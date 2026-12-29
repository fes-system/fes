package tenfoot

import (
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type fakeFolderHostServer struct {
	mu          sync.Mutex
	settings    hostclient.LibrarySettings
	scan        hostclient.LibraryScanStatus
	nextScan    *hostclient.LibraryScanStatus
	scanStarts  int
	scanPolls   int
	patchBodies []string
	pagePIN     string // set: the host serves the games page with this PIN
}

func (f *fakeFolderHostServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/games":
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{}})
		case r.URL.Path == "/api/v1/platforms":
			_ = json.NewEncoder(w).Encode(map[string]any{"platforms": []hostclient.Platform{}})
		case r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodGet:
			f.mu.Lock()
			_ = json.NewEncoder(w).Encode(f.settings)
			f.mu.Unlock()
		case r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch:
			raw, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.patchBodies = append(f.patchBodies, string(raw))
			var body struct {
				Libraries *[]hostclient.LibraryRoot `json:"libraries"`
			}
			_ = json.Unmarshal(raw, &body)
			if body.Libraries != nil {
				out := make([]hostclient.LibraryRoot, len(*body.Libraries))
				for i, lr := range *body.Libraries {
					if lr.ID == "" {
						lr.ID = "root-" + lr.System
					}
					out[i] = lr
				}
				f.settings.Libraries = out
			}
			_ = json.NewEncoder(w).Encode(f.settings)
			f.mu.Unlock()
		case r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodPost:
			f.mu.Lock()
			f.scanStarts++
			if f.nextScan != nil {
				f.scan = *f.nextScan
			}
			_ = json.NewEncoder(w).Encode(f.scan)
			f.mu.Unlock()
		case r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodGet:
			f.mu.Lock()
			f.scanPolls++
			_ = json.NewEncoder(w).Encode(f.scan)
			f.mu.Unlock()
		case r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 0, "disk_total_bytes": 1 << 20})
		case r.URL.Path == "/api/v1/content-page" && f.pagePIN != "":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": f.pagePIN, "pin_required": true})
		default:
			http.NotFound(w, r)
		}
	})
}

// Settings › Games folders lists each folder FES reads by its place, with
// the scan's word on it; X stops reading one, Left/Right then A moves one to
// another system, and Rescan scans them all.
func TestSettingsGamesFoldersListFoldersByPlace(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-zx81", System: "zx81", Root: "/media/fat/games/ZX81"},
				{ID: "root-spectrum", System: "spectrum", Root: "/run/fogcast/usb/0123-ABCD/Games/Spectrum"},
				{ID: "root-c64", System: "c64", Root: "/run/fogcast/shares/nas-games/C64"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "zx81", Label: "Sinclair ZX81"}, {ID: "spectrum", Label: "ZX Spectrum"}, {ID: "c64", Label: "Commodore 64"}},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-zx81", System: "zx81", State: "done", Checked: 4, Games: 2},
				{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 60, Games: 18, Unrecognised: 3},
				{RootID: "root-c64", System: "c64", State: "offline", Offline: true, Reason: "share offline"},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 3
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "library-1" && strings.Contains(r.Value, "18 games") {
				return true
			}
		}
		return false
	})

	snap := app.Snapshot()
	if first := snap.Settings.Rows[0]; first.ID != settingsAddGamesID || first.Label != "Add games" || !strings.Contains(first.Value, "USB drive") {
		t.Fatalf("first row = %#v, want Add games", first)
	}
	for id, want := range map[string]string{
		"library-0": "This FES's card › ZX81 · 2 games",
		"library-1": "USB drive › Games › Spectrum · 18 games · 3 unrecognised",
		"library-2": "Network share › C64 · Offline: share offline",
	} {
		if row := settingsRowByID(t, app, id); row.Value != want {
			t.Fatalf("%s = %q, want %q", id, row.Value, want)
		}
	}
	for _, r := range snap.Settings.Rows {
		if strings.HasPrefix(r.ID, "family-folder:") || r.ID == "add-library" || r.ID == "save-libraries" {
			t.Fatalf("old row %#v still listed", r)
		}
	}

	// A shows the folder's choices; Right on System moves it to the next
	// system, and A saves it.
	focusSettingsRow(t, app, "library-1", now)
	app.HandleCommand(CmdSelect, now) // its choices
	focusSettingsRow(t, app, "library-1-system", now)
	app.HandleCommand(CmdRight, now)
	if row := settingsRowByID(t, app, "library-1"); !strings.Contains(row.Value, "A save") {
		t.Fatalf("changed row = %#v, want A save", row)
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return !s.Settings.Busy && len(fh.patchBodies) == 1 && fh.settings.Libraries[1].System != "spectrum"
	})

	// X stops reading the ZX81 folder at once.
	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSortCycle, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return !s.Settings.Busy && len(fh.settings.Libraries) == 2 && s.Settings.LibraryCount == 2
	})
	for _, lib := range app.Snapshot().Settings.Rows {
		if strings.Contains(lib.Value, "ZX81") {
			t.Fatalf("removed folder still listed: %#v", lib)
		}
	}

	// Rescan all folders starts a scan.
	fh.mu.Lock()
	startsBefore := fh.scanStarts
	fh.mu.Unlock()
	focusSettingsRow(t, app, "rescan-folders", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return fh.scanStarts > startsBefore
	})
}

