package fogcast

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func streamedFile(data []byte) *coreEntryMedia {
	return &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(data)), size: int64(len(data)), stream: true}
}

func TestAUsersGbaBiosGoesAheadOfTheCartridge(t *testing.T) {
	bios := bytes.Repeat([]byte{0xb1}, 16<<10)
	path := filepath.Join(t.TempDir(), "gba_bios.bin")
	if err := os.WriteFile(path, bios, 0o600); err != nil {
		t.Fatal(err)
	}
	rom := []byte("a GBA cartridge")
	gba := misterShellPort("p", "mister.gba", true).Descriptor
	media, err := withMisterBootROMs(gba, map[string]string{"gba_bios": path}, streamedFile(rom))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(media)
	if err != nil || media.Close() != nil {
		t.Fatal(err)
	}
	want := []byte("FESBOOT1")
	want = binary.LittleEndian.AppendUint32(want, 1)
	want = binary.LittleEndian.AppendUint32(want, 0)
	want = binary.LittleEndian.AppendUint32(want, 16<<10)
	want = append(append(want, bios...), rom...)
	if !bytes.Equal(got, want) || media.size != int64(len(want)) || !media.stream {
		t.Fatalf("stream is %d bytes (size %d), want %d", len(got), media.size, len(want))
	}
}

func TestAGbaCartridgeWithoutTheUsersBiosKeepsTheBuiltInOne(t *testing.T) {
	rom := []byte("a GBA cartridge")
	gba := misterShellPort("p", "mister.gba", true).Descriptor
	for name, files := range map[string]map[string]string{"none": nil, "another port's": {"other": "/x"}} {
		media := streamedFile(rom)
		got, err := withMisterBootROMs(gba, files, media)
		if err != nil || got != media {
			t.Fatalf("%s: media replaced (%v)", name, err)
		}
	}
	// A port that declares nothing, or a package that is no MiSTer shell port, is left alone.
	nes := misterShellPort("p", "mister.nes", true).Descriptor
	if got, err := withMisterBootROMs(nes, map[string]string{"gba_bios": "/x"}, streamedFile(rom)); err != nil || got.size != int64(len(rom)) {
		t.Fatalf("NES media changed: %v", err)
	}
	native := corepackage.Descriptor{Core: corepackage.Core{ID: "mister.gba"}}
	if got, err := withMisterBootROMs(native, map[string]string{"gba_bios": "/x"}, streamedFile(rom)); err != nil || got.size != int64(len(rom)) {
		t.Fatalf("non-shell media changed: %v", err)
	}
}

func TestAGbaBiosOfTheWrongSizeIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gba_bios.bin")
	if err := os.WriteFile(path, make([]byte, 8<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	gba := misterShellPort("p", "mister.gba", true).Descriptor
	for _, file := range []string{path, filepath.Join(t.TempDir(), "missing.bin")} {
		if _, err := withMisterBootROMs(gba, map[string]string{"gba_bios": file}, streamedFile([]byte("rom"))); err == nil {
			t.Fatalf("%s was accepted", file)
		}
	}
}

func TestARequiredBootROMMustBeConfigured(t *testing.T) {
	saved := misterBootROMs
	t.Cleanup(func() { misterBootROMs = saved })
	misterBootROMs = map[string][]misterBootROM{"mister.test": {{ID: "test_bios", Index: 0xc0, Size: 4, Required: true}}}
	port := misterShellPort("p", "mister.test", true).Descriptor
	if _, err := withMisterBootROMs(port, nil, streamedFile([]byte("disc"))); err == nil {
		t.Fatal("launched without its required boot ROM")
	}
}

func TestABootROMThatWouldOverfillTheStreamIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gba_bios.bin")
	if err := os.WriteFile(path, make([]byte, 16<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	gba := misterShellPort("p", "mister.gba", true).Descriptor
	// A 32 MiB cartridge WITH its 16 KiB BIOS succeeds under the separate boot-ROM overhead (#724).
	full := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), size: protocol.MaxMediaStreamBytes, stream: true}
	if got, err := withMisterBootROMs(gba, map[string]string{"gba_bios": path}, full); err != nil || got.size != protocol.MaxMediaStreamBytes+12+8+(16<<10) {
		t.Fatalf("a 32 MiB cartridge with a BIOS: got=%v err=%v", got, err)
	}
	// A cartridge exceeding MaxMediaStreamBytes is still refused.
	over := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), size: protocol.MaxMediaStreamBytes + 1, stream: true}
	_, err := withMisterBootROMs(gba, map[string]string{"gba_bios": path}, over)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("an oversized cartridge with a BIOS: %v", err)
	}
	// Without the BIOS the 32 MiB cartridge is untouched.
	if got, err := withMisterBootROMs(gba, nil, full); err != nil || got != full {
		t.Fatalf("a 32 MiB cartridge alone: %v", err)
	}
}

