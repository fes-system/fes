package corepackage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func testFormat6Descriptor() Descriptor {
	return Descriptor{
		Format: 6,
		Core: Core{
			ID:          "mister.neogeo",
			Name:        "Neo Geo",
			Description: "Neo Geo MiSTer port with format-6 declarative slots",
			Version:     "1.0.0",
			System:      "neogeo",
		},
		Target: Target{
			Platform:           "de25_nano",
			Device:             "A5EB013BB23BE4SCS",
			ProgrammingProfile: "de25-mister-shell-v1",
		},
		ABI: Contract{
			ID:    "fes.mister-shell",
			Major: 1,
			Minor: 9,
		},
		Interfaces: []Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
			{ID: "fes.media.blob-stream", Major: 1, Minor: 0, Required: true},
		},
		Build: Build{
			ID:           strings.Repeat("a", 32),
			Repository:   "https://github.com/fes-system/fes",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro-26.3",
		},
		Media: &MediaDeclaration{
			Slots: []MediaSlotDescriptor{
				{
					ID:          "cart",
					Kind:        "cartridge",
					Transport:   "rom-load",
					TargetIndex: 0,
					Required:    true,
					HotSwap:     false,
					Writable:    false,
					Extensions:  []string{".neo", ".zip"},
					MinBytes:    1024,
					MaxBytes:    128 << 20,
					Format:      "neo",
					Icon:        "neogeo-cart",
				},
				{
					ID:          "disk0",
					Kind:        "disk",
					Transport:   "removable",
					TargetIndex: 1,
					Required:    false,
					HotSwap:     true,
					Writable:    true,
					Extensions:  []string{".dsk"},
					MinBytes:    1024,
					MaxBytes:    2 << 20,
				},
			},
		},
		Firmware: &FirmwareDeclaration{
			Slots: []FirmwareSlotDescriptor{
				{
					ID:             "neogeo_bios",
					Required:       true,
					Delivery:       "mister-neogeo-pack",
					WhenExtensions: []string{".neo", ".zip"},
					RegionKeyed:    true,
					Files: []FirmwareFileDescriptor{
						{
							Role:        "system",
							TargetIndex: 0,
							Candidates:  []string{"sp-s2.sp1", "neo-epo.sp1"},
							Sizes:       []int64{128 << 10},
						},
						{
							Role:        "lo",
							TargetIndex: 1,
							Candidates:  []string{"000-lo.lo"},
							Sizes:       []int64{64 << 10, 128 << 10},
						},
						{
							Role:        "sfix",
							TargetIndex: 2,
							Candidates:  []string{"sfix.sfix", "sfix.sfx"},
							Sizes:       []int64{128 << 10},
						},
					},
				},
			},
		},
	}
}

func TestFormat6RoundTripAndIdentity(t *testing.T) {
	payload := []byte("synthetic-format-6-payload")
	d := testFormat6Descriptor()
	archive, built, err := BuildFormat6Archive(d, payload)
	if err != nil {
		t.Fatalf("BuildFormat6Archive: %v", err)
	}
	if built.Descriptor.Format != 6 {
		t.Fatalf("format = %d, want 6", built.Descriptor.Format)
	}
	if !reflect.DeepEqual(built.Descriptor.Media, d.Media) {
		t.Fatalf("media mismatch: got %+v want %+v", built.Descriptor.Media, d.Media)
	}
	if !reflect.DeepEqual(built.Descriptor.Firmware, d.Firmware) {
		t.Fatalf("firmware mismatch: got %+v want %+v", built.Descriptor.Firmware, d.Firmware)
	}

	manifest, err := EncodeFormat6Manifest(built.Descriptor)
	if err != nil {
		t.Fatalf("EncodeFormat6Manifest: %v", err)
	}
	wantHash := sha256.New()
	wantHash.Write([]byte("FES-CORE-PACKAGE-6\n"))
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(manifest)))
	wantHash.Write(lenBuf[:])
	wantHash.Write(manifest)
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(payload)))
	wantHash.Write(lenBuf[:])
	wantHash.Write(payload)
	wantID := hex.EncodeToString(wantHash.Sum(nil))
	if built.PackageID != wantID {
		t.Fatalf("package_id = %s, want %s", built.PackageID, wantID)
	}

	// RetainArchive must agree with PrepareImport and produce an independent Clone.
	retained, err := RetainArchive(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("RetainArchive: %v", err)
	}
	ins := retained.Inspection()
	if ins.PackageID != wantID {
		t.Fatalf("retained package_id = %s, want %s", ins.PackageID, wantID)
	}
	ins.Descriptor.Media.Slots[0].Extensions[0] = ".bad"
	ins.Descriptor.Firmware.Slots[0].Files[0].Candidates[0] = "evil.bin"
	ins.Descriptor.Firmware.Slots[0].Files[0].Sizes[0] = 1
	again := retained.Inspection()
	if again.Descriptor.Media.Slots[0].Extensions[0] != ".neo" ||
		again.Descriptor.Firmware.Slots[0].Files[0].Candidates[0] != "sp-s2.sp1" ||
		again.Descriptor.Firmware.Slots[0].Files[0].Sizes[0] != 128<<10 {
		t.Fatalf("Clone leaked mutation: %+v %+v", again.Descriptor.Media, again.Descriptor.Firmware)
	}

	// Also verify InspectDirectory path hashes with FES-CORE-PACKAGE-6\n.
	staged, err := Stage(context.Background(), t.TempDir(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("StageArchive: %v", err)
	}
	defer func() { _ = staged.Cleanup() }()
	dirIns, err := InspectPackage(staged.Directory)
	if err != nil {
		t.Fatalf("InspectPackage(dir): %v", err)
	}
	if dirIns.PackageID != wantID {
		t.Fatalf("dir package_id = %s, want %s", dirIns.PackageID, wantID)
	}
	if !reflect.DeepEqual(dirIns.Descriptor.Media, d.Media) || !reflect.DeepEqual(dirIns.Descriptor.Firmware, d.Firmware) {
		t.Fatalf("dir descriptor mismatch")
	}
}