func TestSettingsFolderPlaceNamesWhereAFolderIs(t *testing.T) {
	for root, want := range map[string]string{
		"/media/fat/games":                      "This FES's card",
		"/media/fat/games/NES":                  "This FES's card › NES",
		"/run/fogcast/usb/0123-ABCD/Games/SNES": "USB drive › Games › SNES",
		"/run/fogcast/shares/nas-games/Retro":   "Network share › Retro",
		"/home/me/roms":                         "/home/me/roms",
	} {
		if got := settingsFolderPlace(root); got != want {
			t.Errorf("settingsFolderPlace(%q) = %q, want %q", root, got, want)
		}
	}
}

// A system row on the games step's Found screen opens Settings › Games
// folders on that system's row, and Back returns to the Found screen.
func TestSetupFoldersOpensSettingsFoldersAndResumesOnBack(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries:          []hostclient.LibraryRoot{{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"}},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{{RootID: "root-spectrum", System: "spectrum", State: "done", Games: 12}}},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	walkSetupToFolders(t, app)
	waitFor(t, app, "Continue offered", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "Continue")
	})
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Found screen", func(s Snapshot) bool {
		return roomTextHas(s, "FES FOUND 12 GAMES") && s.Room.Destination.LauncherAction == "games_folders" && s.Room.Destination.System == "spectrum"
	})
	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && s.Settings.Index >= 0 &&
			s.Settings.Index < len(s.Settings.Rows) && s.Settings.Rows[s.Settings.Index].ID == "library-0"
	})
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "back on the Found screen", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.ID == "example.setup-folders" && roomTextHas(s, "FES FOUND 12 GAMES")
	})
}

func TestPairedModeHidesFamilyFoldersAndRejectsRoomServices(t *testing.T) {
	fh := &fakeFolderHostServer{}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	pairedClient := &Client{Client: hostclient.NewClient(server.URL, server.Client()), paired: true}
	app := newTestApp(pairedClient, 1280, 720)
	// A kit launcher paired to another host has no Add games, so it keeps
	// the drives row for its file pickers.
	app.kitDisplay = true

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	if snap.Settings.Title != "Games folders" {
		t.Fatalf("section = %q", snap.Settings.Title)
	}
	for _, r := range snap.Settings.Rows {
		if strings.HasPrefix(r.ID, "library-") || r.ID == settingsAddGamesID || r.ID == "rescan-folders" {
			t.Fatalf("paired launcher exposed host row %#v", r)
		}
	}
	if !slices.ContainsFunc(snap.Settings.Rows, func(r SettingsRow) bool { return r.ID == "drives" }) {
		t.Fatalf("paired kit launcher lost the drives row: %#v", snap.Settings.Rows)
	}

	app.mu.Lock()
	app.runLauncherActionLocked("games_folders")
	status := app.status
	app.mu.Unlock()
	if status != "Games folders are managed on the host." {
		t.Fatalf("paired games_folders status = %q", status)
	}

	svc := roomServices{client: pairedClient}
	if _, err := svc.LibrarySuggestions(t.Context()); !errors.Is(err, errNoHostClient) {
		t.Fatalf("paired LibrarySuggestions err = %v, want errNoHostClient", err)
	}
	if _, err := svc.StartLibraryScan(t.Context()); !errors.Is(err, errNoHostClient) {
		t.Fatalf("paired StartLibraryScan err = %v, want errNoHostClient", err)
	}
	if _, err := svc.LibraryScanStatus(t.Context()); !errors.Is(err, errNoHostClient) {
		t.Fatalf("paired LibraryScanStatus err = %v, want errNoHostClient", err)
	}
	if _, err := svc.SaveLibraryRoots(t.Context(), nil); !errors.Is(err, errNoHostClient) {
		t.Fatalf("paired SaveLibraryRoots err = %v, want errNoHostClient", err)
	}
}

