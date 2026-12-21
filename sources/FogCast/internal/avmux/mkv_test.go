package avmux

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"io"
	"math"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type parsedMKVBlock struct {
	Track   uint8
	PTSMS   int64
	Flags   byte
	Payload []byte
}

type parsedMKV struct {
	DocType        string
	TimestampScale uint64
	VideoCodec     string
	VideoWidth     uint64
	VideoHeight    uint64
	AudioCodec     string
	SampleRate     float64
	Channels       uint64
	BitDepth       uint64
	Clusters       []int64
	Blocks         []parsedMKVBlock
}

func readEBMLID(data []byte, off int) (uint32, int, error) {
	if off >= len(data) {
		return 0, off, io.EOF
	}
	first := data[off]
	width := 0
	for i := 0; i < 4; i++ {
		if first&(0x80>>i) != 0 {
			width = i + 1
			break
		}
	}
	if width == 0 || off+width > len(data) {
		return 0, off, errors.New("invalid EBML ID")
	}
	var id uint32
	for i := 0; i < width; i++ {
		id = (id << 8) | uint32(data[off+i])
	}
	return id, off + width, nil
}

func readEBMLSize(data []byte, off int) (uint64, bool, int, error) {
	if off >= len(data) {
		return 0, false, off, io.EOF
	}
	first := data[off]
	width := 0
	for i := 0; i < 8; i++ {
		if first&(0x80>>i) != 0 {
			width = i + 1
			break
		}
	}
	if width == 0 || off+width > len(data) {
		return 0, false, off, errors.New("invalid EBML size")
	}
	mask := byte((1 << (8 - width)) - 1)
	val := uint64(first & mask)
	allOnes := (first & mask) == mask
	for i := 1; i < width; i++ {
		val = (val << 8) | uint64(data[off+i])
		if data[off+i] != 0xFF {
			allOnes = false
		}
	}
	return val, allOnes, off + width, nil
}

func parseUInt(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v
}

func parseMKVStream(t *testing.T, data []byte) parsedMKV {
	t.Helper()
	var out parsedMKV
	off := 0

	// EBML header
	id, off, err := readEBMLID(data, off)
	if err != nil || id != ebmlIDHeader {
		t.Fatalf("expected EBML header, got id=%#x err=%v", id, err)
	}
	sz, unk, off, err := readEBMLSize(data, off)
	if err != nil || unk || off+int(sz) > len(data) {
		t.Fatalf("bad EBML header size: sz=%d unk=%v err=%v", sz, unk, err)
	}
	hdrEnd := off + int(sz)
	for off < hdrEnd {
		eid, next, err := readEBMLID(data, off)
		if err != nil {
			t.Fatal(err)
		}
		esz, eunk, next, err := readEBMLSize(data, next)
		if err != nil || eunk {
			t.Fatalf("bad EBML child size: %v", err)
		}
		body := data[next : next+int(esz)]
		if eid == ebmlIDDocType {
			out.DocType = string(body)
		}
		off = next + int(esz)
	}

	// Segment (unknown size)
	id, off, err = readEBMLID(data, off)
	if err != nil || id != mkvIDSegment {
		t.Fatalf("expected Segment, got id=%#x err=%v", id, err)
	}
	_, unk, off, err = readEBMLSize(data, off)
	if err != nil || !unk {
		t.Fatalf("expected unknown-size Segment, unk=%v err=%v", unk, err)
	}

	var curClusterTS int64
	hasCluster := false
	for off < len(data) {
		eid, next, err := readEBMLID(data, off)
		if err != nil {
			t.Fatalf("element at %d: %v", off, err)
		}
		esz, eunk, next, err := readEBMLSize(data, next)
		if err != nil {
			t.Fatalf("size at %d: %v", next, err)
		}
		switch eid {
		case mkvIDInfo:
			if eunk {
				t.Fatal("unexpected unknown-size Info")
			}
			end := next + int(esz)
			for next < end {
				cid, cnext, err := readEBMLID(data, next)
				if err != nil {
					t.Fatal(err)
				}
				csz, _, cnext, err := readEBMLSize(data, cnext)
				if err != nil {
					t.Fatal(err)
				}
				if cid == mkvIDTimestampScale {
					out.TimestampScale = parseUInt(data[cnext : cnext+int(csz)])
				}
				next = cnext + int(csz)
			}
			off = end
		case mkvIDTracks:
			if eunk {
				t.Fatal("unexpected unknown-size Tracks")
			}
			end := next + int(esz)
			for next < end {
				tid, tnext, err := readEBMLID(data, next)
				if err != nil {
					t.Fatal(err)
				}
				tsz, _, tnext, err := readEBMLSize(data, tnext)
				if err != nil {
					t.Fatal(err)
				}
				if tid == mkvIDTrackEntry {
					parseTrackEntry(t, data[tnext:tnext+int(tsz)], &out)
				}
				next = tnext + int(tsz)
			}
			off = end
		case mkvIDCluster:
			if !eunk {
				t.Fatal("expected unknown-size Cluster")
			}
			off = next
			hasCluster = true
			curClusterTS = 0
		case mkvIDClusterTimestamp:
			if !hasCluster || eunk {
				t.Fatal("bad Cluster Timestamp")
			}
			curClusterTS = int64(parseUInt(data[next : next+int(esz)]))
			out.Clusters = append(out.Clusters, curClusterTS)
			off = next + int(esz)
		case mkvIDSimpleBlock:
			if !hasCluster || eunk || esz < 4 || next+int(esz) > len(data) {
				t.Fatalf("bad SimpleBlock: hasCluster=%v unk=%v sz=%d", hasCluster, eunk, esz)
			}
			body := data[next : next+int(esz)]
			track := body[0] & 0x7F
			relTS := int64(int16(binary.BigEndian.Uint16(body[1:3])))
			flags := body[3]
			payload := append([]byte(nil), body[4:]...)
			out.Blocks = append(out.Blocks, parsedMKVBlock{
				Track:   track,
				PTSMS:   curClusterTS + relTS,
				Flags:   flags,
				Payload: payload,
			})
			off = next + int(esz)
		default:
			if eunk {
				t.Fatalf("unknown master element %#x at %d", eid, off)
			}
			off = next + int(esz)
		}
	}
	return out
}

