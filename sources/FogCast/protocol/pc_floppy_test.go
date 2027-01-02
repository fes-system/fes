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
	if m := PcFloppySizeError(PcFloppyUnitA, 1228800, PcDisks).Message; !strings.Contains(m, "put it in B:") {
		t.Fatal(m)
	}
	if m := PcFloppySizeError(PcFloppyUnitB, 1474560, PcDisks).Message; !strings.Contains(m, "put it in A:") {
		t.Fatal(m)
	}
	if m := PcFloppySizeError(PcFloppyUnitA, 2949120, PcDisks).Message; !strings.Contains(m, "2.88M") {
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
	if DeclaredFloppyDisks(pc) != PcDisks || DeclaredFloppyDisks(amiga) != AdfDisks {
		t.Fatal("declaration")
	}
	for _, unit := range []uint8{PcFloppyUnitA, PcFloppyUnitB} {
		if !PcFloppyDriveReads(unit, AdfBytes, AdfDisks) || PcFloppyDriveReads(unit, AdfBytes, PcDisks) ||
			PcFloppyDriveReads(unit, 737280, AdfDisks) || PcFloppyDriveReads(unit, AdfBytes-512, AdfDisks) {
			t.Fatal("unit", unit)
		}
		if !(StagedFloppy{Unit: unit, SHA256: strings.Repeat("a", 64), Size: AdfBytes}).Valid() {
			t.Fatal("staged", unit)
		}
	}
	if PcFloppyDriveReads(0, AdfBytes, AdfDisks) || PcFloppyDriveReads(3, AdfBytes, AdfDisks) || !AdmitPcFloppySize(AdfBytes) {
		t.Fatal("units and sizes")
	}
	if !AdmitPcFloppyName("Workbench.ADF", AdfDisks) || AdmitPcFloppyName("boot.img", AdfDisks) || AdmitPcFloppyName("Workbench.adf", PcDisks) {
		t.Fatal("names")
	}
	for name, want := range map[string]bool{"Workbench.ADF": true, "setup.vfd": true, "a/Workbench.adf": false} {
		if AdmitLiveMediaName(name) != want {
			t.Fatal("live name", name)
		}
	}
	if PcFloppyDriveName(PcFloppyUnitA, AdfDisks) != "DF0:" || PcFloppyDriveName(PcFloppyUnitB, AdfDisks) != "DF1:" {
		t.Fatal("drive names")
	}
	if m := PcFloppySizeError(PcFloppyUnitA, 737280, AdfDisks).Message; !strings.Contains(m, "901120") {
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
	if !unit.Valid() || LiveFloppyDisks(nil, unit) != AdfDisks {
		t.Fatal(unit)
	}
	unit.MinBytes = uint32(PcFloppyMinBytes)
	if unit.Valid() || LiveFloppyDisks(nil, unit) != PcDisks {
		t.Fatal("half an ADF range accepted")
	}
}

// An Amiga's hard disk image may be named .hdf; a PC's is an .img file.
func TestAmigaHardDiskTakesHDF(t *testing.T) {
	disk := []corepackage.Interface{{ID: AtaDiskInterface().ID, Major: 1, Required: true}}
	amiga := append(slices.Clone(disk), corepackage.Interface{ID: PcFloppyInterface().ID, Major: 1, Required: true},
		corepackage.Interface{ID: PcFloppyAdfInterfaceID, Major: 1, Required: true})
	for _, c := range []struct {
		interfaces []corepackage.Interface
		want       []string
	}{{disk, []string{".img"}}, {amiga, []string{".img", ".hdf"}}} {
		found := false
		for _, capability := range DeclaredCoreMediaCapabilities(corepackage.Descriptor{
			ABI: corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 1}, Interfaces: c.interfaces}) {
			if capability.Role == HardDiskRole {
				found = true
				if !slices.Equal(capability.Extensions, c.want) {
					t.Fatal(capability)
				}
			}
		}
		if !found {
			t.Fatal("no hard disk")
		}
	}
}

