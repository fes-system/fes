// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type libraryTestFS struct {
	*rwStandardFS
}

func (l *libraryTestFS) RemoveFile(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := l.MapFS[name]; !ok {
		return fs.ErrNotExist
	}
	delete(l.MapFS, name)
	return nil
}

func newLibraryTestStore(t *testing.T, r *romProgramFixture, mapFS fstest.MapFS) (*packagestore.Store, *libraryTestFS) {
	t.Helper()
	lfs := &libraryTestFS{rwStandardFS: &rwStandardFS{MapFS: mapFS}}
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(lfs, sl)
	if err != nil {
		t.Fatal(err)
	}
	return store, lfs
}

func TestLibraryPersistencePCXTSettingsAndMachineLaunch(t *testing.T) {
	ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)
	store, _ := newLibraryTestStore(t, r, fsWrap.MapFS)
	r.f.s.state.store = store

	romInEmpty, err := corepackage.WriteROMInput(corepackage.ROMInput{Package: pcxtPkg, ROM: pcxtROM})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Package-without-game rejects PCXT machine inspection.
	if _, apiErr := target.InspectCoreData(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("InspectCoreData without gameID = %+v, want CodeBadRequest", apiErr)
	}

	// 2. Inspect defaults -> update settings -> stale CAS rejection.
	insp, apiErr := target.InspectGameCoreData(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID, "doom-xt")
	if apiErr != nil || insp.Mode != "persistent" || insp.PcxtMachine == nil || insp.Revision != protocol.MediaRecordAbsent {
		t.Fatalf("InspectGameCoreData = %+v err=%v", insp, apiErr)
	}
	wantSettings := protocol.PcxtMachineSettings{VideoCard: 1, MonoTint: 2}
	updated, apiErr := target.UpdateCoreSettings(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pcxtPkgID,
		ExpectedRevision:  protocol.MediaRecordAbsent,
		GameID:            "doom-xt",
		PcxtMachine:       &wantSettings,
	})
	if apiErr != nil || updated.PcxtMachine == nil || *updated.PcxtMachine != wantSettings || updated.Revision == protocol.MediaRecordAbsent {
		t.Fatalf("UpdateCoreSettings = %+v err=%v", updated, apiErr)
	}
	if _, staleErr := target.UpdateCoreSettings(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pcxtPkgID,
		ExpectedRevision:  protocol.MediaRecordAbsent,
		GameID:            "doom-xt",
		PcxtMachine:       &wantSettings,
	}); staleErr == nil || staleErr.Code != protocol.CodeStaleRevision {
		t.Fatalf("expected CodeStaleRevision, got %+v", staleErr)
	}

	// 3. LoadLibraryMachineCore restores the updated machine words and blocks concurrent same-game updates.
	stLoad, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID, protocol.LibraryMachineBinding{
		GameID: "doom-xt",
	})
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil || stLoad.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("LoadLibraryMachineCore = %+v err=%v", stLoad, apiErr)
	}
	if len(pcxtPort.dataWords) < 2 || pcxtPort.dataWords[0] != 1 || pcxtPort.dataWords[1] != 2 {
		t.Fatalf("expected restored PCXT words [1,2,...], got %v", pcxtPort.dataWords)
	}
	if _, busyErr := target.UpdateCoreSettings(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pcxtPkgID,
		ExpectedRevision:  updated.Revision,
		GameID:            "doom-xt",
		PcxtMachine:       &protocol.PcxtMachineSettings{VideoCard: 0, MonoTint: 0},
	}); busyErr == nil || busyErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy for active game settings update, got %+v", busyErr)
	}
	otherUpdated, otherErr := target.UpdateCoreSettings(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), protocol.CoreSettingsUpdate{
		ExpectedPackageID: pcxtPkgID,
		ExpectedRevision:  protocol.MediaRecordAbsent,
		GameID:            "other-xt",
		PcxtMachine:       &wantSettings,
	})
	if otherErr != nil || otherUpdated.GameID != "other-xt" {
		t.Fatalf("expected different game settings update to succeed while doom-xt runs: %+v err=%v", otherUpdated, otherErr)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatalf("Stop = %v", stopErr)
	}
}

