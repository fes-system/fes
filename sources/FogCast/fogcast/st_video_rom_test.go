package fogcast

import (
	"bytes"
	"context"
	"fmt"
	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSTVideoNormalPlayCarriesFirmwareVideoAndCartridge(t *testing.T) {
	for _, parts := range []struct {
		name             string
		video, cartridge bool
	}{
		{"plain", false, false}, {"cartridge-only", false, true}, {"video-only", true, false}, {"video-and-cartridge", true, true},
	} {
		for _, disk := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/initial-disk=%v", parts.name, disk), func(t *testing.T) {
				testSTVideoNormalPlay(t, disk, parts.video, parts.cartridge, time.Minute, 0, false)
			})
		}
	}
	for _, tc := range []struct {
		name                         string
		initialDisk                  bool
		uploadTimeout, parentTimeout time.Duration
		cancelCaller                 bool
	}{
		{"diskless-longer-configured-budget", false, 400 * time.Second, 0, false},
		{"initial-disk-longer-configured-budget", true, 400 * time.Second, 0, false},
		{"diskless-earlier-caller-deadline", false, time.Minute, 30 * time.Second, false},
		{"initial-disk-earlier-caller-deadline", true, time.Minute, 30 * time.Second, false},
		{"diskless-caller-cancellation", false, time.Minute, 0, true},
		{"initial-disk-caller-cancellation", true, time.Minute, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSTVideoNormalPlay(t, tc.initialDisk, true, true, tc.uploadTimeout, tc.parentTimeout, tc.cancelCaller)
		})
	}
}

