package protocol

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCueSheetAndLineErrors(t *testing.T) {
	cue := `FILE "disc.bin" BINARY
  TRACK 01 MODE1/2352
    INDEX 01 00:00:00
  TRACK 02 AUDIO
    PREGAP 00:02:00
    FLAGS DCP
    INDEX 00 00:00:02
    INDEX 01 00:00:04
  TRACK 03 AUDIO
    FLAGS dcp pre
    INDEX 01 00:00:07
`
	sizes := map[string]int64{"disc.bin": 10 * 2352}
	tracks, err := ParseCueSheet(cue, func(name string) (int64, error) {
		sz, ok := sizes[name]
		if !ok {
			return 0, http.ErrMissingFile
		}
		return sz, nil
	})
	if err != nil {
		t.Fatalf("ParseCueSheet: %v", err)
	}
	if len(tracks) != 3 || tracks[0].Type != "MODE1/2352" || tracks[0].StartLBA != 0 ||
		tracks[0].EndLBA != 2 || tracks[0].Control != 0 ||
		tracks[1].Number != 2 || !tracks[1].IsAudio || tracks[1].Control != 0x02 ||
		tracks[1].StartLBA != 154 || tracks[1].EndLBA != 157 ||
		tracks[2].Number != 3 || !tracks[2].IsAudio || tracks[2].Control != 0x03 ||
		tracks[2].StartLBA != 157 || tracks[2].EndLBA != 160 {
		t.Fatalf("unexpected tracks: %+v", tracks)
	}

	if _, err := ParseCueSheet("CATALOG 0123456789012\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 1:") {
		t.Fatalf("expected line-numbered CATALOG error, got %v", err)
	}
	if _, err := ParseCueSheet("FLAGS DCP\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 1:") {
		t.Fatalf("expected line-numbered FLAGS-before-TRACK error, got %v", err)
	}
	if _, err := ParseCueSheet("FILE \"disc.bin\" BINARY\nTRACK 01 AUDIO\nFLAGS\nINDEX 01 00:00:00\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 3:") {
		t.Fatalf("expected line-numbered empty FLAGS error, got %v", err)
	}
	if _, err := ParseCueSheet("FILE \"disc.bin\" BINARY\nTRACK 01 AUDIO\nFLAGS SCMS\nINDEX 01 00:00:00\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 3:") {
		t.Fatalf("expected line-numbered unsupported SCMS error, got %v", err)
	}
	if _, err := ParseCueSheet("FILE \"disc.bin\" BINARY\nTRACK 01 AUDIO\nFLAGS BOGUS\nINDEX 01 00:00:00\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 3:") {
		t.Fatalf("expected line-numbered unknown FLAGS error, got %v", err)
	}
	if _, err := ParseCueSheet("FILE \"missing.bin\" BINARY\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n", func(string) (int64, error) { return 0, http.ErrMissingFile }); err == nil || !strings.Contains(err.Error(), "cue line 1:") {
		t.Fatalf("expected line-numbered missing file error, got %v", err)
	}
	if _, err := ParseCueSheet("FILE \"odd.bin\" BINARY\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n", func(string) (int64, error) { return 2353, nil }); err == nil || !strings.Contains(err.Error(), "cue line 2:") {
		t.Fatalf("expected line-numbered unaligned audio error, got %v", err)
	}
}

func TestCDHeadersAndBounds(t *testing.T) {
	sha := strings.Repeat("c", 64)
	h := make(http.Header)
	LibraryMachineBinding{
		GameID: "doom-cd",
		CD:     &StagedCD{SHA256: sha, Size: AtapiCdMinBytes},
	}.SetHeaders(h)
	got, ok := LibraryMachineHeaders(h)
	if !ok || got == nil || got.CD == nil || got.CD.SHA256 != sha {
		t.Fatalf("LibraryMachineHeaders(CD) = %+v, ok=%v", got, ok)
	}
	if !AdmitAtapiCdSize(AtapiCdMaxBytes) || AdmitAtapiCdSize(AtapiCdMaxBytes+1) {
		t.Fatal("ATAPI CD max size bounds wrong")
	}
	if !AdmitAtapiCdName("DESCENT.ISO") || !AdmitAtapiCdName("disc.cue") || AdmitAtapiCdName("track01.bin") {
		t.Fatal("AdmitAtapiCdName should admit .iso and .cue")
	}
}

