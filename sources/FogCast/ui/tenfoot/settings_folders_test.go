package tenfoot

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type fakeFolderHostServer struct {
	mu          sync.Mutex
	settings    hostclient.LibrarySettings
	suggestions []hostclient.LibraryFolderSuggestion
	scan        hostclient.LibraryScanStatus
	nextScan    *hostclient.LibraryScanStatus
	scanStarts  int
	scanPolls   int
	patchBodies []string
	sugRequests int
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
		case r.URL.Path == "/api/v1/library/suggestions" && r.Method == http.MethodGet:
			f.mu.Lock()
			f.sugRequests++
			_ = json.NewEncoder(w).Encode(map[string]any{"suggestions": f.suggestions})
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
		default:
			http.NotFound(w, r)
		}
	})
}

func TestAppSettingsFamilyFoldersAcceptSuggestionScanClearAndOSK(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-1", System: "zx81", Root: "/media/fat/games/ZX81"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "zx81", Label: "Sinclair ZX81"}},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 18},
		},
		nextScan: &hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "zx81", State: "done", Checked: 4, Games: 2, Unrecognised: 0},
				{System: "spectrum", State: "scanning", Checked: 42, Games: 18, Unrecognised: 0},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	// Wait for suggestions & scan status extras to load.
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	if row := settingsRowByID(t, app, "family-folder:zx81"); row.Value != "/media/fat/games/ZX81" {
		t.Fatalf("zx81 row = %#v", row)
	}
	if row := settingsRowByID(t, app, "family-folder:c64"); row.Value != "Not set · A choose" {
		t.Fatalf("c64 row = %#v", row)
	}
	if row := settingsRowByID(t, app, "family-folder:spectrum"); !strings.Contains(row.Value, "18 games") || !strings.Contains(row.Value, "A accept") {
		t.Fatalf("spectrum row = %#v", row)
	}

	// Accepting suggestion on Spectrum saves libraries and starts async scan.
	focusSettingsRow(t, app, "family-folder:spectrum", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Scanning (42 checked)") {
				return true
			}
		}
		return false
	})
	if row := settingsRowByID(t, app, "family-folder:spectrum"); strings.Contains(row.Value, "%") {
		t.Fatalf("scan progress must not contain %%: %#v", row)
	}
	if row := settingsRowByID(t, app, "rescan-folders"); row.Value != "Scanning…" {
		t.Fatalf("rescan row = %#v, want Scanning…", row)
	}

	// Finish scan with unrecognised files and tick past poll interval.
	fh.mu.Lock()
	fh.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "zx81", State: "done", Checked: 4, Games: 2, Unrecognised: 0},
			{System: "spectrum", State: "done", Checked: 60, Games: 18, Unrecognised: 3},
		},
	}
	fh.mu.Unlock()
	now = now.Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "18 games · 3 unrecognised") {
				return true
			}
		}
		return false
	})

	// Clear ZX81 root with X (CmdSortCycle).
	fh.mu.Lock()
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 2,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Checked: 60, Games: 18, Unrecognised: 3},
		},
	}
	fh.mu.Unlock()
	focusSettingsRow(t, app, "family-folder:zx81", now)
	app.HandleCommand(CmdSortCycle, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		app.mu.Lock()
		scanGen := app.settingsScan.Generation
		inFlight := app.settingsScanInFlight
		app.mu.Unlock()
		if scanGen != 2 || inFlight {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:zx81" && r.Value == "Not set · A choose" {
				return true
			}
		}
		return false
	})

	// Rescan all folders explicitly and let it settle before configuring PC / XT.
	fh.mu.Lock()
	startsBefore := fh.scanStarts
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 3,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Checked: 60, Games: 18, Unrecognised: 3},
		},
	}
	fh.mu.Unlock()
	focusSettingsRow(t, app, "rescan-folders", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		fh.mu.Lock()
		started := fh.scanStarts > startsBefore
		fh.mu.Unlock()
		if !started {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "rescan-folders" && r.Value == "Scan now" {
				return true
			}
		}
		return false
	})

	// Configure PC / XT manually via OSK, including an offline root scan result.
	fh.mu.Lock()
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 4,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "pcxt", State: "offline", Offline: true, Reason: "drive disconnected"},
		},
	}
	fh.mu.Unlock()
	focusSettingsRow(t, app, "family-folder:pcxt", now)
	app.HandleCommand(CmdSelect, now)
	if !app.OSKOpen() || app.Snapshot().OSK.Prompt != "PC / XT games folder" {
		t.Fatalf("unexpected family OSK = %#v", app.Snapshot().OSK)
	}
	app.TypeText("/media/fat/games/PCXT", now)
	app.ConfirmSearch(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:pcxt" && strings.Contains(r.Value, "/media/fat/games/PCXT") && strings.Contains(r.Value, "Offline: drive disconnected") {
				return true
			}
		}
		return false
	})
}