func testSTVideoNormalPlay(t *testing.T, initialDisk, video, cartridge bool, uploadTimeout, parentTimeout time.Duration, cancelCaller bool) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pkg, firmware := apple2LibraryPackageFixture(t, true, func(text string) string {
		// Required interfaces describe implemented hardware, not inserted media.
		// Every composition uses the writable ST package; drive A may start empty.
		text += "\n[[interfaces]]\nid = \"fes.media.atari-st-floppy-write\"\nmajor = 1\nminor = 0\nrequired = true\n"
		return strings.ReplaceAll(text, "apple2", "atari-st") + "\n[[interfaces]]\nid = \"fes.fabric.video.raster-rgb888\"\nmajor = 1\nminor = 0\nrequired = false\n"
	})
	s, client, entry, inspection := newCoreEntryLaunchFixture(t, pkg, "ST video", uploadTimeout)
	s.targets[0].Enabled = true
	s.targets[0].Address = "http://example.invalid:8182"
	s.targets[0].Agent = "test-token"
	firmwareMedia, _, err := s.ImportCoreMedia(ctx, int64(len(firmware)), bytes.NewReader(firmware))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryROM(ctx, entry.GameID, entry.PackageID, "atari-st-firmware", "", firmwareMedia.MediaID); err != nil {
		t.Fatal(err)
	}
	var disk []byte
	var diskID string
	if initialDisk {
		disk = bytes.Repeat([]byte{0xA5}, int(protocol.AtariStFloppyBytes))
		image, _, err := s.ImportCoreMedia(ctx, int64(len(disk)), bytes.NewReader(disk))
		if err != nil {
			t.Fatal(err)
		}
		diskID = image.MediaID
		if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, protocol.AtariStFloppyUnit, "", protocol.DiskRole, diskID); err != nil {
			t.Fatal(err)
		}
	}
	base := misterossROMFixture(t, "blank.rbf")
	var selected []expansion.Asset
	for _, role := range []string{expansion.PartRoleVideo, expansion.PartRoleExpansion} {
		if (role == expansion.PartRoleVideo && !video) || (role == expansion.PartRoleExpansion && !cartridge) {
			continue
		}
		m := expansion.Manifest{CartSHA256: inspection.Descriptor.Payload.SHA256, CartSize: int64(len(base)), Device: expansion.Device, Format: 1, Map: expansion.AtariStVideoMap, RecipeSHA256: strings.Repeat("b", 64), Revision: strings.Repeat("c", 40), ShellBuildID: inspection.Descriptor.Build.ID, ShellPackageID: entry.PackageID, ShellSHA256: inspection.Descriptor.Payload.SHA256, Slot: expansion.VideoSlot, SlotMajor: 1}
		if role == expansion.PartRoleExpansion {
			m.Slot, m.Map, m.SlotIndex = expansion.AtariStSlot, expansion.AtariStMap, 1
		}
		asset, err := expansion.NewAsset(m, base)
		if err != nil {
			t.Fatal(err)
		}
		selected = append(selected, asset)
		if role == expansion.PartRoleVideo {
			importVideoFixture(t, s, asset, "scanlines")
		} else {
			var encoded bytes.Buffer
			if err := asset.Write(&encoded); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ImportCoreExpansion(ctx, int64(encoded.Len()), &encoded); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SelectCoreEntrySlotExpansion(ctx, entry.GameID, entry.PackageID, 1, "", asset.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	profile := "scanlines"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	s.targetClients[s.selectedTarget] = client
	choices, err := s.CoreEntryVideo(ctx, entry.GameID)
	if err != nil || choices.Builtin == video || (video && choices.PartID != selected[0].ID) {
		t.Fatalf("video selection %+v %v", choices, err)
	}
	root := t.TempDir()
	var received *expansion.PartsComposition
	var receivedSlots *expansion.SlotComposition
	var launchStarted time.Time
	var callerDeadline time.Time
	client.coreLoad = func(ctx context.Context, size int64, body io.Reader) (protocol.Status, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("core activation has no deadline")
		}
		if parentTimeout != 0 {
			if !deadline.Equal(callerDeadline) {
				t.Fatalf("activation deadline %v exceeded caller deadline %v", deadline, callerDeadline)
			}
		} else {
			want := max(uploadTimeout, 300*time.Second)
			if deadline.Before(launchStarted.Add(want)) || deadline.After(time.Now().Add(want)) {
				t.Fatalf("activation deadline %v does not preserve %v budget", deadline, want)
			}
		}
		if cancelCaller {
			cancel()
			if ctx.Err() != context.Canceled {
				t.Fatal("activation ignored caller cancellation")
			}
			return protocol.Status{}, ctx.Err()
		}
		data, err := io.ReadAll(body)
		if err != nil || int64(len(data)) != size || !corepackage.IsROMInput(data) || bytes.Contains(data, []byte("part-video.tar")) != video || bytes.Contains(data, []byte("part-expansion.tar")) != (video && cartridge) || bytes.Contains(data, []byte("slot-1.tar")) != (!video && cartridge) {
			t.Fatal("normal Play discarded ROM or parts", err)
		}
		staged, err := corepackage.StageROMInput(ctx, root, size, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer staged.Cleanup()
		if initialDisk {
			m := staged.InitialMedia
			if m == nil || m.GameID != entry.GameID || m.BaseMediaID != diskID || m.Unit != 0 {
				t.Fatal("initial disk binding missing", m)
			}
			actual, err := os.ReadFile(m.Path)
			if err != nil || !bytes.Equal(actual, disk) {
				t.Fatal("initial disk bytes changed", err)
			}
		} else if staged.InitialMedia != nil {
			t.Fatal("diskless launch acquired initial media")
		}
		received = staged.PartsComposition
		receivedSlots = staged.SlotComposition
		status := coreEntryActiveStatus(inspection, 3, true)
		status.CorePackage.CoreID = inspection.Descriptor.Core.ID
		status.CorePackage.ROMLink = staged.ROMLink
		status.CorePackage.PartsComposition = staged.PartsComposition
		status.CorePackage.SlotComposition = staged.SlotComposition
		status.CorePackage.PersistenceMode = "volatile"
		status.CorePackage.ActiveInterfaces = append(status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.AtariStFloppyInterface().ID, Major: 1}, protocol.RuntimeInterface{ID: protocol.AtariStFloppyWriteInterface().ID, Major: 1})
		status.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{Unit: 0, Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyBytes), MaxBytes: uint32(protocol.AtariStFloppyBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty}}
		if initialDisk {
			status.CorePackage.PersistenceMode = "persistent"
			status.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{Unit: 0, Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyBytes), MaxBytes: uint32(protocol.AtariStFloppyBytes), ChunkBytes: 512, State: protocol.MediaUnitReady, Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: entry.GameID, BaseMediaID: diskID, Revision: "absent"}}}
		}
		client.statusResult = status
		return status, nil
	}
	if parentTimeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, parentTimeout)
		defer cancel()
		callerDeadline, _ = ctx.Deadline()
	}
	launchStarted = time.Now()
	response, err := s.Launch(ctx, entry.GameID, nil)
	if cancelCaller {
		if err == nil || client.coreCalls != 1 {
			t.Fatal("canceled activation succeeded or replayed", err, client.coreCalls)
		}
		return
	}
	if err != nil || client.coreCalls != 1 {
		t.Fatalf("Play %+v %v calls%d", response, err, client.coreCalls)
	}
	if !initialDisk {
		unit, ok := protocol.MediaUnit(response.Status.CorePackage, 0)
		if !ok || unit.State != protocol.MediaUnitEmpty || unit.Persistence != nil || response.Status.CorePackage.PersistenceMode != "volatile" {
			t.Fatal("diskless writable ST must launch with empty volatile drive A", response.Status.CorePackage)
		}
	}
	if video {
		want, err := corepackage.ComposePartsArchive(ctx, pkg, selected)
		if err != nil {
			t.Fatal(err)
		}
		if received == nil || !reflect.DeepEqual(received, &want.Composition) || !reflect.DeepEqual(response.Status.CorePackage.PartsComposition, received) || response.Status.CorePackage.SlotComposition != nil {
			t.Fatal("Play confirmation lost video parts", fmt.Sprintf("%+v", response.Status.CorePackage))
		}
	} else {
		if received != nil || response.Status.CorePackage.PartsComposition != nil {
			t.Fatal("unselected video acquired parts")
		}
		if cartridge {
			want, err := corepackage.PrepareROMInput(ctx, corepackage.ROMInput{Package: pkg, ROM: firmware, SlotExpansions: selected})
			if err != nil {
				t.Fatal(err)
			}
			if receivedSlots == nil || !reflect.DeepEqual(receivedSlots, want.SlotComposition) || !reflect.DeepEqual(response.Status.CorePackage.SlotComposition, receivedSlots) {
				t.Fatal("Play confirmation lost selected ST cartridge")
			}
		} else if receivedSlots != nil || response.Status.CorePackage.SlotComposition != nil {
			t.Fatal("plain firmware acquired a cartridge")
		}
	}
	if response.Status.CorePackage.ROMLink == nil || response.Status.CorePackage.ROMLink.SourceSHA256 != firmwareMedia.MediaID {
		t.Fatal("Play confirmation lost firmware identity")
	}

	if response.Status.GameID == nil || *response.Status.GameID != entry.GameID {
		t.Fatal("ST parts lost normal library association")
	}
}