func TestSettingsFoldersDefersRescanDuringActiveGeneration(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "scanning", Checked: 5},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitFoldersHydrated(t, app)

	// While generation 1 is active, accept C64 suggestion. A new scan must NOT be
	// posted yet (it would only attach to generation 1 instead of scanning C64).
	addSettingsFolder(t, app, "c64", "/media/fat/games/C64")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "c64") && strings.Contains(r.Value, "This FES's card › C64") {
				return true
			}
		}
		return false
	})
	fh.mu.Lock()
	startsDuringActive := fh.scanStarts
	fh.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-spectrum", System: "spectrum", State: "done", Games: 10},
		},
	}
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 2,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-spectrum", System: "spectrum", State: "done", Games: 10},
			{RootID: "root-c64", System: "c64", State: "done", Games: 6},
		},
	}
	fh.mu.Unlock()
	if startsDuringActive != 0 {
		t.Fatalf("scanStarts while gen 1 running = %d, want 0", startsDuringActive)
	}

	// Next poll sees generation 1 finished and immediately starts generation 2 for C64.
	now = now.Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "c64") && strings.Contains(r.Value, "6 games") {
				return true
			}
		}
		return false
	})
	fh.mu.Lock()
	startsAfter := fh.scanStarts
	fh.mu.Unlock()
	if startsAfter != 1 {
		t.Fatalf("scanStarts after active gen finished = %d, want 1", startsAfter)
	}
}

func TestSettingsFoldersConsumesScanProducedByPatch(t *testing.T) {
	var fh *fakeFolderHostServer
	fh = &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 14, Games: 14},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitFoldersHydrated(t, app)

	addSettingsFolder(t, app, "spectrum", "/media/fat/games/Spectrum")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "14 games") {
				return true
			}
		}
		return false
	})
	fh.mu.Lock()
	starts := fh.scanStarts
	fh.mu.Unlock()
	if starts != 0 {
		t.Fatalf("scanStarts = %d, want 0 when PATCH already completed generation 2", starts)
	}
}

func TestSettingsFoldersDefersRoomResumeUntilPendingSaveSettles(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
	}
	patchStarted := make(chan struct{})
	releasePatch := make(chan struct{})
	var getsMu sync.Mutex
	settingsGets := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodGet {
			getsMu.Lock()
			settingsGets++
			getsMu.Unlock()
		}
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			close(patchStarted)
			<-releasePatch
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Games: 12},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	walkSetupToFolders(t, app)
	waitFor(t, app, "Folders loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "WHERE ARE YOUR GAMES?")
	})
	// The games step's rows open Settings › Games folders (games_folders).
	app.mu.Lock()
	app.runLauncherActionLocked("games_folders")
	app.mu.Unlock()
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && !s.Settings.Loading
	})
	waitFoldersHydrated(t, app)
	addSettingsFolder(t, app, "spectrum", "/media/fat/games/Spectrum")
	<-patchStarted

	// Close Settings while PATCH is still in flight; room must stay un-resumed
	// until the PATCH commits, then resume and load the newly saved root.
	getsMu.Lock()
	getsBeforeBack := settingsGets
	getsMu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	if s := app.Snapshot(); s.Settings.Open {
		t.Fatal("Settings did not close on Back")
	}
	for i := 0; i < 5; i++ {
		app.Tick(time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	getsMu.Lock()
	getsWhileBlocked := settingsGets
	getsMu.Unlock()
	if getsWhileBlocked != getsBeforeBack {
		t.Fatalf("room resumed prematurely while PATCH in flight: gets=%d -> %d", getsBeforeBack, getsWhileBlocked)
	}
	if roomTextHas(app.Snapshot(), "Continue") {
		t.Fatal("setup-folders showed saved root before PATCH finished")
	}

	close(releasePatch)
	waitFor(t, app, "setup-folders resumed after PATCH commit", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.Open && s.Room.ID == "example.setup-folders" && roomTextHas(s, "Continue")
	})
}

func TestSettingsFoldersReusesCompletedPatchScanWhenPriorGenWasStaleRunning(t *testing.T) {
	var fh *fakeFolderHostServer
	fh = &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "scanning", Checked: 4},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			fh.mu.Lock()
			// Host waited for gen 1 and synchronously finished gen 2 with C64.
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-c64", System: "c64", State: "done", Checked: 8, Games: 8},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitFoldersHydrated(t, app)

	addSettingsFolder(t, app, "c64", "/media/fat/games/C64")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "c64") && strings.Contains(r.Value, "8 games") {
				return true
			}
		}
		return false
	})

	// Polling later must NOT trigger an extra follow-up scan since gen 2 already covered C64.
	now = now.Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	app.mu.Lock()
	queued := app.settingsScanQueued
	app.mu.Unlock()
	fh.mu.Lock()
	starts := fh.scanStarts
	fh.mu.Unlock()
	if queued || starts != 0 {
		t.Fatalf("queued=%v starts=%d, want false and 0 after reusing gen 2", queued, starts)
	}
}

