package tenfoot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestKitNameDefaultsRenamesAndSurvivesFactoryReset(t *testing.T) {
	defaultName := kitDefaultName
	kitDefaultName = func() string { return "Kit 0A1B" }
	t.Cleanup(func() { kitDefaultName = defaultName })
	dir := t.TempDir()
	path := filepath.Join(dir, "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{SafeAreaPct: 0.08, SetupDone: true}); err != nil {
		t.Fatal(err)
	}
	host := newRoomHost(t)
	app := newTestApp(NewClient(host.server.URL, host.server.Client()), 1280, 720, 50)
	app.SetPrefsPath(path)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(installedCoresHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.SetKitDisplay("")
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
	if got := app.shownKitName(); got != "Kit 0A1B" {
		t.Fatalf("default kit name = %q", got)
	}

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "kit-name", now)
	if got := settingsRowByID(t, app, "kit-name").Value; got != "Kit 0A1B (default)" {
		t.Fatalf("kit name row = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	app.mu.Lock()
	open := app.settingsOSKKind == settingsOSKKitName
	app.settingsOSKField.Buffer = "  CBL   bench  "
	app.mu.Unlock()
	if !open {
		t.Fatal("A on Kit name did not open the keyboard")
	}
	app.HandleCommand(CmdTab, now)
	if got := app.shownKitName(); got != "CBL bench" {
		t.Fatalf("renamed kit = %q", got)
	}
	prefs, err := loadTenfootPrefs(path)
	if err != nil || prefs.KitName != "CBL bench" {
		t.Fatalf("saved kit name = %+v, %v", prefs, err)
	}

	focusSettingsRow(t, app, "factory-reset", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	waitRoom(t, app, "example.welcome")
	prefs, err = loadTenfootPrefs(path)
	if err != nil || prefs.KitName != "CBL bench" || prefs.SetupDone || prefs.SafeAreaPct == 0.08 {
		t.Fatalf("after reset = %+v, %v", prefs, err)
	}
	if got := app.shownKitName(); got != "CBL bench" {
		t.Fatalf("kit name after reset = %q", got)
	}
}

func TestNormalizeKitNameBoundsLength(t *testing.T) {
	if got := normalizeKitName("  a\tb  "); got != "a b" {
		t.Fatalf("spaces = %q", got)
	}
	if got := normalizeKitName("abcdefghijklmnopqrstuvwxyz0123"); len([]rune(got)) != maxKitNameRunes {
		t.Fatalf("long name = %q", got)
	}
}

// TestHomeHeaderShowsKitName renders Home with a kit name in its header.
// Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestHomeHeaderShowsKitName(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		app := startHomeLounge(t, &fakeLocalCores{cores: homeFixtureCores()}, size.w, size.h)
		app.SetKitDisplay("")
		app.SetKitName("Bench DE25 (CBL)")
		snap := waitFor(t, app, "kit name in header", func(s Snapshot) bool {
			return homeFamilySettled(s) && roomTextHas(s, "Bench DE25 (CBL)")
		})
		writeHomeScreenshot(t, snap, "kit-name")
	}
}