func TestSetupFoldersOpensSettingsFoldersAndResumesOnBack(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 12},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	// Welcome -> Controllers -> Folders.
	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders suggestion loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "Scan 1 folder")
	})

	// Move right to "Choose folders" (action = games_folders) and open Settings › Games folders.
	app.HandleCommand(CmdRight, time.Now())
	snap := waitFor(t, app, "Choose folders focused", func(s Snapshot) bool {
		return s.Room.Destination.Kind == rooms.KindAction && s.Room.Destination.LauncherAction == "games_folders"
	})
	_ = snap
	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		if !s.Settings.Open || s.Settings.Title != "Games folders" {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	// Accept Spectrum suggestion inside Settings › Games folders (without leaving the section).
	for i := 0; i < 32; i++ {
		snap = app.Snapshot()
		if snap.Settings.Open && snap.Settings.Index >= 0 && snap.Settings.Index < len(snap.Settings.Rows) &&
			snap.Settings.Rows[snap.Settings.Index].ID == "family-folder:spectrum" {
			break
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	if s := app.Snapshot(); !s.Settings.Open || s.Settings.Rows[s.Settings.Index].ID != "family-folder:spectrum" {
		t.Fatalf("could not focus family-folder:spectrum directly: %+v", s.Settings)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "/media/fat/games/Spectrum") {
				return true
			}
		}
		return false
	})
	fh.mu.Lock()
	savedLibraries := append([]hostclient.LibraryRoot(nil), fh.settings.Libraries...)
	patchCount := len(fh.patchBodies)
	fh.mu.Unlock()
	if patchCount == 0 || len(savedLibraries) != 1 || savedLibraries[0].System != "spectrum" || savedLibraries[0].Root != "/media/fat/games/Spectrum" {
		t.Fatalf("Settings > Games folders did not save its root: patches=%d libraries=%+v", patchCount, savedLibraries)
	}

	// Back closes Settings straight back to example.setup-folders and triggers on_resume() showing Set root.
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "Returned to Folders with saved root", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.Open && s.Room.ID == "example.setup-folders" && roomTextHas(s, "/media/fat/games/Spectrum")
	})
}