func TestInitialSTDiskLaunchRequiresReadySelectedBinding(t *testing.T) {
	selected := coreLoadSource{initialMedia: &corepackage.InitialMedia{
		GameID: "st-boot", BaseMediaID: strings.Repeat("a", 64), Unit: 0,
	}}
	good := protocol.CorePackageStatus{CoreID: "fes.atari-st", ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1}, ActiveInterfaces: []protocol.RuntimeInterface{{ID: protocol.AtariStFloppyInterface().ID, Major: 1}, {ID: protocol.AtariStFloppyWriteInterface().ID, Major: 1}}, PersistenceMode: "persistent", MediaUnits: []protocol.MediaUnitStatus{{
		Unit: 0, Interface: protocol.AtariStFloppyInterface(), MinBytes: uint32(protocol.AtariStFloppyBytes), MaxBytes: uint32(protocol.AtariStFloppyBytes), ChunkBytes: 512, State: protocol.MediaUnitReady, Persistence: &protocol.MediaDataStatus{
			Mode: "persistent", GameID: "st-boot", BaseMediaID: strings.Repeat("a", 64), Revision: "absent",
		},
	}}}
	if !selected.matchesLoadedIdentity(&good) {
		t.Fatal("ready selected binding rejected")
	}
	pcxtSelection := selected
	pcxtMedia := *selected.initialMedia
	pcxtMedia.InterfaceID = protocol.PcxtFloppyInterface().ID
	pcxtSelection.initialMedia = &pcxtMedia
	if pcxtSelection.matchesLoadedIdentity(&good) {
		t.Fatal("ST status accepted for PC/XT selection")
	}
	pcxt := good
	pcxt.CoreID = "fes.pcxt-dos"
	pcxt.ABI.Minor = 1
	pcxt.ActiveInterfaces = []protocol.RuntimeInterface{{ID: protocol.PcxtFloppyInterface().ID, Major: 1}, {ID: protocol.PcxtFloppyWriteInterface().ID, Major: 1}}
	pcxt.MediaUnits = append([]protocol.MediaUnitStatus(nil), good.MediaUnits...)
	pcxt.MediaUnits[0].Interface = protocol.PcxtFloppyInterface()
	pcxt.MediaUnits[0].MinBytes, pcxt.MediaUnits[0].MaxBytes = 368640, 368640
	if !pcxtSelection.matchesLoadedIdentity(&pcxt) || selected.matchesLoadedIdentity(&pcxt) {
		t.Fatal("wrong PC/XT launch identity")
	}
	for _, mutation := range []func(*protocol.CorePackageStatus){
		func(p *protocol.CorePackageStatus) { p.MediaUnits[0].State = protocol.MediaUnitEmpty },
		func(p *protocol.CorePackageStatus) { p.MediaUnits[0].Persistence = nil },
		func(p *protocol.CorePackageStatus) { p.MediaUnits[0].Persistence.GameID = "other-game" },
		func(p *protocol.CorePackageStatus) { p.MediaUnits[0].Persistence.BaseMediaID = strings.Repeat("b", 64) },
		func(p *protocol.CorePackageStatus) { p.PersistenceMode = "volatile" },
	} {
		candidate := good
		candidate.MediaUnits = append([]protocol.MediaUnitStatus(nil), good.MediaUnits...)
		binding := *good.MediaUnits[0].Persistence
		candidate.MediaUnits[0].Persistence = &binding
		mutation(&candidate)
		if selected.matchesLoadedIdentity(&candidate) {
			t.Fatal("different or incomplete initial disk accepted")
		}
	}
}