func TestLibraryPersistencePCXTMediaSaveExportAndDiscard(t *testing.T) {
	ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)
	store, _ := newLibraryTestStore(t, r, fsWrap.MapFS)
	r.f.s.state.store = store

	floppyA := bytes.Repeat([]byte{0x55}, 368640)
	sumA := sha256.Sum256(floppyA)
	baseA := hex.EncodeToString(sumA[:])
	romInMedia, err := corepackage.WriteROMInput(corepackage.ROMInput{
		Package: pcxtPkg,
		ROM:     pcxtROM,
		InitialMedia: &corepackage.InitialMedia{
			GameID:      "pcxt-disk",
			BaseMediaID: baseA,
			Unit:        0,
			Bytes:       floppyA,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The initial floppy supplies the title ID without a machine save
	// binding. Options still apply, but must not create a machine save.
	prefs := r.f.s.state.preferences
	record := machineOptionRecord(t, "fes-pcxt", "fes.pcxt-dos", pcxtPkgID)
	target.backend.SetCoreOptionRecords([]corecatalog.CoreRecord{record})
	entry := coreoptions.Target{CoreID: "fes.pcxt-dos", GameID: "pcxt-disk", Schema: *record.Core.Options}
	var profiles coreoptions.Profiles
	pinOption(t, &profiles, entry, coreoptions.Core, "video_card", "mda")
	pinOption(t, &profiles, entry, coreoptions.Game, "mono_tint", "amber")
	writeOptionProfiles(t, prefs, profiles)
	stMedia, apiErr := target.LoadLibraryCore(ctx, int64(len(romInMedia)), bytes.NewReader(romInMedia), pcxtPkgID)
	if apiErr != nil || stMedia.CorePackage == nil || stMedia.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("LoadLibraryCore(initial media) = %+v err=%v", stMedia, apiErr)
	}
	if len(pcxtPort.dataWords) < 2 || pcxtPort.dataWords[0] != 1 || pcxtPort.dataWords[1] != 2 {
		t.Fatalf("initial media settings: %v", pcxtPort.dataWords)
	}
	if r.f.s.state.dataLayout.WordCount != 0 {
		t.Fatal("initial media unexpectedly selected a machine save")
	}
	binding := protocol.MediaUnitBinding{PackageID: pcxtPkgID, Generation: stMedia.CorePackage.Generation, Unit: 0}
	saveUnmod, apiErr := target.SaveMedia(ctx, binding)
	if apiErr != nil || saveUnmod.CorePackage == nil || saveUnmod.CorePackage.MediaUnits[0].Persistence.Revision == protocol.MediaRecordAbsent {
		t.Fatalf("SaveMedia(unmodified initial publish) = %+v err=%v", saveUnmod, apiErr)
	}

	recID := protocol.MediaRecordIdentity{CoreID: "fes.pcxt-dos", GameID: "pcxt-disk", BaseMediaID: baseA, Unit: 0}
	rec, apiErr := target.InspectMediaRecord(ctx, recID)
	if apiErr != nil || rec.State != protocol.MediaRecordPresent || rec.Changed {
		t.Fatalf("InspectMediaRecord(unmodified) = %+v err=%v", rec, apiErr)
	}
	if _, busyErr := target.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: recID, ExpectedRevision: rec.Revision}); busyErr == nil || busyErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy discarding mounted record, got %+v", busyErr)
	}

	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0x99
	if _, saveErr := target.SaveMedia(ctx, binding); saveErr != nil {
		t.Fatalf("SaveMedia(dirty) = %v", saveErr)
	}
	recDirty, apiErr := target.InspectMediaRecord(ctx, recID)
	if apiErr != nil || recDirty.State != protocol.MediaRecordPresent || !recDirty.Changed {
		t.Fatalf("InspectMediaRecord(dirty) = %+v err=%v", recDirty, apiErr)
	}
	exported, apiErr := target.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: recID, ExpectedRevision: recDirty.Revision})
	if apiErr != nil || len(exported) != len(floppyA) || exported[0] != 0x99 {
		t.Fatalf("ExportMediaRecord len=%d first=%#x err=%v", len(exported), exported[0], apiErr)
	}

	floppyB := bytes.Repeat([]byte{0x77}, 368640)
	sumB := sha256.Sum256(floppyB)
	baseB := hex.EncodeToString(sumB[:])
	insSt, apiErr := target.InsertLibraryMedia(ctx, int64(len(floppyB)), bytes.NewReader(floppyB), protocol.LibraryMediaBinding{
		MediaUnitBinding: binding,
		GameID:           "pcxt-disk",
		BaseMediaID:      baseB,
	})
	if apiErr != nil || insSt.CorePackage.MediaUnits[0].Persistence == nil || insSt.CorePackage.MediaUnits[0].Persistence.BaseMediaID != baseB {
		t.Fatalf("InsertLibraryMedia = %+v err=%v", insSt, apiErr)
	}

	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatalf("Stop = %v", stopErr)
	}
	discarded, apiErr := target.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: recID, ExpectedRevision: recDirty.Revision})
	if apiErr != nil || discarded.State != protocol.MediaRecordAbsent {
		t.Fatalf("DiscardMediaRecord(after stop) = %+v err=%v", discarded, apiErr)
	}
}