func TestSettingsFoldersDefersRoomResumeUntilInFlightRescanStarts(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
	}
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var statusMu sync.Mutex
	statusGets := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodGet {
			statusMu.Lock()
			statusGets++
			statusMu.Unlock()
		}
		if r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodPost {
			close(scanStarted)
			<-releaseScan
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 15, Games: 15},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	walkSetupToFolders(t, app)
	waitFor(t, app, "Folders loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "WHERE ARE YOUR GAMES?")
	})
	// The games step's rows open Settings › Games folders (games_folders).
	app.mu.Lock()
	app.runLauncherActionLocked("games_folders")
	app.mu.Unlock()
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && !s.Settings.Loading
	})

	for i := 0; i < 32; i++ {
		snap := app.Snapshot()
		if snap.Settings.Open && snap.Settings.Index >= 0 && snap.Settings.Rows[snap.Settings.Index].ID == "rescan-folders" {
			break
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	app.HandleCommand(CmdSelect, time.Now())
	<-scanStarted

	// Closing Settings immediately after starting rescan-folders must wait for
	// the POST /api/v1/library/scan call to settle before resuming setup-folders.
	statusMu.Lock()
	getsBeforeBack := statusGets
	statusMu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	for i := 0; i < 5; i++ {
		app.Tick(time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	statusMu.Lock()
	getsWhileBlocked := statusGets
	statusMu.Unlock()
	if getsWhileBlocked != getsBeforeBack {
		t.Fatalf("setup-folders resumed prematurely while rescan POST in flight: %d -> %d", getsBeforeBack, getsWhileBlocked)
	}

	close(releaseScan)
	waitFor(t, app, "setup-folders shows completed rescan results", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.Open && s.Room.ID == "example.setup-folders" && roomTextHas(s, "15 games")
	})
}

func TestSettingsFoldersIgnoresStaleInitialScanStatus(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
		nextScan: &hostclient.LibraryScanStatus{
			Generation: 2,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "scanning", Checked: 7},
			},
		},
	}

	initialGetEntered := make(chan struct{})
	releaseInitialGet := make(chan struct{})
	initialGetDone := make(chan struct{})
	var getMu sync.Mutex
	getCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodGet {
			getMu.Lock()
			getCalls++
			first := getCalls == 1
			getMu.Unlock()
			if first {
				close(initialGetEntered)
				<-releaseInitialGet
				defer close(initialGetDone)
				_ = json.NewEncoder(w).Encode(hostclient.LibraryScanStatus{
					Generation: 1,
					Running:    false,
				})
				return
			}
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})

	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	<-initialGetEntered

	focusSettingsRow(t, app, "rescan-folders", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "rescan-folders" && r.Value == "Scanning…" {
				return true
			}
		}
		return false
	})

	// Release the delayed generation-1 GET while generation 2 is running.
	close(releaseInitialGet)
	<-initialGetDone
	time.Sleep(30 * time.Millisecond)

	if row := settingsRowByID(t, app, "rescan-folders"); row.Value != "Scanning…" {
		t.Fatalf("stale initial scan response overwrote rescan row: %#v, want Scanning…", row)
	}
	app.mu.Lock()
	gen := app.settingsScan.Generation
	running := app.settingsScan.Running
	app.mu.Unlock()
	if gen != 2 || !running {
		t.Fatalf("app.settingsScan = {Gen:%d Running:%v}, want Gen:2 Running:true", gen, running)
	}

	fh.mu.Lock()
	fh.scan = hostclient.LibraryScanStatus{
		Generation: 2,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 19, Games: 19},
		},
	}
	fh.mu.Unlock()

	now = time.Now().Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		var spectrumOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "19 games") {
				spectrumOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				rescanOK = true
			}
		}
		return spectrumOK && rescanOK
	})
}

