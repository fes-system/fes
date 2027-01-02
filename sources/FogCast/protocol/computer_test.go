package protocol

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/spectrumsnapshots"
)

func apple2Descriptor(floppy corepackage.Interface) corepackage.Descriptor {
	return corepackage.Descriptor{
		Core: corepackage.Core{ID: "example.any-core"}, ABI: corepackage.Contract{ID: "fes.computer", Major: 1},
		Interfaces: []corepackage.Interface{{ID: "fes.keyboard.hid", Major: 1, Required: true}, floppy},
	}
}

func TestDiskMediaProjectionFollowsTheFloppyContract(t *testing.T) {
	got := DeclaredCoreMediaCapabilities(apple2Descriptor(corepackage.Interface{ID: "fes.media.apple2-floppy", Major: 1, Required: true}))
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"disk","format":"apple2-dos-order","min_bytes":143360,"max_bytes":143360,"interface":{"id":"fes.media.apple2-floppy","major":1,"minor":0},"transport":"fes-computer-media-unit-v1","unit":0,"extensions":[".dsk",".do"]}]`
	if string(encoded) != want {
		t.Fatalf("projection %s", encoded)
	}
	for name, descriptor := range map[string]corepackage.Descriptor{
		"future floppy": apple2Descriptor(corepackage.Interface{ID: "fes.media.apple2-floppy", Major: 2, Required: true}),
		"floppy minor":  apple2Descriptor(corepackage.Interface{ID: "fes.media.apple2-floppy", Major: 1, Minor: 1, Required: true}),
		"blob on computer": {ABI: corepackage.Contract{ID: "fes.computer", Major: 1},
			Interfaces: []corepackage.Interface{{ID: "fes.media.blob", Major: 1, Required: true}}},
		"floppy on simple computer": {ABI: corepackage.Contract{ID: "fes.simple-computer", Major: 1},
			Interfaces: []corepackage.Interface{{ID: "fes.media.apple2-floppy", Major: 1, Required: true}}},
		"future abi": {ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 2},
			Interfaces: []corepackage.Interface{{ID: "fes.media.apple2-floppy", Major: 1, Required: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := DeclaredCoreMediaCapabilities(descriptor); len(got) != 0 {
				t.Fatalf("projected %+v", got)
			}
		})
	}
}

func TestPcxtFloppyRequiresExtendedComputerAndExactGeometry(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: PcxtFloppyInterface().ID, Major: 1, Required: true})
	if got := DeclaredCoreMediaCapabilities(descriptor); len(got) != 0 {
		t.Fatalf("1.0 advertised extended floppy: %+v", got)
	}
	descriptor.ABI.Minor = 1
	got := DeclaredCoreMediaCapabilities(descriptor)
	if len(got) != 1 || got[0].Format != "pcxt-floppy" || got[0].MinBytes != 368640 || got[0].MaxBytes != 368640 || got[0].Interface != PcxtFloppyInterface() {
		t.Fatalf("PC floppy projection: %+v", got)
	}
	if !ComputerABI("fes.computer", 1, 0) || !ComputerABI("fes.computer", 1, 1) ||
		!ComputerMediaABI("fes.computer", 1, 0) || !ComputerMediaABI("fes.computer", 1, 1) ||
		ComputerMediaABI("fes.computer", 1, 2) || ComputerMediaABI("fes.computer", 1, -1) {
		t.Fatal("computer ABI admission differs")
	}
	for _, name := range []string{"boot.img", "DOS.IMA"} {
		if !AdmitPcxtFloppyName(name) || !AdmitLiveMediaName(name) {
			t.Fatalf("PC floppy name rejected: %q", name)
		}
	}
	for _, name := range []string{"disk.st", "disk.img.gz", "../disk.img", `dir\disk.ima`} {
		if AdmitPcxtFloppyName(name) {
			t.Fatalf("PC floppy name accepted: %q", name)
		}
	}
	unit := MediaUnitStatus{Unit: PcxtFloppyUnit, Interface: PcxtFloppyInterface(), MinBytes: 368640, MaxBytes: 368640, ChunkBytes: 512, State: MediaUnitReady}
	status := computerStatus(unit)
	status.CorePackage.ActiveInterfaces = []RuntimeInterface{{ID: PcxtFloppyInterface().ID, Major: 1}}
	if _, ok := MediaUnit(status.CorePackage, 0); ok {
		t.Fatal("1.0 live identity accepted extended floppy")
	}
	status.CorePackage.ABI.Minor = 1
	binding := MediaUnitBinding{PackageID: status.CorePackage.PackageID, Generation: 3}
	if !binding.Matches(status) || !binding.AcceptsSize(status, 368640) || binding.AcceptsSize(status, 368639) {
		t.Fatal("PC floppy binding or exact-size admission differs")
	}
	for _, change := range []func(*MediaUnitStatus){func(u *MediaUnitStatus) { u.MinBytes-- }, func(u *MediaUnitStatus) { u.MaxBytes++ }, func(u *MediaUnitStatus) { u.Unit = 1 }, func(u *MediaUnitStatus) { u.ChunkBytes = 256 }} {
		bad := unit
		change(&bad)
		if bad.Valid() {
			t.Fatalf("invalid PC floppy unit accepted: %+v", bad)
		}
	}
}

func TestDiskMediaNames(t *testing.T) {
	for _, name := range []string{"dos33.dsk", "GAME.DSK", "x.do", "Y.DO"} {
		if !AdmitDiskMediaName(name) || !AdmitLiveMediaName(name) {
			t.Fatalf("%s refused", name)
		}
	}
	for _, name := range []string{"", "prodos.po", "image.nib", "a/b.dsk", `a\b.do`, "tape.p", "disk.dsk.gz"} {
		if AdmitDiskMediaName(name) {
			t.Fatalf("%s accepted", name)
		}
	}
	if !AdmitLiveMediaName("tape.P") || AdmitTapeMediaName("disk.dsk") {
		t.Fatal("tape and disk names confused")
	}
	for _, name := range []string{"game.tap", "game.TZX", "game.pzx", "game.csw"} {
		if !AdmitSpectrumTapeName(name) || !AdmitLiveMediaName(name) {
			t.Fatalf("spectrum tape %s refused", name)
		}
	}
	if AdmitSpectrumTapeName("game.p") || AdmitSpectrumTapeName("game.dsk") || AdmitSpectrumTapeName("dir/game.tzx") {
		t.Fatal("spectrum tape names")
	}
}

func TestAtariStFloppyContract(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: AtariStFloppyInterface().ID, Major: 1, Required: true})
	got := DeclaredCoreMediaCapabilities(descriptor)
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"disk","format":"atari-st-floppy","min_bytes":737280,"max_bytes":737280,"interface":{"id":"fes.media.atari-st-floppy","major":1,"minor":0},"transport":"fes-computer-media-unit-v1","unit":0,"extensions":[".st"]}]`
	if string(encoded) != want || !DeclaresDiskMedia(descriptor) {
		t.Fatalf("Atari ST projection %s", encoded)
	}
	for _, name := range []string{"disk.st", "GAME.ST"} {
		if !AdmitAtariStFloppyName(name) || !AdmitComputerDiskName(name) || !AdmitLiveMediaName(name) {
			t.Fatalf("Atari ST name %q rejected", name)
		}
	}
	for _, name := range []string{"", "disk.msa", "disk.stx", "disk.st.gz", "a/b.st", `a\b.st`, "disk.dsk"} {
		if AdmitAtariStFloppyName(name) {
			t.Fatalf("Atari ST name %q accepted", name)
		}
	}
	unit := MediaUnitStatus{Unit: AtariStFloppyUnit, Interface: AtariStFloppyInterface(), MinBytes: 737280, MaxBytes: 737280, ChunkBytes: 512, State: MediaUnitReady}
	status := computerStatus(unit)
	status.CorePackage.ActiveInterfaces = []RuntimeInterface{{ID: AtariStFloppyInterface().ID, Major: 1}}
	binding := MediaUnitBinding{PackageID: status.CorePackage.PackageID, Generation: 3}
	if !binding.Matches(status) || !binding.AcceptsSize(status, AtariStFloppyBytes) || binding.AcceptsSize(status, AtariStFloppyBytes-1) {
		t.Fatal("exact Atari ST binding rejected or wrong size accepted")
	}
	for _, change := range []func(*MediaUnitStatus){
		func(u *MediaUnitStatus) { u.MinBytes-- }, func(u *MediaUnitStatus) { u.MaxBytes++ },
		func(u *MediaUnitStatus) { u.Unit = 1 }, func(u *MediaUnitStatus) { u.ChunkBytes = 256 },
		func(u *MediaUnitStatus) { u.Interface.Minor = 1 },
	} {
		bad := unit
		change(&bad)
		if bad.Valid() {
			t.Fatalf("invalid Atari ST unit accepted %+v", bad)
		}
	}
}