func TestPairedModeHidesFamilyFoldersAndRejectsRoomServices(t *testing.T) {
	fh := &fakeFolderHostServer{}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	pairedClient := &Client{Client: hostclient.NewClient(server.URL, server.Client()), paired: true}
	app := newTestApp(pairedClient, 1280, 720, 4)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	if snap.Settings.Title != "Games folders" {
		t.Fatalf("section = %q", snap.Settings.Title)
	}
	for _, r := range snap.Settings.Rows {
		if strings.HasPrefix(r.ID, settingsFamilyFolderRowPrefix) || r.ID == "rescan-folders" {
			t.Fatalf("paired launcher exposed host row %#v", r)
		}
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
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 10},
			{System: "c64", Label: "USB / C64", Path: "/media/fat/games/C64", GameCount: 6},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "scanning", Checked: 5},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	// While generation 1 is active, accept C64 suggestion. A new scan must NOT be
	// posted yet (it would only attach to generation 1 instead of scanning C64).
	focusSettingsRow(t, app, "family-folder:c64", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "/media/fat/games/C64") {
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
			{System: "spectrum", State: "done", Games: 10},
		},
	}
	fh.nextScan = &hostclient.LibraryScanStatus{
		Generation: 2,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Games: 10},
			{System: "c64", State: "done", Games: 6},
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
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "6 games") {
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
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 14},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/settings" && r.Method == http.MethodPatch {
			fh.mu.Lock()
			fh.scan = hostclient.LibraryScanStatus{
				Generation: 2,
				Running:    false,
				Roots: []hostclient.LibraryScanRoot{
					{System: "spectrum", State: "done", Checked: 14, Games: 14},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "family-folder:spectrum", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "14 games") {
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
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 12},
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
					{System: "spectrum", State: "done", Games: 12},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders suggestion loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "Scan 1 folder")
	})

	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "Choose folders focused", func(s Snapshot) bool {
		return s.Room.Destination.LauncherAction == "games_folders"
	})
	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		if !s.Settings.Open || s.Settings.Title != "Games folders" {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	for i := 0; i < 32; i++ {
		snap := app.Snapshot()
		if snap.Settings.Open && snap.Settings.Index >= 0 && snap.Settings.Rows[snap.Settings.Index].ID == "family-folder:spectrum" {
			break
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	app.HandleCommand(CmdSelect, time.Now())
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
	if roomTextHas(app.Snapshot(), "/media/fat/games/Spectrum") {
		t.Fatal("setup-folders showed saved root before PATCH finished")
	}

	close(releasePatch)
	waitFor(t, app, "setup-folders resumed after PATCH commit", func(s Snapshot) bool {
		return !s.Settings.Open && s.Room.Open && s.Room.ID == "example.setup-folders" && roomTextHas(s, "/media/fat/games/Spectrum")
	})
}

func TestSettingsFoldersReusesCompletedPatchScanWhenPriorGenWasStaleRunning(t *testing.T) {
	var fh *fakeFolderHostServer
	fh = &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "c64", Label: "USB / C64", Path: "/media/fat/games/C64", GameCount: 8},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "scanning", Checked: 4},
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
					{System: "c64", State: "done", Checked: 8, Games: 8},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.Settings.Open && !s.Settings.Loading })
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "family-folder:c64", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "8 games") {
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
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
					{System: "spectrum", State: "done", Checked: 15, Games: 15},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "/media/fat/games/Spectrum")
	})

	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "Choose folders focused", func(s Snapshot) bool {
		return s.Room.Destination.LauncherAction == "games_folders"
	})
	app.HandleCommand(CmdSelect, time.Now())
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
		nextScan: &hostclient.LibraryScanStatus{
			Generation: 2,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "scanning", Checked: 7},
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

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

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
			{System: "spectrum", State: "done", Checked: 19, Games: 19},
		},
	}
	fh.mu.Unlock()

	now = time.Now().Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		var spectrumOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "19 games") {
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
				{ID: "zx81-1", System: "zx81", Root: "/media/fat/games/ZX81"},
			},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 18},
			{System: "c64", Label: "USB drive / games/C64", Path: "/media/fat/games/C64", GameCount: 9},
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
						{System: "spectrum", State: "offline", Offline: true, Reason: "usb drive offline"},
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

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "Suggested") {
				return true
			}
		}
		return false
	})

	// First PATCH persists spectrum root on host, then fails during sync scan.
	focusSettingsRow(t, app, "family-folder:spectrum", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" &&
				!strings.Contains(r.Value, "Suggested") &&
				strings.Contains(r.Value, "/media/fat/games/Spectrum") &&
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
	focusSettingsRow(t, app, "family-folder:c64", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:c64" && strings.Contains(r.Value, "/media/fat/games/C64") {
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 5,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "scanning", Checked: 4},
			},
		},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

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
			{System: "spectrum", State: "scanning", Checked: 3},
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
			{System: "spectrum", State: "done", Checked: 21, Games: 21},
		},
	}
	fh.mu.Unlock()

	now = time.Now().Add(settingsScanPollInterval + 50*time.Millisecond)
	app.Tick(now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		var spectrumOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "21 games") {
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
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
					{System: "spectrum", State: "done", Checked: 23, Games: 23},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "/media/fat/games/Spectrum")
	})

	app.HandleCommand(CmdRight, time.Now())
	waitFor(t, app, "Choose folders focused", func(s Snapshot) bool {
		return s.Room.Destination.LauncherAction == "games_folders"
	})
	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && s.Settings.Title == "Games folders" && !s.Settings.Loading
	})

	for i := 0; i < 32; i++ {
		snap := app.Snapshot()
		if snap.Settings.Open && snap.Settings.Index >= 0 && snap.Settings.Rows[snap.Settings.Index].ID == "family-folder:spectrum" {
			break
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	app.HandleCommand(CmdSelect, time.Now())
	if !app.OSKOpen() {
		t.Fatal("expected OSK to open for family-folder:spectrum")
	}
	app.ConfirmSearch(time.Now())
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
			roomTextHas(s, "SCAN RESULTS") && roomTextHas(s, "23 games")
	})
}