func TestC64MachineLaunchAcceptsOnlyItsInitialDisk(t *testing.T) {
	game, base := "first-save", strings.Repeat("a", 64)
	source := coreLoadSource{machine: &protocol.LibraryMachineBinding{GameID: game}, machineModel: true,
		initialMedia: &corepackage.InitialMedia{InterfaceID: protocol.C64DiskInterface().ID, GameID: game, BaseMediaID: base}}
	unit := protocol.MediaUnitStatus{Interface: protocol.C64DiskInterface(), MinBytes: uint32(protocol.C64DiskBytes), MaxBytes: uint32(protocol.C64DiskBytes), ChunkBytes: 512,
		State: protocol.MediaUnitReady, Persistence: &protocol.MediaDataStatus{Mode: "persistent", GameID: game, BaseMediaID: base, Revision: "absent"}}
	status := &protocol.CorePackageStatus{CoreID: "fes.c64",
		ABI:              protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []protocol.RuntimeInterface{{ID: protocol.C64DiskInterface().ID, Major: 1}, {ID: protocol.C64DiskWriteInterface().ID, Major: 1}, {ID: protocol.MachineModelInterface().ID, Major: 1}},
		PersistenceMode:  "persistent", MediaUnits: []protocol.MediaUnitStatus{unit}}
	if !source.matchesLoadedIdentity(status) {
		t.Fatal("model and disk rejected on launch")
	}
	source.machine.GameID = "second-save"
	if source.matchesLoadedIdentity(status) {
		t.Fatal("accepted someone else's disk")
	}
	source.machine.GameID = game
	unit.Persistence.BaseMediaID = strings.Repeat("c", 64)
	if source.matchesLoadedIdentity(status) {
		t.Fatal("accepted a different base image")
	}
	source.initialMedia = nil
	if source.matchesLoadedIdentity(status) {
		t.Fatal("accepted a disk on empty launch")
	}
}

func TestMachineModelLaunchIdentityAcceptsItsOwnEmptyUnit(t *testing.T) {
	tape := protocol.MediaUnitStatus{Unit: 0, Interface: protocol.Zx81TapeInterface(), MinBytes: 1, MaxBytes: 16375,
		ChunkBytes: 512, State: protocol.MediaUnitEmpty}
	status := func(mode string, units ...protocol.MediaUnitStatus) *protocol.CorePackageStatus {
		return &protocol.CorePackageStatus{CoreID: "fes.zx81",
			ABI:              protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{{ID: protocol.Zx81TapeInterface().ID, Major: protocol.Zx81TapeInterface().Major}, {ID: protocol.MachineModelInterface().ID, Major: 1}},
			PersistenceMode:  mode, MediaUnits: units}
	}
	source := coreLoadSource{machine: &protocol.LibraryMachineBinding{GameID: "maze-game"}, machineModel: true}
	if !source.matchesLoadedIdentity(status("persistent", tape)) || !source.matchesLoadedIdentity(status("persistent")) {
		t.Fatal("family core launch was rejected")
	}
	if source.matchesLoadedIdentity(status("volatile", tape)) {
		t.Fatal("family core launch accepted volatile persistence")
	}
	loaded := tape
	loaded.State = protocol.MediaUnitReady
	if source.matchesLoadedIdentity(status("persistent", loaded)) {
		t.Fatal("family core launch accepted a medium it did not send")
	}
}

