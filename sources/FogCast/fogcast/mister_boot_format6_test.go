package fogcast

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestWithMisterBootROMsFormat6Allows32MiBGBAPlusBIOS(t *testing.T) {
	dir := t.TempDir()
	biosPath := filepath.Join(dir, "gba_bios.bin")
	bios := bytes.Repeat([]byte{0x42}, 16<<10)
	if err := os.WriteFile(biosPath, bios, 0o600); err != nil {
		t.Fatal(err)
	}
	d := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.custom-gba"},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 9},
		Firmware: &corepackage.FirmwareDeclaration{
			Slots: []corepackage.FirmwareSlotDescriptor{
				{
					ID:       "custom_gba_bios",
					Required: false,
					Delivery: "mister-ioctl",
					Files: []corepackage.FirmwareFileDescriptor{
						{Role: "bios", TargetIndex: 0, Sizes: []int64{16 << 10}},
					},
				},
			},
		},
	}
	if !validMisterFirmwareID("custom_gba_bios") {
		t.Fatal("expected arbitrary firmware slot id to be accepted")
	}
	gameSize := protocol.MaxMediaStreamBytes
	media := &coreEntryMedia{
		ReadCloser: io.NopCloser(bytes.NewReader([]byte{0x99})),
		size:       gameSize,
		stream:     true,
		extension:  "gba",
	}
	out, err := withMisterBootROMs(d, map[string]string{"custom_gba_bios": biosPath}, media)
	if err != nil {
		t.Fatalf("expected 32 MiB GBA ROM + 16 KiB BIOS to succeed, got: %v", err)
	}
	wantPrefixLen := int64(12 + 8 + len(bios))
	if out.size != wantPrefixLen+gameSize {
		t.Fatalf("out.size = %d, want %d", out.size, wantPrefixLen+gameSize)
	}
	head := make([]byte, wantPrefixLen)
	if _, err := io.ReadFull(out, head); err != nil {
		t.Fatal(err)
	}
	if string(head[:8]) != "FESBOOT1" || binary.LittleEndian.Uint32(head[8:12]) != 1 ||
		binary.LittleEndian.Uint32(head[12:16]) != 0 || binary.LittleEndian.Uint32(head[16:20]) != uint32(len(bios)) {
		t.Fatalf("unexpected FESBOOT1 header: %x", head[:20])
	}
}

func TestWithMisterBootROMsFormat6FolderCandidatesAndExtensions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alt.bin"), bytes.Repeat([]byte{0x11}, 8<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "font.bin"), bytes.Repeat([]byte{0x22}, 4<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	d := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.newport"},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 9},
		Firmware: &corepackage.FirmwareDeclaration{
			Slots: []corepackage.FirmwareSlotDescriptor{
				{
					ID:             "newport_rom",
					Required:       true,
					Delivery:       "mister-ioctl",
					WhenExtensions: []string{".fds"},
					Files: []corepackage.FirmwareFileDescriptor{
						{Role: "main", TargetIndex: 0, Candidates: []string{"main.bin", "alt.bin"}, Sizes: []int64{4 << 10, 8 << 10}},
						{Role: "font", TargetIndex: 0x40, Candidates: []string{"font.bin"}, Sizes: []int64{4 << 10}},
					},
				},
			},
		},
	}
	// Non-matching extension skips the required FDS slot.
	nes := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader([]byte{1})), size: 1, stream: true, extension: "nes"}
	if out, err := withMisterBootROMs(d, nil, nes); err != nil || out != nes {
		t.Fatalf("expected .nes to skip .fds slot, got out=%v err=%v", out, err)
	}
	// Matching extension resolves alt.bin (8 KiB) + font.bin (4 KiB).
	fds := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader([]byte{2})), size: 1, stream: true, extension: "fds"}
	out, err := withMisterBootROMs(d, map[string]string{"newport_rom": dir}, fds)
	if err != nil {
		t.Fatalf("folder resolution failed: %v", err)
	}
	buf, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(buf[8:12]) != 2 ||
		binary.LittleEndian.Uint32(buf[12:16]) != 0 || binary.LittleEndian.Uint32(buf[16:20]) != 8<<10 ||
		binary.LittleEndian.Uint32(buf[20:24]) != 0x40 || binary.LittleEndian.Uint32(buf[24:28]) != 4<<10 {
		t.Fatalf("unexpected header: %x", buf[:28])
	}
}

func TestMisterTypedMediaFormat6FromMediaSlots(t *testing.T) {
	d := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.newport"},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 9},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{ID: "primary", Kind: "cartridge", Transport: "mister-ioctl", TargetIndex: 0, Extensions: []string{".nes", ".fds"}, MinBytes: 1, MaxBytes: 1 << 20},
			},
		},
	}
	if misterTypedMedia(d, []*coreEntryMedia{{stream: true, extension: "nes"}}) {
		t.Fatal("first extension on index 0 should not require MediaExtension")
	}
	if !misterTypedMedia(d, []*coreEntryMedia{{stream: true, extension: "fds"}}) {
		t.Fatal("second extension on index 0 should require MediaExtension")
	}
}

func TestWithMisterBootROMsFormat6RejectsMoreThanFourROMs(t *testing.T) {
	dir := t.TempDir()
	var files []corepackage.FirmwareFileDescriptor
	for i := range 5 {
		name := fmt.Sprintf("rom%d.bin", i)
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte{byte(i + 1)}, 1024), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, corepackage.FirmwareFileDescriptor{
			Role:        fmt.Sprintf("r%d", i),
			TargetIndex: int64(i),
			Candidates:  []string{name},
			Sizes:       []int64{1024},
		})
	}
	d := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.fiveboot"},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 9},
		Firmware: &corepackage.FirmwareDeclaration{
			Slots: []corepackage.FirmwareSlotDescriptor{{
				ID:       "five_roms",
				Required: true,
				Delivery: "mister-ioctl",
				Files:    files,
			}},
		},
	}
	media := &coreEntryMedia{ReadCloser: io.NopCloser(bytes.NewReader([]byte{1})), size: 1, stream: true, extension: "bin"}
	_, err := withMisterBootROMs(d, map[string]string{"five_roms": dir}, media)
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected BAD_REQUEST for 5 resolved boot ROMs, got %v", err)
	}
}
