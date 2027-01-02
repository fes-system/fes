package rooms

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestCatalogRoomRendersFiltersAndTriggersActions(t *testing.T) {
	pack := examplePack(t, "example.catalog")
	svc := &fakeCatalogSvc{
		snap: CatalogSnapshot{
			Sources: []CatalogSourceItem{{ID: "official", Label: "FES Official", Channel: "stable", Official: true}},
			Cores: []CatalogCoreItem{
				{SourceID: "official", CoreID: "fes.zx81", Label: "Sinclair ZX81", CoreClass: "computer", Origin: "fes-native", Standing: "tier1", Version: "1.0.0", Size: 1024, Status: "ready", Installed: true},
				{SourceID: "official", CoreID: "mister.gameboy", Label: "Game Boy", CoreClass: "handheld", Origin: "mister-rbf", Standing: "supported", Version: "2026.6.3", Size: 3782524, Status: "ready"},
				{SourceID: "official", CoreID: "mister.saturn", Label: "Sega Saturn", CoreClass: "console", Origin: "mister-rbf", Standing: "experimental", Version: "2026.11.0", Size: 2048, SystemMenuLabel: "Saturn System Menu", Status: "needs-software-update", StatusReason: "Requires kit software update"},
				{SourceID: "official", CoreID: "community.galaga", Label: "Galaga", CoreClass: "arcade", Origin: "community", Standing: "experimental", Version: "0.9.0", Size: 1024, Status: "ready"},
			},
			Rooms: []CatalogPackItem{
				{SourceID: "official", ID: "example.console", Title: "Console Shelf", Author: "FogCast", Version: "1.0.0", Size: 8192},
			},
			Themes: []CatalogPackItem{
				{SourceID: "official", ID: "paper-light", Title: "Paper Light", Author: "FogCast", Version: "1.0.0", Size: 512, Installed: true},
			},
			Jobs: []CatalogJobItem{
				{ID: "job-active", Kind: "core", TargetID: "mister.sms", Label: "Master System", Phase: "downloading", Downloaded: 50, Total: 100},
			},
		},
	}

	inst := newRoom(t, pack, Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	// Wait until initial catalog.snapshot has arrived and populated list rows.
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Game Boy") })

	// Move down to Game Boy (second item) and trigger install.
	if !inst.Input("down") || !inst.Input("select") {
		t.Fatal("expected core list navigation/select to be handled")
	}
	// Move up to filters (item 2 -> item 1 -> filters), switch filter, then return to list.
	inst.Input("up")
	inst.Input("up")
	inst.Input("right")
	inst.Input("right")
	inst.Step(time.Now())
	if inst.Err() != nil {
		t.Fatal(inst.Err())
	}

	// Up reaches the tabs: Rooms, Themes, then Activity.
	nextTab := func() {
		inst.Input("up")
		inst.Input("right")
		inst.Input("down")
	}
	nextTab()
	inst.Input("select") // install room
	nextTab()
	inst.Input("select") // apply installed theme
	nextTab()
	inst.Input("select") // cancel active job

	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) >= 2 && svc.appliedTheme == "paper-light" && len(svc.canceled) >= 1
	})
	if inst.Err() != nil {
		t.Fatal(inst.Err())
	}
}

func TestCatalogRoomDownloadsInstalledThemeUpdate(t *testing.T) {
	pack := examplePack(t, "example.catalog")
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{
		Themes: []CatalogPackItem{{SourceID: "official", ID: "paper-light", Title: "Paper Light", Installed: true, UpdateAvailable: true}},
	}}
	inst := newRoom(t, pack, Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"up", "up", "right", "right", "down"} {
		inst.Input(cmd)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Paper Light") })
	inst.Input("select")
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 1
	})
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.installed[0] != "theme:official:paper-light" || svc.appliedTheme != "" {
		t.Fatalf("theme update action: installed=%v applied=%q", svc.installed, svc.appliedTheme)
	}
}

