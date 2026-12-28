package protocol

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestPcFloppyDrivesAndSizes(t *testing.T) {
	for size, want := range map[int64]uint8{163840: 2, 184320: 2, 327680: 2, 368640: 2, 737280: 1, 1228800: 2, 1474560: 1, 1720320: 1} {
		if got, ok := PcFloppyDrive(size); !ok || got != want || !AdmitPcFloppySize(size) {
			t.Fatal(size, got, ok)
		}
	}
	for _, size := range []int64{0, 2949120, 1474560 - 512, 1474560 + 1, 1474560 * 2} {
		if _, ok := PcFloppyDrive(size); ok || AdmitPcFloppySize(size) {
			t.Fatal("admitted", size)
		}
	}
	if m := PcFloppySizeError(PcFloppyUnitA, 1228800, false).Message; !strings.Contains(m, "put it in B:") {
		t.Fatal(m)
	}
	if m := PcFloppySizeError(PcFloppyUnitB, 1474560, false).Message; !strings.Contains(m, "put it in A:") {
		t.Fatal(m)
	}
	if m := PcFloppySizeError(PcFloppyUnitA, 2949120, false).Message; !strings.Contains(m, "2.88M") {
		t.Fatal(m)
	}
}

// A machine that declares fes.media.pc-floppy-adf reads an ADF in both drives
// and no PC disk; a PC machine reads no ADF.
func TestPcFloppyAdf(t *testing.T) {
	pc := corepackage.Descriptor{ABI: corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 1}, Interfaces: []corepackage.Interface{
		{ID: PcFloppyInterface().ID, Major: 1, Required: true}, {ID: AtaDiskInterface().ID, Major: 1, Required: true}}}
	amiga := pc
	amiga.Interfaces = append(slices.Clone(pc.Interfaces), corepackage.Interface{ID: PcFloppyAdfInterfaceID, Major: 1, Required: true})
	if DeclaresPcFloppyAdf(pc) || !DeclaresPcFloppyAdf(amiga) {
		t.Fatal("declaration")
	}
	for _, unit := range []uint8{PcFloppyUnitA, PcFloppyUnitB} {
		if !PcFloppyDriveReads(unit, AdfBytes, true) || PcFloppyDriveReads(unit, AdfBytes, false) ||
			PcFloppyDriveReads(unit, 737280, true) || PcFloppyDriveReads(unit, AdfBytes-512, true) {
			t.Fatal("unit", unit)
		}
		if !(StagedFloppy{Unit: unit, SHA256: strings.Repeat("a", 64), Size: AdfBytes}).Valid() {
			t.Fatal("staged", unit)
		}
	}
	if PcFloppyDriveReads(0, AdfBytes, true) || PcFloppyDriveReads(3, AdfBytes, true) || !AdmitPcFloppySize(AdfBytes) {
		t.Fatal("units and sizes")
	}
	if !AdmitPcFloppyName("Workbench.ADF", true) || AdmitPcFloppyName("boot.img", true) || AdmitPcFloppyName("Workbench.adf", false) {
		t.Fatal("names")
	}
	for name, want := range map[string]bool{"Workbench.ADF": true, "setup.vfd": true, "a/Workbench.adf": false} {
		if AdmitLiveMediaName(name) != want {
			t.Fatal("live name", name)
		}
	}
	if PcFloppyDriveName(PcFloppyUnitA, true) != "DF0:" || PcFloppyDriveName(PcFloppyUnitB, true) != "DF1:" {
		t.Fatal("drive names")
	}
	if m := PcFloppySizeError(PcFloppyUnitA, 737280, true).Message; !strings.Contains(m, "901120") {
		t.Fatal(m)
	}
	drives := 0
	for _, capability := range DeclaredCoreMediaCapabilities(amiga) {
		if capability.Role != FloppyRole {
			continue
		}
		drives++
		if capability.Format != "adf" || capability.MinBytes != AdfBytes || capability.MaxBytes != AdfBytes || !slices.Equal(capability.Extensions, []string{".adf"}) {
			t.Fatal(capability)
		}
	}
	if drives != 2 {
		t.Fatal(drives)
	}
	no := false
	unit := MediaUnitStatus{Unit: PcFloppyUnitB, Interface: PcFloppyInterface(), MinBytes: uint32(AdfBytes),
		MaxBytes: uint32(AdfBytes), ChunkBytes: 512, State: MediaUnitEmpty, Saveable: &no}
	if !unit.Valid() || !PcFloppyUnitAdf(unit) {
		t.Fatal(unit)
	}
	unit.MinBytes = uint32(PcFloppyMinBytes)
	if unit.Valid() || PcFloppyUnitAdf(unit) {
		t.Fatal("half an ADF range accepted")
	}
}

