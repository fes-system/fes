package chd

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readExpectedSHA(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func streamDisc(t *testing.T, cd *CD) []byte {
	t.Helper()
	var out bytes.Buffer
	var lba int64
	for i, tr := range cd.Tracks() {
		if tr.Pregap > 0 && !tr.PregapInFile {
			out.Write(make([]byte, tr.Pregap*SectorBytes))
			lba += tr.Pregap
		}
		data, err := io.ReadAll(cd.NewTrackReader(i, 0, tr.Frames, lba))
		if err != nil {
			t.Fatalf("track %d read failed: %v", tr.Number, err)
		}
		if int64(len(data)) != tr.Frames*SectorBytes {
			t.Fatalf("track %d len = %d, want %d", tr.Number, len(data), tr.Frames*SectorBytes)
		}
		out.Write(data)
		lba += tr.Frames
	}
	return out.Bytes()
}

func TestOpenCDAllCodecsMatchExpected(t *testing.T) {
	want := readExpectedSHA(t, "pce_expected.sha256")
	for _, name := range []string{"none", "cdlz", "cdzl", "cdfl", "lzma", "zlib", "flac", "huff", "combo"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("testdata", "pce_"+name+".chd")
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			cd, err := OpenCD(f, info.Size(), 0)
			if err != nil {
				t.Fatalf("OpenCD(%s): %v", name, err)
			}
			tracks := cd.Tracks()
			if len(tracks) != 4 {
				t.Fatalf("tracks = %d, want 4", len(tracks))
			}
			if tracks[0].Type != TrackMode1Raw || tracks[0].Frames != 4 || tracks[0].Pregap != 0 {
				t.Fatalf("track 1 = %+v", tracks[0])
			}
			if tracks[1].Type != TrackAudio || tracks[1].Frames != 6 || tracks[1].Pregap != 2 || !tracks[1].PregapInFile {
				t.Fatalf("track 2 = %+v", tracks[1])
			}
			if tracks[2].Type != TrackAudio || tracks[2].Frames != 3 || tracks[2].Pregap != 2 || tracks[2].PregapInFile {
				t.Fatalf("track 3 = %+v", tracks[2])
			}
			if tracks[3].Type != TrackAudio || tracks[3].Frames != 20 {
				t.Fatalf("track 4 = %+v", tracks[3])
			}
			raw := streamDisc(t, cd)
			sum := sha256.Sum256(raw)
			if got := hex.EncodeToString(sum[:]); got != want {
				t.Fatalf("codec %s sha256 = %s, want %s (len=%d)", name, got, want, len(raw))
			}
		})
	}
}