func TestAFamicomDiskNeedsTheUsersDiskSystemBios(t *testing.T) {
	bios := bytes.Repeat([]byte{0xfd}, 8<<10)
	path := filepath.Join(t.TempDir(), "disksys.rom")
	if err := os.WriteFile(path, bios, 0o600); err != nil {
		t.Fatal(err)
	}
	nes := misterShellPort("p", "mister.nes", true).Descriptor
	file := func(name string) *coreEntryMedia {
		media := streamedFile([]byte("game"))
		media.extension = protocol.MediaExtension(name)
		return media
	}
	if _, err := withMisterBootROMs(nes, nil, file("Zelda.FDS")); err == nil {
		t.Fatal("a Famicom disk launched without its BIOS")
	}
	files := map[string]string{"nes_fds_bios": path}
	media, err := withMisterBootROMs(nes, files, file("Zelda.FDS"))
	if err != nil || media.extension != "fds" || media.size != 8+4+8+8<<10+4 {
		t.Fatalf("media = %+v, %v", media, err)
	}
	// A cartridge or a music file never carries it.
	for _, name := range []string{"Zelda.nes", "Zelda.nsf", "Zelda"} {
		for _, configured := range []map[string]string{nil, files} {
			if got, err := withMisterBootROMs(nes, configured, file(name)); err != nil || got.size != 4 {
				t.Fatalf("%s: %+v, %v", name, got, err)
			}
		}
	}
}

// The Game Boy core runs a .gb file as a Game Boy only when it is told the
// type, so kit software that would drop it must not take one.
func TestAPlainGameBoyFileNeedsItsType(t *testing.T) {
	port := misterShellPort("p", "mister.gameboy", true).Descriptor
	for extension, typed := range map[string]bool{"gb": true, "bin": true, "gbc": false, "": false} {
		file := streamedFile([]byte("game"))
		file.extension = extension
		if misterTypedMedia(port, []*coreEntryMedia{file}) != typed {
			t.Errorf("%q: typed is not %v", extension, typed)
		}
	}
}

func TestAnSVI328NeedsTheUsersBasicAndTakesTheCardsFont(t *testing.T) {
	dir := t.TempDir()
	basic, font := bytes.Repeat([]byte{0xba}, 32<<10), bytes.Repeat([]byte{0xf0}, 4<<10)
	files := map[string]string{"svi328_basic": filepath.Join(dir, "basic.rom"), "svi328_sv806_font": filepath.Join(dir, "sv806.rom")}
	if os.WriteFile(files["svi328_basic"], basic, 0o600) != nil || os.WriteFile(files["svi328_sv806_font"], font, 0o600) != nil {
		t.Fatal("write ROMs")
	}
	svi := misterShellPort("p", "mister.svi328", true).Descriptor
	tape := streamedFile([]byte("tape"))
	tape.extension = "cas"
	if _, err := withMisterBootROMs(svi, map[string]string{"svi328_sv806_font": files["svi328_sv806_font"]}, tape); err == nil {
		t.Fatal("an SVI-328 tape launched without BASIC")
	}
	media, err := withMisterBootROMs(svi, files, tape)
	if err != nil || media.extension != "cas" || media.size != 8+4+2*8+(32<<10)+(4<<10)+4 {
		t.Fatalf("media = %+v, %v", media, err)
	}
	media, err = withMisterBootROMs(svi, map[string]string{"svi328_basic": files["svi328_basic"]}, tape)
	if err != nil || media.size != 8+4+8+(32<<10)+4 {
		t.Fatalf("media without the card = %+v, %v", media, err)
	}
	if !misterTypedMedia(svi, []*coreEntryMedia{tape}) {
		t.Fatal("a tape is not the SVI-328's first file type")
	}
}
