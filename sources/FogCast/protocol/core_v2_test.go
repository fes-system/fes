package protocol

import (
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestCoreV2CartridgePlusRemovableDiskContract(t *testing.T) {
	if !CoreV2ABI("fes.core", 2, 0) || CoreV2ABI("fes.core", 2, 1) || CoreV2ABI("fes.core", 1, 0) {
		t.Fatal("CoreV2ABI version check mismatch")
	}
	d := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "fes.test-v2", Name: "Test V2", Version: "1.0.0"},
		Target: corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-core-v2"},
		ABI:    corepackage.Contract{ID: CoreV2ABIID, Major: 2, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: CoreVideoScanoutInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreVideoOverlayInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreVideoBlitterInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreAudioPcmInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreAudioHostPcmInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreInputGamepadInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreInputKeypadInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreInputKeyboardInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreInputPointerInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: StorageRomLoadInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: StorageRemovableInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: StorageBlockInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: PersistStateInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: RtcWallClockInterface().ID, Major: 1, Minor: 0, Required: true},
			{ID: CoreMemoryHpsDdrInterface().ID, Major: 1, Minor: 0, Required: true},
		},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".col"}},
				{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
				{ID: "hdd0", Kind: "hard_disk", Transport: "block", TargetIndex: 2, Required: false, MinBytes: 512, MaxBytes: 64 << 20, Extensions: []string{".img"}},
			},
		},
	}

	if !RequiresCoreMedia(d) {
		t.Fatal("expected RequiresCoreMedia true for format-6 package with required slot")
	}
	caps := DeclaredCoreMediaCapabilities(d)
	if len(caps) != 3 {
		t.Fatalf("len(caps) = %d, want 3", len(caps))
	}
	if caps[0].Interface != StorageRomLoadInterface() || caps[1].Interface != StorageRemovableInterface() || caps[2].Interface != StorageBlockInterface() {
		t.Fatalf("unexpected format-6 fes.core 2.0 interfaces: %+v", caps)
	}
	wantSlots := []MediaSlot{
		{Unit: 0, Role: CartridgeRole},
		{Unit: 1, Role: DiskRole},
		{Unit: 2, Role: HardDiskRole},
	}
	if got := DeclaredMediaSlots(d); !reflect.DeepEqual(got, wantSlots) {
		t.Fatalf("DeclaredMediaSlots = %+v, want %+v", got, wantSlots)
	}

	pkgID := strings.Repeat("a", 64)
	coreStatus := &CorePackageStatus{
		PackageID:          pkgID,
		Generation:         3,
		ProgrammingProfile: "de25-core-v2",
		ABI:                RuntimeContract{ID: CoreV2ABIID, Major: 2, Minor: 0},
		BuildID:            "0123456789abcdef0123456789abcdef",
		Gamepad:            true,
		ActiveInterfaces: []RuntimeInterface{
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
			{ID: CoreAudioPcmInterface().ID, Major: 1, Minor: 0},
			{ID: CoreInputGamepadInterface().ID, Major: 1, Minor: 0},
			{ID: CoreInputKeyboardInterface().ID, Major: 1, Minor: 0},
			{ID: CoreInputKeypadInterface().ID, Major: 1, Minor: 0},
			{ID: CoreInputPointerInterface().ID, Major: 1, Minor: 0},
			{ID: CoreVideoOverlayInterface().ID, Major: 1, Minor: 0},
			{ID: CoreVideoScanoutInterface().ID, Major: 1, Minor: 0},
			{ID: StorageBlockInterface().ID, Major: 1, Minor: 0},
			{ID: StorageRemovableInterface().ID, Major: 1, Minor: 0},
			{ID: StorageRomLoadInterface().ID, Major: 1, Minor: 0},
		},
		MediaUnits: []MediaUnitStatus{
			{Unit: 0, Interface: StorageRomLoadInterface(), MinBytes: 1024, MaxBytes: 1 << 20, ChunkBytes: CoreMediaChunkBytes, State: MediaUnitReady},
			{Unit: 1, Interface: StorageRemovableInterface(), MinBytes: 1024, MaxBytes: 1 << 20, ChunkBytes: CoreMediaChunkBytes, State: MediaUnitEmpty},
			{Unit: 2, Interface: StorageBlockInterface(), MinBytes: 512, MaxBytes: 64 << 20, ChunkBytes: AtaDiskChunkBytes, State: MediaUnitEmpty},
		},
	}

	if !SessionDisplayCapable(coreStatus) {
		t.Fatal("expected SessionDisplayCapable true for fes.core 2.0 overlay + de25-scanout + display-plane")
	}
	if !CartridgeSwapCapable(coreStatus) {
		t.Fatal("expected CartridgeSwapCapable true for fes.core 2.0 with active rom-load unit")
	}
	ports, keypad := ControllerPorts(coreStatus)
	if !ports || !keypad {
		t.Fatalf("ControllerPorts = (%v, %v), want (true, true)", ports, keypad)
	}
	if !KeyboardHIDCapable(coreStatus) {
		t.Fatal("expected KeyboardHIDCapable true")
	}
	if !MouseRelativeCapable(coreStatus) {
		t.Fatal("expected MouseRelativeCapable true")
	}
	for i, want := range wantSlots {
		u, ok := MediaUnit(coreStatus, want.Unit)
		if !ok {
			t.Fatalf("MediaUnit(%d) missing", want.Unit)
		}
		got, ok := MediaSlotForUnit(u)
		if !ok || got != want {
			t.Fatalf("MediaSlotForUnit[%d] = (%+v, %v), want %+v", i, got, ok, want)
		}
	}

	b := DevelopmentMediaBinding{PackageID: pkgID, Generation: 3}
	s := Status{State: StateActive, Development: true, CorePackage: coreStatus}
	if !b.MatchesSessionDisplay(s) {
		t.Fatal("expected MatchesSessionDisplay true for fes.core 2.0")
	}
}
