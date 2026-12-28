package protocol

import (
	"slices"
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

// A MiSTer core's menu entries for different types of one kind of file are one
// place to put a file. Slots with their own limits stay apart.
func TestDeclaredFormat6SlotsForMoreFileTypesAreOneSelection(t *testing.T) {
	slot := func(id string, index, maximum int64, extensions ...string) corepackage.MediaSlotDescriptor {
		return corepackage.MediaSlotDescriptor{ID: id, Kind: "cartridge", Transport: "mister-ioctl", TargetIndex: index,
			Extensions: extensions, MinBytes: 1, MaxBytes: maximum}
	}
	d := corepackage.Descriptor{Format: 6, ABI: corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 1},
		Media: &corepackage.MediaDeclaration{Slots: []corepackage.MediaSlotDescriptor{
			slot("cartridge", 1, 1<<20, ".col", ".bin"), slot("sg1000_cartridge", 2, 1<<20, ".sg")}}}
	caps := DeclaredCoreMediaCapabilities(d)
	if len(caps) != 1 || caps[0].Role != CartridgeRole || !slices.Equal(caps[0].Extensions, []string{".col", ".bin", ".sg"}) {
		t.Fatalf("capabilities = %+v", caps)
	}
	if got := d.Media.Slots[0].Extensions; !slices.Equal(got, []string{".col", ".bin"}) {
		t.Fatalf("the package's own slot changed: %v", got)
	}
	d.Media.Slots[1].MaxBytes = 48 << 10
	if caps := DeclaredCoreMediaCapabilities(d); len(caps) != 2 {
		t.Fatalf("slots with other limits were joined: %+v", caps)
	}
}

func TestMisterShellBoundStreamAcceptsBootROMOverhead(t *testing.T) {
	const packageID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const baseMediaID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	status := Status{
		State:       StateActive,
		Development: true,
		CorePackage: &CorePackageStatus{
			PackageID:          packageID,
			Generation:         1,
			ProgrammingProfile: MisterShellProfile,
			ABI:                RuntimeContract{ID: "fes.mister-shell", Major: 1, Minor: 3},
			ActiveInterfaces:   []RuntimeInterface{{ID: "fes.media.blob", Major: 1}, {ID: MediaStreamInterface().ID, Major: 1}},
			MediaStream: &MediaStreamCapability{
				Interface:  MediaStreamInterface(),
				MinBytes:   1,
				MaxBytes:   uint32(MaxMediaStreamBytes + MaxMisterBootOverheadBytes),
				ChunkBytes: 512,
			},
		},
	}
	binding := DevelopmentMediaBinding{
		PackageID:   packageID,
		Generation:  1,
		Stream:      true,
		GameID:      "gba-game",
		BaseMediaID: baseMediaID,
	}
	if !binding.AcceptsSize(status, MaxMediaStreamBytes+(16<<10)) {
		t.Fatal("expected bound MiSTer shell stream to accept 32 MiB game + 16 KiB boot ROM")
	}
	if binding.AcceptsSize(status, MaxMediaStreamBytes+MaxMisterBootOverheadBytes+1) {
		t.Fatal("expected bound MiSTer shell stream to reject size past MaxMediaStreamBytes + MaxMisterBootOverheadBytes")
	}
}
