package protocol

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestMediaSlotValidAdmitsFormat6Roles(t *testing.T) {
	for _, role := range []string{"blob", DiskRole, CassetteRole, HardDiskRole, FloppyRole, CDRole, CartridgeRole, "disc", "romset"} {
		slot := MediaSlot{Unit: 0, Role: role}
		if !slot.Valid() {
			t.Fatalf("expected role %q to be valid", role)
		}
	}
	if (MediaSlot{Unit: 0, Role: "unknown"}).Valid() {
		t.Fatal("expected unknown role to be rejected")
	}
}

func TestDeclaredCoreMediaCapabilitiesFormat6CartridgePlusDisk(t *testing.T) {
	d := corepackage.Descriptor{
		Format: 6,
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 9},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{
					ID:          "cart",
					Kind:        "cartridge",
					Transport:   "rom-load",
					TargetIndex: 0,
					Required:    true,
					HotSwap:     false,
					Writable:    false,
					Extensions:  []string{".col", ".rom"},
					MinBytes:    1024,
					MaxBytes:    256 << 10,
					Icon:        "coleco-cart",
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
					MaxBytes:    1 << 20,
				},
			},
		},
	}
	caps := DeclaredCoreMediaCapabilities(d)
	if len(caps) != 2 {
		t.Fatalf("len(caps) = %d, want 2", len(caps))
	}
	if caps[0].Role != CartridgeRole || caps[0].Unit == nil || *caps[0].Unit != 0 {
		t.Fatalf("cart cap = %+v", caps[0])
	}
	if caps[1].Role != DiskRole || caps[1].Unit == nil || *caps[1].Unit != 1 {
		t.Fatalf("disk cap = %+v", caps[1])
	}
	slots := DeclaredMediaSlots(d)
	if len(slots) != 2 || slots[0] != (MediaSlot{Unit: 0, Role: CartridgeRole}) || slots[1] != (MediaSlot{Unit: 1, Role: DiskRole}) {
		t.Fatalf("DeclaredMediaSlots = %+v", slots)
	}
}
