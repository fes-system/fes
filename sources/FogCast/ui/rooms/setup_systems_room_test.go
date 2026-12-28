package rooms

import (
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
