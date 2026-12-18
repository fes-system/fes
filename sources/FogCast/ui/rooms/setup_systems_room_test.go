package rooms

import (
	"slices"
	"strings"
	"testing"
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
