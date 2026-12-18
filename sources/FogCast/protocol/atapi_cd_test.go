package protocol

import (
	"net/http"
	"strings"
	"testing"
)

func TestParseCueSheetAndLineErrors(t *testing.T) {
	cue := `FILE "disc.bin" BINARY
  TRACK 01 MODE1/2352
    INDEX 01 00:00:00
  TRACK 02 AUDIO
    PREGAP 00:02:00
    INDEX 00 00:00:02
    INDEX 01 00:00:04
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
	if len(tracks) != 2 || tracks[0].Type != "MODE1/2352" || tracks[0].StartLBA != 0 ||
		tracks[1].Number != 2 || !tracks[1].IsAudio || tracks[1].StartLBA != 154 {
		t.Fatalf("unexpected tracks: %+v", tracks)
	}

	if _, err := ParseCueSheet("CATALOG 0123456789012\n", func(string) (int64, error) { return 2352, nil }); err == nil || !strings.Contains(err.Error(), "cue line 1:") {
		t.Fatalf("expected line-numbered CATALOG error, got %v", err)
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
	if !AdmitAtapiCdName("DESCENT.ISO") || AdmitAtapiCdName("disc.cue") || AdmitAtapiCdName("track01.bin") {
		t.Fatal("AdmitAtapiCdName should admit only .iso in slice C2")
	}
}