func TestPcFloppyUnitStatus(t *testing.T) {
	no := false
	empty := MediaUnitStatus{Unit: PcFloppyUnitA, Interface: PcFloppyInterface(), MinBytes: uint32(PcFloppyMinBytes),
		MaxBytes: uint32(PcFloppyMaxBytes), ChunkBytes: 512, State: MediaUnitEmpty, Saveable: &no}
	protected := empty
	protected.Unit, protected.State = PcFloppyUnitB, MediaUnitReady
	writable := empty
	writable.State = MediaUnitReady
	writable.Persistence = &MediaDataStatus{Mode: "persistent", GameID: "freedos", BaseMediaID: strings.Repeat("c", 64), Revision: "absent"}
	for _, u := range []MediaUnitStatus{empty, protected, writable} {
		if !u.Valid() {
			t.Fatal(u)
		}
	}
	yes := true
	bad := []MediaUnitStatus{empty, empty, writable, writable, empty}
	bad[0].Unit = 3
	bad[1].Saveable = &yes
	bad[2].State = MediaUnitEmpty
	bad[3].Unit = 0
	bad[4].MaxBytes = uint32(PcFloppyMaxBytes) - 512
	for i, u := range bad {
		if u.Valid() {
			t.Fatal("accepted", i)
		}
	}
}

func TestPcFloppyRecordUnitIsTheNamespaceUnit(t *testing.T) {
	id := MediaRecordIdentity{CoreID: "fes.pc386", GameID: "freedos", BaseMediaID: strings.Repeat("d", 64), Unit: PcFloppyRecordUnit}
	if !id.Valid() {
		t.Fatal(id)
	}
	// The unit follows the declared fes.media.pc-floppy, not the core id.
	renamed := id
	renamed.CoreID = "community.dos-pc"
	if !renamed.Valid() {
		t.Fatal(renamed)
	}
	for _, change := range []func(*MediaRecordIdentity){
		func(i *MediaRecordIdentity) { i.Unit = PcFloppyUnitB },
	} {
		bad := id
		change(&bad)
		if bad.Valid() {
			t.Fatal("accepted", bad)
		}
	}
}

func TestLibraryMachineFloppyHeaders(t *testing.T) {
	b := LibraryMachineBinding{GameID: "msdos-622", Floppies: []StagedFloppy{
		{Unit: PcFloppyUnitA, SHA256: strings.Repeat("e", 64), Size: 1474560},
		{Unit: PcFloppyUnitB, SHA256: strings.Repeat("f", 64), Size: 1228800, WriteProtected: true}}}
	if !b.Valid() {
		t.Fatal(b)
	}
	h := make(http.Header)
	b.SetHeaders(h)
	got, ok := LibraryMachineHeaders(h)
	if !ok || got == nil || len(got.Floppies) != 2 || got.Disk != nil {
		t.Fatal(got, ok)
	}
	for i := range got.Floppies {
		got.Floppies[i].Size = b.Floppies[i].Size // the kit fills it from the staged file
	}
	if !got.Valid() || got.Floppies[0] != b.Floppies[0] || got.Floppies[1] != b.Floppies[1] {
		t.Fatal(got)
	}
	// One disk per drive; a drive the size does not fit; bad header forms.
	twice := b
	twice.Floppies = []StagedFloppy{b.Floppies[0], b.Floppies[0]}
	wrong := b
	wrong.Floppies = []StagedFloppy{{Unit: PcFloppyUnitB, SHA256: b.Floppies[0].SHA256, Size: 1474560}}
	if twice.Valid() || wrong.Valid() {
		t.Fatal("bad binding accepted")
	}
	for _, values := range [][]string{
		{"1:" + strings.Repeat("e", 64), "1:" + strings.Repeat("f", 64)},
		{"3:" + strings.Repeat("e", 64)},
		{"1:" + strings.Repeat("e", 64) + ":ro"},
		{"1:" + strings.Repeat("E", 64)},
		{"1:a", "2:b", "1:c"},
	} {
		bad := make(http.Header)
		bad.Set(LibraryGameHeader, "msdos-622")
		for _, v := range values {
			bad.Add(FloppyImageHeader, v)
		}
		if _, ok := LibraryMachineHeaders(bad); ok {
			t.Fatal("accepted", values)
		}
	}
}