// The status line follows an install started in Get More to its end.
func TestCatalogRoomStatusFollowsAnInstall(t *testing.T) {
	for _, tc := range []struct {
		end  CatalogJobItem
		want string
	}{
		{CatalogJobItem{Phase: "ready"}, "NES installed"},
		{CatalogJobItem{Phase: "failed", Error: "no space left"}, "NES didn't install: no space left"},
	} {
		svc := &fakeCatalogSvc{snap: CatalogSnapshot{
			Cores: []CatalogCoreItem{{SourceID: "official", CoreID: "mister.nes", Label: "NES", CoreClass: "console", Status: "ready"}},
		}}
		inst := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
		if err := inst.Load(); err != nil {
			t.Fatal(err)
		}
		stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "NES") })
		job := CatalogJobItem{ID: "job-1", Kind: "core", TargetID: "mister.nes", Label: "NES", Phase: "downloading", Downloaded: 40, Total: 100}
		svc.mu.Lock()
		svc.snap.Jobs = []CatalogJobItem{job}
		svc.mu.Unlock()
		// The room does not know the job yet, so Select starts the install.
		inst.Input("select")
		stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "NES: downloading 40%") })
		job.Phase, job.Error = tc.end.Phase, tc.end.Error
		svc.mu.Lock()
		svc.snap.Jobs = []CatalogJobItem{job}
		svc.mu.Unlock()
		stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), tc.want) })
	}
}

// An install that failed stays on the line when a later one succeeds.
func TestCatalogRoomKeepsAFailureOverALaterSuccess(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{
		Cores: []CatalogCoreItem{{SourceID: "official", CoreID: "mister.nes", Label: "NES", CoreClass: "console", Status: "ready"}},
		Rooms: []CatalogPackItem{{SourceID: "official", ID: "example.console", Title: "Console Shelf"}},
	}}
	inst := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	set := func(jobs ...CatalogJobItem) {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		svc.snap.Jobs = jobs
	}
	shows := func(want string) {
		t.Helper()
		stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), want) })
	}
	press := func(cmds ...string) {
		for _, cmd := range cmds {
			inst.Input(cmd)
		}
	}
	shows("NES")
	nes := CatalogJobItem{ID: "job-1", Kind: "core", TargetID: "mister.nes", Label: "NES", Phase: "downloading"}
	shelf := CatalogJobItem{ID: "job-2", Kind: "room", TargetID: "example.console", Label: "Shelf", Phase: "downloading"}
	set(nes)
	inst.Input("select")
	shows("NES: downloading")
	set(nes, shelf)
	press("up", "up", "right", "down", "select") // past the filters to the tabs, then Rooms
	shows("Shelf: downloading")
	nes.Phase, nes.Error = "failed", "no space left"
	set(nes, shelf)
	shows("NES didn't install: no space left")
	shelf.Phase = "ready"
	set(nes, shelf)
	press("up", "right", "right", "down") // Activity lists the job as ready
	shows("ready")
	shows("NES didn't install: no space left")
}