func TestOpenCDMode1AndMode2AndPostgap(t *testing.T) {
	want := readExpectedSHA(t, "mixed_expected.sha256")
	f, err := os.Open(filepath.Join("testdata", "mixed_cdzl.chd"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	cd, err := OpenCD(f, info.Size(), 0)
	if err != nil {
		t.Fatal(err)
	}
	tracks := cd.Tracks()
	if len(tracks) != 3 {
		t.Fatalf("tracks = %d, want 3", len(tracks))
	}
	if tracks[0].Type != TrackMode1 || tracks[0].Frames != 2 {
		t.Fatalf("track 1 = %+v", tracks[0])
	}
	if tracks[1].Type != TrackMode2Raw || tracks[1].Frames != 2 {
		t.Fatalf("track 2 = %+v", tracks[1])
	}
	if tracks[2].Type != TrackAudio || tracks[2].Frames != 2 || tracks[2].Postgap != 1 {
		t.Fatalf("track 3 = %+v", tracks[2])
	}
	raw := streamDisc(t, cd)
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("mixed sha256 = %s, want %s (len=%d)", got, want, len(raw))
	}
}

// A PlayStation data track's Mode 2 Form 1 sectors carry P/Q ECC computed with
// their 4 header bytes taken as zero; chdman strips that ECC and the reader
// must regenerate it the same way. The fixture is 160 synthetic sectors with
// valid EDC and ECC, compressed by chdman 0.276.
func TestOpenCDRegeneratesModeTwoECC(t *testing.T) {
	want := readExpectedSHA(t, "mode2_expected.sha256")
	for _, name := range []string{"mode2_cdlz.chd", "mode2_cdzl.chd"} {
		t.Run(name, func(t *testing.T) {
			f, err := os.Open(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			cd, err := OpenCD(f, info.Size(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if tracks := cd.Tracks(); len(tracks) != 1 || tracks[0].Type != TrackMode2Raw || tracks[0].Frames != 160 {
				t.Fatalf("tracks = %+v", tracks)
			}
			raw := streamDisc(t, cd)
			sum := sha256.Sum256(raw)
			if got := hex.EncodeToString(sum[:]); got != want {
				t.Fatalf("sha256 = %s, want %s (len=%d)", got, want, len(raw))
			}
		})
	}
}

func TestOpenCDMatchesChdmanExtractCDLive(t *testing.T) {
	if _, err := exec.LookPath("chdman"); err != nil {
		t.Skip("chdman not installed")
	}
	for _, name := range []string{"none", "cdlz", "cdzl", "cdfl", "lzma", "zlib", "flac", "huff", "combo"} {
		t.Run(name, func(t *testing.T) {
			chdPath, err := filepath.Abs(filepath.Join("testdata", "pce_"+name+".chd"))
			if err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			cueOut := filepath.Join(tmp, "out.cue")
			binOut := filepath.Join(tmp, "out.bin")
			cmd := exec.CommandContext(t.Context(), "chdman", "extractcd", "-i", chdPath, "-o", cueOut, "-ob", binOut)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("extractcd: %v\n%s", err, out)
			}
			wantBin, err := os.ReadFile(binOut)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(chdPath)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			cd, err := OpenCD(f, info.Size(), 0)
			if err != nil {
				t.Fatal(err)
			}
			// Compare exact frames stored in CHD (excluding synthesized pregap of track 3).
			var got bytes.Buffer
			var lba int64
			for i, tr := range cd.Tracks() {
				if tr.Pregap > 0 && !tr.PregapInFile {
					lba += tr.Pregap
				}
				data, err := io.ReadAll(cd.NewTrackReader(i, 0, tr.Frames, lba))
				if err != nil {
					t.Fatal(err)
				}
				got.Write(data)
				lba += tr.Frames
			}
			if !bytes.Equal(got.Bytes(), wantBin) {
				t.Fatalf("codec %s output (%d bytes) differs from chdman extractcd (%d bytes)", name, got.Len(), len(wantBin))
			}
		})
	}
}

func TestOpenCDCHTRMetadataV1(t *testing.T) {
	// Synthesize a minimal uncompressed v5 CD CHD carrying CHTR (v1) metadata.
	const frames = 2
	const hunkBytes = 4 * FrameBytes
	meta := []byte("TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:2\x00")
	metaOff := uint64(HeaderV5Bytes)
	mapOff := metaOff + 16 + uint64(len(meta))
	dataOff := uint64(hunkBytes) // block index 1

	buf := make([]byte, int(dataOff)+hunkBytes)
	copy(buf[0:8], "MComprHD")
	binary.BigEndian.PutUint32(buf[8:12], HeaderV5Bytes)
	binary.BigEndian.PutUint32(buf[12:16], 5)
	binary.BigEndian.PutUint64(buf[32:40], 4*FrameBytes)
	binary.BigEndian.PutUint64(buf[40:48], mapOff)
	binary.BigEndian.PutUint64(buf[48:56], metaOff)
	binary.BigEndian.PutUint32(buf[56:60], hunkBytes)
	binary.BigEndian.PutUint32(buf[60:64], FrameBytes)

	copy(buf[metaOff:metaOff+4], "CHTR")
	buf[metaOff+5] = byte(len(meta) >> 16)
	buf[metaOff+6] = byte(len(meta) >> 8)
	buf[metaOff+7] = byte(len(meta))
	copy(buf[metaOff+16:], meta)

	binary.BigEndian.PutUint32(buf[mapOff:mapOff+4], 1)
	for i := range SectorBytes {
		buf[int(dataOff)+i] = byte(i)
	}

	cd, err := OpenCD(bytes.NewReader(buf), int64(len(buf)), 0)
	if err != nil {
		t.Fatal(err)
	}
	tracks := cd.Tracks()
	if len(tracks) != 1 || tracks[0].Type != TrackMode1Raw || tracks[0].Frames != frames {
		t.Fatalf("tracks = %+v", tracks)
	}
	var sec [SectorBytes]byte
	if err := cd.ReadSector(sec[:], 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if sec[1] != 1 || sec[255] != 255 {
		t.Fatalf("unexpected sector bytes: %x %x", sec[1], sec[255])
	}
}

func TestOpenCDRejectsInvalidImages(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("testdata", "pce_none.chd"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		make func() []byte
		max  int64
	}{
		{"too small", func() []byte { return base[:64] }, 0},
		{"bad magic", func() []byte { b := bytes.Clone(base); b[0] = 'X'; return b }, 0},
		{"bad version", func() []byte { b := bytes.Clone(base); binary.BigEndian.PutUint32(b[12:16], 4); return b }, 0},
		{"non-CD unit", func() []byte { b := bytes.Clone(base); binary.BigEndian.PutUint32(b[60:64], 512); return b }, 0},
		{"parent SHA1", func() []byte { b := bytes.Clone(base); b[104] = 1; return b }, 0},
		{"oversized", func() []byte { return base }, 4},
		{"truncated hunk", func() []byte { return base[:len(base)-100] }, 0},
		{"missing metadata", func() []byte { b := bytes.Clone(base); binary.BigEndian.PutUint64(b[48:56], 0); return b }, 0},
		{"metadata loop", func() []byte {
			b := bytes.Clone(base)
			off := binary.BigEndian.Uint64(b[48:56])
			binary.BigEndian.PutUint64(b[off+8:off+16], off)
			return b
		}, 0},
		{"corrupt compressed map CRC", func() []byte {
			c, err := os.ReadFile(filepath.Join("testdata", "pce_cdzl.chd"))
			if err != nil {
				t.Fatal(err)
			}
			mapOff := binary.BigEndian.Uint64(c[40:48])
			c[mapOff+10] ^= 0xFF
			return c
		}, 0},
		{"corrupt hunk payload CRC", func() []byte {
			c, err := os.ReadFile(filepath.Join("testdata", "pce_cdzl.chd"))
			if err != nil {
				t.Fatal(err)
			}
			mapOff := binary.BigEndian.Uint64(c[40:48])
			firstOff := uint64(c[mapOff+4])<<40 | uint64(c[mapOff+5])<<32 | uint64(c[mapOff+6])<<24 |
				uint64(c[mapOff+7])<<16 | uint64(c[mapOff+8])<<8 | uint64(c[mapOff+9])
			c[firstOff+20] ^= 0xFF
			return c
		}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.make()
			cd, err := OpenCD(bytes.NewReader(data), int64(len(data)), tc.max)
			if err == nil {
				_, err = io.ReadAll(cd.NewTrackReader(0, 0, cd.Tracks()[0].Frames, 0))
			}
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestOpenCDRejectsParentMapEntry(t *testing.T) {
	// Single-hunk compressed map with type = PARENT (6) and valid CRC-16.
	var buf [HeaderV5Bytes + 64]byte
	copy(buf[0:8], "MComprHD")
	binary.BigEndian.PutUint32(buf[8:12], HeaderV5Bytes)
	binary.BigEndian.PutUint32(buf[12:16], 5)
	copy(buf[16:20], "zlib")
	binary.BigEndian.PutUint64(buf[32:40], 4*FrameBytes)
	mapOff := uint64(HeaderV5Bytes)
	binary.BigEndian.PutUint64(buf[40:48], mapOff)
	binary.BigEndian.PutUint32(buf[56:60], 4*FrameBytes)
	binary.BigEndian.PutUint32(buf[60:64], FrameBytes)
	// No metadata needed since OpenCD fails on missing metadata first; attach valid CHTR.
	meta := []byte("TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:1\x00")
	out := make([]byte, HeaderV5Bytes+16+len(meta)+32)
	copy(out, buf[:])
	metaOff := uint64(HeaderV5Bytes)
	newMapOff := metaOff + 16 + uint64(len(meta))
	binary.BigEndian.PutUint64(out[40:48], newMapOff)
	binary.BigEndian.PutUint64(out[48:56], metaOff)
	copy(out[metaOff:metaOff+4], "CHTR")
	out[metaOff+7] = byte(len(meta))
	copy(out[metaOff+16:], meta)
	// Compressed map: 9 bytes of tree (16 * 4 bits = 8 bytes + 1 byte for symbol 6).
	// Wait: use 1-symbol degenerate tree? Actually set all 16 lengths to 4 bits (complete tree).
	mapData := []byte{0x44, 0x44, 0x44, 0x44, 0x44, 0x44, 0x44, 0x44, 0x60}
	binary.BigEndian.PutUint32(out[newMapOff:newMapOff+4], uint32(len(mapData)))
	copy(out[newMapOff+16:], mapData)
	if _, err := OpenCD(bytes.NewReader(out), int64(len(out)), 0); err == nil {
		t.Fatal("expected parent map entry error")
	}
}

func TestDecodeLZMASlot4AndEOS(t *testing.T) {
	// Raw LZMA1 (lc=3, lp=0, pb=2) for bytes.Repeat([]byte("abcde"), 100),
	// exercising distance slot 4 (rep0 == 4, base == -1) and EOS marker.
	src, err := hex.DecodeString("00309888983ed5f7c35c87b57dfffffdcc2000")
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("abcde"), 100)
	got := make([]byte, len(want))
	if err := decodeLZMA(got, src); err != nil {
		t.Fatalf("decodeLZMA slot 4 failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("decodeLZMA slot 4 mismatch: got %d bytes", len(got))
	}

	// Requesting more bytes than the stream produces must hit the 0xFFFFFFFF
	// EOS marker and return io.ErrUnexpectedEOF on both 32-bit and 64-bit hosts.
	tooLarge := make([]byte, len(want)+16)
	if err := decodeLZMA(tooLarge, src); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("decodeLZMA early EOS err = %v, want io.ErrUnexpectedEOF", err)
	}
}
