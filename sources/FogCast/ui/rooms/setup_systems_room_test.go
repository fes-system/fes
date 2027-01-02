package rooms

import (
	"github.com/fes-system/fes/sources/software/hostclient"

	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSetupSystemsRoomListsFamiliesAndInstallsTicked(t *testing.T) {
	svc := &fakeStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
		CanInstallStarterGames: true,
		Sources:                []CatalogSourceItem{{ID: "official", Official: true}},
		Cores: []CatalogCoreItem{
			{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready", Size: 2 << 20},
			{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready",
				Firmware: []CatalogFirmwareItem{{ID: "emutos-192us", Name: "EmuTOS 1.4", Licence: "GPL-2.0-or-later"}}},
			{SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "the KERNAL, BASIC and character ROMs"},
			{SourceID: "official", CoreID: "fes.saturn", System: "saturn", FamilyID: "saturn", Label: "Saturn", Status: "needs-software-update"},
		},
		StarterGames: []CatalogStarterGameItem{
			{SourceID: "official", ID: "thwaite", Name: "Thwaite", System: "nes"},
			{SourceID: "official", ID: "concentration-room", Name: "Concentration Room", System: "nes"},
		},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Commodore 64") })
	text := frameText(f)
	for _, want := range []string{"PICK YOUR SYSTEMS", "Free EmuTOS 1.4 included", "GPL-2.0-or-later", "No system file needed", "Needs your ROM files", "+ 2 free games", "Install 2 + 2"} {
		if !strings.Contains(text, want) {
			t.Errorf("screen lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Saturn") {
		t.Error("a core the kit can't run is listed")
	}
	// A installs the ticked rows: Atari ST and NES with its starter games,
	// not the C64 that needs its owner's ROMs.
	if !inst.Input("select") {
		t.Fatal("A on the list was not handled")
	}
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 2 && len(svc.starter) == 2
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	installed, starter := slices.Sorted(slices.Values(svc.installed)), slices.Sorted(slices.Values(svc.starter))
	if strings.Join(installed, ",") != "core:official:fes.atari-st,core:official:mister.nes" || strings.Join(starter, ",") != "official:concentration-room,official:thwaite" {
		t.Fatalf("installed %v starter %v", svc.installed, svc.starter)
	}
}

// An installed system says which free files came with it, and one that lacks
// a file the catalog now serves can be installed again to get it.
func TestSetupSystemsRoomShowsFreeFilesOfInstalledSystems(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready", Installed: true,
			Firmware: []CatalogFirmwareItem{{ID: "emutos-192us", Name: "EmuTOS", Licence: "GPL-2.0-only", State: CatalogFirmwareHeld}}},
		{SourceID: "official", CoreID: "fes.pcxt-dos", System: "pcxt", FamilyID: "pcxt", Label: "PC/XT", Status: "ready", Installed: true,
			Firmware: []CatalogFirmwareItem{{ID: "freedos-xt-360", Name: "FreeDOS", Licence: "GPL-2.0-only", State: CatalogFirmwareMissing}}},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Atari ST") })
	for _, want := range []string{"Already on this FES  ·  free EmuTOS included", "Free FreeDOS included", "Install 1"} {
		if !strings.Contains(frameText(f), want) {
			t.Errorf("screen lacks %q:\n%s", want, frameText(f))
		}
	}
	inst.Input("select")
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 1 && svc.installed[0] == "core:official:fes.pcxt-dos"
	})
}

func TestSetupSystemsRoomTicksAndUnticks(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "ROMs"},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Commodore 64") })
	inst.Input("sort")
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 1") })
	inst.Input("sort")
	stepUntil(t, inst, func(f Frame) bool { return !strings.Contains(frameText(f), "Install 1") })
}

// numberedStarterCatalogSvc gives each starter game its own job id.
type numberedStarterCatalogSvc struct {
	*fakeCatalogSvc
	starter []string
}