func parseTrackEntry(t *testing.T, body []byte, out *parsedMKV) {
	t.Helper()
	var trackNum uint64
	var codec string
	var vw, vh uint64
	var sr float64
	var ch, bd uint64
	off := 0
	for off < len(body) {
		id, next, err := readEBMLID(body, off)
		if err != nil {
			t.Fatal(err)
		}
		sz, _, next, err := readEBMLSize(body, next)
		if err != nil {
			t.Fatal(err)
		}
		val := body[next : next+int(sz)]
		switch id {
		case mkvIDTrackNumber:
			trackNum = parseUInt(val)
		case mkvIDCodecID:
			codec = string(val)
		case mkvIDVideo:
			sub := 0
			for sub < len(val) {
				sid, snext, err := readEBMLID(val, sub)
				if err != nil {
					t.Fatal(err)
				}
				ssz, _, snext, err := readEBMLSize(val, snext)
				if err != nil {
					t.Fatal(err)
				}
				switch sid {
				case mkvIDPixelWidth:
					vw = parseUInt(val[snext : snext+int(ssz)])
				case mkvIDPixelHeight:
					vh = parseUInt(val[snext : snext+int(ssz)])
				}
				sub = snext + int(ssz)
			}
		case mkvIDAudio:
			sub := 0
			for sub < len(val) {
				sid, snext, err := readEBMLID(val, sub)
				if err != nil {
					t.Fatal(err)
				}
				ssz, _, snext, err := readEBMLSize(val, snext)
				if err != nil {
					t.Fatal(err)
				}
				switch sid {
				case mkvIDSamplingFrequency:
					sr = math.Float64frombits(binary.BigEndian.Uint64(val[snext : snext+int(ssz)]))
				case mkvIDChannels:
					ch = parseUInt(val[snext : snext+int(ssz)])
				case mkvIDBitDepth:
					bd = parseUInt(val[snext : snext+int(ssz)])
				}
				sub = snext + int(ssz)
			}
		}
		off = next + int(sz)
	}
	switch trackNum {
	case 1:
		out.VideoCodec, out.VideoWidth, out.VideoHeight = codec, vw, vh
	case 2:
		out.AudioCodec, out.SampleRate, out.Channels, out.BitDepth = codec, sr, ch, bd
	}
}

func TestEncodeVINTSizeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		n    uint64
		want []byte
	}{
		{0, []byte{0x80}},
		{126, []byte{0xFE}},
		{127, []byte{0x40, 0x7F}},
		{16382, []byte{0x7F, 0xFE}},
		{16383, []byte{0x20, 0x3F, 0xFF}},
		{2097150, []byte{0x3F, 0xFF, 0xFE}},
		{2097151, []byte{0x10, 0x1F, 0xFF, 0xFF}},
	} {
		got, err := encodeVINTSize(tc.n)
		if err != nil {
			t.Fatalf("encodeVINTSize(%d): %v", tc.n, err)
		}
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("encodeVINTSize(%d) = %x, want %x", tc.n, got, tc.want)
		}
		decoded, unk, end, err := readEBMLSize(got, 0)
		if err != nil || unk || end != len(got) || decoded != tc.n {
			t.Fatalf("round-trip %d -> decoded=%d unk=%v end=%d err=%v", tc.n, decoded, unk, end, err)
		}
	}
}

func TestAlignTimestampMS(t *testing.T) {
	if got := AlignTimestampMS(100, 200); got != 0 {
		t.Fatalf("backward clamp = %d, want 0", got)
	}
	if got := AlignTimestampMS(500, 500); got != 0 {
		t.Fatalf("equal = %d, want 0", got)
	}
	if got := AlignTimestampMS(1_499_999, 0); got != 1 {
		t.Fatalf("round down = %d, want 1", got)
	}
	if got := AlignTimestampMS(1_500_000, 0); got != 2 {
		t.Fatalf("round half-up = %d, want 2", got)
	}
	if got := AlignTimestampMS(1_000_000_000+125_000_000, 1_000_000_000); got != 125 {
		t.Fatalf("exact ms = %d, want 125", got)
	}
}

func TestReadFESFFrameAndFESAChunk(t *testing.T) {
	rgb := make([]byte, 4*2*3)
	for i := range rgb {
		rgb[i] = byte(i * 3)
	}
	fhdr, err := protocol.EncodeRawStreamFrameHeader(protocol.RawStreamFrameHeader{
		Width: 4, Height: 2, PixelFormat: protocol.DisplayFramePixelFormatRGB24,
		Source: protocol.DisplayFrameSourceRaw, Sequence: 7, MonoNS: 123_456_789, PayloadBytes: uint32(len(rgb)),
	})
	if err != nil {
		t.Fatal(err)
	}
	gotFH, gotRGB, err := ReadFESFFrame(bytes.NewReader(append(fhdr[:], rgb...)))
	if err != nil || gotFH.Sequence != 7 || gotFH.MonoNS != 123_456_789 || !bytes.Equal(gotRGB, rgb) {
		t.Fatalf("ReadFESFFrame mismatch: hdr=%+v err=%v", gotFH, err)
	}
	if _, _, err := ReadFESFFrame(bytes.NewReader(append(fhdr[:], rgb[:3]...))); err == nil {
		t.Fatal("expected error for truncated FESF payload")
	}
	bad := append([]byte(nil), fhdr[:]...)
	bad[0] = 'X'
	if _, _, err := ReadFESFFrame(bytes.NewReader(bad)); err == nil {
		t.Fatal("expected error for invalid FESF magic")
	}

	pcm := make([]byte, 16)
	for i := range pcm {
		pcm[i] = byte(0xA0 + i)
	}
	ahdr, err := protocol.EncodeRawAudioStreamHeader(protocol.RawAudioStreamHeader{
		SampleRate: 48000, Channels: 2, Sequence: 9, MonoNS: 222_333_444, PayloadBytes: uint32(len(pcm)),
	})
	if err != nil {
		t.Fatal(err)
	}
	gotAH, gotPCM, err := ReadFESAChunk(bytes.NewReader(append(ahdr[:], pcm...)))
	if err != nil || gotAH.Sequence != 9 || gotAH.MonoNS != 222_333_444 || !bytes.Equal(gotPCM, pcm) {
		t.Fatalf("ReadFESAChunk mismatch: hdr=%+v err=%v", gotAH, err)
	}
	if _, _, err := ReadFESAChunk(bytes.NewReader(append(ahdr[:], pcm[:4]...))); err == nil {
		t.Fatal("expected error for truncated FESA payload")
	}
}