func TestFormat6AllowsDE10AndEmptyOptionalTables(t *testing.T) {
	d := testFormat6Descriptor()
	d.Target = Target{Platform: "de10_nano", Device: "5CSEBA6U23I7", ProgrammingProfile: "mister-gba-v1"}
	d.Media = nil
	d.Firmware = nil
	if _, _, err := BuildFormat6Archive(d, []byte("de10")); err != nil {
		t.Fatalf("format 6 without media/firmware on de10_nano failed: %v", err)
	}
}

func TestFormat6RejectsInvalidDeclarations(t *testing.T) {
	basePayload := []byte("payload")
	fillPayload := func(d *Descriptor) {
		sum := sha256.Sum256(basePayload)
		d.Payload = Payload{File: "core.rbf", Size: int64(len(basePayload)), SHA256: hex.EncodeToString(sum[:])}
	}

	cases := []struct {
		name   string
		mutate func(*Descriptor)
	}{
		{"media on format 2", func(d *Descriptor) { d.Format = 2; d.Firmware = nil }},
		{"firmware on format 2", func(d *Descriptor) { d.Format = 2; d.Media = nil }},
		{"empty media slots", func(d *Descriptor) { d.Media.Slots = nil }},
		{"duplicate media slot id", func(d *Descriptor) { d.Media.Slots[1].ID = d.Media.Slots[0].ID }},
		{"bad media kind", func(d *Descriptor) { d.Media.Slots[0].Kind = "laserdisc" }},
		{"bad media transport", func(d *Descriptor) { d.Media.Slots[0].Transport = "usb" }},
		{"target_index > 255", func(d *Descriptor) { d.Media.Slots[0].TargetIndex = 256 }},
		{"max < min bytes", func(d *Descriptor) { d.Media.Slots[0].MinBytes = 2048; d.Media.Slots[0].MaxBytes = 1024 }},
		{"bad extension", func(d *Descriptor) { d.Media.Slots[0].Extensions = []string{"neo"} }},
		{"duplicate extension", func(d *Descriptor) { d.Media.Slots[0].Extensions = []string{".neo", ".neo"} }},
		{"bad icon id", func(d *Descriptor) { d.Media.Slots[0].Icon = "../bad" }},
		{"empty firmware slots", func(d *Descriptor) { d.Firmware.Slots = nil }},
		{"bad firmware delivery", func(d *Descriptor) { d.Firmware.Slots[0].Delivery = "http" }},
		{"duplicate firmware role", func(d *Descriptor) { d.Firmware.Slots[0].Files[1].Role = d.Firmware.Slots[0].Files[0].Role }},
		{"multi-file missing candidates", func(d *Descriptor) { d.Firmware.Slots[0].Files[1].Candidates = nil }},
		{"bad candidate path", func(d *Descriptor) { d.Firmware.Slots[0].Files[0].Candidates = []string{"sub/bios.bin"} }},
		{"candidate dotdot", func(d *Descriptor) { d.Firmware.Slots[0].Files[0].Candidates = []string{"../bios.bin"} }},
		{"duplicate size", func(d *Descriptor) { d.Firmware.Slots[0].Files[1].Sizes = []int64{65536, 65536} }},
		{"zero size", func(d *Descriptor) { d.Firmware.Slots[0].Files[0].Sizes = []int64{0} }},
		{"oversized firmware", func(d *Descriptor) { d.Firmware.Slots[0].Files[0].Sizes = []int64{MaxFirmwareFileBytes + 1} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := testFormat6Descriptor()
			fillPayload(&d)
			tc.mutate(&d)
			if err := ValidateDescriptor(d); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