func (f *numberedStarterCatalogSvc) InstallStarterGame(_ context.Context, sourceID, gameID string) (CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starter = append(f.starter, sourceID+":"+gameID)
	return CatalogJobItem{ID: "game-" + gameID, Kind: "starter-game", TargetID: gameID, Phase: "queued"}, nil
}

func TestSetupSystemsRoomWaitsForEveryJobBeforeDone(t *testing.T) {
	svc := &numberedStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
		CanInstallStarterGames: true,
		Sources:                []CatalogSourceItem{{ID: "official", Official: true}},
		Cores:                  []CatalogCoreItem{{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"}},
		StarterGames: []CatalogStarterGameItem{
			{SourceID: "official", ID: "thwaite", Name: "Thwaite", System: "nes"},
			{SourceID: "official", ID: "concentration-room", Name: "Concentration Room", System: "nes"},
		},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 1 + 2") })
	setJobs := func(jobs ...CatalogJobItem) {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		svc.snap.Jobs = jobs
	}
	// One game fails while the other is still downloading.
	setJobs(CatalogJobItem{ID: "job-1", Kind: "core", Phase: "ready"},
		CatalogJobItem{ID: "game-thwaite", Kind: "starter-game", Phase: "failed"},
		CatalogJobItem{ID: "game-concentration-room", Kind: "starter-game", Phase: "downloading", Downloaded: 1, Total: 4})
	inst.Input("select")
	now := time.Unix(1000, 0)
	var text string
	for i := 0; i < 400; i++ { // a little over six seconds of polling
		now = now.Add(16 * time.Millisecond)
		text = frameText(inst.Step(now))
		if inst.Err() != nil {
			t.Fatal(inst.Err())
		}
	}
	if strings.Contains(text, "Done.") || strings.Contains(text, "Failed") || !strings.Contains(text, "25%") {
		t.Fatalf("finished before every job ended:\n%s", text)
	}
	setJobs(CatalogJobItem{ID: "job-1", Kind: "core", Phase: "ready"},
		CatalogJobItem{ID: "game-thwaite", Kind: "starter-game", Phase: "failed"},
		CatalogJobItem{ID: "game-concentration-room", Kind: "starter-game", Phase: "ready"})
	stepUntil(t, inst, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "Some downloads failed") && strings.Contains(text, "Failed") && strings.Contains(text, "Try again")
	})
	// Try again queues the failed row once more.
	svc.mu.Lock()
	before := len(svc.starter)
	svc.mu.Unlock()
	if !inst.Input("select") {
		t.Fatal("A on Try again was not handled")
	}
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.starter) == before+2
	})
}

func TestSetupSystemsRoomTicksTheSystemsOfTheGamesFound(t *testing.T) {
	svc := &fakeStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
		CanInstallStarterGames: true,
		Sources:                []CatalogSourceItem{{ID: "official", Official: true}},
		Cores: []CatalogCoreItem{
			{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready"},
			{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
			{SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "ROMs"},
		},
		StarterGames: []CatalogStarterGameItem{{SourceID: "official", ID: "thwaite", Name: "Thwaite", System: "nes"}},
	}}}
	folders := &fakeFolderServices{scan: hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{
		{RootID: "a", System: "nes", State: "done", Games: 10},
		{RootID: "b", System: "nes", State: "done", Games: 2},
		{RootID: "c", System: "c64", State: "done", Games: 5},
		{RootID: "d", System: "snes", State: "done", Games: 0},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: folders, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "12 games found") })
	text := frameText(f)
	// NES is ticked with its starter game, and the C64 too: it has games,
	// though it needs its owner's ROMs (often in the BIOS folder beside
	// them). The Atari ST has no games, so it is not ticked.
	for _, want := range []string{"NES", "5 games found", "Needs your ROM files", "Install 2 + 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("screen lacks %q:\n%s", want, text)
		}
	}
	if nes, c64, st := strings.Index(text, "12 games found"), strings.Index(text, "5 games found"), strings.Index(text, "Atari ST"); nes > st || c64 > st {
		t.Errorf("systems with games are not listed first:\n%s", text)
	}
	inst.Input("select")
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 2 && len(svc.starter) == 1
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	slices.Sort(svc.installed)
	if !slices.Equal(svc.installed, []string{"core:official:fes.c64", "core:official:mister.nes"}) {
		t.Fatalf("installed %v", svc.installed)
	}
}