func TestMKVWriterInterleavedClustersAndResolutionChange(t *testing.T) {
	cfg := MKVConfig{Width: 16, Height: 8, SampleRate: 48000, Channels: 2, BitDepth: 16}
	var out bytes.Buffer
	mw, err := NewMKVWriter(&out, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteHeader(cfg); err != nil {
		t.Fatal(err)
	}

	rgb1 := bytes.Repeat([]byte{0x10, 0x80, 0xE0}, 16*8)
	j1, scratch, err := EncodeRGB24JPEG(rgb1, 16, 8, 80, nil)
	if err != nil {
		t.Fatal(err)
	}
	rgb2 := bytes.Repeat([]byte{0xF0, 0x20, 0x40}, 32*16)
	j2, _, err := EncodeRGB24JPEG(rgb2, 32, 16, 80, scratch)
	if err != nil {
		t.Fatal(err)
	}
	pcm1 := []byte{1, 0, 2, 0, 3, 0, 4, 0}
	pcm2 := []byte{5, 0, 6, 0, 7, 0, 8, 0}

	if err := mw.WriteVideo(100, j1); err != nil {
		t.Fatal(err)
	}
	// Slightly earlier audio timestamp inside the same cluster (rel = -15 ms).
	if err := mw.WriteAudio(85, pcm1); err != nil {
		t.Fatal(err)
	}
	// Video >= 1000 ms after cluster base starts a new cluster.
	if err := mw.WriteVideo(1100, j2); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteAudio(1120, pcm2); err != nil {
		t.Fatal(err)
	}

	parsed := parseMKVStream(t, out.Bytes())
	if parsed.DocType != "matroska" || parsed.TimestampScale != 1_000_000 {
		t.Fatalf("unexpected header: %+v", parsed)
	}
	if parsed.VideoCodec != "V_MJPEG" || parsed.VideoWidth != 16 || parsed.VideoHeight != 8 {
		t.Fatalf("unexpected video track: %+v", parsed)
	}
	if parsed.AudioCodec != "A_PCM/INT/LIT" || parsed.SampleRate != 48000 || parsed.Channels != 2 || parsed.BitDepth != 16 {
		t.Fatalf("unexpected audio track: %+v", parsed)
	}
	if len(parsed.Clusters) != 2 || parsed.Clusters[0] != 100 || parsed.Clusters[1] != 1100 {
		t.Fatalf("clusters = %v, want [100 1100]", parsed.Clusters)
	}
	if len(parsed.Blocks) != 4 {
		t.Fatalf("blocks = %d, want 4", len(parsed.Blocks))
	}
	wantPTS := []int64{100, 85, 1100, 1120}
	wantTrack := []uint8{1, 2, 1, 2}
	for i, blk := range parsed.Blocks {
		if blk.Track != wantTrack[i] || blk.PTSMS != wantPTS[i] || blk.Flags != 0x80 {
			t.Fatalf("block[%d] = {track:%d pts:%d flags:%#x}, want {%d %d 0x80}", i, blk.Track, blk.PTSMS, blk.Flags, wantTrack[i], wantPTS[i])
		}
	}
	img1, err := jpeg.Decode(bytes.NewReader(parsed.Blocks[0].Payload))
	if err != nil || img1.Bounds().Dx() != 16 || img1.Bounds().Dy() != 8 {
		t.Fatalf("decoded frame 1 invalid: err=%v", err)
	}
	img2, err := jpeg.Decode(bytes.NewReader(parsed.Blocks[2].Payload))
	if err != nil || img2.Bounds().Dx() != 32 || img2.Bounds().Dy() != 16 {
		t.Fatalf("decoded frame 2 invalid: err=%v", err)
	}
	if !bytes.Equal(parsed.Blocks[1].Payload, pcm1) || !bytes.Equal(parsed.Blocks[3].Payload, pcm2) {
		t.Fatal("PCM payloads did not match")
	}
}