func TestPcxtMachineLaunchIdentityAcceptsFloppyAndRejectsMismatches(t *testing.T) {
	baseMediaID := strings.Repeat("a", 64)
	pcxtUnit := protocol.MediaUnitStatus{
		Unit:       0,
		Interface:  protocol.PcxtFloppyInterface(),
		MinBytes:   uint32(protocol.PcxtFloppyBytes),
		MaxBytes:   uint32(protocol.PcxtFloppyBytes),
		ChunkBytes: 512,
		State:      protocol.MediaUnitReady,
		Persistence: &protocol.MediaDataStatus{
			Mode: "persistent", GameID: "pcxt-game", BaseMediaID: baseMediaID, Revision: "absent",
		},
	}
	makeStatus := func(coreID, persistenceMode string, unit protocol.MediaUnitStatus) *protocol.CorePackageStatus {
		return &protocol.CorePackageStatus{
			CoreID: coreID,
			ABI:    protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: protocol.PcxtFloppyInterface().ID, Major: 1},
				{ID: protocol.PcxtFloppyWriteInterface().ID, Major: 1},
				{ID: protocol.PcxtMachineInterface().ID, Major: 1},
			},
			PersistenceMode: persistenceMode,
			MediaUnits:      []protocol.MediaUnitStatus{unit},
		}
	}

	withDisk := coreLoadSource{
		machine:    &protocol.LibraryMachineBinding{GameID: "pcxt-game"},
		pcxtFloppy: true,
		initialMedia: &corepackage.InitialMedia{
			InterfaceID: protocol.PcxtFloppyInterface().ID,
			GameID:      "pcxt-game",
			BaseMediaID: baseMediaID,
			Unit:        0,
		},
	}
	if !withDisk.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "persistent", pcxtUnit)) {
		t.Fatal("PC/XT machine launch with matching initial floppy was rejected")
	}

	mismatchedGame := withDisk
	mismatchedGame.machine = &protocol.LibraryMachineBinding{GameID: "other-game"}
	if mismatchedGame.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "persistent", pcxtUnit)) {
		t.Fatal("mismatched machine and initialMedia game IDs accepted")
	}

	emptyUnit := pcxtUnit
	emptyUnit.State = protocol.MediaUnitEmpty
	emptyUnit.Persistence = nil
	diskless := coreLoadSource{machine: &protocol.LibraryMachineBinding{GameID: "pcxt-game"}, pcxtFloppy: true}
	if !diskless.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "persistent", emptyUnit)) {
		t.Fatal("diskless PC/XT machine launch with empty unit 0 was rejected")
	}
	if diskless.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "persistent", pcxtUnit)) {
		t.Fatal("diskless PC/XT launch accepted ready floppy binding")
	}
	if diskless.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "volatile", emptyUnit)) {
		t.Fatal("diskless PC/XT machine launch accepted volatile persistence")
	}
	ataMachine := coreLoadSource{machine: &protocol.LibraryMachineBinding{GameID: "pcxt-game"}}
	if ataMachine.matchesLoadedIdentity(makeStatus("fes.pc386", "persistent", emptyUnit)) {
		t.Fatal("ATA disk machine launch accepted PC/XT floppy interface on unit 0")
	}

	missingUnit := makeStatus("fes.pcxt-dos", "persistent", emptyUnit)
	missingUnit.MediaUnits = nil
	if diskless.matchesLoadedIdentity(missingUnit) {
		t.Fatal("diskless PC/XT launch accepted missing unit 0")
	}

	emptyATA := protocol.MediaUnitStatus{
		Unit:      protocol.AtaDiskUnit,
		Interface: protocol.AtaDiskInterface(),
		State:     protocol.MediaUnitEmpty,
	}
	if diskless.matchesLoadedIdentity(makeStatus("fes.pcxt-dos", "persistent", emptyATA)) {
		t.Fatal("diskless PC/XT launch accepted empty ATA disk on unit 0")
	}

	disklessWithEntry := diskless
	disklessWithEntry.entry = &catalog.CoreEntry{CoreID: "fes.pcxt-dos"}
	if disklessWithEntry.matchesLoadedIdentity(makeStatus("fes.pc386", "persistent", emptyATA)) {
		t.Fatal("PC/XT core entry accepted fes.pc386 status with empty ATA disk")
	}
}