func TestAtaDiskUnitContractAndPersistentStatus(t *testing.T) {
	noSave := false
	unit := MediaUnitStatus{Unit: AtaDiskUnit, Interface: AtaDiskInterface(), MinBytes: uint32(AtaDiskMinBytes),
		MaxBytes: uint32(AtaDiskMaxBytes), ChunkBytes: AtaDiskChunkBytes, State: MediaUnitEmpty, Saveable: &noSave}
	if !unit.Valid() {
		t.Fatal("empty fixed ATA unit refused")
	}
	p := &CorePackageStatus{PackageID: strings.Repeat("a", 64), Generation: 3,
		ABI:              RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: AtaDiskInterface().ID, Major: AtaDiskInterface().Major}}, MediaUnits: []MediaUnitStatus{unit}}
	if !ComputerABI("fes.computer", 1, 0) || !ComputerABI("fes.computer", 1, 1) ||
		ComputerABI("fes.computer", 1, 2) || ComputerABI("fes.computer", 2, 1) || !ComputerAtaDiskABI("fes.computer", 1, 1) ||
		ComputerAtaDiskABI("fes.computer", 1, 0) || ComputerAtaDiskABI("fes.computer", 2, 1) {
		t.Fatal("computer ABI support range is incorrect")
	}
	if got, ok := MediaUnit(p, AtaDiskUnit); !ok || got.State != MediaUnitEmpty || got.CanSave() ||
		!PersistentMediaStatusValid(p) || PersistentMediaBound(p) || MediaDataBound(p) {
		t.Fatalf("empty ATA status = %+v, found=%v", got, ok)
	}
	unit.State = MediaUnitReady
	unit.Persistence = &MediaDataStatus{Mode: "persistent", GameID: "ultima-vi", BaseMediaID: strings.Repeat("c", 64), Revision: "absent"}
	p.MediaUnits[0] = unit
	if !unit.Valid() || !PersistentMediaStatusValid(p) || !PersistentMediaBound(p) || MediaDataBound(p) {
		t.Fatalf("bound ATA status lost its fixed, non-saveable binding: %+v", unit)
	}
	legacy := *p
	legacy.ABI.Minor = 0
	if PersistentMediaStatusValid(&legacy) || PersistentMediaBound(&legacy) {
		t.Fatal("ATA binding was accepted under the 1.0 computer ABI")
	}
	binding := MediaUnitBinding{PackageID: p.PackageID, Generation: p.Generation}
	status := Status{State: StateActive, Development: true, CorePackage: p}
	if binding.Matches(status) || binding.AcceptsSize(status, AtaDiskMinBytes) {
		t.Fatal("fixed ATA disk entered the removable-media operation path")
	}
	for name, change := range map[string]func(*MediaUnitStatus){
		"saveable omitted":      func(u *MediaUnitStatus) { u.Saveable = nil },
		"saveable enabled":      func(u *MediaUnitStatus) { yes := true; u.Saveable = &yes },
		"oversized limit":       func(u *MediaUnitStatus) { u.MaxBytes++ },
		"short chunks":          func(u *MediaUnitStatus) { u.ChunkBytes = 512 },
		"wrong unit":            func(u *MediaUnitStatus) { u.Unit = 1 },
		"wrong interface minor": func(u *MediaUnitStatus) { u.Interface.Minor++ },
	} {
		t.Run(name, func(t *testing.T) {
			bad := unit
			change(&bad)
			if bad.Valid() {
				t.Fatalf("invalid ATA unit accepted: %+v", bad)
			}
		})
	}
	boundOnEmpty := unit
	boundOnEmpty.State = MediaUnitEmpty
	if boundOnEmpty.Valid() {
		t.Fatal("empty ATA unit retained a durable binding")
	}
	readyWithoutBinding := unit
	readyWithoutBinding.Persistence = nil
	if readyWithoutBinding.Valid() {
		t.Fatal("ready ATA disk without a durable binding was accepted")
	}
}

