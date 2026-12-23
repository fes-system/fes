package chd

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

// A tiny uncompressed GD-ROM layout. The GD data lengths are 2, 1, 4,
// the disc LBAs are 0, 3, 8, and the CHD frame offsets are 0, 4, 12.
// The Dreamcast-specific density break is checked by the caller.
func gdFixture() []byte {
	const hunk = 4 * FrameBytes
	buf := make([]byte, 4*hunk)
	be := binary.BigEndian
	copy(buf, "MComprHD")
	be.PutUint32(buf[8:], HeaderV5Bytes)
	be.PutUint32(buf[12:], 5)
	be.PutUint64(buf[32:], 16*FrameBytes)
	be.PutUint64(buf[40:], 1024)
	be.PutUint64(buf[48:], HeaderV5Bytes)
	be.PutUint32(buf[56:], hunk)
	be.PutUint32(buf[60:], FrameBytes)
	off := HeaderV5Bytes
	for i, row := range []string{
		"TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:3 PAD:1",
		"TRACK:2 TYPE:AUDIO SUBTYPE:NONE FRAMES:5 PAD:4",
		"TRACK:3 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:4 PAD:0",
	} {
		row += " PREGAP:0 PGTYPE:MODE1 PGSUB:NONE POSTGAP:0\x00"
		copy(buf[off:], "CHGD")
		be.PutUint32(buf[off+4:], uint32(len(row)))
		copy(buf[off+16:], row)
		next := off + 16 + len(row)
		if i < 2 {
			be.PutUint64(buf[off+8:], uint64(next))
		}
		off = next
	}
	for i, block := range []uint32{1, 2, 0, 3} {
		be.PutUint32(buf[1024+4*i:], block)
	}
	copy(buf[hunk:], "\x11\x22\x33\x44")
	copy(buf[2*hunk:], "\x55\x66\x77\x88")
	copy(buf[3*hunk:], "\x99\xaa\xbb\xcc")
	return buf
}

func TestOpenGDTrackAlignmentAndAudio(t *testing.T) {
	buf := gdFixture()
	if _, err := OpenCD(bytes.NewReader(buf), int64(len(buf)), 16); err == nil {
		t.Fatal("ordinary CD reader accepted a GD-ROM")
	}
	if _, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 15); err == nil {
		t.Fatal("frame limit ignored alignment")
	}
	cd, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 16)
	if err != nil {
		t.Fatal(err)
	}
	tracks := cd.Tracks()
	if len(tracks) != 3 {
		t.Fatalf("tracks = %v", tracks)
	}
	// Prefixes and sizes match chdman 0.276 extractcd -o test.gdi.
	for i, want := range []struct {
		start, frames, pad int64
		prefix             string
	}{
		{0, 3, 1, "\x11\x22\x33\x44"},
		{4, 5, 4, "\x66\x55\x88\x77"},
		{12, 4, 0, "\x99\xaa\xbb\xcc"},
	} {
		tr := tracks[i]
		if tr.CHDStart != want.start || tr.Frames != want.frames || tr.Pad != want.pad {
			t.Fatalf("track %d = %+v", i+1, tr)
		}
		data, err := io.ReadAll(cd.NewTrackReader(i, 0, tr.Frames-tr.Pad, 0))
		if err != nil || len(data) != int(want.frames-want.pad)*SectorBytes || !bytes.HasPrefix(data, []byte(want.prefix)) {
			t.Fatalf("track %d: unexpected data (%d bytes), %v", i+1, len(data), err)
		}
		if err := cd.ReadSector(data[:SectorBytes], i, tr.Frames-tr.Pad, 0); err == nil {
			t.Fatalf("track %d read past the data end", i+1)
		}
	}
}

func TestOpenGDRejectsBadMetadata(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"CHGD", "CHT2"}, {"CHGD", "CHGT"}, {"CHGD", "CHTR"},
		{"TRACK:2", "TRACK:3"}, {"PAD:1", "PAD:3"}, {"PAD:1", "PAD:x"},
		{"PAD:1", "XXX:1"}, {"PREGAP:0", "PREGAP:1"}, {"POSTGAP:0", "POSTGAP:1"},
		{"MODE1_RAW", "MODE2_RAW"}, {"SUBTYPE:NONE", "SUBTYPE:RW  "},
		{"FRAMES:5", "FRAMES:9"},
	} {
		buf := bytes.Replace(gdFixture(), []byte(tc.from), []byte(tc.to), 1)
		if _, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 16); err == nil {
			t.Errorf("accepted %q replaced with %q", tc.from, tc.to)
		}
	}
	buf := gdFixture()
	clear(buf[40:48])
	if _, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 16); err == nil {
		t.Error("accepted a missing hunk map")
	}
	buf = gdFixture()
	binary.BigEndian.PutUint64(buf[32:], 20*FrameBytes)
	if _, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 20); err == nil {
		t.Error("accepted trailing logical frames")
	}
	for _, spec := range []string{"FRAMES:9223372036854775807 PAD:0", "FRAMES:3 PAD:1 PAD:0", "FRAMES:3 PAD:-1"} {
		buf := gdFixture()
		off := HeaderV5Bytes
		row := "TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE " + spec + " PREGAP:0 PGTYPE:MODE1 PGSUB:NONE POSTGAP:0"
		binary.BigEndian.PutUint32(buf[off+4:], uint32(len(row)))
		binary.BigEndian.PutUint64(buf[off+8:], 0)
		binary.BigEndian.PutUint64(buf[32:], 4*FrameBytes)
		copy(buf[off+16:], row)
		if _, err := OpenGD(bytes.NewReader(buf), int64(len(buf)), 16); err == nil {
			t.Errorf("accepted %q", row)
		}
	}
}

func TestHunkCRC16(t *testing.T) {
	if got := crc16CCITT([]byte("123456789")); got != 0x29b1 {
		t.Errorf("CRC-16-CCITT = %04x", got)
	}
}
