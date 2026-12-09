package tenfoot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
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

func TestHomeRecentsHideGamesForCoresOutsideTheRelease(t *testing.T) {
	app := newTestApp(nil, 1280, 720, 10)
	t.Cleanup(app.Stop)
	app.mu.Lock()
	app.homeRecentsLoaded = true
	app.homeRecents = []hostclient.Game{
		{ID: "zx", Title: "3D Monster Maze", CoreID: "fes.zx81"},
		{ID: "pong", Title: "Pong", CoreID: "fes.pong"},
		{ID: "rom", Title: "Scanned ROM"},
		{ID: "xt", Title: "Digger", CoreID: "fes.pcxt-dos"},
		{ID: "386", Title: "DOOM", CoreID: "fes.pc386"},
	}
	ids := func() []string {
		var out []string
		for _, game := range app.shownRecentsLocked() {
			out = append(out, game.ID)
		}
		return out
	}
	if got := ids(); len(got) != 4 || got[0] != "zx" || got[1] != "rom" || got[2] != "xt" || got[3] != "386" {
		t.Fatalf("default recents = %v", got)
	}
	if _, ok := app.homeRecentByIDLocked("pong"); ok {
		t.Fatal("a hidden recent can still be chosen")
	}
	app.mu.Unlock()
	app.SetAllCores(true)
	app.mu.Lock()
	defer app.mu.Unlock()
	if got := ids(); len(got) != 5 {
		t.Fatalf("all-cores recents = %v", got)
	}
}

func TestHomeRecentsPaginatePastHeldBackCores(t *testing.T) {
	var cursorMu sync.Mutex
	var cursors []string
	var limits []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		cursorMu.Lock()
		cursors = append(cursors, cursor)
		limits = append(limits, r.URL.Query().Get("limit"))
		cursorMu.Unlock()
		games := make([]hostclient.Game, homeRecentPageLimit)
		coreID := "fes.pong"
		next := "v1-recents"
		if cursor != "" {
			coreID = "fes.zx81"
			next = ""
		}
		for i := range games {
			games[i] = hostclient.Game{ID: coreID + "-" + strconv.Itoa(i), Title: "Recent", CoreID: coreID}
		}
		_ = json.NewEncoder(w).Encode(hostclient.GamePage{Games: games, NextCursor: next})
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 10)
	t.Cleanup(app.Stop)
	app.mu.Lock()
	app.homeRecentsGen = 1
	app.mu.Unlock()
	app.loadHomeRecents(context.Background(), 1)

	cursorMu.Lock()
	gotCursors := append([]string(nil), cursors...)
	gotLimits := append([]string(nil), limits...)
	cursorMu.Unlock()
	if len(gotCursors) != 2 || gotCursors[0] != "" || gotCursors[1] != "v1-recents" {
		t.Fatalf("recent cursors = %v", gotCursors)
	}
	if len(gotLimits) != 2 {
		t.Fatalf("recent page limits = %v, want two requests", gotLimits)
	}
	for _, limit := range gotLimits {
		if limit != strconv.Itoa(homeRecentPageLimit) {
			t.Fatalf("recent page limit = %v, want %d", gotLimits, homeRecentPageLimit)
		}
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if len(app.homeRecents) != homeRecentLimit {
		t.Fatalf("eligible recent count = %d, want %d", len(app.homeRecents), homeRecentLimit)
	}
	for _, game := range app.homeRecents {
		if game.CoreID != "fes.zx81" {
			t.Fatalf("held-back recent reached Home: %+v", game)
		}
	}
}