func TestPc386MachineRecordAlonePersists(t *testing.T) {
	machine := RuntimeInterface{ID: Pc386MachineInterface().ID, Major: Pc386MachineInterface().Major}
	p := &CorePackageStatus{PackageID: strings.Repeat("a", 64), Generation: 3, PersistenceMode: "persistent",
		ABI: RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}, ActiveInterfaces: []RuntimeInterface{machine}}
	if !PersistentMediaStatusValid(p) || PersistentMediaBound(p) {
		t.Fatal("a pc386 package without a disk was refused its machine record")
	}
	// A package with the disk must still report the disk's unit.
	withDisk := *p
	withDisk.ActiveInterfaces = []RuntimeInterface{machine, {ID: AtaDiskInterface().ID, Major: AtaDiskInterface().Major}}
	legacy := *p
	legacy.ABI.Minor = 0
	recordless := *p
	recordless.ActiveInterfaces = nil
	for name, status := range map[string]*CorePackageStatus{"disk without its unit": &withDisk, "computer 1.0": &legacy, "no record": &recordless} {
		if PersistentMediaStatusValid(status) {
			t.Errorf("%s accepted as persistent", name)
		}
	}
}

func TestPcxtMachineRecordPersistsWithoutBoundFloppy(t *testing.T) {
	machine := RuntimeInterface{ID: PcxtMachineInterface().ID, Major: PcxtMachineInterface().Major}
	floppy := RuntimeInterface{ID: PcxtFloppyInterface().ID, Major: PcxtFloppyInterface().Major}
	emptyUnit := MediaUnitStatus{
		Unit:       PcxtFloppyUnit,
		Interface:  PcxtFloppyInterface(),
		MinBytes:   uint32(PcxtFloppyBytes),
		MaxBytes:   uint32(PcxtFloppyBytes),
		ChunkBytes: 512,
		State:      MediaUnitEmpty,
	}
	volatileReadyUnit := emptyUnit
	volatileReadyUnit.State = MediaUnitReady

	withEmptyFloppy := &CorePackageStatus{
		PackageID:        strings.Repeat("a", 64),
		Generation:       3,
		PersistenceMode:  "persistent",
		ABI:              RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{floppy, machine},
		MediaUnits:       []MediaUnitStatus{emptyUnit},
	}
	withVolatileFloppy := *withEmptyFloppy
	withVolatileFloppy.MediaUnits = []MediaUnitStatus{volatileReadyUnit}
	recordOnly := *withEmptyFloppy
	recordOnly.ActiveInterfaces = []RuntimeInterface{machine}
	recordOnly.MediaUnits = nil

	for name, status := range map[string]*CorePackageStatus{
		"empty floppy":    withEmptyFloppy,
		"volatile floppy": &withVolatileFloppy,
		"record only":     &recordOnly,
	} {
		if !PersistentMediaStatusValid(status) || PersistentMediaBound(status) {
			t.Errorf("%s rejected or marked media-bound: valid=%v bound=%v", name, PersistentMediaStatusValid(status), PersistentMediaBound(status))
		}
	}

	missingUnit := *withEmptyFloppy
	missingUnit.MediaUnits = nil
	legacy := *withEmptyFloppy
	legacy.ABI.Minor = 0
	recordless := *withEmptyFloppy
	recordless.ActiveInterfaces = []RuntimeInterface{floppy, {ID: PcxtFloppyWriteInterface().ID, Major: PcxtFloppyWriteInterface().Major}}
	withAta := *withEmptyFloppy
	withAta.ActiveInterfaces = []RuntimeInterface{{ID: AtaDiskInterface().ID, Major: AtaDiskInterface().Major}, machine}
	withAta.MediaUnits = nil
	for name, status := range map[string]*CorePackageStatus{
		"floppy without its unit": &missingUnit,
		"computer 1.0":            &legacy,
		"recordless floppy":       &recordless,
		"ata disk without unit":   &withAta,
	} {
		if PersistentMediaStatusValid(status) {
			t.Errorf("%s accepted as persistent", name)
		}
	}
}