func TestCatalogRoomOnboardsDetectedGameFolderAfterInstallReady(t *testing.T) {
	pack := examplePack(t, "example.catalog")
	svc := &fakeOnboardingCatalogSvc{
		fakeCatalogSvc: &fakeCatalogSvc{
			snap: CatalogSnapshot{
				CanOnboardFolders: true,
				Cores: []CatalogCoreItem{
					{SourceID: "official", CoreID: "mister.gameboy", System: "gb", Label: "Game Boy", CoreClass: "handheld", Version: "1.0", Status: "ready"},
				},
				Jobs: []CatalogJobItem{
					{ID: "job-pre", Kind: "core", TargetID: "fes.zx81", Label: "ZX81", Phase: "ready"},
					{ID: "job-gb", Kind: "core", TargetID: "mister.gameboy", Label: "Game Boy", Phase: "downloading", Downloaded: 50, Total: 100},
				},
			},
		},
		foldersByCore: map[string][]CatalogFolderMatch{
			"mister.gameboy": {
				{Path: "/media/usb0/games/Gameboy", Label: "usb0/games/Gameboy", System: "gb", GameCount: 18, AlreadyAdded: false},
				{Path: "/media/usb0/gb", Label: "usb0/gb", System: "gb", GameCount: 4, AlreadyAdded: false},
			},
		},
	}

	inst := newRoom(t, pack, Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	// Initial snapshot seeds pre-existing job-pre=ready without opening onboarding.
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Game Boy") })
	if strings.Contains(frameText(inst.Step(time.Now())), "Games found for") {
		t.Fatal("did not expect onboarding banner for pre-existing ready job")
	}

	// Transition job-gb -> ready and trigger snapshot poll via update(dt).
	svc.mu.Lock()
	svc.snap.Jobs[1].Phase = "ready"
	svc.mu.Unlock()
	inst.Step(time.Now().Add(400 * time.Millisecond))
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Games found for Game Boy") })

	txt := frameText(inst.Step(time.Now()))
	if !strings.Contains(txt, "Found 18 games in usb0/games/Gameboy") {
		t.Fatalf("expected detected folder prompt in frame, got:\n%s", txt)
	}

	// The launcher hands Back to the room only while the window holds it.
	if !inst.Modal() {
		t.Fatal("Back would leave Get More with the window open")
	}

	// Cycle right to second detected folder, then press select to add and scan it.
	if !inst.Input("right") {
		t.Fatal("expected onboarding banner to consume right input")
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Found 4 games in usb0/gb") })

	if !inst.Input("select") {
		t.Fatal("expected onboarding banner to consume select input")
	}
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.addedFolders) == 1
	})
	svc.mu.Lock()
	gotAdded := svc.addedFolders[0]
	svc.mu.Unlock()
	if gotAdded != "gb:/media/usb0/gb" {
		t.Fatalf("addedFolders[0] = %q, want gb:/media/usb0/gb", gotAdded)
	}
	stepUntil(t, inst, func(f Frame) bool { return !strings.Contains(frameText(f), "Games found for") })
	if inst.Modal() {
		t.Fatal("the window is closed and still holds Back")
	}
}

// B Dismiss closes the window, and the next Back leaves the page.
func TestCatalogRoomBackClosesTheGamesFoundWindow(t *testing.T) {
	svc := &fakeOnboardingCatalogSvc{
		fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
			CanOnboardFolders: true,
			Cores:             []CatalogCoreItem{{SourceID: "official", CoreID: "mister.gameboy", System: "gb", Label: "Game Boy", CoreClass: "handheld", Version: "1.0", Status: "ready"}},
			Jobs:              []CatalogJobItem{{ID: "job-gb", Kind: "core", TargetID: "mister.gameboy", Label: "Game Boy", Phase: "installing"}},
		}},
		foldersByCore: map[string][]CatalogFolderMatch{
			"mister.gameboy": {{Path: "/media/usb0/GB", Label: "usb0/GB", System: "gb", GameCount: 18}},
		},
	}
	inst := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Game Boy") })
	if inst.Modal() {
		t.Fatal("the list holds Back")
	}
	svc.mu.Lock()
	svc.snap.Jobs[0].Phase = "ready"
	svc.mu.Unlock()
	inst.Step(time.Now().Add(400 * time.Millisecond))
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "B Dismiss") })
	if !inst.Modal() || !inst.Input("back") || inst.Modal() {
		t.Fatal("Back did not close the window in place")
	}
	if f := inst.Step(time.Now()); strings.Contains(frameText(f), "Games found for") || !strings.Contains(frameText(f), "Game Boy") {
		t.Fatalf("after Back:\n%s", frameText(f))
	}
}