func TestLibraryPersistencePC386MachineLaunchWithStagedDisk(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader

	store, lfs := newLibraryTestStore(t, r, r.f.files.files)
	r.f.s.state.store = store

	pc386Spec, ok := runtimeadmission.FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386 spec")
	}
	if !protocol.DeclaresPcFloppy(corepackage.Descriptor{
		ABI: corepackage.Contract{ID: "fes.computer", Major: 1, Minor: 1},
		Interfaces: func() []corepackage.Interface {
			out := make([]corepackage.Interface, len(pc386Spec.Interfaces))
			for i, v := range pc386Spec.Interfaces {
				out[i] = corepackage.Interface{ID: v.ID, Major: int64(v.Major), Minor: int64(v.Minor), Required: v.Required}
			}
			return out
		}(),
	}) {
		pc386Spec.Interfaces = append(append([]runtimeadmission.DE25StandardInterface(nil), pc386Spec.Interfaces...),
			runtimeadmission.DE25StandardInterface{ID: cg.FesComputerInterfaceMediaPcFloppyID, Major: 1, Minor: 0, Required: true},
		)
	}
	fwSize := 0
	if len(pc386Spec.FirmwareBytes) > 0 {
		fwSize = int(pc386Spec.FirmwareBytes[0])
	}
	req, files, _, _ := standardPackageFixture(t, loader, pc386Spec, fwSize, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	romIn := files[req.Path]
	if len(req.Sources) > 0 {
		romIn, err = corepackage.WriteROMInput(corepackage.ROMInput{Package: romIn, ROM: files[req.Sources[0].Path]})
		if err != nil {
			t.Fatal(err)
		}
	}

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	caps |= cg.FesComputerCapabilityMediaPcFloppy
	pc386Port := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	pc386Port.fwExpectedBytes = uint32(fwSize)
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pc386Port.dataTag = uint16(cg.FesComputerPc386MachineTag)
	pc386Port.dataMajor = computer.Pc386MachineLayout.Major
	pc386Port.dataMinor = computer.Pc386MachineLayout.Minor
	r.f.cpu.port = pc386Port
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pc386Port}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesDe25AtaPagedWindowOffset)+int(cg.FesDe25AtaPagedWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	prefs := &ProgramPreferences{}
	if err := r.f.s.AttachPreferences(prefs); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}

	// Stage 1 MiB ATA disk + 1.44 MiB A: floppy.
	hdBytes := make([]byte, 1<<20)
	hdBytes[0] = 0xeb
	hdSum := sha256.Sum256(hdBytes)
	hdSHA := hex.EncodeToString(hdSum[:])
	if _, err := target.StageDiskImage(ctx, hdSHA, int64(len(hdBytes)), bytes.NewReader(hdBytes)); err != nil {
		t.Fatalf("StageDiskImage(hd) = %v", err)
	}
	floppyBytes := bytes.Repeat([]byte{0x3c}, 1474560)
	floppySum := sha256.Sum256(floppyBytes)
	floppySHA := hex.EncodeToString(floppySum[:])
	if _, err := target.StageDiskImage(ctx, floppySHA, int64(len(floppyBytes)), bytes.NewReader(floppyBytes)); err != nil {
		t.Fatalf("StageDiskImage(floppy) = %v", err)
	}

	record := machineOptionRecord(t, "fes-pc386", "fes.pc386", req.PackageID)
	backend.SetCoreOptionRecords([]corecatalog.CoreRecord{record})
	entry := coreoptions.Target{CoreID: "fes.pc386", GameID: "doom-386", DiskID: hdSHA, Schema: *record.Core.Options}
	var profiles coreoptions.Profiles
	pinOption(t, &profiles, entry, coreoptions.Core, "sb_irq", "irq3")
	pinOption(t, &profiles, entry, coreoptions.Disk, "sb_base", "240h")
	pinOption(t, &profiles, entry, coreoptions.Game, "sb_irq", "irq5")
	writeOptionProfiles(t, prefs, profiles)

	geom := protocol.DiskGeometry{Cylinders: 64, Heads: 2, SectorsPerTrack: 16, Translation: protocol.AtaDiskTranslationLBA}
	st, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-386",
		Disk:   &protocol.StagedDisk{SHA256: hdSHA, Geometry: geom},
		Floppies: []protocol.StagedFloppy{{
			Unit:   protocol.PcFloppyUnitA,
			SHA256: floppySHA,
		}},
	})
	if apiErr != nil || st.State != protocol.StateActive || st.CorePackage == nil || st.CorePackage.PersistenceMode != "persistent" {
		t.Fatalf("LoadLibraryMachineCore(pc386) = %+v err=%v", st, apiErr)
	}
	if got := backend.CoreOptionTargets(); len(got) != 1 || got[0].GameID != entry.GameID || got[0].DiskID != hdSHA {
		t.Fatalf("missing host launch in Tenfoot: %+v", got)
	}
	if !pc386Port.ataCommitted || pc386Port.ataSectors != uint32(len(hdBytes)/512) {
		t.Fatalf("unexpected committed ATA state: committed=%t sectors=%d", pc386Port.ataCommitted, pc386Port.ataSectors)
	}
	if pc386Port.dataWords[4] != 0x240 || pc386Port.dataWords[5] != 5 {
		t.Fatalf("disk and game were not applied to Sound Blaster: %v", pc386Port.dataWords)
	}
	pc386Port.dataWords[40] = 1234     // firmware changes CMOS during play
	writeOptionProfiles(t, prefs, nil) // edit affects the next launch only
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatalf("Stop = %v", stopErr)
	}

	saved, err := store.ReadGameCoreData(ctx, entry.CoreID, entry.GameID, entry.Schema.Layout)
	if err != nil || saved.Words[4] != 0x220 || saved.Words[5] != 7 || saved.Words[40] != 1234 {
		t.Fatalf("Stop saved a transient setting or lost CMOS: %+v %v", saved, err)
	}

	// The host-only launch above gives the editor a real library and disk
	// identity. Drive Tenfoot from that snapshot, then boot through the same
	// service again without constructing profiles in the test.
	ui := tenfoot.NewApp(tenfoot.NewClient("http://native.invalid", &http.Client{Transport: backend, Timeout: 3 * time.Second}), 1280, 720)
	defer ui.Stop()
	if err := ui.SetPreferenceStore(prefs); err != nil {
		t.Fatal(err)
	}
	ui.SetKitDisplay("test-25")
	ui.SetCoreOptions(backend.CoreOptionTargets)
	press := func(c tenfoot.Command) { ui.HandleCommand(c, time.Now()) }
	focus := func(label string) {
		t.Helper()
		for i := 0; i < 32; i++ {
			s := ui.Snapshot().Settings
			if s.Open && s.Index >= 0 && s.Index < len(s.Rows) && s.Rows[s.Index].Label == label {
				return
			}
			press(tenfoot.CmdDown)
		}
		t.Fatalf("cannot focus %q: %+v", label, ui.Snapshot().Settings.Rows)
	}
	openEditor := func() {
		t.Helper()
		press(tenfoot.CmdSettings)
		focus("Core settings")
		press(tenfoot.CmdSelect)
	}
	openEditor()
	focus("Base port")
	press(tenfoot.CmdFilterNext) // Hard disk
	press(tenfoot.CmdRight)      // 240h
	press(tenfoot.CmdFilterNext) // This game
	press(tenfoot.CmdDown)
	press(tenfoot.CmdLeft) // IRQ 5
	press(tenfoot.CmdBack)
	press(tenfoot.CmdBack)

	relaunch := func(game string, irq, cmos uint16) {
		t.Helper()
		pc386Port.dataWords = [72]uint16{}
		pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
		pc386Port.ataCommitted = false
		state, err := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
			GameID: game, Disk: &protocol.StagedDisk{SHA256: hdSHA, Geometry: geom},
		})
		if err != nil || state.State != protocol.StateActive {
			t.Fatalf("relaunch %q: state=%s err=%v", game, state.State, err)
		}
		if w := pc386Port.dataWords; w[4] != 0x240 || w[5] != irq || w[40] != cmos {
			t.Fatalf("%s: port=%xh IRQ=%d CMOS=%d, want 240h/%d/%d", game, w[4], w[5], w[40], irq, cmos)
		}
		if _, stopErr := target.Stop(ctx); stopErr != nil {
			t.Fatal(stopErr)
		}
	}
	relaunch("second-title", 7, 0)
	relaunch(entry.GameID, 5, 1234)
	openEditor()
	focus("Interrupt")
	press(tenfoot.CmdFilterPrev) // This game
	press(tenfoot.CmdSortCycle)  // Reset only the title's interrupt.
	press(tenfoot.CmdBack)
	press(tenfoot.CmdBack)
	relaunch(entry.GameID, 7, 1234)

	// Corrupt staged floppy must be removed and return CodeDigestMismatch.
	corruptPath := store.DiskImagePath(floppySHA)
	lfs.MapFS[corruptPath].Data[0] ^= 0xff
	if _, badErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-386",
		Floppies: []protocol.StagedFloppy{{
			Unit:   protocol.PcFloppyUnitA,
			SHA256: floppySHA,
		}},
	}); badErr == nil || badErr.Code != protocol.CodeDigestMismatch {
		t.Fatalf("expected CodeDigestMismatch for corrupt staged floppy, got %+v", badErr)
	}
	if probe, pErr := target.DiskImage(ctx, floppySHA); pErr != nil || probe.Staged {
		t.Fatalf("expected corrupt staged floppy to be removed, probe=%+v err=%v", probe, pErr)
	}
}