func TestMediaUnitKeepsV10ContractsOnComputer11(t *testing.T) {
	floppy := AtariStFloppyInterface()
	unit := MediaUnitStatus{Unit: AtariStFloppyUnit, Interface: floppy,
		MinBytes: uint32(AtariStFloppyBytes), MaxBytes: uint32(AtariStFloppyBytes),
		ChunkBytes: ComputerMediaChunkBytes, State: MediaUnitEmpty}
	p := &CorePackageStatus{
		ABI:              RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: floppy.ID, Major: floppy.Major, Minor: floppy.Minor}},
		MediaUnits:       []MediaUnitStatus{unit},
	}
	got, ok := MediaUnit(p, AtariStFloppyUnit)
	if !ok || got.Interface != floppy || got.Unit != AtariStFloppyUnit {
		t.Fatalf("1.1 package's active 1.0 floppy unit = %+v, found=%v", got, ok)
	}
}

func TestComputerInputCapabilitiesIncludeMinorOne(t *testing.T) {
	p := computerStatus()
	p.CorePackage.ActiveInterfaces = append(p.CorePackage.ActiveInterfaces,
		RuntimeInterface{ID: MouseRelativeInterface().ID, Major: MouseRelativeInterface().Major,
			Minor: MouseRelativeInterface().Minor})
	for _, minor := range []uint16{0, 1} {
		p.CorePackage.ABI.Minor = minor
		if !KeyboardHIDCapable(p.CorePackage) || !MouseRelativeCapable(p.CorePackage) {
			t.Fatalf("computer ABI minor %d lost keyboard or mouse input", minor)
		}
	}
	p.CorePackage.ABI.Minor = 2
	if KeyboardHIDCapable(p.CorePackage) || MouseRelativeCapable(p.CorePackage) {
		t.Fatal("unsupported computer ABI minor received input bindings")
	}
}

func TestMisterShellTakesKeyboardHID(t *testing.T) {
	keyboard := KeyboardHIDInterface()
	status := func(id string, major uint16, interfaces ...RuntimeInterface) *CorePackageStatus {
		return &CorePackageStatus{ABI: RuntimeContract{ID: id, Major: major, Minor: 7}, ActiveInterfaces: interfaces}
	}
	hid := RuntimeInterface{ID: keyboard.ID, Major: keyboard.Major, Minor: keyboard.Minor}
	if !KeyboardHIDCapable(status(MisterShellABIID, 1, hid)) {
		t.Fatal("a MiSTer port that declares the keyboard takes no keys")
	}
	for name, p := range map[string]*CorePackageStatus{
		"no package":           nil,
		"undeclared keyboard":  status(MisterShellABIID, 1, RuntimeInterface{ID: "fes.gamepad", Major: 1}),
		"another shell major":  status(MisterShellABIID, 2, hid),
		"another keyboard":     status(MisterShellABIID, 1, RuntimeInterface{ID: keyboard.ID, Major: 2}),
		"another package type": status("fes.simple-computer", 1, hid),
	} {
		if KeyboardHIDCapable(p) {
			t.Fatalf("%s took keys", name)
		}
	}
	if MouseRelativeCapable(status(MisterShellABIID, 1, RuntimeInterface{ID: MouseRelativeInterface().ID, Major: 1})) {
		t.Fatal("the shell has no mouse contract")
	}
}

