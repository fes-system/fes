package corepackage

import (
	"strings"
	"testing"
)

func TestSupportedCoreV2ABIAndSlotCollisions(t *testing.T) {
	for _, tc := range []struct {
		abi  Contract
		want bool
	}{
		{Contract{ID: "fes.core", Major: 2, Minor: 0}, true},
		{Contract{ID: "fes.core", Major: 2, Minor: 1}, false},
		{Contract{ID: "fes.core", Major: 1, Minor: 0}, false},
		{Contract{ID: "fes.computer", Major: 1, Minor: 0}, false},
	} {
		if got := SupportedCoreV2ABI(tc.abi); got != tc.want {
			t.Fatalf("SupportedCoreV2ABI(%+v) = %v, want %v", tc.abi, got, tc.want)
		}
	}

	base := Descriptor{
		Format: 6,
		Core:   Core{ID: "fes.test-v2", Name: "Test V2", Version: "1.0.0"},
		Target: Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-core-v2"},
		Payload: Payload{
			File:   "core.rbf",
			Size:   1024,
			SHA256: strings.Repeat("a", 64),
		},
		ABI: Contract{ID: "fes.core", Major: 2, Minor: 0},
		Interfaces: []Interface{
			{ID: "fes.video.scanout", Major: 1, Minor: 0, Required: true},
			{ID: "fes.storage.rom-load", Major: 1, Minor: 0, Required: true},
			{ID: "fes.storage.removable", Major: 1, Minor: 0, Required: true},
		},
		Build: Build{
			ID:           "0123456789abcdef0123456789abcdef",
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
		Media: &MediaDeclaration{
			Slots: []MediaSlotDescriptor{
				{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".col"}},
				{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
			},
		},
	}
	if err := ValidateDescriptor(base); err != nil {
		t.Fatalf("ValidateDescriptor(cart+disk): %v", err)
	}

	dup := base
	dup.Media = &MediaDeclaration{
		Slots: []MediaSlotDescriptor{
			{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20},
			{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 0, MinBytes: 1024, MaxBytes: 1 << 20},
		},
	}
	if ValidateDescriptor(dup) == nil {
		t.Fatal("expected duplicate media target_index to fail validation")
	}

	fwCollide := base
	fwCollide.Firmware = &FirmwareDeclaration{
		Slots: []FirmwareSlotDescriptor{{
			ID: "bios", Required: true, Delivery: "rom-load",
			Files: []FirmwareFileDescriptor{{Role: "bios", TargetIndex: 0, Sizes: []int64{8192}}},
		}},
	}
	if ValidateDescriptor(fwCollide) == nil {
		t.Fatal("expected firmware rom-load collision with media slot to fail validation")
	}

	fwOK := base
	fwOK.Firmware = &FirmwareDeclaration{
		Slots: []FirmwareSlotDescriptor{{
			ID: "bios", Required: true, Delivery: "rom-load",
			Files: []FirmwareFileDescriptor{{Role: "bios", TargetIndex: 2, Sizes: []int64{8192}}},
		}},
	}
	if err := ValidateDescriptor(fwOK); err != nil {
		t.Fatalf("ValidateDescriptor(non-colliding fw): %v", err)
	}
}
