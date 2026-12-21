package tenfoot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestCoreLibraryListsOnlyReleaseCoresUnlessAllShown(t *testing.T) {
	app := newTestApp(nil, 1280, 720, 10)
	t.Cleanup(app.Stop)
	app.coreLibrary = coreLibraryState{Open: true, Online: true, Cores: []hostclient.AvailableCore{
		{CoreReference: hostclient.CoreReference{CoreID: "fes.c64"}, Label: "C64"},
		{CoreReference: hostclient.CoreReference{CoreID: "fes.coleco"}, Label: "ColecoVision"},
		{CoreReference: hostclient.CoreReference{CoreID: "fes.pcxt-dos"}, Label: "PC/XT"},
		{CoreReference: hostclient.CoreReference{CoreID: "fes.pc386"}, Label: "PC 386"},
	}}
	listed := func() []string {
		app.mu.Lock()
		defer app.mu.Unlock()
		var ids []string
		for _, row := range app.coreLibraryRowsLocked() {
			if row.Core != nil {
				ids = append(ids, row.Core.CoreID)
			}
		}
		return ids
	}
	if got := listed(); len(got) != 3 || got[0] != "fes.c64" || got[1] != "fes.pcxt-dos" || got[2] != "fes.pc386" {
		t.Fatalf("default catalog = %v", got)
	}
	app.SetAllCores(true)
	if got := listed(); len(got) != 4 {
		t.Fatalf("all-cores catalog = %v", got)
	}
}

func TestAllCoresSettingTogglesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := newTestApp(nil, 1280, 720, 20)
	t.Cleanup(app.Stop)
	app.SetPrefsPath(path)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "all-cores", now)
	if row := settingsRowByID(t, app, "all-cores"); row.Value != "Off" {
		t.Fatalf("row = %#v", row)
	}
	app.mu.Lock()
	app.settingsTargetsDirty = true
	app.settingsDraftTargets = []settingsTargetDraft{{Name: "unsaved target"}}
	app.settingsLibrariesDirty = true
	app.settingsDraftLibraries = []hostclient.LibraryRoot{{ID: "unsaved library", System: "zx81", Root: "/draft"}}
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, now)
	if !app.Snapshot().Settings.Open {
		t.Fatal("all-cores toggle closed Settings and could discard other edits")
	}
	app.mu.Lock()
	if !app.settingsTargetsDirty || !app.settingsLibrariesDirty || len(app.settingsDraftTargets) != 1 || app.settingsDraftTargets[0].Name != "unsaved target" || len(app.settingsDraftLibraries) != 1 || app.settingsDraftLibraries[0].ID != "unsaved library" {
		app.mu.Unlock()
		t.Fatal("all-cores toggle discarded unrelated Settings drafts")
	}
	app.mu.Unlock()
	row := settingsRowByID(t, app, "all-cores")
	if row.Value != "On" {
		t.Fatalf("toggled row = %#v", row)
	}
	got, err := loadTenfootPrefs(path)
	if err != nil || !got.AllCores {
		t.Fatalf("prefs = %#v err=%v", got, err)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if !app.allCores {
		t.Fatal("toggle did not show all cores")
	}
}

func TestAllCoresChangeFromSettingsRebuildsHome(t *testing.T) {
	cores := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true},
	}}
	app := startHomeLoungeInWithAllCores(t, t.TempDir(), cores, 1280, 720, true)
	waitFor(t, app, "home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == defaultHomeID })
	app.mu.Lock()
	before := app.room
	app.mu.Unlock()
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "all-cores", now)
	app.HandleCommand(CmdSelect, now)
	if !app.Snapshot().Settings.Open {
		t.Fatal("scope toggle should leave Settings open until Back")
	}
	leaveSettings(t, app, now)
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.settingsOpen || app.room == nil || app.room == before || !app.room.ReleaseOnly() || app.room.ID() != defaultHomeID {
		t.Fatalf("settings open %v, room %p (was %p), release only %v", app.settingsOpen, app.room, before, app.room != nil && app.room.ReleaseOnly())
	}
}

func TestHomeReopensRoomWithChangedReleaseScope(t *testing.T) {
	cores := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true},
	}}
	app := startHomeLounge(t, cores, 1280, 720)
	waitFor(t, app, "v1 Home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == defaultHomeID })
	app.mu.Lock()
	original := app.room
	app.mu.Unlock()
	app.SetAllCores(true)

	app.mu.Lock()
	app.openHomeRoomAsRootLocked()
	defer app.mu.Unlock()
	if app.room == original || app.room == nil || app.room.ReleaseOnly() {
		t.Fatalf("Home kept a room from the old scope: original=%p current=%p release-only=%v", original, app.room, app.room != nil && app.room.ReleaseOnly())
	}
}

func TestOptionsNormalizedLoadsAllCoresFromEnvironmentAndPrefs(t *testing.T) {
	t.Setenv("FOGCAST_TENFOOT_ALL_CORES", "")
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	if err := saveTenfootPrefs(path, tenfootPrefs{AllCores: true}); err != nil {
		t.Fatal(err)
	}
	if opts := (Options{PrefsPath: path}).normalized(); !opts.AllCores {
		t.Fatal("tenfoot.json all_cores was ignored at startup")
	}
	t.Setenv("FOGCAST_TENFOOT_ALL_CORES", "1")
	if opts := (Options{PrefsPath: filepath.Join(t.TempDir(), "missing.json")}).normalized(); !opts.AllCores {
		t.Fatal("FOGCAST_TENFOOT_ALL_CORES was ignored at startup")
	}
}