func TestZx81TapeProjection(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
	got := DeclaredCoreMediaCapabilities(descriptor)
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"cassette","format":"zx81-p","min_bytes":1,"max_bytes":16384,"interface":{"id":"fes.media.zx81-tape","major":1,"minor":0},"transport":"fes-computer-media-unit-v1","unit":0,"extensions":[".p"]}]`
	if string(encoded) != want || !DeclaresZx81Tape(descriptor) || DeclaresDiskMedia(descriptor) {
		t.Fatalf("projection %s", encoded)
	}
	unit := MediaUnitStatus{Unit: Zx81TapeUnit, Interface: Zx81TapeInterface(), MinBytes: 1, MaxBytes: 16384, ChunkBytes: 512, State: MediaUnitReady}
	if !unit.Valid() {
		t.Fatal("exact ZX81 tape unit rejected")
	}
	unit.MaxBytes = 65536
	if unit.Valid() {
		t.Fatal("widened ZX81 tape unit accepted")
	}
	role, ok := ZX81FamilyTapeSelectionRole(got)
	if !ok || role != CassetteRole {
		t.Fatalf("tape-unit role = %q ok=%v", role, ok)
	}
	blob := []CoreMediaCapability{{Role: "blob", Format: "raw", Interface: RuntimeContract{ID: "fes.media.blob", Major: 1}}}
	if role, ok = ZX81FamilyTapeSelectionRole(blob); !ok || role != "blob" {
		t.Fatalf("legacy blob role = %q ok=%v", role, ok)
	}
	both := append(append([]CoreMediaCapability{}, blob...), got...)
	if role, ok = ZX81FamilyTapeSelectionRole(both); !ok || role != CassetteRole {
		t.Fatalf("declared tape unit should win, role=%q ok=%v", role, ok)
	}
	if _, ok = ZX81FamilyTapeSelectionRole(DeclaredCoreMediaCapabilities(apple2Descriptor(corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true}))); ok {
		t.Fatal("spectrum cassette is not a ZX81 .p role")
	}
}

func TestDE25Zx81TapeProjectionAndReportedLimit(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
	descriptor.Core.ID = "fes.zx81"
	descriptor.Target = corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-hps-first-v1"}
	capabilities := DeclaredCoreMediaCapabilities(descriptor)
	if len(capabilities) != 1 || capabilities[0].MaxBytes != 16375 {
		t.Fatalf("DE25 library admission lost the BRAM limit: %+v", capabilities)
	}
	unit := MediaUnitStatus{Unit: Zx81TapeUnit, Interface: Zx81TapeInterface(), MinBytes: 1, MaxBytes: 16375, ChunkBytes: 512, State: MediaUnitReady}
	if !unit.Valid() {
		t.Fatal("known DE25 tape limit was rejected")
	}
	for _, size := range []uint32{16374, 16376, 16385} {
		unit.MaxBytes = size
		if unit.Valid() {
			t.Fatalf("unknown tape capacity accepted: %d", size)
		}
	}
}

func TestDE25TimexZx81TapeProjectionAndReportedLimit(t *testing.T) {
	for _, coreID := range []string{"fes.zx81", "fes.ts1000", "fes.ts1500"} {
		t.Run(coreID, func(t *testing.T) {
			descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
			descriptor.Core.ID = coreID
			descriptor.Target = corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"}

			capabilities := DeclaredCoreMediaCapabilities(descriptor)
			if len(capabilities) != 1 || capabilities[0].MaxBytes != 16375 {
				t.Fatalf("DE25 Timex library admission lost the BRAM limit: %+v", capabilities)
			}
			unit := MediaUnitStatus{Unit: Zx81TapeUnit, Interface: Zx81TapeInterface(), MinBytes: 1,
				MaxBytes: 16375, ChunkBytes: 512, State: MediaUnitReady}
			acceptsUnitMaximum := func() bool {
				return unit.Valid() && int64(unit.MaxBytes) == Zx81TapeMaxBytesFor(descriptor)
			}
			if !acceptsUnitMaximum() {
				t.Fatal("DE25 Timex tape limit was not accepted as its reported unit maximum")
			}
			for _, size := range []uint32{16376, 16384} {
				unit.MaxBytes = size
				if capabilities[0].MaxBytes == int64(size) {
					t.Fatalf("DE25 Timex capability advertised unsafe tape capacity: %d", size)
				}
				if acceptsUnitMaximum() {
					t.Fatalf("unsafe DE25 Timex tape capacity accepted as unit maximum: %d", size)
				}
			}
		})
	}
}

func TestZx80TapeProjection(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
	descriptor.Core.ID = "fes.zx80"
	got := DeclaredCoreMediaCapabilities(descriptor)
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"cassette","format":"zx80-o","min_bytes":1,"max_bytes":16384,"interface":{"id":"fes.media.zx81-tape","major":1,"minor":0},"transport":"fes-computer-media-unit-v1","unit":0,"extensions":[".o"]}]`
	if string(encoded) != want || !DeclaresZx81Tape(descriptor) || DeclaresDiskMedia(descriptor) {
		t.Fatalf("projection %s", encoded)
	}
	if role, ok := ZX81FamilyTapeSelectionRole(got); !ok || role != CassetteRole {
		t.Fatalf("tape-unit role = %q ok=%v", role, ok)
	}
}

func TestZx81FamilyCoreTakesBothTapeFormats(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
	descriptor.Core.ID, descriptor.ABI.Minor = "fes.zx81", 1
	for _, i := range []RuntimeContract{PersistenceWordsInterface(), MachineModelInterface()} {
		descriptor.Interfaces = append(descriptor.Interfaces, corepackage.Interface{ID: i.ID, Major: int64(i.Major), Minor: int64(i.Minor), Required: true})
	}
	got := DeclaredCoreMediaCapabilities(descriptor)
	if len(got) != 1 || got[0].Format != "zx81-p" || !slices.Equal(got[0].Extensions, []string{".p", ".o"}) || !ReadsZX81ProgramTapes(descriptor) {
		t.Fatalf("family core cassette = %+v", got)
	}
}