func TestSettingsFoldersRefetchesPersistedRootsAfterPatchScanError(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-zx81", System: "zx81", Root: "/media/fat/games/ZX81"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 0, Running: false},
	}

	var patchMu sync.Mutex
	patchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			patchMu.Lock()
			patchCalls++
			first := patchCalls == 1
			patchMu.Unlock()
			if first {
				raw, _ := io.ReadAll(r.Body)
				fh.mu.Lock()
				fh.patchBodies = append(fh.patchBodies, string(raw))
				var body struct {
					Libraries *[]hostclient.LibraryRoot `json:"libraries"`
				}
				_ = json.Unmarshal(raw, &body)
				if body.Libraries != nil {
					out := make([]hostclient.LibraryRoot, len(*body.Libraries))
					for i, lr := range *body.Libraries {
						if lr.ID == "" {
							lr.ID = "root-" + lr.System
						}
						out[i] = lr
					}
					fh.settings.Libraries = out
				}
				fh.scan = hostclient.LibraryScanStatus{
					Generation: 1,
					Running:    false,
					Error:      "usb drive offline",
					Roots: []hostclient.LibraryScanRoot{
						{RootID: "root-spectrum", System: "spectrum", State: "offline", Offline: true, Reason: "usb drive offline"},
					},
				}
				fh.mu.Unlock()
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"usb drive offline"}`))
				return
			}
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitFoldersHydrated(t, app)

	// First PATCH persists spectrum root on host, then fails during sync scan.
	addSettingsFolder(t, app, "spectrum", "/media/fat/games/Spectrum")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") &&
				strings.Contains(r.Value, "This FES's card › Spectrum") &&
				strings.Contains(r.Value, "usb drive offline") {
				return true
			}
		}
		return false
	})

	app.mu.Lock()
	hostLibs := cloneLibraryRoots(app.hostSettings.Libraries)
	draftLibs := cloneLibraryRoots(app.settingsDraftLibraries)
	app.mu.Unlock()
	if len(hostLibs) != 2 || len(draftLibs) != 2 {
		t.Fatalf("after PATCH scan failure: hostLibs=%v draftLibs=%v, want 2 roots in both", hostLibs, draftLibs)
	}

	// Second edit (accept C64 suggestion) must preserve spectrum root alongside zx81 and c64.
	addSettingsFolder(t, app, "c64", "/media/fat/games/C64")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "c64") && strings.Contains(r.Value, "This FES's card › C64") {
				return true
			}
		}
		return false
	})

	fh.mu.Lock()
	finalLibs := cloneLibraryRoots(fh.settings.Libraries)
	fh.mu.Unlock()
	if len(finalLibs) != 3 {
		t.Fatalf("final persisted libraries = %v, want 3 roots (zx81, spectrum, c64)", finalLibs)
	}
}

func TestSettingsFoldersAcceptsRestartedHostLowerGeneration(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 5,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "scanning", Checked: 4},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "rescan-folders" && r.Value == "Scanning…" {
				return true
			}
		}
		return false
	})

	// Simulate host restart resetting its process-local scan generation from 5 to 0.
	fh.mu.Lock()
	fh.scan = hostclient.LibraryScanStatus{Generation: 0, Running: false}
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    true,
		Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-spectrum", System: "spectrum", State: "scanning", Checked: 3},
		},
	}
	fh.mu.Unlock()

	now = time.Now().Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				return true
			}
		}
		return false
	})

	// Explicit Rescan POST must accept the restarted host's lower generation (1 < previous 5).
	focusSettingsRow(t, app, "rescan-folders", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "rescan-folders" && r.Value == "Scanning…" {
				return true
			}
		}
		return false
	})

	app.mu.Lock()
	gen := app.settingsScan.Generation
	running := app.settingsScan.Running
	app.mu.Unlock()
	if gen != 1 || !running {
		t.Fatalf("app.settingsScan = {Gen:%d Running:%v}, want Gen:1 Running:true", gen, running)
	}

	fh.mu.Lock()
	fh.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 21, Games: 21},
		},
	}
	fh.mu.Unlock()

	now = time.Now().Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		var spectrumOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "21 games") {
				spectrumOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				rescanOK = true
			}
		}
		return spectrumOK && rescanOK
	})
}

func TestSettingsFoldersDefersRoomResumeThroughUnchangedPatchScanFallback(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
	}
	patchStarted := make(chan struct{})
	releasePatch := make(chan struct{})
	scanStarted := make(chan struct{})
	releaseScan := make(chan struct{})
	var getsMu sync.Mutex
	settingsGets := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodGet:
			getsMu.Lock()
			settingsGets++
			getsMu.Unlock()
		case r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch:
			close(patchStarted)
			<-releasePatch
			// Unchanged path: fh.scan stays at Generation 1 so client must fall back to POST /scan.
		case r.URL.Path == "/api/v1/library/scan" && r.Method == http.MethodPost:
			close(scanStarted)
			<-releaseScan
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 23, Games: 23},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	walkSetupToFolders(t, app)
	waitFor(t, app, "Folders loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "WHERE ARE YOUR GAMES?")
	})
	// The games step's rows open Settings › Games folders (games_folders).
	app.mu.Lock()
	app.runLauncherActionLocked("games_folders")
	app.mu.Unlock()
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && !s.Settings.Loading
	})

	waitFoldersHydrated(t, app)
	saveSettingsFolders(t, app)
	<-patchStarted

	// Closing Settings during PATCH must defer room resume through the fallback POST /scan.
	getsMu.Lock()
	getsBeforeBack := settingsGets
	getsMu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	close(releasePatch)
	<-scanStarted

	for i := 0; i < 5; i++ {
		app.Tick(time.Now())
		time.Sleep(5 * time.Millisecond)
	}
	getsMu.Lock()
	getsWhileScanning := settingsGets
	getsMu.Unlock()
	if getsWhileScanning != getsBeforeBack {
		t.Fatalf("setup-folders resumed before fallback scan POST completed: %d -> %d", getsBeforeBack, getsWhileScanning)
	}

	close(releaseScan)
	waitFor(t, app, "setup-folders shows fallback scan results", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.Open && s.Room.ID == "example.setup-folders" &&
			roomTextHas(s, "23 games")
	})
}

func TestSettingsFoldersClearFamilyRefreshesScanStatus(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-zx81", System: "zx81", Root: "/media/fat/games/ZX81"},
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Error:      "zx81 drive offline",
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-zx81", System: "zx81", State: "offline", Offline: true, Reason: "zx81 drive offline"},
				{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 5, Games: 5},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 12, Games: 12},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 2
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		var specOK, rescanErr bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "5 games") {
				specOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Last scan: zx81 drive offline" {
				rescanErr = true
			}
		}
		return specOK && rescanErr
	})

	focusFolderRow(t, app, "zx81", now)
	app.HandleCommand(CmdSortCycle, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		zx81Cleared, specUpdated, rescanCleared := true, false, false
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "zx81") {
				zx81Cleared = false
			}
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "12 games") {
				specUpdated = true
			}
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				rescanCleared = true
			}
		}
		return zx81Cleared && specUpdated && rescanCleared
	})

	fh.mu.Lock()
	starts := fh.scanStarts
	fh.mu.Unlock()
	if starts != 0 {
		t.Fatalf("scanStarts = %d, want 0 when reusing synchronous PATCH scan after clear", starts)
	}
}

func TestSettingsFoldersManualSaveLibrariesRefreshesScanSummary(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "spectrum", Label: "ZX Spectrum"}},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Error:      "old error",
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 3, Games: 3},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 25, Games: 25},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		var specOK, rescanErr bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "3 games") {
				specOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Last scan: old error" {
				rescanErr = true
			}
		}
		return specOK && rescanErr
	})

	replaceSettingsFolder(t, app, "spectrum", "/media/fat/games/Spectrum2")
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		var specOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") &&
				strings.Contains(r.Value, "This FES's card › Spectrum2") &&
				strings.Contains(r.Value, "25 games") {
				specOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				rescanOK = true
			}
		}
		return specOK && rescanOK
	})

	fh.mu.Lock()
	starts := fh.scanStarts
	fh.mu.Unlock()
	if starts != 0 {
		t.Fatalf("scanStarts = %d, want 0 when Save libraries reuses synchronous PATCH scan", starts)
	}
}

func TestSettingsFoldersClearsStaleScanWhenPatchScanFailsWithoutNewGeneration(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-spectrum", System: "spectrum", Root: "/media/fat/games/SpectrumOld"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Roots: []hostclient.LibraryScanRoot{
				{RootID: "root-spectrum", System: "spectrum", State: "done", Checked: 12, Games: 12},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			raw, _ := io.ReadAll(r.Body)
			fh.mu.Lock()
			var body struct {
				Libraries *[]hostclient.LibraryRoot `json:"libraries"`
			}
			_ = json.Unmarshal(raw, &body)
			if body.Libraries != nil {
				fh.settings.Libraries = cloneLibraryRoots(*body.Libraries)
			}
			// Simulate fogcast.scanLocked failing before recording a new scan generation:
			// fh.scan deliberately remains on Generation 1.
			fh.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"INTERNAL","message":"scan boom"}}`))
			return
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") && strings.Contains(r.Value, "12 games") {
				return true
			}
		}
		return false
	})

	replaceSettingsFolder(t, app, "spectrum", "/media/fat/games/SpectrumNew")

	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		var specUpdated, rescanFailed bool
		for _, r := range s.Settings.Rows {
			if folderRowIs(app, r, "spectrum") &&
				strings.Contains(r.Value, "This FES's card › SpectrumNew") &&
				!strings.Contains(r.Value, "12 games") {
				specUpdated = true
			}
			if r.ID == "rescan-folders" && r.Value == "Last scan: scan boom" {
				rescanFailed = true
			}
		}
		return specUpdated && rescanFailed
	})
}

