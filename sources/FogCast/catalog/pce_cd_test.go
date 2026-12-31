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
	"time"
)

func TestPceISORequiresConfinedWholeSectorsWithinLaunchLimit(t *testing.T) {
	root := t.TempDir()
	data := bytes.Repeat([]byte{74}, 4096)
	for name, payload := range map[string][]byte{"disc.iso": data, "empty.iso": nil, "partial.iso": data[1:]} {
		if err := os.WriteFile(filepath.Join(root, name), payload, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range []struct {
		name string
		max  int64
	}{{"disc.iso", 4095}, {"empty.iso", 4096}, {"partial.iso", 4096}, {"../disc.iso", 4096}, {".", 4096}} {
		if image, err := OpenPceISO(t.Context(), root, invalid.name, invalid.max); err == nil {
			image.Close()
			t.Errorf("opened invalid ISO %+v", invalid)
		}
	}
	image, err := OpenPceISO(t.Context(), root, "disc.iso", 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	got, err := io.ReadAll(image)
	if err != nil || !bytes.Equal(got, data) || image.Digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("ISO payload or digest mismatch: %v", err)
	}
}

func TestPceCDMixedTracks(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("system.pce", bytes.Repeat([]byte{7}, PceSystemCardBytes))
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
	raw := body[16+3*12+PceSystemCardBytes:]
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
	for _, name := range []string{"../outside.bin", "/outside.bin", `C:\outside.bin`, "../outside.img"} {
		cue := "FILE \"" + name + "\" BINARY\n TRACK 01 MODE1/2352\n INDEX 01 00:00:00\n"
		if _, _, err := parsePceCue([]byte(cue)); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("accepted escaping companion %q: %v", name, err)
		}
	}
}

func TestPceCueIMGIsScopedToRawPCETracks(t *testing.T) {
	cue := []byte("FILE \"data.IMG\" BINARY\n TRACK 01 MODE1/2352\n INDEX 01 00:00:00\n")
	if _, _, err := parsePceCue(cue); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []rawCDKind{psxRawCD, megaRawCD} {
		if _, _, err := parseRawCue(cue, kind); err == nil {
			t.Errorf("%s unexpectedly accepted IMG", kind.magic)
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
	disc, err := OpenPsxCD(root, "game.cue", filepath.Join(root, "scph.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	body, err := io.ReadAll(disc)
	if err != nil || int64(len(body)) != disc.Size {
		t.Fatalf("disc size mismatch: %v", err)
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
	if _, err := OpenPsxCD(root, "game.cue", filepath.Join(root, "game (Track 2).bin")); err == nil {
		t.Fatal("PSX path accepted a BIOS that is not 512 KiB")
	}
}

// The key must change with everything that changes the stream, because the kit
// reuses the disc it holds under that key.
func TestPsxSourceKeyFollowsTheDiscAndItsBIOS(t *testing.T) {
	root := t.TempDir()
	bios := filepath.Join(root, "scph.bin")
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	date := func(at time.Time) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(root, "game.bin"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	key := func() string {
		t.Helper()
		disc, err := OpenPsxCD(root, "game.cue", bios)
		if err != nil {
			t.Fatal(err)
		}
		defer disc.Close()
		got, err := disc.SourceKey(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	write("scph.bin", bytes.Repeat([]byte{9}, 512<<10))
	write("game.cue", []byte("FILE \"game.bin\" BINARY\n  TRACK 01 MODE2/2352\n    INDEX 01 00:00:00\n"))
	write("game.bin", bytes.Repeat([]byte{1}, 4*pceSectorBytes))
	date(stamp)
	first := key()
	if again := key(); again != first {
		t.Fatalf("the same disc has two keys: %s and %s", first, again)
	}
	seen := map[string]string{first: "the first disc"}
	for _, change := range []struct {
		name string
		do   func()
	}{
		{"a newer file", func() { date(stamp.Add(time.Second)) }},
		{"other bytes at the same time", func() { write("game.bin", bytes.Repeat([]byte{2}, 4*pceSectorBytes)); date(stamp) }},
		{"a longer file", func() { write("game.bin", bytes.Repeat([]byte{2}, 5*pceSectorBytes)); date(stamp) }},
		{"another BIOS", func() { write("scph.bin", bytes.Repeat([]byte{8}, 512<<10)) }},
	} {
		change.do()
		got := key()
		if prior, ok := seen[got]; ok {
			t.Fatalf("%s kept the key of %s", change.name, prior)
		}
		seen[got] = change.name
	}
}

func TestPceCDPositions(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("card.pce", bytes.Repeat([]byte{7}, PceSystemCardBytes))
	write("disc.bin", make([]byte, 6*pceSectorBytes))
	card := filepath.Join(root, "card.pce")
	const cue = "FILE \"disc.bin\" BINARY\n TRACK 01 MODE1/2352\n INDEX 01 00:00:00\n TRACK 02 AUDIO\n FLAGS PRE\n INDEX 00 00:00:02\n INDEX 01 00:00:03\n"
	write("disc.cue", []byte(cue+" INDEX 02 00:00:04\n INDEX 03 00:00:05\n"))
	if _, err := OpenPceCD(t.Context(), root, "disc.cue", card); err == nil {
		t.Fatal("extended cue sent to DE10")
	}
	image, err := OpenPceCDPositions(t.Context(), root, "disc.cue", card)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	data, err := io.ReadAll(image)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 64+PceSystemCardBytes+6*pceSectorBytes || data[64] != 7 || data[64+PceSystemCardBytes] != 0 {
		t.Fatal("wrong media offsets")
	}
	for i, want := range []uint32{0x302, 6, 0, 0, 1, 2, 3, 0, 0x10201, 3, 0x10202, 4, 0x10203, 5} {
		if got := binary.LittleEndian.Uint32(data[8+i*4:]); got != want {
			t.Fatalf("field %d got %x want %x", i, got, want)
		}
	}
	for _, extra := range []string{"INDEX 02 00:00:06", "INDEX 02 00:00:03", "INDEX 03 00:00:05", "INDEX 02 00:00:04\n INDEX 03 00:00:04"} {
		write("disc.cue", []byte(cue+extra+"\n"))
		if _, err := OpenPceCDPositions(t.Context(), root, "disc.cue", card); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}