func TestDE25Zx80TapeProjectionAndReportedLimit(t *testing.T) {
	descriptor := apple2Descriptor(corepackage.Interface{ID: "fes.media.zx81-tape", Major: 1, Required: true})
	descriptor.Core.ID = "fes.zx80"
	descriptor.Target = corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-linux-computer-v1"}
	capabilities := DeclaredCoreMediaCapabilities(descriptor)
	if len(capabilities) != 1 || capabilities[0].MaxBytes != 16383 || Zx81TapeMaxBytesFor(descriptor) != 16383 {
		t.Fatalf("DE25 ZX80 tape limit = %+v", capabilities)
	}
	unit := MediaUnitStatus{Unit: Zx81TapeUnit, Interface: Zx81TapeInterface(), MinBytes: 1,
		MaxBytes: 16383, ChunkBytes: 512, State: MediaUnitReady}
	if !unit.Valid() {
		t.Fatal("DE25 ZX80 tape limit was rejected")
	}
	for _, size := range []uint32{16376, 16377, 16378, 16379, 16380, 16381, 16382, 16383} {
		if !AdmitZx81TapeSize(int64(size)) || int64(size) > Zx81TapeMaxBytesFor(descriptor) {
			t.Fatalf("valid raw ZX80 tape payload rejected: %d", size)
		}
		if size == 16383 {
			continue
		}
		unit.MaxBytes = size
		if unit.Valid() {
			t.Fatalf("non-contract tape capacity accepted as reported maximum: %d", size)
		}
	}
	if AdmitZx81TapeSize(16384) && 16384 <= Zx81TapeMaxBytesFor(descriptor) {
		t.Fatal("DE25 ZX80 advertised maximum admitted 16,384-byte payload")
	}
	if !AdmitZx81TapeSize(16384) {
		t.Fatal("generic ABI maximum ZX80 tape payload rejected")
	}
}