// Games found before the core was installed are in the library: the room
// says so, and asks nothing.
func TestCatalogRoomSaysThatGamesAreThereAlready(t *testing.T) {
	svc := &fakeOnboardingCatalogSvc{
		fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{
			CanOnboardFolders: true,
			Cores:             []CatalogCoreItem{{SourceID: "official", CoreID: "mister.gameboy", System: "gb", Label: "Game Boy", CoreClass: "handheld", Version: "1.0", Status: "ready"}},
			Jobs:              []CatalogJobItem{{ID: "job-gb", Kind: "core", TargetID: "mister.gameboy", Label: "Game Boy", Phase: "installing"}},
		}},
		foldersByCore: map[string][]CatalogFolderMatch{
			"mister.gameboy": {{Path: "/media/usb0/GB", Label: "USB drive › GB", System: "gb", GameCount: 18, AlreadyAdded: true}},
		},
	}
	inst := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Game Boy") })
	svc.mu.Lock()
	svc.snap.Jobs[0].Phase = "ready"
	svc.mu.Unlock()
	inst.Step(time.Now().Add(400 * time.Millisecond))
	f := stepUntil(t, inst, func(f Frame) bool {
		return strings.Contains(frameText(f), "Game Boy installed. Your games for it are in the library: USB drive › GB (18 files)")
	})
	if strings.Contains(frameText(f), "Games found for") {
		t.Fatal("asked about a folder that is in the library")
	}
}

func TestCatalogRoomQueuesMultipleReadyCoresForOnboarding(t *testing.T) {
	pack := examplePack(t, "example.catalog")
	svc := &fakeOnboardingCatalogSvc{
		fakeCatalogSvc: &fakeCatalogSvc{
			snap: CatalogSnapshot{
				CanOnboardFolders: true,
				Cores: []CatalogCoreItem{
					{SourceID: "official", CoreID: "mister.gameboy", System: "gb", Label: "Game Boy", CoreClass: "handheld", Version: "1.0", Status: "ready"},
					{SourceID: "official", CoreID: "mister.snes", System: "snes", Label: "Super Nintendo", CoreClass: "console", Version: "1.0", Status: "ready"},
				},
				Jobs: []CatalogJobItem{
					{ID: "job-gb", Kind: "core", TargetID: "mister.gameboy", Label: "Game Boy", Phase: "downloading", Downloaded: 50, Total: 100},
					{ID: "job-snes", Kind: "core", TargetID: "mister.snes", Label: "Super Nintendo", Phase: "installing", Downloaded: 90, Total: 100},
				},
			},
		},
		foldersByCore: map[string][]CatalogFolderMatch{
			"mister.gameboy": {{Path: "/media/usb0/games/Gameboy", Label: "usb0/games/Gameboy", System: "gb", GameCount: 18}},
			"mister.snes":    {{Path: "/media/usb0/games/SNES", Label: "usb0/games/SNES", System: "snes", GameCount: 9}},
		},
	}

	inst := newRoom(t, pack, Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Game Boy") })

	// Complete both concurrent core installs before the next poll.
	svc.mu.Lock()
	svc.snap.Jobs[0].Phase = "ready"
	svc.snap.Jobs[1].Phase = "ready"
	svc.mu.Unlock()
	inst.Step(time.Now().Add(400 * time.Millisecond))
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Games found for Game Boy") })

	// Dismiss the first core; the second queued core should prompt next.
	if !inst.Input("back") {
		t.Fatal("expected onboarding modal to consume back input")
	}
	stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Games found for Super Nintendo") })
	if !inst.Input("select") {
		t.Fatal("expected onboarding modal to consume select input")
	}
	stepUntil(t, inst, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.addedFolders) == 1
	})
	svc.mu.Lock()
	gotAdded := svc.addedFolders[0]
	svc.mu.Unlock()
	if gotAdded != "snes:/media/usb0/games/SNES" {
		t.Fatalf("addedFolders[0] = %q, want snes:/media/usb0/games/SNES", gotAdded)
	}
}