func TestLibraryPersistenceVolatileDiskImagesAndZX81Tape(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu

	sharedStore, _ := newLibraryTestStore(t, r, r.f.files.files)
	r.f.s.state.store = sharedStore

	zxSpec, ok := runtimeadmission.FindDE25StandardCore("fes.zx81")
	if !ok {
		t.Fatal("missing fes.zx81")
	}
	zxReq, zxFiles, _, _ := standardPackageFixture(t, loader, zxSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	zxBytes := zxFiles[zxReq.Path]

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.zx81")
	zxPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", 0)
	zxPort.mediaMin = 1
	zxPort.mediaMax = 16384
	zxPort.snapTag = 2 // FesComputerZx81TapeLayoutTag
	zxPort.snapMajor = 1
	zxPort.snapMinor = 0
	r.f.cpu.port = zxPort

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}

	// 1. Volatile core data inspect & unsupported update.
	ramSpec, ok := runtimeadmission.FindDE25StandardCore("fes.ramtest")
	if !ok {
		t.Fatal("missing fes.ramtest")
	}
	ramReq, ramFiles, _, _ := standardPackageFixture(t, loader, ramSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	ramBytes := ramFiles[ramReq.Path]
	vol, apiErr := target.InspectCoreData(ctx, int64(len(ramBytes)), bytes.NewReader(ramBytes), ramReq.PackageID)
	if apiErr != nil || vol.Mode != "volatile" || vol.PaddleSpeed != protocol.PaddleNormal || vol.Revision != protocol.MediaRecordAbsent {
		t.Fatalf("InspectCoreData(volatile) = %+v err=%v", vol, apiErr)
	}
	if _, updErr := target.UpdateCoreSettings(ctx, int64(len(ramBytes)), bytes.NewReader(ramBytes), protocol.CoreSettingsUpdate{
		ExpectedPackageID: ramReq.PackageID,
		ExpectedRevision:  protocol.MediaRecordAbsent,
		PaddleSpeed:       protocol.PaddleFast,
	}); updErr == nil || updErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected CodeUnsupportedOperation for volatile update, got %+v", updErr)
	}

	// The host asks with the bare package, also when a launch would need its ROM (format 3).
	stSpec, ok := runtimeadmission.FindDE25StandardCore("fes.atari-st")
	if !ok {
		t.Fatal("missing fes.atari-st")
	}
	stReq, stFiles, _, _ := standardPackageFixture(t, loader, stSpec, int(stSpec.FirmwareBytes[0]), packagestore.TapeRequest{}, packagestore.TapeRequest{})
	stBytes := stFiles[stReq.Path]
	st, apiErr := target.InspectCoreData(ctx, int64(len(stBytes)), bytes.NewReader(stBytes), stReq.PackageID)
	if apiErr != nil || st.Mode != "volatile" || st.CoreID != "fes.atari-st" || st.Descriptor.Format != 3 {
		t.Fatalf("InspectCoreData(format 3) = %+v err=%v", st, apiErr)
	}

	// 2. Staged disk image probe / stage / digest mismatch.
	img := bytes.Repeat([]byte{0xa5}, 1<<20)
	sum := sha256.Sum256(img)
	imgSHA := hex.EncodeToString(sum[:])
	if probe, pErr := target.DiskImage(ctx, imgSHA); pErr != nil || probe.Staged {
		t.Fatalf("DiskImage(absent) = %+v err=%v", probe, pErr)
	}
	if _, badErr := target.StageDiskImage(ctx, fmt.Sprintf("%064d", 9), int64(len(img)), bytes.NewReader(img)); badErr == nil || badErr.Code != protocol.CodeDigestMismatch {
		t.Fatalf("expected CodeDigestMismatch, got %+v", badErr)
	}
	if staged, sErr := target.StageDiskImage(ctx, imgSHA, int64(len(img)), bytes.NewReader(img)); sErr != nil || !staged.Staged || staged.Size != int64(len(img)) {
		t.Fatalf("StageDiskImage = %+v err=%v", staged, sErr)
	}

	// 3. ZX81 capture (empty vs dirty) & acknowledge.
	stZX, apiErr := target.LoadCore(ctx, int64(len(zxBytes)), bytes.NewReader(zxBytes))
	if apiErr != nil || stZX.CorePackage == nil {
		t.Fatalf("LoadCore(zx81) = %+v err=%v", stZX, apiErr)
	}
	gen := stZX.CorePackage.Generation
	if capEmpty, cErr := target.CaptureZX81Tape(ctx, zxReq.PackageID, gen); cErr != nil || len(capEmpty) != 0 {
		t.Fatalf("CaptureZX81Tape(empty) = %x err=%v", capEmpty, cErr)
	}
	if _, ackErr := target.AcknowledgeZX81Tape(ctx, zxReq.PackageID, gen); ackErr == nil || ackErr.Code != protocol.CodeSaveFailed {
		t.Fatalf("expected CodeSaveFailed when nothing pending ack, got %+v", ackErr)
	}
	zxPort.mediaUnits[0].data = []byte{0x00, 0x01, 0x02, 0x76}
	zxPort.mediaUnits[0].dirty = true
	captured, apiErr := target.CaptureZX81Tape(ctx, zxReq.PackageID, gen)
	if apiErr != nil || !bytes.Equal(captured, []byte{0x00, 0x01, 0x02, 0x76}) {
		t.Fatalf("CaptureZX81Tape(dirty) = %x err=%v", captured, apiErr)
	}
	if _, ackErr := target.AcknowledgeZX81Tape(ctx, zxReq.PackageID, gen); ackErr != nil {
		t.Fatalf("AcknowledgeZX81Tape = %v", ackErr)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatalf("Stop = %v", stopErr)
	}
}