// waitFoldersHydrated waits for Settings to hold the host's folders.
func waitFoldersHydrated(t *testing.T, app *App) {
	t.Helper()
	waitSnapshot(t, app, func(s Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.settingsHydrated && !app.settingsBusy
	})
}

// addSettingsFolder saves one more folder for system, as the games screen
// does once a folder is picked.
func addSettingsFolder(t *testing.T, app *App, system, root string) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.settingsDraftLibraries = append(app.settingsDraftLibraries, hostclient.LibraryRoot{System: system, Root: root})
	app.settingsLibrariesDirty = true
	app.saveSettingsLibrariesLocked()
}

// replaceSettingsFolder points system's folder somewhere else and saves.
func replaceSettingsFolder(t *testing.T, app *App, system, root string) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	for i := range app.settingsDraftLibraries {
		if app.settingsDraftLibraries[i].System == system {
			app.settingsDraftLibraries[i].Root = root
		}
	}
	app.settingsLibrariesDirty = true
	app.saveSettingsLibrariesLocked()
}

// saveSettingsFolders saves the folders as they are.
func saveSettingsFolders(t *testing.T, app *App) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.settingsLibrariesDirty = true
	app.saveSettingsLibrariesLocked()
}

// folderRowIs reports that r is the Settings row of a folder for system.
func folderRowIs(app *App, r SettingsRow, system string) bool {
	index, ok := parseSettingsLibraryRowID(r.ID)
	if !ok {
		return false
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	return index < len(app.settingsDraftLibraries) && app.settingsDraftLibraries[index].System == system
}

func folderRowBySystem(t *testing.T, app *App, system string) SettingsRow {
	t.Helper()
	for _, r := range app.Snapshot().Settings.Rows {
		if folderRowIs(app, r, system) {
			return r
		}
	}
	t.Fatalf("no folder row for %s", system)
	return SettingsRow{}
}

func focusFolderRow(t *testing.T, app *App, system string, now time.Time) {
	t.Helper()
	focusSettingsRow(t, app, folderRowBySystem(t, app, system).ID, now)
}

// Settings › Games folders › Add games opens the same games screen as
// setup's Games step, with Done in place of the setup buttons; Done and B
// both come back to Settings › Games folders.
func TestSettingsAddGamesOpensTheGamesScreenAndComesBack(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-nes", System: "nes", Root: "/media/fat/games/NES"},
				{ID: "root-spectrum", System: "spectrum", Root: "/run/fogcast/usb/0123-ABCD/Games/Spectrum"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "nes", Label: "NES"}, {ID: "spectrum", Label: "ZX Spectrum"}},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-nes", System: "nes", State: "done", Games: 2},
			{RootID: "root-spectrum", System: "spectrum", State: "done", Games: 41},
		}},
		pagePIN: "042517",
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	// A kit's own screen, restarted after setup: Settings › Storage hasn't
	// fetched the games page yet, so Add games must.
	app.SetKitDisplay("fes-kit-test")
	// The screen names the games page by the kit's wired address, so the test
	// brings its own and not the one of the machine it runs on.
	app.kitWiredStatusFn = func() string { return "Connected · 192.168.1.50" }
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == defaultHomeID })

	openAddGames := func() {
		t.Helper()
		now := time.Now()
		app.HandleCommand(CmdSettings, now)
		waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
		focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
		app.HandleCommand(CmdSelect, now)
		focusSettingsRow(t, app, settingsAddGamesID, now)
		app.HandleCommand(CmdSelect, now)
		var shot Snapshot
		deadline := time.Now().Add(testwait.Timeout)
		for {
			app.Tick(time.Now())
			shot = app.Snapshot()
			if !shot.Settings.Open && shot.Room.ID == gamesPlacesRoomID && roomTextHas(shot, "WHERE ARE YOUR GAMES?") &&
				roomTextHas(shot, "Done") && !roomTextHas(shot, "Skip for now") && !roomTextHas(shot, "CONTROLS") && !roomTextHas(shot, "SETUP") &&
				roomTextHas(shot, "See what FES found") && roomTextHas(shot, "042517") {
				break
			}
			if time.Now().After(deadline) {
				focused := ""
				if i := shot.Settings.Index; i >= 0 && i < len(shot.Settings.Rows) {
					focused = shot.Settings.Rows[i].ID
				}
				// Say which part failed: the screen never opened, or it
				// opened without the games page's address and PIN.
				t.Fatalf("games screen: room=%q open=%v error=%q settings open=%v title=%q focused=%q status=%q settings status=%q pin shown=%v",
					shot.Room.ID, shot.Room.Open, shot.Room.Err, shot.Settings.Open, shot.Settings.Title, focused, shot.Status, shot.Settings.Status, roomTextHas(shot, "042517"))
			}
			time.Sleep(5 * time.Millisecond)
		}
		saveSettingsShot(t, shot, "settings-add-games")
	}
	backInSettings := func(why string) {
		t.Helper()
		waitSnapshot(t, app, func(s Snapshot) bool {
			return s.Settings.Open && s.Settings.Title == "Games folders" && s.Room.ID == defaultHomeID && !s.Settings.Loading &&
				len(s.Settings.Rows) > 2 && !strings.Contains(s.Settings.Rows[2].Value, "loading") &&
				s.Settings.Index >= 0 && s.Settings.Index < len(s.Settings.Rows) && s.Settings.Rows[s.Settings.Index].ID == settingsAddGamesID
		})
		if app.Snapshot().Settings.Title != "Games folders" {
			t.Fatalf("%s: not back in Games folders", why)
		}
		saveSettingsShot(t, app.Snapshot(), "settings-games-folders")
	}

	openAddGames()
	app.HandleCommand(CmdBack, time.Now())
	backInSettings("B")

	leaveSettings(t, app, time.Now())
	openAddGames()
	app.mu.Lock()
	app.runLauncherActionLocked("games_places_done")
	app.mu.Unlock()
	backInSettings("Done")
}