func TestSpectrumTapeProjection(t *testing.T) {
	got := DeclaredCoreMediaCapabilities(apple2Descriptor(corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true}))
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"cassette","format":"spectrum-tape","min_bytes":1,"max_bytes":33554432,"interface":{"id":"fes.media.spectrum-tape","major":2,"minor":0},"transport":"fes-computer-media-unit-v1","unit":0,"extensions":[".tzx",".tap",".pzx",".csw"]}]`
	if string(encoded) != want {
		t.Fatalf("projection %s", encoded)
	}
	// The 64 KiB .tap contract (1.0) is no longer a cassette.
	if got := DeclaredCoreMediaCapabilities(apple2Descriptor(corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 1, Required: true})); len(got) != 0 {
		t.Fatalf("1.0 projected %v", got)
	}
	if DeclaresDiskMedia(apple2Descriptor(corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true})) ||
		!DeclaresSpectrumTape(apple2Descriptor(corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true})) {
		t.Fatal("tape projected as a disk")
	}
}

func TestSpectrumSnapshotDeclarations(t *testing.T) {
	tape := corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true}
	snapshot := func(id string) corepackage.Interface { return corepackage.Interface{ID: id, Major: 1} }
	base, paged, plus3 := snapshot(SpectrumSnapshotInterfaceID), snapshot(SpectrumSnapshot128InterfaceID), snapshot(SpectrumSnapshotPlus3InterfaceID)
	for name, tc := range map[string]struct {
		interfaces []corepackage.Interface
		runs       [3]bool
	}{
		"tape only":     {[]corepackage.Interface{tape}, [3]bool{}},
		"48K":           {[]corepackage.Interface{tape, base}, [3]bool{true, false, false}},
		"128K":          {[]corepackage.Interface{tape, base, paged}, [3]bool{true, true, false}},
		"+2A/+3":        {[]corepackage.Interface{tape, base, paged, plus3}, [3]bool{true, true, true}},
		"no tape unit":  {[]corepackage.Interface{base, paged, plus3}, [3]bool{}},
		"128K, no base": {[]corepackage.Interface{tape, paged}, [3]bool{}},
	} {
		d := corepackage.Descriptor{Core: corepackage.Core{ID: "example.any-core"},
			ABI: corepackage.Contract{ID: "fes.computer", Major: 1}, Interfaces: tc.interfaces}
		for machine, want := range tc.runs {
			if got := SpectrumSnapshotRuns(d, spectrumsnapshots.Machine(machine)); got != want {
				t.Errorf("%s: class %d runs = %v", name, machine, got)
			}
		}
		media := DeclaredCoreMediaCapabilities(d)
		listed := len(media) == 1 && strings.Contains(strings.Join(media[0].Extensions, " "), ".z80 .sna .szx")
		if listed != tc.runs[0] {
			t.Errorf("%s: snapshot extensions listed = %v (%v)", name, listed, media)
		}
	}
	for name, want := range map[string]bool{"game.z80": true, "GAME.SNA": true, "game.tzx": true, "game.p": false, "a/game.z80": false} {
		if AdmitSpectrumCassetteName(name) != want || AdmitLiveMediaName(name) != (want || name == "game.p") {
			t.Errorf("cassette name %q admitted = %v", name, !want)
		}
	}
}

func TestSpectrumDiskDeclarations(t *testing.T) {
	tape := corepackage.Interface{ID: "fes.media.spectrum-tape", Major: 2, Required: true}
	disk := corepackage.Interface{ID: "fes.media.spectrum-disk", Major: 1, Required: true}
	trdos := corepackage.Interface{ID: SpectrumDiskTrdosInterfaceID, Major: 1}
	plus3 := corepackage.Interface{ID: SpectrumDiskPlus3InterfaceID, Major: 1}
	words := corepackage.Interface{ID: PersistenceWordsInterface().ID, Major: 1, Required: true}
	model := corepackage.Interface{ID: MachineModelInterface().ID, Major: 1, Required: true}
	optional := disk
	optional.Required = false
	for name, tc := range map[string]struct {
		interfaces []corepackage.Interface
		minor      int64
		extensions string
	}{
		"tape only":           {[]corepackage.Interface{tape}, 0, ""},
		"TR-DOS drive":        {[]corepackage.Interface{tape, disk, trdos}, 0, ".trd .scl"},
		"+3 drive":            {[]corepackage.Interface{tape, disk, plus3}, 0, ".dsk"},
		"two controllers":     {[]corepackage.Interface{tape, disk, trdos, plus3}, 0, ""},
		"every model":         {[]corepackage.Interface{tape, disk, trdos, plus3, words, model}, 1, ".trd .scl .dsk"},
		"no controller":       {[]corepackage.Interface{tape, disk}, 0, ""},
		"no cassette":         {[]corepackage.Interface{disk, trdos}, 0, ""},
		"optional disk":       {[]corepackage.Interface{tape, optional, trdos}, 0, ""},
		"controller, no unit": {[]corepackage.Interface{tape, plus3}, 0, ""},
	} {
		d := corepackage.Descriptor{Core: corepackage.Core{ID: "example.any-core"},
			ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: tc.minor}, Interfaces: tc.interfaces}
		var found *CoreMediaCapability
		for _, m := range DeclaredCoreMediaCapabilities(d) {
			if m.Role == DiskRole {
				found = &m
			}
		}
		if (found != nil) != (tc.extensions != "") {
			t.Fatalf("%s: disk role listed = %v", name, found != nil)
		}
		if found != nil && (*found.Unit != SpectrumDiskUnit || found.Interface != SpectrumDiskInterface() ||
			strings.Join(found.Extensions, " ") != tc.extensions ||
			found.MaxBytes != SpectrumDiskImageMaxBytes) {
			t.Errorf("%s: disk capability %+v", name, *found)
		}
	}
	for name, want := range map[string]bool{"game.trd": true, "GAME.SCL": true, "game.dsk": true, "a/game.trd": false} {
		if AdmitSpectrumDiskName(name) != want || AdmitLiveMediaName(name) != want {
			t.Errorf("disk name %q admitted = %v", name, !want)
		}
	}
	unit := MediaUnitStatus{Unit: SpectrumDiskUnit, Interface: SpectrumDiskInterface(),
		MinBytes: uint32(SpectrumDiskMinBytes), MaxBytes: uint32(SpectrumDiskMaxBytes), ChunkBytes: 512, State: MediaUnitReady}
	if !unit.Valid() {
		t.Fatal("observed disk unit refused")
	}
	for _, bad := range []MediaUnitStatus{
		{Unit: 0, Interface: unit.Interface, MinBytes: unit.MinBytes, MaxBytes: unit.MaxBytes, ChunkBytes: 512, State: MediaUnitReady},
		{Unit: 1, Interface: unit.Interface, MinBytes: 1, MaxBytes: unit.MaxBytes, ChunkBytes: 512, State: MediaUnitReady},
	} {
		if bad.Valid() {
			t.Errorf("disk unit %+v admitted", bad)
		}
	}
}

func computerStatus(units ...MediaUnitStatus) Status {
	return Status{State: StateActive, Development: true, CorePackage: &CorePackageStatus{
		PackageID: strings.Repeat("a", 64), Generation: 3, ABI: RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}, {ID: "fes.media.apple2-floppy", Major: 1}},
		MediaUnits:       units,
	}}
}

func TestMediaUnitBindingRequiresTheObservedUnit(t *testing.T) {
	unit := MediaUnitStatus{Unit: 0, Interface: Apple2FloppyInterface(), MinBytes: 143360, MaxBytes: 143360, ChunkBytes: 512, State: "empty"}
	status := computerStatus(unit)
	b := MediaUnitBinding{PackageID: strings.Repeat("a", 64), Generation: 3, Target: "dev", TargetID: "kit"}
	if !b.Matches(status) || !b.AcceptsSize(status, 143360) || b.AcceptsSize(status, 143359) || !KeyboardHIDCapable(status.CorePackage) {
		t.Fatal("exact binding refused")
	}
	for name, change := range map[string]func(*Status){
		"no unit":         func(s *Status) { s.CorePackage.MediaUnits = nil },
		"other gen":       func(s *Status) { s.CorePackage.Generation = 4 },
		"inactive floppy": func(s *Status) { s.CorePackage.ActiveInterfaces = s.CorePackage.ActiveInterfaces[:1] },
		"other abi":       func(s *Status) { s.CorePackage.ABI.ID = "fes.simple-computer" },
		"recovery":        func(s *Status) { s.Recovery = RecoveryRebootRequired },
		"bad unit":        func(s *Status) { s.CorePackage.MediaUnits[0].MaxBytes = 1 << 20 },
	} {
		t.Run(name, func(t *testing.T) {
			changed := computerStatus(unit)
			change(&changed)
			if b.Matches(changed) {
				t.Fatal("binding matched")
			}
		})
	}
	headers := http.Header{}
	b.Unit = 0
	b.SetHeaders(headers)
	parsed, ok := MediaUnitHeaders(headers)
	if !ok || parsed != b {
		t.Fatalf("headers %v %+v", headers, parsed)
	}
	for _, bad := range []string{"8", "00", "-1", "x"} {
		headers.Set(MediaUnitHeader, bad)
		if _, ok := MediaUnitHeaders(headers); ok {
			t.Fatalf("unit header %q accepted", bad)
		}
	}
}

func TestAtariStGeometryRequiresDeclaredAndActiveOptIn(t *testing.T) {
	d := apple2Descriptor(corepackage.Interface{ID: AtariStFloppyInterface().ID, Major: 1, Required: true})
	extension := corepackage.Interface{ID: AtariStFloppyGeometryInterface().ID, Major: 1, Required: true}
	d.Interfaces = append(d.Interfaces, extension)
	projected := DeclaredCoreMediaCapabilities(d)
	if len(projected) != 1 || projected[0].MinBytes != AtariStFloppyGeometryMinBytes || projected[0].MaxBytes != AtariStFloppyGeometryMaxBytes {
		t.Fatal(projected)
	}
	for _, change := range []func(*corepackage.Interface){func(i *corepackage.Interface) { i.Required = false }, func(i *corepackage.Interface) { i.Minor = 1 }, func(i *corepackage.Interface) { i.Major = 2 }} {
		bad := d
		bad.Interfaces = append([]corepackage.Interface(nil), d.Interfaces...)
		change(&bad.Interfaces[len(bad.Interfaces)-1])
		if DeclaredCoreMediaCapabilities(bad)[0].MaxBytes != AtariStFloppyBytes {
			t.Fatal("inexact/optional extension widened declaration")
		}
	}
	u := MediaUnitStatus{Interface: AtariStFloppyInterface(), MinBytes: uint32(AtariStFloppyGeometryMinBytes), MaxBytes: uint32(AtariStFloppyGeometryMaxBytes), ChunkBytes: 512, State: MediaUnitReady}
	s := computerStatus(u)
	s.CorePackage.ActiveInterfaces = []RuntimeInterface{{ID: AtariStFloppyInterface().ID, Major: 1}}
	b := MediaUnitBinding{PackageID: s.CorePackage.PackageID, Generation: 3}
	if b.Matches(s) || b.AcceptsSize(s, 409600) {
		t.Fatal("widened unit admitted without active extension")
	}
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, RuntimeInterface{ID: AtariStFloppyGeometryInterface().ID, Major: 1})
	if !b.AcceptsSize(s, 409600) || !b.AcceptsSize(s, 839680) || b.AcceptsSize(s, 400000) || b.AcceptsSize(s, 839681) {
		t.Fatal("discrete live geometry admission")
	}
	// Raw tracks need their own interface, on top of the geometry's.
	if b.AcceptsSize(s, TrackImageBytes) || corepackage.AdmitsAtariStDisk(d, TrackImageBytes) {
		t.Fatal("raw tracks admitted without their interface")
	}
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, RuntimeInterface{ID: corepackage.AtariStTracksInterfaceID, Major: 1})
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: corepackage.AtariStTracksInterfaceID, Major: 1})
	if !b.AcceptsSize(s, TrackImageBytes) || b.AcceptsSize(s, TrackImageBytes-512) || !b.AcceptsSize(s, 409600) ||
		!corepackage.AdmitsAtariStDisk(d, TrackImageBytes) || DeclaredCoreMediaCapabilities(d)[0].MaxBytes != AtariStFloppyGeometryMaxBytes {
		t.Fatal("raw tracks")
	}
	d.Interfaces = slices.DeleteFunc(d.Interfaces, func(i corepackage.Interface) bool { return i.ID == extension.ID })
	if corepackage.AdmitsAtariStDisk(d, TrackImageBytes) {
		t.Fatal("raw tracks admitted without the geometry extension")
	}
}

func TestC64TapeAdmission(t *testing.T) {
	v0 := []byte("C64-TAPE-RAW\000\000\000\000\001\000\000\000\000")
	v1 := []byte("C64-TAPE-RAW\001\000\001\000\005\000\000\000\072\000\000\001\000")
	if !ValidC64Tape(v0) || !ValidC64Tape(v1) || !AdmitC64TapeName("Sound.TaP") || AdmitC64TapeName("disk/tape.tap") {
		t.Fatal("C64 TAP v0 and v1 should be accepted by basename")
	}
	for i, data := range [][]byte{v0[:20], v1[:22], []byte("SPECTRUM TAPE TEST   ")} {
		if ValidC64Tape(data) {
			t.Fatalf("invalid tape %d accepted", i)
		}
	}
	for _, i := range []int{0, 12, 13, 14, 15, 16, 19, 23} {
		bad := slices.Clone(v1)
		bad[i] = 4
		if i == 23 {
			bad[i] = 0
		}
		if ValidC64Tape(bad) {
			t.Fatalf("accepted tape corruption at %d", i)
		}
	}
	v0[12] = 1
	if ValidC64Tape(v0) {
		t.Fatal("partial extended pulse")
	}
}