func TestPlanAndStreamCueDiscFesCd01(t *testing.T) {
	dir := t.TempDir()
	bin1 := bytes.Repeat([]byte{0x11}, 4*2352)
	bin2 := bytes.Repeat([]byte{0x22}, 3*2352)
	if err := os.WriteFile(filepath.Join(dir, "t1.bin"), bin1, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "t2.bin"), bin2, 0o600); err != nil {
		t.Fatal(err)
	}
	cue := "FILE \"t1.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n" +
		"FILE \"t2.bin\" BINARY\n  TRACK 02 AUDIO\n    PREGAP 00:00:02\n    FLAGS DCP PRE 4CH\n    INDEX 01 00:00:00\n"
	cuePath := filepath.Join(dir, "disc.cue")
	if err := os.WriteFile(cuePath, []byte(cue), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanCueDisc(cuePath)
	if err != nil {
		t.Fatalf("PlanCueDisc: %v", err)
	}
	if len(plan.Tracks) != 2 || len(plan.Files) != 2 || plan.TotalBytes != int64(FesCdHeaderBytes+len(bin1)+len(bin2)) {
		t.Fatalf("unexpected plan: tracks=%d files=%d total=%d", len(plan.Tracks), len(plan.Files), plan.TotalBytes)
	}
	rc, err := OpenCueDiscStream(plan)
	if err != nil {
		t.Fatalf("OpenCueDiscStream: %v", err)
	}
	container, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || int64(len(container)) != plan.TotalBytes {
		t.Fatalf("stream len=%d err=%v", len(container), err)
	}
	if err := ValidateFesCdHeader(container[:FesCdHeaderBytes], int64(len(container))); err != nil {
		t.Fatalf("ValidateFesCdHeader: %v", err)
	}
	if binary.LittleEndian.Uint32(container[16:20]) != 9 {
		t.Fatalf("total_sectors = %d, want 9", binary.LittleEndian.Uint32(container[16:20]))
	}
	if got := container[32+1]; got != 0x14 {
		t.Fatalf("track 1 adr_ctrl = %#x, want 0x14", got)
	}
	if got := container[32+FesCdTrackBytes+1]; got != 0x1b {
		t.Fatalf("track 2 adr_ctrl = %#x, want 0x1b (ADR=1 | PRE | DCP | 4CH)", got)
	}
	if !bytes.Equal(container[FesCdHeaderBytes:FesCdHeaderBytes+len(bin1)], bin1) ||
		!bytes.Equal(container[FesCdHeaderBytes+len(bin1):], bin2) {
		t.Fatal("stream payload mismatch")
	}

	// Corrupt payload length must fail ValidateFesCdHeader.
	if err := ValidateFesCdHeader(container[:FesCdHeaderBytes], int64(len(container))-1); err == nil {
		t.Fatal("ValidateFesCdHeader accepted mismatched file length")
	}

	// Path traversal in CUE FILE must be rejected.
	badCue := filepath.Join(dir, "bad.cue")
	if err := os.WriteFile(badCue, []byte("FILE \"../escape.bin\" BINARY\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanCueDisc(badCue); err == nil {
		t.Fatal("PlanCueDisc accepted path traversal")
	}
}

// A CD-i disc's cue as Redump writes it: a CATALOG line and one CDI/2352
// track, raw Mode 2 sectors packed as a MODE2/2352 track is. CATALOG stays
// refused in any other cue.
func TestPlanCueDiscCdiTrack(t *testing.T) {
	dir := t.TempDir()
	bin := bytes.Repeat([]byte{0x33}, 5*2352)
	if err := os.WriteFile(filepath.Join(dir, "cdi.bin"), bin, 0o600); err != nil {
		t.Fatal(err)
	}
	cuePath := filepath.Join(dir, "cdi.cue")
	cue := "CATALOG 0000000000000\nFILE \"cdi.bin\" BINARY\n  TRACK 01 CDI/2352\n    INDEX 01 00:00:00\n"
	if err := os.WriteFile(cuePath, []byte(cue), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanCueDisc(cuePath)
	if err != nil {
		t.Fatalf("PlanCueDisc: %v", err)
	}
	e := plan.Header[32:]
	if len(plan.Tracks) != 1 || e[1] != 0x14 || binary.LittleEndian.Uint16(e[4:6]) != 2352 ||
		binary.LittleEndian.Uint16(e[6:8]) != 24 || binary.LittleEndian.Uint32(e[16:20]) != 5 {
		t.Fatalf("CD-i track entry = % x, tracks %+v", e[:24], plan.Tracks)
	}
	size := func(string) (int64, error) { return 5 * 2352, nil }
	for _, other := range []string{"MODE2/2352", "MODE1/2352", "AUDIO"} {
		text := "CATALOG 0000000000000\nFILE \"cdi.bin\" BINARY\n  TRACK 01 " + other + "\n    INDEX 01 00:00:00\n"
		if _, err := ParseCueSheet(text, size); err == nil || !strings.Contains(err.Error(), `cue line 1: unsupported directive "CATALOG"`) {
			t.Fatalf("%s: CATALOG accepted or wrong error: %v", other, err)
		}
	}
}