// saveSettingsShot writes s as a PNG when FES_ROOM_SCREENSHOT_DIR is set.
func saveSettingsShot(t *testing.T, s Snapshot, name string) {
	t.Helper()
	output := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR"))
	if output == "" {
		return
	}
	dev, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	presentFrame(dev, s, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(output, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(file, dev.Snapshot())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// A on a games folder shows its choices under it; Change folder opens the
// games screen to pick a new place for that folder, and comes back.
func TestSettingsGamesFolderChoicesChangeTheFolder(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-nes", System: "nes", Root: "/media/fat/games/NES"},
				{ID: "root-psx", System: "psx", Root: "/media/fat/games/psx"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "nes", Label: "NES"}, {ID: "psx", Label: "PlayStation"}},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-nes", System: "nes", State: "done", Games: 2},
			{RootID: "root-psx", System: "psx", State: "done", Games: 4},
		}},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-test")
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == defaultHomeID })

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	focusSettingsRow(t, app, "library-1", now)
	// Left/Right on the folder itself no longer changes its system.
	app.HandleCommand(CmdRight, now)
	if row := settingsRowByID(t, app, "library-1"); row.Label != "PlayStation" {
		t.Fatalf("row = %+v", row)
	}
	saveSettingsShot(t, app.Snapshot(), "games-folder-row")
	app.HandleCommand(CmdSelect, now)
	for _, id := range []string{"library-1-change", "library-1-system", "library-1-remove"} {
		settingsRowByID(t, app, id)
	}
	if got := app.Snapshot().Settings.Rows[app.Snapshot().Settings.Index].ID; got != "library-1-change" {
		t.Fatalf("focus = %s", got)
	}
	if row := settingsRowByID(t, app, "library-1-system"); row.Value != "‹ PlayStation ›" {
		t.Fatalf("system row = %+v", row)
	}
	saveSettingsShot(t, app.Snapshot(), "games-folder-choices")

	app.HandleCommand(CmdSelect, now) // Change folder
	shot := waitFor(t, app, "games screen", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.ID == gamesPlacesRoomID && roomTextHas(s, "A NEW FOLDER FOR") && roomTextHas(s, "THIS FES'S CARD")
	})
	saveSettingsShot(t, shot, "games-folder-change")
	app.HandleCommand(CmdBack, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && s.Room.ID == defaultHomeID && !s.Settings.Loading &&
			s.Settings.Index >= 0 && s.Settings.Index < len(s.Settings.Rows) && s.Settings.Rows[s.Settings.Index].ID == "library-1"
	})
	if st := app.shownSetupStatus(); st.ReplaceID != "" {
		t.Fatalf("still changing a folder after leaving: %+v", st)
	}
}