func TestLibraryPersistenceStopRetainsPendingCapturesAcrossNoSpace(t *testing.T) {
	ctx, r, target, pcxtPort, fsWrap, pcxtPkg, pcxtROM, pcxtPkgID := setupDevPcxtPersistenceHarness(t)

	romInEmpty, err := corepackage.WriteROMInput(corepackage.ROMInput{Package: pcxtPkg, ROM: pcxtROM})
	if err != nil {
		t.Fatal(err)
	}
	stLoad, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID, protocol.LibraryMachineBinding{
		GameID: "pcxt-full",
	})
	if apiErr != nil || stLoad.State != protocol.StateActive || stLoad.CorePackage == nil {
		t.Fatalf("LoadLibraryMachineCore = %+v err=%v", stLoad, apiErr)
	}

	floppy := bytes.Repeat([]byte{0x61}, 368640)
	floppySum := sha256.Sum256(floppy)
	baseID := hex.EncodeToString(floppySum[:])
	insSt, apiErr := target.InsertLibraryMedia(ctx, int64(len(floppy)), bytes.NewReader(floppy), protocol.LibraryMediaBinding{
		MediaUnitBinding: protocol.MediaUnitBinding{
			PackageID:  pcxtPkgID,
			Generation: stLoad.CorePackage.Generation,
			Unit:       0,
		},
		GameID:      "pcxt-full",
		BaseMediaID: baseID,
	})
	if apiErr != nil || insSt.CorePackage == nil || insSt.CorePackage.MediaUnits[0].Persistence == nil || insSt.CorePackage.MediaUnits[0].Persistence.BaseMediaID != baseID {
		t.Fatalf("InsertLibraryMedia = %+v err=%v", insSt, apiErr)
	}

	// Simulate dirty machine words and dirty unit-0 floppy, then fill storage before Stop.
	pcxtPort.dataWrite = true
	pcxtPort.dataWords[0] = 1
	pcxtPort.dataWords[1] = 2
	pcxtPort.mediaUnits[0].dirty = true
	pcxtPort.mediaUnits[0].data[0] = 0xcc
	fsWrap.failWrite = fat.ErrNoSpace

	stStop, stopErr := target.Stop(ctx)
	if stopErr == nil || stopErr.Code != protocol.CodeSaveFailed {
		t.Fatalf("Stop with ErrNoSpace = (%+v, %+v), want CodeSaveFailed", stStop, stopErr)
	}
	if cur := r.f.s.Status(); cur.State != ProgramReady {
		t.Fatalf("expected service to stay ProgramReady after recoverable Stop ErrNoSpace, got %s", cur.State)
	}

	// While storage cannot accept the retained captures, launching a new core must fail cleanly.
	if _, lErr := target.LoadLibraryCore(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID); lErr == nil {
		t.Fatalf("expected LoadLibraryCore to refuse while pending captures remain unflushed")
	}

	// Repair storage and retry Stop: retained captures flush cleanly without losing updates.
	fsWrap.failWrite = nil
	if stRetry, retryErr := target.Stop(ctx); retryErr != nil || stRetry.State != protocol.StateIdle {
		t.Fatalf("Stop retry after clearing ErrNoSpace = (%+v, %+v)", stRetry, retryErr)
	}
	if cur := r.f.s.Status(); cur.Error != "" {
		t.Fatalf("expected cleared service error after retry Stop, got %q", cur.Error)
	}

	recID := protocol.MediaRecordIdentity{CoreID: "fes.pcxt-dos", GameID: "pcxt-full", BaseMediaID: baseID, Unit: 0}
	rec, inspErr := target.InspectMediaRecord(ctx, recID)
	if inspErr != nil || rec.State != protocol.MediaRecordPresent || !rec.Changed {
		t.Fatalf("InspectMediaRecord after retry = (%+v, %+v)", rec, inspErr)
	}
	exported, expErr := target.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: recID, ExpectedRevision: rec.Revision})
	if expErr != nil || len(exported) != len(floppy) || exported[0] != 0xcc {
		t.Fatalf("ExportMediaRecord after retry len=%d first=%#x err=%v", len(exported), exported[0], expErr)
	}
	gInsp, gErr := target.InspectGameCoreData(ctx, int64(len(romInEmpty)), bytes.NewReader(romInEmpty), pcxtPkgID, "pcxt-full")
	if gErr != nil || gInsp.PcxtMachine == nil || gInsp.PcxtMachine.VideoCard != 1 || gInsp.PcxtMachine.MonoTint != 2 {
		t.Fatalf("InspectGameCoreData after retry = (%+v, %+v)", gInsp, gErr)
	}
}