// Games a core plays beside its own system's are found for it too: a disc is
// filed under PC Engine CD, a .gbc file under Game Boy Color.
func TestSetupSystemsRoomCountsEverySystemACorePlays(t *testing.T) {
	svc := &fakeStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
		Sources: []CatalogSourceItem{{ID: "official", Official: true}},
		Cores: []CatalogCoreItem{
			{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
			{SourceID: "official", CoreID: "mister.fes-pce", System: "pce", Extensions: []string{".pce", ".sgx"}, FamilyID: "pce", Label: "PC Engine", Status: "ready"},
			{SourceID: "official", CoreID: "mister.gameboy", System: "gb", Extensions: []string{".gb", ".gbc"}, FamilyID: "gb", Label: "Game Boy", Status: "ready"},
		},
	}}}
	folders := &fakeFolderServices{scan: hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{
		{RootID: "a", System: "pcecd", State: "done", Games: 7},
		{RootID: "b", System: "gb", State: "done", Games: 2},
		{RootID: "c", System: "gbc", State: "done", Games: 3},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: folders, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "7 games found") && strings.Contains(text, "5 games found")
	})
	inst.Input("select")
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 2
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	slices.Sort(svc.installed)
	if !slices.Equal(svc.installed, []string{"core:official:mister.fes-pce", "core:official:mister.gameboy"}) {
		t.Fatalf("installed %v", svc.installed)
	}
}

// The games step can be left while FES still lists the folder: nothing is
// ticked until a system is found there, before its games are counted.
func TestSetupSystemsRoomFollowsAFolderStillBeingListed(t *testing.T) {
	const share = "/run/fogcast/shares/Games"
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready"},
		{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
	}}}
	host := &fakeGamesPlaces{
		listingFor: 1 << 20,
		places:     hostclient.GamesPlaces{Places: []hostclient.GamesPlace{{Path: share, State: "listing"}}},
	}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: host, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Still looking through your games") })
	if text := frameText(f); strings.Contains(text, "Install 1") || strings.Contains(text, "Install 2") {
		t.Fatalf("systems are ticked before any is found:\n%s", text)
	}
	host.mu.Lock()
	host.places.Places[0].Systems = []hostclient.GamesPlaceSystem{{System: "nes", Path: "NES", RootID: "a", Files: 1698}}
	host.mu.Unlock()
	f = stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 1") })
	for _, want := range []string{"You have NES games", "Its games are being read"} {
		if !strings.Contains(frameText(f), want) {
			t.Errorf("screen lacks %q:\n%s", want, frameText(f))
		}
	}
	host.mu.Lock()
	host.listingFor, host.finds = 0, map[string]hostclient.GamesPlace{share: {Systems: []hostclient.GamesPlaceSystem{{System: "nes", Path: "NES", RootID: "a"}}}}
	host.foundScan = &hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{RootID: "a", System: "nes", State: "done", Games: 1698}}}
	host.mu.Unlock()
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "1698 games found") })
}

func TestSetupSystemsRoomTicksEveryFreeSystemWithNoGamesFound(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready"},
		{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
	}}}
	folders := &fakeFolderServices{scan: hostclient.LibraryScanStatus{Generation: 1}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: folders, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 2") })
	if text := frameText(f); !strings.Contains(text, "Your FES starts empty") || strings.Contains(text, "games found") {
		t.Fatalf("no games found screen:\n%s", text)
	}
}

