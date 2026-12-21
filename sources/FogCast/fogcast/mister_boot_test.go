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
	full := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader(nil)), size: protocol.MaxMediaStreamBytes, stream: true}
	_, err := withMisterBootROMs(gba, map[string]string{"gba_bios": path}, full)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("a 32 MiB cartridge with a BIOS: %v", err)
	}
	// Without the BIOS the same cartridge is untouched.
	if got, err := withMisterBootROMs(gba, nil, full); err != nil || got != full {
		t.Fatalf("a 32 MiB cartridge alone: %v", err)
	}
}
