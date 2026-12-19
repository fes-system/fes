package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPceCDMixedTracks(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("system.pce", bytes.Repeat([]byte{7}, pceSystemCardBytes))
	write("disc.cue", []byte(`FILE "track one.bin" BINARY
 TRACK 01 AUDIO
 INDEX 01 00:00:00
 TRACK 02 MODE1/2352
 INDEX 00 00:00:01
 INDEX 01 00:00:02
FILE "last.bin" BINARY
 TRACK 03 AUDIO
 PREGAP 00:00:01
 INDEX 01 00:00:00
`))
	first := bytes.Repeat([]byte{31}, 3*pceSectorBytes)
	last := bytes.Repeat([]byte{42}, pceSectorBytes)
	write("track one.bin", first)
	write("last.bin", last)
	disc, err := OpenPceCD(t.Context(), root, "disc.cue", filepath.Join(root, "system.pce"))
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	body, err := io.ReadAll(disc)
	if err != nil || int64(len(body)) != disc.Size || fmt.Sprintf("%x", sha256.Sum256(body)) != disc.Digest {
		t.Fatalf("disc size/digest mismatch: %v", err)
	}
	if string(body[:8]) != "FESPCD2\x00" {
		t.Fatal("wrong raw disc signature")
	}
	wantFields := []uint32{3, 5, 0, 0, 0, 1, 2, 1, 3, 4, 0}
	for i, want := range wantFields {
		if got := binary.LittleEndian.Uint32(body[8+4*i:]); got != want {
			t.Errorf("TOC field %d = %d, want %d", i, got, want)
		}
	}
	raw := body[16+3*12+pceSystemCardBytes:]
	if !bytes.Equal(raw[:len(first)], first) ||
		!bytes.Equal(raw[len(first):len(first)+pceSectorBytes], make([]byte, pceSectorBytes)) ||
		!bytes.Equal(raw[len(raw)-pceSectorBytes:], last) {
		t.Fatal("raw sectors escaped their track or pregap")
	}
	if err := disc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := disc.Close(); err != nil {
		t.Fatalf("launch cleanup after closing the upload failed: %v", err)
	}
}

func TestPceCueRejectsEscapingCompanion(t *testing.T) {
	for _, name := range []string{"../outside.bin", "/outside.bin", `C:\outside.bin`} {
		cue := "FILE \"" + name + "\" BINARY\n TRACK 01 MODE1/2352\n INDEX 01 00:00:00\n"
		if _, _, err := parsePceCue([]byte(cue)); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("accepted escaping companion %q: %v", name, err)
		}
	}
}

func TestPsxCDTakesModeTwoAndItsBios(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("scph.bin", bytes.Repeat([]byte{9}, 512<<10))
	write("game.cue", []byte(`FILE "game (Track 1).bin" BINARY
  TRACK 01 MODE2/2352
    INDEX 01 00:00:00
FILE "game (Track 2).bin" BINARY
  TRACK 02 AUDIO
    INDEX 00 00:00:00
    INDEX 01 00:00:02
`))
	data := bytes.Repeat([]byte{1}, 4*pceSectorBytes)
	audio := bytes.Repeat([]byte{2}, 3*pceSectorBytes)
	write("game (Track 1).bin", data)
	write("game (Track 2).bin", audio)
	disc, err := OpenPsxCD(t.Context(), root, "game.cue", filepath.Join(root, "scph.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	body, err := io.ReadAll(disc)
	if err != nil || int64(len(body)) != disc.Size || fmt.Sprintf("%x", sha256.Sum256(body)) != disc.Digest {
		t.Fatalf("disc size/digest mismatch: %v", err)
	}
	if string(body[:8]) != "FESPSX1\x00" {
		t.Fatal("wrong raw disc signature")
	}
	// Two tracks over seven sectors; the audio track's pregap at 4, index 1 at 6.
	for i, want := range []uint32{2, 7, 0, 0, 1, 4, 6, 0} {
		if got := binary.LittleEndian.Uint32(body[8+4*i:]); got != want {
			t.Errorf("TOC field %d = %d, want %d", i, got, want)
		}
	}
	raw := body[16+2*12+512<<10:]
	if !bytes.Equal(raw, append(append([]byte(nil), data...), audio...)) {
		t.Fatal("raw sectors differ from the BIN files")
	}
	if _, err := OpenPceCD(t.Context(), root, "game.cue", filepath.Join(root, "scph.bin")); err == nil {
		t.Fatal("PC Engine path accepted a Mode 2 track")
	}
	if _, err := OpenPsxCD(t.Context(), root, "game.cue", filepath.Join(root, "game (Track 2).bin")); err == nil {
		t.Fatal("PSX path accepted a BIOS that is not 512 KiB")
	}
}