func TestSettingsFoldersClearFamilyRefreshesScanStatus(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-1", System: "zx81", Root: "/media/fat/games/ZX81"},
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Error:      "zx81 drive offline",
			Roots: []hostclient.LibraryScanRoot{
				{System: "zx81", State: "offline", Offline: true, Reason: "zx81 drive offline"},
				{System: "spectrum", State: "done", Checked: 5, Games: 5},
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
					{System: "spectrum", State: "done", Checked: 12, Games: 12},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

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
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "5 games") {
				specOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Last scan: zx81 drive offline" {
				rescanErr = true
			}
		}
		return specOK && rescanErr
	})

	focusSettingsRow(t, app, "family-folder:zx81", now)
	app.HandleCommand(CmdSortCycle, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		var zx81Cleared, specUpdated, rescanCleared bool
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:zx81" && r.Value == "Not set · A choose" {
				zx81Cleared = true
			}
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "12 games") {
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/Spectrum"},
			},
			Systems: []hostclient.LibrarySystem{{ID: "spectrum", Label: "ZX Spectrum"}},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Error:      "old error",
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "done", Checked: 3, Games: 3},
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
					{System: "spectrum", State: "done", Checked: 25, Games: 25},
				},
			}
			fh.mu.Unlock()
		}
		fh.handler().ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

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
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "3 games") {
				specOK = true
			}
			if r.ID == "rescan-folders" && r.Value == "Last scan: old error" {
				rescanErr = true
			}
		}
		return specOK && rescanErr
	})

	focusSettingsRow(t, app, "library-0", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdBack, now)
	app.TypeText("/media/fat/games/Spectrum2", now)
	app.ConfirmSearch(now)

	focusSettingsRow(t, app, "save-libraries", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		var specOK, rescanOK bool
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" &&
				strings.Contains(r.Value, "/media/fat/games/Spectrum2") &&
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
				{ID: "spec-1", System: "spectrum", Root: "/media/fat/games/SpectrumOld"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "done", Checked: 12, Games: 12},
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

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 4)
	app.games = []hostclient.Game{{ID: "g0", Title: "Game"}}
	app.grid.SetCount(1)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.Settings.Open && !s.Settings.Loading && s.Settings.LibraryCount == 1
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" && strings.Contains(r.Value, "12 games") {
				return true
			}
		}
		return false
	})

	focusSettingsRow(t, app, "family-folder:spectrum", now)
	app.HandleCommand(CmdSelect, now)
	app.mu.Lock()
	app.settingsOSKField.Buffer = ""
	app.mu.Unlock()
	app.TypeText("/media/fat/games/SpectrumNew", now)
	app.ConfirmSearch(now)

	waitSnapshot(t, app, func(s Snapshot) bool {
		if s.Settings.Busy {
			return false
		}
		var specUpdated, rescanFailed bool
		for _, r := range s.Settings.Rows {
			if r.ID == "family-folder:spectrum" &&
				strings.Contains(r.Value, "/media/fat/games/SpectrumNew") &&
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

func TestSetupFoldersRowSelectFocusesMatchingFamilyInSettings(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 18},
			{System: "c64", Label: "USB / C64", Path: "/media/fat/games/C64", GameCount: 9},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders suggestion loaded", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "Scan 2 folders")
	})

	// Rows with a suggestion come first, so Up past the top row focuses
	// Commodore 64 (c64), the first of them.
	for i := 0; i < 24; i++ {
		app.HandleCommand(CmdUp, time.Now())
	}
	waitFor(t, app, "C64 row focused", func(s Snapshot) bool {
		return s.Room.Destination.Kind == rooms.KindAction &&
			s.Room.Destination.LauncherAction == "games_folders" &&
			s.Room.Destination.System == "c64"
	})

	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		if !s.Settings.Open || s.Settings.Title != "Games folders" || s.Settings.Loading {
			return false
		}
		return s.Settings.Index >= 0 && s.Settings.Index < len(s.Settings.Rows) &&
			s.Settings.Rows[s.Settings.Index].ID == "family-folder:c64"
	})
}

// A Games step row for a system outside the five computer families opens
// Settings › Games folders on that system's own row.
func TestSetupFoldersRowSelectFocusesOtherSystemInSettings(t *testing.T) {
	fh := &fakeFolderHostServer{
		settings: hostclient.LibrarySettings{AttractIdleSeconds: 60, PreferredRegions: []string{"usa"}},
		scan:     hostclient.LibraryScanStatus{Generation: 1, Running: false},
	}
	server := httptest.NewServer(fh.handler())
	t.Cleanup(server.Close)

	dir := t.TempDir()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)

	waitRoom(t, app, "example.welcome")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Games step", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "WHERE ARE YOUR GAMES?")
	})

	computers := map[string]bool{}
	for _, spec := range familyFolderSpecs {
		computers[spec.id] = true
	}
	for i := 0; i < 24; i++ {
		app.HandleCommand(CmdUp, time.Now())
	}
	system := ""
	for i := 0; i < 24 && system == ""; i++ {
		d := waitFor(t, app, "row focused", func(s Snapshot) bool { return s.Room.Destination.LauncherAction == "games_folders" }).Room.Destination
		if !computers[d.System] {
			system = d.System
			break
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	if system == "" {
		t.Fatal("the Games step listed no system outside the computer families")
	}

	app.HandleCommand(CmdSelect, time.Now())
	waitSnapshot(t, app, func(s Snapshot) bool {
		if !s.Settings.Open || s.Settings.Title != "Games folders" || s.Settings.Loading {
			return false
		}
		return s.Settings.Index >= 0 && s.Settings.Index < len(s.Settings.Rows) &&
			s.Settings.Rows[s.Settings.Index].ID == "family-folder:"+system
	})
}
