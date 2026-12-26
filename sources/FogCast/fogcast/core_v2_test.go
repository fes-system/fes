package fogcast

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRecognizedPlayABIAndCoreV2MultiSlotLookup(t *testing.T) {
	if !RecognizedPlayABI("fes.core", 2, 0) || RecognizedPlayABI("fes.core", 2, 1) || RecognizedPlayABI("fes.core", 1, 0) {
		t.Fatal("RecognizedPlayABI(fes.core) mismatch")
	}

	d := corepackage.Descriptor{
		Format: 6,
		ABI:    corepackage.Contract{ID: protocol.CoreV2ABIID, Major: 2, Minor: 0},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".col"}},
				{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
			},
		},
	}
	cartCap, ok := declaredCapabilityForSlot(d, 0, protocol.CartridgeRole)
	if !ok || cartCap.Interface != protocol.StorageRomLoadInterface() {
		t.Fatalf("cart slot cap = (%+v, %v)", cartCap, ok)
	}
	diskCap, ok := declaredCapabilityForSlot(d, 1, protocol.DiskRole)
	if !ok || diskCap.Interface != protocol.StorageRemovableInterface() {
		t.Fatalf("disk slot cap = (%+v, %v)", diskCap, ok)
	}
}