// With fes.media.pc-floppy-tracks the drives also take an IPF file and the raw
// tracks made from it. The running drive still reports an ADF's limits.
func TestPcFloppyTracks(t *testing.T) {
	amiga := corepackage.Descriptor{ABI: corepackage.Contract{ID: ComputerABIID, Major: 1, Minor: 1}, Interfaces: []corepackage.Interface{
		{ID: PcFloppyInterface().ID, Major: 1, Required: true}, {ID: PcFloppyTracksInterfaceID, Major: 1}}}
	if DeclaredFloppyDisks(amiga) != PcDisks {
		t.Fatal("raw tracks need fes.media.pc-floppy-adf")
	}
	amiga.Interfaces = append(amiga.Interfaces, corepackage.Interface{ID: PcFloppyAdfInterfaceID, Major: 1, Required: true})
	if DeclaredFloppyDisks(amiga) != AmigaDisks {
		t.Fatal("declaration")
	}
	for _, capability := range DeclaredCoreMediaCapabilities(amiga) {
		if capability.FloppyDisks() != AmigaDisks || capability.MinBytes != AdfBytes || !slices.Equal(capability.Extensions, []string{".adf", ".ipf"}) {
			t.Fatal(capability)
		}
	}
	for _, unit := range []uint8{PcFloppyUnitA, PcFloppyUnitB} {
		for _, c := range []struct {
			name              string
			size              int64
			pc, adf, tracks   bool // the file fits
			spc, sadf, stored bool // an image of this size fits
		}{
			{"Game.adf", AdfBytes, false, true, true, false, true, true},
			{"Game.ipf", 500000, false, false, true, false, false, false},
			{"Game.IPF", TrackImageBytes, false, false, true, false, false, true},
			{"Game.adf", TrackImageBytes, false, false, false, false, false, true},
			{"Game.ipf", IpfMaxBytes + 1, false, false, false, false, false, false},
			{"Game.ipf", 0, false, false, false, false, false, false},
		} {
			for _, k := range []struct {
				disks        FloppyDisks
				file, stored bool
			}{{PcDisks, c.pc, c.spc}, {AdfDisks, c.adf, c.sadf}, {AmigaDisks, c.tracks, c.stored}} {
				if AdmitPcFloppyFile(unit, c.name, c.size, k.disks) != k.file || PcFloppyDriveReads(unit, c.size, k.disks) != k.stored {
					t.Fatalf("%s of %d bytes on unit %d with disks %d", c.name, c.size, unit, k.disks)
				}
			}
		}
	}
	if !AdmitLiveMediaName("Game (Disk 1 of 2).ipf") || !AdmitStagedDiskImageSize(TrackImageBytes) ||
		!(StagedFloppy{Unit: 2, SHA256: strings.Repeat("a", 64), Size: TrackImageBytes}).Valid() {
		t.Fatal("name or staging")
	}
	for disks, want := range map[FloppyDisks]string{PcDisks: "update the core", AdfDisks: "update the core", AmigaDisks: "IPF file or an ADF"} {
		if m := PcFloppySizeError(PcFloppyUnitA, TrackImageBytes, disks).Message; !strings.Contains(m, want) {
			t.Fatal(m)
		}
	}
	no := false
	unit := MediaUnitStatus{Unit: PcFloppyUnitA, Interface: PcFloppyInterface(), MinBytes: uint32(AdfBytes),
		MaxBytes: uint32(AdfBytes), ChunkBytes: 512, State: MediaUnitEmpty, Saveable: &no}
	live := &CorePackageStatus{PackageID: strings.Repeat("b", 64), Generation: 3, ABI: RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: PcFloppyInterface().ID, Major: 1}}, MediaUnits: []MediaUnitStatus{unit}}
	status := Status{State: StateActive, Development: true, CorePackage: live}
	binding := MediaUnitBinding{PackageID: live.PackageID, Generation: 3, Unit: PcFloppyUnitA}
	if LiveFloppyDisks(live, unit) != AdfDisks || !binding.AcceptsSize(status, AdfBytes) || binding.AcceptsSize(status, TrackImageBytes) {
		t.Fatal("a drive for ADF images")
	}
	live.ActiveInterfaces = append(live.ActiveInterfaces, RuntimeInterface{ID: PcFloppyTracksInterfaceID, Major: 1})
	if LiveFloppyDisks(live, unit) != AmigaDisks || !binding.AcceptsSize(status, AdfBytes) || !binding.AcceptsSize(status, TrackImageBytes) ||
		binding.AcceptsSize(status, TrackImageBytes-512) {
		t.Fatal("a drive for raw tracks")
	}
	if !ImportedAs(5, 5) || ImportedAs(5, 6) || !ImportedAs(1000000, TrackImageBytes) || ImportedAs(IpfMaxBytes+1, TrackImageBytes) {
		t.Fatal("imported sizes")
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
