package protocol

import (
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestMediaSlotValidationAndProjection(t *testing.T) {
	if !ValidMediaUnit(0) || !ValidMediaUnit(3) || ValidMediaUnit(99) {
		t.Fatal("ValidMediaUnit bounds mismatch")
	}
	for _, slot := range []MediaSlot{
		{Unit: 0, Role: CassetteRole},
		{Unit: 1, Role: DiskRole},
		{Unit: 0, Role: HardDiskRole},
		{Unit: 1, Role: FloppyRole},
		{Unit: 2, Role: FloppyRole},
		{Unit: 3, Role: CDRole},
		{Unit: 0, Role: "blob"},
	} {
		if !slot.Valid() {
			t.Fatalf("expected valid slot: %+v", slot)
		}
	}
	for _, bad := range []MediaSlot{
		{Unit: 0, Role: ""},
		{Unit: 0, Role: "unknown"},
		{Unit: 99, Role: DiskRole},
	} {
		if bad.Valid() {
			t.Fatalf("expected invalid slot: %+v", bad)
		}
	}
	var noUnit CoreMediaCapability
	noUnit.Role = "blob"
	if _, ok := noUnit.Slot(); ok {
		t.Fatal("capability without unit must not return a slot")
	}
	u1 := uint8(1)
	withUnit := CoreMediaCapability{Role: DiskRole, Unit: &u1}
	if got, ok := withUnit.Slot(); !ok || got != (MediaSlot{Unit: 1, Role: DiskRole}) {
		t.Fatalf("Slot() = %+v %v", got, ok)
	}
}

func TestDeclaredMediaSlotsMultiUnitCores(t *testing.T) {
	plus3 := corepackage.Descriptor{
		Core: corepackage.Core{ID: "fes.spectrum-plus3"},
		ABI:  corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: SpectrumTapeInterface().ID, Major: int64(SpectrumTapeInterface().Major), Minor: int64(SpectrumTapeInterface().Minor), Required: true},
			{ID: SpectrumDiskInterface().ID, Major: int64(SpectrumDiskInterface().Major), Minor: int64(SpectrumDiskInterface().Minor), Required: true},
			{ID: SpectrumDiskPlus3InterfaceID, Major: 1, Required: true},
		},
	}
	wantPlus3 := []MediaSlot{
		{Unit: SpectrumTapeUnit, Role: CassetteRole},
		{Unit: SpectrumDiskUnit, Role: DiskRole},
	}
	if got := DeclaredMediaSlots(plus3); !reflect.DeepEqual(got, wantPlus3) {
		t.Fatalf("Spectrum +3 slots = %+v, want %+v", got, wantPlus3)
	}

	pc386 := corepackage.Descriptor{
		Core: corepackage.Core{ID: "fes.pc386"},
		ABI:  corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 1},
		Interfaces: []corepackage.Interface{
			{ID: AtaDiskInterface().ID, Major: int64(AtaDiskInterface().Major), Minor: int64(AtaDiskInterface().Minor), Required: true},
			{ID: PcFloppyInterface().ID, Major: int64(PcFloppyInterface().Major), Minor: int64(PcFloppyInterface().Minor), Required: true},
			{ID: AtapiCdInterface().ID, Major: int64(AtapiCdInterface().Major), Minor: int64(AtapiCdInterface().Minor), Required: true},
		},
	}
	wantPC386 := []MediaSlot{
		{Unit: AtaDiskUnit, Role: HardDiskRole},
		{Unit: PcFloppyUnitA, Role: FloppyRole},
		{Unit: PcFloppyUnitB, Role: FloppyRole},
		{Unit: AtapiCdUnit, Role: CDRole},
	}
	if got := DeclaredMediaSlots(pc386); !reflect.DeepEqual(got, wantPC386) {
		t.Fatalf("pc386 slots = %+v, want %+v", got, wantPC386)
	}

	// MediaSlotForUnit maps valid runtime units to their declared (unit, role).
	noSave := false
	status := MediaUnitStatus{
		Unit: PcFloppyUnitB, Interface: PcFloppyInterface(),
		MinBytes: uint32(PcFloppyMinBytes), MaxBytes: uint32(PcFloppyMaxBytes),
		ChunkBytes: ComputerMediaChunkBytes, State: MediaUnitEmpty, Saveable: &noSave,
	}
	if slot, ok := MediaSlotForUnit(status); !ok || slot != (MediaSlot{Unit: PcFloppyUnitB, Role: FloppyRole}) {
		t.Fatalf("MediaSlotForUnit(B:) = %+v %v", slot, ok)
	}
	hdd := MediaUnitStatus{
		Unit: AtaDiskUnit, Interface: AtaDiskInterface(),
		MinBytes: uint32(AtaDiskMinBytes), MaxBytes: uint32(AtaDiskMaxBytes),
		ChunkBytes: AtaDiskChunkBytes, State: MediaUnitReady, Saveable: &noSave,
		Persistence: &MediaDataStatus{Mode: "persistent", GameID: "dos", BaseMediaID: strings.Repeat("a", 64), Revision: strings.Repeat("b", 64)},
	}
	if slot, ok := MediaSlotForUnit(hdd); !ok || slot != (MediaSlot{Unit: AtaDiskUnit, Role: HardDiskRole}) {
		t.Fatalf("MediaSlotForUnit(HDD) = %+v %v", slot, ok)
	}
}