func TestFamiliesColorsFollowActiveTheme(t *testing.T) {
	check := func(th theme.Theme, wantBG, wantDark string) {
		t.Helper()
		pack := memPack(t, "test.families-theme", `
			local F = require "families"
			function load() end
			function draw()
				gfx.rect(0, 0, 10, 10, F.colors.background)
				gfx.rect(10, 0, 10, 10, F.colors.dark)
				gfx.paint({{"c", "#000000"}})
			end
		`, nil)
		r := newRoom(t, pack, Options{Width: 640, Height: 480, Theme: th})
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		f := r.Step(time.Now())
		if r.Err() != nil {
			t.Fatal(r.Err())
		}
		var got []string
		for _, op := range f.Ops {
			if op.Kind == OpRect {
				got = append(got, FormatHexColor(op.Color))
			}
		}
		if len(got) < 2 || got[0] != wantBG || got[1] != wantDark {
			t.Fatalf("theme %q colors = %v, want [%q, %q]", th.Name, got, wantBG, wantDark)
		}
	}

	def := theme.Default()
	check(def, "#f4f0e8", "#22342e")

	night := theme.Night()
	check(night, FormatHexColor(night.SofaBackground), FormatHexColor(night.Text))

	arcade := theme.Arcade()
	check(arcade, FormatHexColor(arcade.SofaBackground), FormatHexColor(arcade.Text))
}

func TestCatalogSnapshotCarriesPortSourceAndCredits(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.catalog"), Options{Catalog: &fakeCatalogSvc{}, Index: NewIndex(Examples())})
	commit := strings.Repeat("a", 40)
	upstream := strings.Repeat("b", 40)
	r.L.SetGlobal("snap", r.catalogSnapshotTable(CatalogSnapshot{Cores: []CatalogCoreItem{{
		CoreID: "mister.nes", Origin: "mister-port", Homepage: "https://github.com/fes-system/NES_MiSTer",
		SourceRepo: "https://github.com/fes-system/NES_MiSTer", SourceCommit: commit,
		UpstreamRepo: "https://github.com/MiSTer-devel/NES_MiSTer", UpstreamCommit: upstream,
		Credits: []string{"Ludvig Strigeus", "Sorgelig"},
	}}}))
	if err := r.L.DoString(`
local c = snap.cores[1]
assert(c.origin == "mister-port")
assert(c.homepage == "https://github.com/fes-system/NES_MiSTer")
assert(c.source_repo == "https://github.com/fes-system/NES_MiSTer")
assert(c.source_commit == "` + commit + `")
assert(c.upstream_repo == "https://github.com/MiSTer-devel/NES_MiSTer")
assert(c.upstream_commit == "` + upstream + `")
assert(#c.credits == 2 and c.credits[2] == "Sorgelig")
`); err != nil {
		t.Fatal(err)
	}
}

// An installed core with a newer build listed reads "Update" on its row, and
// the bar names the same thing A does.
func TestCatalogLegendSaysUpdateForAnUpdateRow(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{
		Sources: []CatalogSourceItem{{ID: "official", Label: "FES Official", Channel: "stable", Official: true}},
		Cores: []CatalogCoreItem{{SourceID: "official", CoreID: "fes.zx81", Label: "Sinclair ZX81", CoreClass: "computer", Origin: "fes-native",
			Standing: "tier1", Version: "2.0.0", Size: 1024, Status: "ready", Installed: true, UpdateAvailable: true}},
	}}
	inst := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Close)
	f := stepUntil(t, inst, func(f Frame) bool { return strings.Contains(frameText(f), "Sinclair ZX81") })
	if text := frameText(f); !strings.Contains(text, "A Update") || strings.Contains(text, "A Reinstall") {
		t.Fatalf("Get More legend for an update row:\n%s", text)
	}
}