func TestSetupSystemsRoomKeepsTheFocusedSystemAsTheScanGoesOn(t *testing.T) {
	svc := &fakeStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready"},
		{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
		{SourceID: "official", CoreID: "mister.vectrex", System: "vectrex", FamilyID: "vectrex", Label: "Vectrex", Status: "ready"},
	}}}}
	folders := &fakeFolderServices{scan: hostclient.LibraryScanStatus{Running: true, Roots: []hostclient.LibraryScanRoot{
		{RootID: "a", System: "nes", State: "done", Games: 4},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: folders, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "4 games found") })
	// NES, Atari ST, Vectrex: move to Vectrex. When the catalog came in
	// before the scan, the focus started on Atari ST (then first) and
	// stayed on it as NES moved above it, so go to the top first.
	inst.Input("up")
	inst.Input("down")
	inst.Input("down")
	folders.mu.Lock()
	folders.scan = hostclient.LibraryScanStatus{Roots: []hostclient.LibraryScanRoot{
		{RootID: "a", System: "nes", State: "done", Games: 4},
		{RootID: "b", System: "vectrex", State: "done", Games: 2},
	}}
	folders.mu.Unlock()
	// The Vectrex moves up beside the NES and is ticked; the focus follows
	// it, so X unticks the Vectrex and A installs the NES alone.
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 2") })
	inst.Input("sort")
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 1") })
	inst.Input("select")
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 1
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.installed[0] != "core:official:mister.nes" {
		t.Fatalf("installed %v", svc.installed)
	}
}

// A ROM the kit already holds (the Spectrum's comes with the kit software)
// needs nothing from the person, so the system starts ticked.
func TestSetupSystemsRoomTicksASystemWhoseROMTheKitHolds(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.spectrum", System: "spectrum", FamilyID: "spectrum", Label: "ZX Spectrum", Status: "ready", FirmwareFile: "a 48K ROM", FirmwareOnKit: true},
		{SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "ROMs"},
	}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	frame := stepUntil(t, inst, func(f Frame) bool {
		return strings.Contains(frameText(f), "ZX Spectrum") && strings.Contains(frameText(f), "Commodore 64")
	})
	text := frameText(frame)
	if !strings.Contains(text, "Install 1") || strings.Count(text, "Needs your ROM files") != 1 {
		t.Fatalf("frame:\n%s", text)
	}
}

// A notebook is not a boot ROM, but a ROM already on the kit still satisfies setup.
func TestSetupSystemsRoomC64NotebookWithROMOnKit(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{{
		SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64",
		Label: "Commodore 64", Status: "ready", FirmwareFile: "ROMs", FirmwareOnKit: true,
		Firmware: []CatalogFirmwareItem{{ID: "field-notes-64", Kind: "disk", Name: "Field Notes 64"}},
	}}}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	frame := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Commodore 64") })
	text := frameText(frame)
	if !strings.Contains(text, "Install 1") || strings.Contains(text, "Needs your ROM files") {
		t.Fatalf("frame:\n%s", text)
	}
}

// A scan can start after the page opened with none running: the page keeps
// looking, so the systems of the games it then finds are ticked.
func TestSetupSystemsRoomFollowsAScanThatStartsLater(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{
		{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready"},
		{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready"},
	}}}
	folders := &fakeFolderServices{scan: hostclient.LibraryScanStatus{Generation: 1}}
	inst := newRoom(t, examplePack(t, "example.setup-systems"), Options{Width: 1280, Height: 720, Catalog: svc, Services: folders, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Install 2") })
	folders.mu.Lock()
	folders.scan = hostclient.LibraryScanStatus{Generation: 2, Roots: []hostclient.LibraryScanRoot{{RootID: "a", System: "nes", State: "done", Games: 3}}}
	folders.mu.Unlock()
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "3 games found") })
	if text := frameText(f); !strings.Contains(text, "Install 1") {
		t.Fatalf("the ticks did not follow the games found:\n%s", text)
	}
}