func TestHomeRecentsKeepVisibleGamesWhenLaterPageFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") != "" {
			http.Error(w, "catalog temporarily unavailable", http.StatusInternalServerError)
			return
		}
		games := make([]hostclient.Game, homeRecentPageLimit)
		for i := range games {
			coreID := "fes.pong"
			if i < 4 {
				coreID = "fes.zx81"
			}
			games[i] = hostclient.Game{ID: "recent-" + strconv.Itoa(i), Title: "Recent", CoreID: coreID}
		}
		_ = json.NewEncoder(w).Encode(hostclient.GamePage{Games: games, NextCursor: "later-page"})
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 10)
	t.Cleanup(app.Stop)
	app.mu.Lock()
	app.homeRecentsGen = 1
	app.mu.Unlock()
	app.loadHomeRecents(context.Background(), 1)

	app.mu.Lock()
	defer app.mu.Unlock()
	if len(app.homeRecents) != 4 {
		t.Fatalf("visible recents after later-page failure = %d, want 4", len(app.homeRecents))
	}
	for _, game := range app.homeRecents {
		if game.CoreID != "fes.zx81" {
			t.Fatalf("unexpected recent after later-page failure: %+v", game)
		}
	}
	if app.homeRecentsErr != "" {
		t.Fatalf("partial recents showed error %q", app.homeRecentsErr)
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
	waitFor(t, app, "home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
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
	if app.settingsOpen || app.room == nil || app.room == before || !app.room.ReleaseOnly() || app.room.ID() != installedCoresHomeID {
		t.Fatalf("settings open %v, room %p (was %p), release only %v", app.settingsOpen, app.room, before, app.room != nil && app.room.ReleaseOnly())
	}
}

func TestAllCoresChangeWithLibraryHomeReloadsOpenRoom(t *testing.T) {
	cores := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true},
	}}
	app := startHomeLoungeInWithAllCores(t, t.TempDir(), cores, 1280, 720, false)
	waitFor(t, app, "v1 Home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
	app.mu.Lock()
	before := app.room
	app.mu.Unlock()
	app.SetHomeRooms(false)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "all-cores", now)
	app.HandleCommand(CmdSelect, now)
	if !app.Snapshot().Settings.Open {
		t.Fatal("scope toggle should leave Settings open until Back")
	}
	leaveSettings(t, app, now)
	if snap := app.Snapshot(); !snap.RoomPicker.Open || snap.Room.Open {
		t.Fatalf("all-cores change did not close stale room and show Library Home: %+v", snap)
	}
	focusHomeRow(t, app, HomeKindRoom, installedCoresHomeID)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "refreshed room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.room == before || app.room.ReleaseOnly() {
		t.Fatalf("room was not reopened with all cores: before=%p after=%p release only=%v", before, app.room, app.room != nil && app.room.ReleaseOnly())
	}
}

func TestAllCoresChangeDiscardsSuspendedLibraryRoom(t *testing.T) {
	for _, homeRooms := range []bool{false, true} {
		t.Run(map[bool]string{false: "library-home", true: "rooms-home"}[homeRooms], func(t *testing.T) {
			cores := &fakeLocalCores{cores: []localcores.Core{
				{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true},
			}}
			app := startHomeLounge(t, cores, 1280, 720)
			waitFor(t, app, "home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
			app.SetHomeRooms(homeRooms)
			app.mu.Lock()
			origin := app.room
			app.suspendRoomsForLibraryLocked()
			app.collectionID = "recents"
			app.mu.Unlock()

			now := time.Now()
			app.HandleCommand(CmdSettings, now)
			focusSettingsRow(t, app, "all-cores", now)
			app.HandleCommand(CmdSelect, now)
			if !app.Snapshot().Settings.Open {
				t.Fatal("scope toggle closed Settings before other edits could be saved")
			}
			leaveSettings(t, app, now)

			app.mu.Lock()
			defer app.mu.Unlock()
			if app.libraryReturn != nil {
				t.Fatal("scope change retained a suspended room with stale core visibility")
			}
			if app.room == origin {
				t.Fatal("scope change restored the old suspended room")
			}
			if homeRooms && (app.room == nil || app.room.ID() != installedCoresHomeID || app.room.ReleaseOnly()) {
				t.Fatalf("rooms Home was not rebuilt for all cores: room=%v", app.room)
			}
			if !homeRooms && (!app.roomPickerOpen || app.room != nil) {
				t.Fatalf("library Home was not restored after scope change: picker=%v room=%v", app.roomPickerOpen, app.room)
			}
		})
	}
}

func TestHomeSelectionReopensRoomWithChangedReleaseScope(t *testing.T) {
	cores := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: tenfootPongID, CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true},
	}}
	app := startHomeLounge(t, cores, 1280, 720)
	waitFor(t, app, "v1 Home room", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == installedCoresHomeID })
	app.mu.Lock()
	original := app.room
	app.mu.Unlock()
	app.SetAllCores(true)

	app.mu.Lock()
	app.activateHomeRowLocked(RoomPickerRow{Kind: HomeKindRoom, ID: installedCoresHomeID})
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