// Settings opened over the games screen itself (setup's Found screen has a
// Change folder button that opens it) still changes a folder: the games
// screen opens again on top for the new place, and leaving it comes back.
func TestSettingsOverTheGamesScreenChangesAFolder(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "root-nes", System: "nes", Root: "/media/fat/games/NES"},
				{ID: "root-psx", System: "psx", Root: "/media/fat/games/psx"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "nes", Label: "NES"}, {ID: "psx", Label: "PlayStation"}},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Roots: []hostclient.LibraryScanRoot{
			{RootID: "root-nes", System: "nes", State: "done", Games: 2},
			{RootID: "root-psx", System: "psx", State: "done", Games: 4},
		}},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-test")
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == defaultHomeID })

	now := time.Now()
	app.mu.Lock()
	app.openGamesPlacesLocked()
	app.mu.Unlock()
	waitFor(t, app, "games screen", func(s Snapshot) bool { return s.Room.ID == gamesPlacesRoomID && !roomTextHas(s, "A NEW FOLDER FOR") })
	app.mu.Lock()
	app.gamesPlacesFromSettings = false // as when setup opened it
	app.openRoomGamesFoldersLocked("psx")
	app.mu.Unlock()
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && !s.Settings.Loading &&
			s.Settings.Index >= 0 && s.Settings.Index < len(s.Settings.Rows) && s.Settings.Rows[s.Settings.Index].ID == "library-1"
	})
	app.HandleCommand(CmdSelect, now)
	if s := app.Snapshot(); s.Settings.Rows[s.Settings.Index].ID != "library-1-change" {
		t.Fatalf("focus = %s", s.Settings.Rows[s.Settings.Index].ID)
	}
	app.HandleCommand(CmdSelect, now) // Change folder
	waitFor(t, app, "games screen for the new folder", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.ID == gamesPlacesRoomID && roomTextHas(s, "A NEW FOLDER FOR")
	})
	app.HandleCommand(CmdBack, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && s.Room.ID == gamesPlacesRoomID && !s.Settings.Loading
	})
	if st := app.shownSetupStatus(); st.ReplaceID != "" {
		t.Fatalf("still changing a folder after leaving: %+v", st)
	}
	leaveSettings(t, app, now)
	waitFor(t, app, "the games screen it started on", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.ID == gamesPlacesRoomID && !roomTextHas(s, "A NEW FOLDER FOR")
	})
}
