package tenfoot

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// startFirstRun starts Home with the first-run gate on and prefs in dir.
func startFirstRun(t *testing.T, dir string, w, h int) *App {
	t.Helper()
	return startFirstRunWithHost(t, newRoomHost(t), dir, w, h)
}

func startFirstRunWithHost(t *testing.T, host *roomHost, dir string, w, h int) *App {
	t.Helper()
	return startFirstRunThemed(t, host, dir, w, h, nil)
}

// startFirstRunThemed is startFirstRunWithHost in th (nil keeps the default).
func startFirstRunThemed(t *testing.T, host *roomHost, dir string, w, h int, th *theme.Theme) *App {
	t.Helper()
	app := newTestApp(NewClient(host.server.URL, host.server.Client()), w, h, 50)
	if th != nil {
		app.SetTheme(*th)
	}
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	// A kit with an address skips the Network step; tests that need it
	// set their own status.
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.0.2.7" })
	app.SetFirstRun(true)
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	return app
}

func waitRoom(t *testing.T, app *App, id string) Snapshot {
	t.Helper()
	return waitFor(t, app, id, func(s Snapshot) bool { return s.Room.Open && s.Room.ID == id && !s.Room.Starting && s.Room.Err == "" })
}

func setupPrefs(t *testing.T, dir string) tenfootPrefs {
	t.Helper()
	prefs, err := loadTenfootPrefs(filepath.Join(dir, "tenfoot.json"))
	if err != nil {
		t.Fatal(err)
	}
	return prefs
}

func TestFirstRunGoesThroughEachStepThenHome(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	snap := waitRoom(t, app, "example.setup-controllers")
	if d := snap.Room.Destination; d.Kind != rooms.KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("Controls opens on %+v", d)
	}
	if _, ok := roomDestGeom(snap); ok {
		t.Fatal("a setup room drew the FES destination strip")
	}
	if !roomTextHas(snap, "PICK UP A CONTROLLER") || !roomTextHas(snap, "1 CONTROLS") {
		t.Fatal("Controls copy or step tabs missing")
	}
	// Controls is the first step: Back stays.
	app.HandleCommand(CmdBack, time.Now())
	waitRoom(t, app, "example.setup-controllers")
	// With an address, Continue skips Network for Update. With nothing to
	// update, Update focuses Continue.
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "Update", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-update" && roomTextHas(s, "YOUR KIT IS UP TO DATE") && roomTextHas(s, "3 UPDATE")
	})
	if d := snap.Room.Destination; d.LauncherAction != "setup_continue" {
		t.Fatalf("Update with nothing to do opens on %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "Start", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-start" && roomTextHas(s, "HOW DO YOU WANT TO START?") && roomTextHas(s, "4 START")
	})
	if d := snap.Room.Destination; d.LauncherAction != "setup_guided" {
		t.Fatalf("Start opens on %+v", d)
	}
	// Get me playing goes through Pick your systems (no catalog here, so it
	// offers Continue) and the games folders.
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "Systems", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-systems" && roomTextHas(s, "PICK YOUR SYSTEMS") && roomTextHas(s, "4 START") && roomTextHas(s, "Can't reach the catalog")
	})
	if d := snap.Room.Destination; d.LauncherAction != "setup_continue" {
		t.Fatalf("Systems without a catalog opens on %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Folders", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-folders" && roomTextHas(s, "WHERE ARE YOUR GAMES?") && roomTextHas(s, "4 START")
	})
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitRoom(t, app, "example.setup-ready")
	if !roomTextHas(snap, "5 READY") {
		t.Fatal("Ready has no step tabs")
	}
	waitFor(t, app, "Ready rows", func(s Snapshot) bool {
		return roomTextHas(s, "YOU'RE READY TO PLAY") && roomTextHas(s, "READY TO START")
	})
	for _, back := range []string{"example.setup-folders", "example.setup-systems", "example.setup-start", "example.setup-update", "example.setup-controllers"} {
		app.HandleCommand(CmdBack, time.Now())
		waitRoom(t, app, back)
	}
	// Set up myself goes from Start straight to Ready, and Back returns
	// to Start.
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-update")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-start")
	app.HandleCommand(CmdRight, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-ready")
	app.HandleCommand(CmdBack, time.Now())
	waitRoom(t, app, "example.setup-start")
	app.HandleCommand(CmdRight, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-ready")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Home", homeFamilySettled)
	if p := setupPrefs(t, dir); !p.SetupDone || len(p.SetupSkipped) != 0 || p.SetupStep != "" {
		t.Fatalf("Finish wrote %+v", p)
	}
	if roomTextHas(app.Snapshot(), "Setup isn't finished") {
		t.Fatal("finished setup still shows the banner")
	}
}

// Without an address the Network step shows; Continue offline skips
// Update, and an address arriving offers Continue to Update.
func TestFirstRunNetworkStepWaitsOrGoesOffline(t *testing.T) {
	app := startFirstRun(t, t.TempDir(), 1280, 720)
	var mu sync.Mutex
	wired := "Not connected"
	app.SetKitWiredStatus(func() string { mu.Lock(); defer mu.Unlock(); return wired })
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	snap := waitFor(t, app, "Network", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-network" && roomTextHas(s, "PLUG IN A NETWORK CABLE") && roomTextHas(s, "2 NETWORK")
	})
	assertSetupTextClearOfButtons(t, snap)
	writeHomeScreenshot(t, snap, "network-down")
	if d := snap.Room.Destination; d.LauncherAction != "setup_offline" {
		t.Fatalf("Network without a cable opens on %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-start")
	app.HandleCommand(CmdBack, time.Now())
	waitRoom(t, app, "example.setup-network")
	mu.Lock()
	wired = "Connected  ·  192.0.2.7"
	mu.Unlock()
	snap = waitFor(t, app, "connected", func(s Snapshot) bool {
		return roomTextHas(s, "YOU'RE CONNECTED") && s.Room.Destination.LauncherAction == "setup_continue"
	})
	writeHomeScreenshot(t, snap, "network-connected")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-update")
}

// An unfinished first run reopens at the step it was on, as after a
// restart for an update.
func TestFirstRunResumesAtTheSavedStep(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-update")
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-start")
	if p := setupPrefs(t, dir); p.SetupDone || p.SetupStep != "start" {
		t.Fatalf("setup saved %+v", p)
	}
	app.Stop()
	again := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, again, "example.setup-start")
}

// The Update step's channel button switches between Stable and Nightly.
func TestFirstRunUpdateStepSwitchesTheChannel(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Update", func(s Snapshot) bool { return s.Room.ID == "example.setup-update" && roomTextHas(s, "Lane: Stable") })
	app.HandleCommand(CmdRight, time.Now())
	if d := app.Snapshot().Room.Destination; d.LauncherAction != "setup_channel" {
		t.Fatalf("right %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Nightly", func(s Snapshot) bool { return roomTextHas(s, "Lane: Nightly") })
	if p := setupPrefs(t, dir); p.UpdateChannel != "nightly" {
		t.Fatalf("channel saved as %q", p.UpdateChannel)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Stable", func(s Snapshot) bool { return roomTextHas(s, "Lane: Stable") })
}

func TestFirstRunSkipShowsTheBannerAndFinishSetupResumes(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdRight, time.Now())
	if d := app.Snapshot().Room.Destination; d.LauncherAction != "setup_skip" {
		t.Fatalf("Skip setup focus %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Home with the banner", func(s Snapshot) bool {
		return homeFamilySettled(s) && roomTextHas(s, "Setup isn't finished") && roomHit(s, "banner:1").ID != ""
	})
	if p := setupPrefs(t, dir); !p.SetupDone || !slices.Equal(p.SetupSkipped, []string{"controllers", "network", "update", "start", "systems", "folders", "ready"}) {
		t.Fatalf("Skip wrote %+v", p)
	}
	// Up from the shelf reaches the banner; its Finish setup resumes at the
	// first skipped step.
	app.HandleCommand(CmdUp, time.Now())
	snap := app.Snapshot()
	if d := snap.Room.Destination; d.LauncherAction != "setup_resume" || d.Label != "Finish setup" {
		t.Fatalf("banner %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	for _, step := range []string{"example.setup-controllers", "example.setup-update", "example.setup-start", "example.setup-systems", "example.setup-folders", "example.setup-ready"} {
		waitRoom(t, app, step)
		app.HandleCommand(CmdSelect, time.Now())
	}
	waitFor(t, app, "Home without the banner", func(s Snapshot) bool { return homeFamilySettled(s) && !roomTextHas(s, "Setup isn't finished") })
	if p := setupPrefs(t, dir); !p.SetupDone || len(p.SetupSkipped) != 0 {
		t.Fatalf("Finish after resume wrote %+v", p)
	}
}

func TestFirstRunMarkerOpensHomeAndRunSetupAgainStartsOver(t *testing.T) {
	dir := t.TempDir()
	if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{SafeAreaPct: DefaultSafeAreaPct, SetupDone: true}); err != nil {
		t.Fatal(err)
	}
	app := startFirstRun(t, dir, 1280, 720)
	waitFor(t, app, "Home", homeFamilySettled)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "setup-again", now)
	app.HandleCommand(CmdSelect, now)
	snap := waitRoom(t, app, "example.setup-controllers")
	if snap.Settings.Open {
		t.Fatal("Run setup again left Settings open")
	}
	if p := setupPrefs(t, dir); !p.SetupDone {
		t.Fatal("Run setup again cleared the marker")
	}
}

func TestKitRoomsHomeEnablesTheFirstRunGate(t *testing.T) {
	for _, tc := range []struct {
		gfx, home string
		want      bool
	}{
		{"menu-display", "rooms", true},
		{"menu-display", "library", false},
		{"sdl", "rooms", false},
	} {
		opts := Options{GFX: tc.gfx, APIBase: "http://127.0.0.1:9", Home: tc.home, HomeSet: true, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}.normalized()
		app, err := configuredTestApp(opts)
		if err != nil {
			t.Fatal(err)
		}
		if app.setup.firstRun != tc.want {
			t.Fatalf("%s %s: first run %v", tc.gfx, tc.home, app.setup.firstRun)
		}
	}
}

func TestFirstRunGateIsOffUnlessEnabled(t *testing.T) {
	app := startHomeLounge(t, &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720)
	waitFor(t, app, "Home", homeFamilySettled)
}

func TestSetupWaitsForRunningOrStartingSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy func(*App)
	}{
		{"active host session", func(a *App) { a.session.State = "active" }},
		{"starting host session", func(a *App) { a.session.State = "launching" }},
		{"starting request", func(a *App) { a.launch.Phase, a.launch.Message = "launching", "Starting the machine" }},
		{"development load", func(a *App) { a.devLoadPhase = "loading" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			app := startFirstRun(t, dir, 1280, 720)
			waitRoom(t, app, "example.setup-controllers")
			waitFor(t, app, "library loaded", func(s Snapshot) bool { return !s.Loading })
			app.mu.Lock()
			// The fake host keeps reporting idle; stop its poll and invalidate
			// an in-flight response before injecting the busy state.
			app.cancel()
			app.sessionGen++
			tc.busy(app)
			app.setup.skipped = []string{"controllers", "ready"}
			app.runSetupActionLocked("setup_continue")
			continueState, continueStatus := app.setup, app.status
			continueState.skipped = slices.Clone(app.setup.skipped)
			app.runSetupActionLocked("setup_skip")
			skipState := app.setup
			skipState.skipped = slices.Clone(app.setup.skipped)
			opened := app.openSetupStepLocked(1)
			app.runSetupAgainLocked()
			settingsStatus := app.settingsStatus
			app.mu.Unlock()
			if continueState.step != 0 || continueState.done || !slices.Equal(continueState.skipped, []string{"controllers", "ready"}) || continueStatus != setupBlockedStatus {
				t.Fatalf("blocked continue changed setup: %+v, status %q", continueState, continueStatus)
			}
			if skipState.step != 0 || skipState.done || !slices.Equal(skipState.skipped, []string{"controllers", "ready"}) {
				t.Fatalf("blocked skip changed setup: %+v", skipState)
			}
			if opened || settingsStatus != setupBlockedStatus {
				t.Fatalf("blocked open = %v, settings status = %q", opened, settingsStatus)
			}
			snap := app.Snapshot()
			if got := renderRoomLabelSource(t, snap, "nopanel-status"); got != setupBlockedStatus {
				app.mu.Lock()
				status, step, id, state, phase := app.status, app.setup.step, app.room.ID(), app.session.State, app.launch.Phase
				app.mu.Unlock()
				t.Fatalf("setup footer = %q, want %q; snapshot status=%q session=%q launch=%q room=%q; app status=%q step=%d room=%q session=%q launch=%q", got, setupBlockedStatus, snap.Status, snap.Session.State, snap.Launch.Phase, snap.Room.ID, status, step, id, state, phase)
			}
		})
	}
}

func TestSetupBlockedStatusSurvivesLibraryResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		httpStatus int
		library    string
	}{
		{"success", 0, "2 titles · All · All · Title"},
		{"failure", http.StatusInternalServerError, "Can't reach the library right now."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := newRoomHost(t)
			gate := make(chan struct{})
			arrived := make(chan struct{}, 1)
			host.mu.Lock()
			host.state, host.gamesGate, host.gamesArrived, host.gamesStatus = "launching", gate, arrived, tc.httpStatus
			host.mu.Unlock()
			t.Cleanup(func() { close(gate) })
			app := startFirstRunWithHost(t, host, t.TempDir(), 1280, 720)
			waitRoom(t, app, "example.setup-controllers")
			select {
			case <-arrived:
			case <-time.After(5 * time.Second):
				t.Fatal("library request did not arrive")
			}
			waitFor(t, app, "busy host session", func(s Snapshot) bool { return s.Session.State == "launching" })
			app.mu.Lock()
			app.runSetupActionLocked("setup_continue")
			app.mu.Unlock()
			if snap := app.Snapshot(); snap.Status != setupBlockedStatus {
				t.Fatalf("blocked status = %q", snap.Status)
			}
			// Release the real in-flight response after the warning is set.
			close(gate)
			gate = make(chan struct{}) // cleanup closes this only on success
			snap := waitFor(t, app, "library response", func(s Snapshot) bool { return !s.Loading })
			if got := renderRoomLabelSource(t, snap, "nopanel-status"); got != setupBlockedStatus {
				t.Fatalf("footer after library response = %q, want %q", got, setupBlockedStatus)
			}
			host.mu.Lock()
			host.state = "idle"
			host.mu.Unlock()
			select {
			case app.sessionKick <- struct{}{}:
			default:
			}
			snap = waitFor(t, app, "idle host session", func(s Snapshot) bool { return s.Session.State == "idle" })
			// The block is over: setup shows the library result deferred while
			// the session was busy.
			app.mu.Lock()
			library := app.libraryStatus
			app.mu.Unlock()
			if snap.Status != tc.library {
				t.Fatalf("status after idle = %q, want the library's %q", snap.Status, tc.library)
			}
			if library != tc.library {
				t.Fatalf("library status = %q, want %q", library, tc.library)
			}
			if got := renderRoomLabelSource(t, snap, "nopanel-status"); got == setupBlockedStatus {
				t.Fatalf("footer remains blocked after idle: %q", got)
			}
			if snap.Room.ID != "example.setup-controllers" {
				t.Fatalf("blocked setup advanced to %q", snap.Room.ID)
			}
		})
	}
}

func TestSetupDeferredOfflineShelfRetainsRefreshFailureNotice(t *testing.T) {
	host := newRoomHost(t)
	host.mu.Lock()
	host.state = "launching"
	host.mu.Unlock()
	app := startFirstRunWithHost(t, host, t.TempDir(), 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	waitFor(t, app, "initial library and busy session", func(s Snapshot) bool {
		return !s.Loading && len(s.Games) > 0 && s.Session.State == "launching"
	})
	host.mu.Lock()
	host.gamesStatus = http.StatusInternalServerError
	host.mu.Unlock()
	const want = "Saved. Couldn't refresh the library."
	app.mu.Lock()
	app.runSetupActionLocked("setup_continue")
	app.reloadCatalogWithNoticeLocked("Saved.")
	app.mu.Unlock()
	waitFor(t, app, "deferred offline refresh notice", func(s Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return !s.Loading && app.setup.deferredNotice == want
	})
	host.mu.Lock()
	host.state = "idle"
	host.mu.Unlock()
	select {
	case app.sessionKick <- struct{}{}:
	default:
	}
	snap := waitFor(t, app, "idle session", func(s Snapshot) bool { return s.Session.State == "idle" })
	if snap.Status != want {
		t.Fatalf("status after idle = %q, want %q", snap.Status, want)
	}
}

func TestSetupOfflineNoticeAfterIdleBeforeSnapshot(t *testing.T) {
	app := startFirstRun(t, t.TempDir(), 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	waitFor(t, app, "library loaded", func(s Snapshot) bool { return !s.Loading })
	app.mu.Lock()
	app.cancel()
	app.sessionGen++
	app.session.State = "launching"
	app.runSetupActionLocked("setup_continue")
	app.setLibraryStatusLocked(savedListOfflineCopy)
	app.session.State = "idle"
	// The refresh goroutine's notice arrives before any idle Snapshot.
	app.setLibraryRefreshNoticeLocked("Saved.")
	app.mu.Unlock()
	const want = "Saved. Couldn't refresh the library."
	if got := app.Snapshot().Status; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
}

func TestSkippingLaterStepRecordsCurrentStep(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	walkSetupToReady(t, app)
	app.mu.Lock()
	app.runSetupActionLocked("setup_skip")
	app.mu.Unlock()
	snap := waitFor(t, app, "Home with unfinished setup", func(s Snapshot) bool {
		return homeFamilySettled(s) && roomTextHas(s, "Setup isn't finished")
	})
	if p := setupPrefs(t, dir); !p.SetupDone || !slices.Equal(p.SetupSkipped, []string{"ready"}) {
		t.Fatalf("Skip on Ready wrote %+v", p)
	}
	app.HandleCommand(CmdUp, time.Now())
	if d := app.Snapshot().Room.Destination; d.LauncherAction != "setup_resume" {
		t.Fatalf("unfinished banner destination after %+v: %+v", snap.Room.ID, d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-ready")
}

func TestSetupBlockedStatusClearsWhenSessionStops(t *testing.T) {
	app := startFirstRun(t, t.TempDir(), 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.mu.Lock()
	app.session.State = "active"
	app.runSetupActionLocked("setup_continue")
	app.session.State = "idle"
	app.mu.Unlock()
	if got := renderRoomLabelSource(t, app.Snapshot(), "nopanel-status"); got == setupBlockedStatus {
		t.Fatal("setup still says to stop the machine after it stopped")
	}
}

func TestSetupWaitsForRunningOrStartingSessionPreservesLibraryStatus(t *testing.T) {
	app := newTestApp(nil, 1280, 720, 50)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.mu.Lock()
	if !app.openSetupStepLocked(0) {
		app.mu.Unlock()
		t.Fatal("could not open setup room")
	}
	app.session.State = "active"
	app.runSetupActionLocked("setup_continue")
	app.setLibraryStatusLocked("Can't reach the library right now.")
	app.mu.Unlock()

	if got := renderRoomLabelSource(t, app.Snapshot(), "nopanel-status"); got != setupBlockedStatus {
		t.Fatalf("setup footer during refresh = %q, want %q", got, setupBlockedStatus)
	}
	app.mu.Lock()
	app.session.State = "idle"
	library := app.libraryStatus
	app.mu.Unlock()
	if got := app.Snapshot().Status; got != library {
		t.Fatalf("status after session stops = %q, want the library's %q", got, library)
	}
	if library != "Can't reach the library right now." {
		t.Fatalf("library status = %q", library)
	}
}

func TestFirstRunMaximumSafeAreaRender(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.SetSafeAreaPct(maxSafeAreaPct)
	snap := waitFor(t, app, "768x432 Controls", func(s Snapshot) bool {
		return s.Room.Width == 768 && s.Room.Height == 432 && roomTextHas(s, "PICK UP A CONTROLLER")
	})
	assertSetupTextClearOfButtons(t, snap)
	writeHomeScreenshot(t, snap, "controllers-max-safe")
	app.HandleCommand(CmdRight, time.Now())
	app.mu.Lock()
	previousSession, previousStatus := app.session.State, app.status
	app.session.State = "active"
	app.runSetupActionLocked("setup_skip")
	app.mu.Unlock()
	snap = app.Snapshot()
	if got := renderRoomLabelSource(t, snap, "nopanel-status"); got != setupBlockedStatus {
		t.Fatalf("small setup footer = %q, want %q", got, setupBlockedStatus)
	}
	writeHomeScreenshot(t, snap, "controllers-blocked-max-safe")
	app.mu.Lock()
	app.session.State, app.status = previousSession, previousStatus
	app.mu.Unlock()
	app.HandleCommand(CmdLeft, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	for _, step := range []struct{ id, text string }{
		{"example.setup-update", "YOUR KIT IS UP TO DATE"},
		{"example.setup-start", "HOW DO YOU WANT TO START?"},
		{"example.setup-systems", "Can't reach the catalog"},
		{"example.setup-folders", "WHERE ARE YOUR GAMES?"},
	} {
		snap = waitFor(t, app, "768x432 "+step.id, func(s Snapshot) bool {
			return s.Room.ID == step.id && s.Room.Width == 768 && roomTextHas(s, step.text)
		})
		assertSetupTextClearOfButtons(t, snap)
		writeHomeScreenshot(t, snap, strings.TrimPrefix(step.id, "example.setup-")+"-max-safe")
		app.HandleCommand(CmdSelect, time.Now())
	}
	snap = waitFor(t, app, "768x432 Ready", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-ready" && s.Room.Width == 768 && s.Room.Height == 432 && roomTextHas(s, "Atari ST") && !roomTextHas(s, "Checking…")
	})
	assertSetupTextClearOfButtons(t, snap)
	writeHomeScreenshot(t, snap, "ready-max-safe")
}

func TestFirstRunIntermediateSafeAreaRender(t *testing.T) {
	for _, tc := range []struct {
		name string
		pct  float64
		h    int
	}{
		{"intermediate", 0.15, 504},
		{"below compact boundary", 0.085, 598},
		{"at compact boundary", 0.083, 600},
		{"above compact boundary", 0.082, 602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := startFirstRun(t, t.TempDir(), 1280, 720)
			waitRoom(t, app, "example.setup-controllers")
			app.SetSafeAreaPct(tc.pct)
			for _, step := range []struct{ id, text string }{
				{"example.setup-controllers", "PICK UP A CONTROLLER"},
				{"example.setup-update", "YOUR KIT IS UP TO DATE"},
				{"example.setup-start", "HOW DO YOU WANT TO START?"},
				{"example.setup-systems", "Can't reach the catalog"},
				{"example.setup-folders", "WHERE ARE YOUR GAMES?"},
			} {
				snap := waitFor(t, app, step.id, func(s Snapshot) bool {
					return s.Room.ID == step.id && s.Room.Height == tc.h && roomTextHas(s, step.text)
				})
				assertSetupTextClearOfButtons(t, snap)
				app.HandleCommand(CmdSelect, time.Now())
			}
			snap := waitFor(t, app, "Ready", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-ready" && s.Room.Height == tc.h && roomTextHas(s, "Atari ST") && !roomTextHas(s, "Checking…")
			})
			assertSetupTextClearOfButtons(t, snap)
		})
	}
}

// walkSetupToFolders goes from Controls to the games folders on the guided
// path, with a network address so the Network step stays out of the way.
func walkSetupToFolders(t *testing.T, app *App) {
	t.Helper()
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.0.2.7" })
	for _, step := range []string{"example.setup-controllers", "example.setup-update", "example.setup-start", "example.setup-systems"} {
		waitRoom(t, app, step)
		app.HandleCommand(CmdSelect, time.Now())
	}
}

// walkSetupToReady goes from Controls to Ready on the guided path.
func walkSetupToReady(t *testing.T, app *App) {
	t.Helper()
	for _, step := range []string{"example.setup-controllers", "example.setup-update", "example.setup-start", "example.setup-systems", "example.setup-folders"} {
		waitRoom(t, app, step)
		app.HandleCommand(CmdSelect, time.Now())
	}
	waitRoom(t, app, "example.setup-ready")
}

func assertSetupTextClearOfButtons(t *testing.T, snap Snapshot) {
	t.Helper()
	if len(snap.Room.Frame.Hits) == 0 {
		t.Fatal("setup buttons have no hit regions")
	}
	for _, op := range snap.Room.Frame.Ops {
		if op.Kind != rooms.OpText {
			continue
		}
		switch op.Text {
		case "Continue", "Skip setup", "Skip for now", "Choose folders", "Finish", "Back", "Continue with keyboard", "▶",
			"Continue offline", "Get me playing", "Set up myself", "Lane: Stable", "Lane: Nightly", "Update kit software",
			"Try again", "Skip", "Carry on", "Installing…":
			continue
		}
		// Pick your systems' first button counts what it installs.
		if strings.HasPrefix(op.Text, "Install ") {
			continue
		}
		width := gfx.MeasureTextWeight(op.Text, op.Size, op.Face)
		if op.MaxW > 0 && width > op.MaxW {
			width = op.MaxW
		}
		x := op.X
		if op.Align == "right" && op.MaxW > 0 {
			x += float32(op.MaxW - width)
		}
		for _, hit := range snap.Room.Frame.Hits {
			if !strings.HasPrefix(hit.ID, "button:") {
				continue
			}
			if x < hit.X+hit.W && x+float32(width) > hit.X && op.Y < hit.Y+hit.H && op.Y+float32(gfx.TextHeightWeight(op.Size, op.Face)) > hit.Y {
				t.Errorf("text %q overlaps button %q", op.Text, hit.ID)
			}
		}
	}
}

func TestFirstRunNativeRender(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1152, 648}, {1024, 600}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			dir := t.TempDir()
			retroTheme := theme.Retro()
			app := startFirstRunThemed(t, newRoomHost(t), dir, size.w, size.h, &retroTheme)
			writeHomeScreenshot(t, waitFor(t, app, "Controllers waiting", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-controllers" && roomTextHas(s, "PICK UP A CONTROLLER")
			}), "controllers-waiting")
			app.SetPadInfo(7, PadInfo{Name: "Xbox 360 Controller", GUID: "030000005e0400008e02000014010000", Vendor: 0x045e, Product: 0x028e,
				Family: gfx.PromptXbox, Recognised: true, Player: 1})
			app.NotePadButton(7, remoteinput.ButtonA, true)
			writeHomeScreenshot(t, waitFor(t, app, "Controllers found", func(s Snapshot) bool { return roomTextHas(s, "PLAYER 1 IS READY") }), "controllers-found")
			app.NotePadButton(7, remoteinput.ButtonA, false)
			app.mu.Lock()
			app.dropPadInfoLocked(7)
			app.mu.Unlock()
			waitFor(t, app, "Controllers waiting again", func(s Snapshot) bool { return roomTextHas(s, "PICK UP A CONTROLLER") })
			app.HandleCommand(CmdSelect, time.Now())
			writeHomeScreenshot(t, waitFor(t, app, "Update", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-update" && roomTextHas(s, "YOUR KIT IS UP TO DATE")
			}), "update")
			app.HandleCommand(CmdSelect, time.Now())
			writeHomeScreenshot(t, waitRoom(t, app, "example.setup-start"), "start")
			app.HandleCommand(CmdSelect, time.Now())
			writeHomeScreenshot(t, waitFor(t, app, "Systems", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-systems" && roomTextHas(s, "Can't reach the catalog")
			}), "systems")
			app.HandleCommand(CmdSelect, time.Now())
			writeHomeScreenshot(t, waitRoom(t, app, "example.setup-folders"), "folders")
			app.HandleCommand(CmdSelect, time.Now())
			waitRoom(t, app, "example.setup-ready")
			snap := waitFor(t, app, "Ready rows", func(s Snapshot) bool { return roomTextHas(s, "Atari ST") && !roomTextHas(s, "Checking…") })
			writeHomeScreenshot(t, snap, "ready")
			for _, back := range []string{"example.setup-folders", "example.setup-systems", "example.setup-start", "example.setup-update", "example.setup-controllers"} {
				app.HandleCommand(CmdBack, time.Now())
				waitRoom(t, app, back)
			}
			app.HandleCommand(CmdRight, time.Now())
			app.HandleCommand(CmdSelect, time.Now())
			snap = waitFor(t, app, "Home with the banner", func(s Snapshot) bool {
				return homeFamilySettled(s) && roomTextHas(s, "Setup isn't finished") && roomHit(s, "banner:1").ID != ""
			})
			writeHomeScreenshot(t, snap, "setup-skipped")
		})
	}
}

func TestFirstRunHomeCommandStaysInSetup(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	walkSetupToReady(t, app)
	// The Home command (GUIDE, h, long-press B) keeps setup open on its
	// current step until it is finished or skipped.
	app.HandleCommand(CmdHome, time.Now())
	waitRoom(t, app, "example.setup-ready")
	if p, err := loadTenfootPrefs(filepath.Join(dir, "tenfoot.json")); err == nil && p.SetupDone {
		t.Fatal("leaving for Home wrote the marker")
	}
}

func TestSkippingRunSetupAgainKeepsTheFinishedSetup(t *testing.T) {
	dir := t.TempDir()
	if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{SafeAreaPct: DefaultSafeAreaPct, SetupDone: true}); err != nil {
		t.Fatal(err)
	}
	app := startFirstRun(t, dir, 1280, 720)
	waitFor(t, app, "Home", homeFamilySettled)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "setup-again", now)
	app.HandleCommand(CmdSelect, now)
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdRight, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	snap := waitFor(t, app, "Home", homeFamilySettled)
	if roomTextHas(snap, "Setup isn't finished") {
		t.Fatal("skipping Run setup again brought the banner back")
	}
	if p := setupPrefs(t, dir); !p.SetupDone || len(p.SetupSkipped) != 0 {
		t.Fatalf("prefs %+v", p)
	}
}

func TestLibraryStatusOutsideSetupRemainsImmediate(t *testing.T) {
	app := &App{status: "previous"}
	app.setLibraryStatusLocked("library updated")
	if app.status != "library updated" || app.setup.deferredNotice != "" {
		t.Fatalf("status = %q, deferred = %q", app.status, app.setup.deferredNotice)
	}
}

// The Controllers step shows the attached pad, Swap A / B changes Player
// 1's saved profile, and Controller settings opens over the step and Back
// returns to it.
func TestFirstRunControllersStepActions(t *testing.T) {
	dir := t.TempDir()
	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.SetPadInfo(7, PadInfo{Name: "Xbox 360 Controller", GUID: testPadGUID, Vendor: 0x045e, Product: 0x028e,
		Family: gfx.PromptXbox, Recognised: true, Player: 1})
	app.AttachInput(InputGamepad, 7)
	waitFor(t, app, "Controllers found", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-controllers" && roomTextHas(s, "PLAYER 1 IS READY") && roomTextHas(s, "buttons as printed")
	})
	app.NotePadButton(7, remoteinput.ButtonY, true)
	waitFor(t, app, "Y pressed", func(s Snapshot) bool {
		return roomTextHas(s, string(gfx.PromptRune(gfx.PromptXbox, gfx.PromptNorth))+" pressed")
	})
	app.NotePadButton(7, remoteinput.ButtonY, false)

	app.HandleCommand(CmdRight, time.Now())
	if d := app.Snapshot().Room.Destination; d.LauncherAction != "setup_swap_ab" {
		t.Fatalf("right %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "swapped", func(s Snapshot) bool { return roomTextHas(s, "A and B swapped") && roomTextHas(s, "Swap A / B: on") })
	if p := setupPrefs(t, dir); p.Controllers[testPadGUID].Preset != inputmap.PresetSwapAB {
		t.Fatalf("Swap A / B saved %+v", p.Controllers)
	}

	app.HandleCommand(CmdRight, time.Now())
	if d := app.Snapshot().Room.Destination; d.LauncherAction != "controllers" {
		t.Fatalf("right twice %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	if snap := app.Snapshot(); !snap.Controllers.Open || !snap.Controllers.SwapAB {
		t.Fatalf("Controller settings did not open on the swapped pad: %+v", snap.Controllers)
	}
	app.HandleCommand(CmdBack, time.Now())
	snap := app.Snapshot()
	if snap.Controllers.Open || snap.Settings.Open || snap.Room.ID != "example.setup-controllers" {
		t.Fatalf("Back from Controller settings left controllers=%v settings=%v room=%q", snap.Controllers.Open, snap.Settings.Open, snap.Room.ID)
	}
}

func TestFirstRunControllerPromptsFollowSavedManualBindings(t *testing.T) {
	dir := t.TempDir()
	if err := saveTenfootPrefs(filepath.Join(dir, "tenfoot.json"), tenfootPrefs{
		SafeAreaPct: DefaultSafeAreaPct,
		Controllers: map[string]inputmap.Profile{testPadGUID: {Bindings: map[string]string{
			"a": "x", "x": "a", "b": "y", "y": "b",
		}}},
	}); err != nil {
		t.Fatal(err)
	}

	app := startFirstRun(t, dir, 1280, 720)
	waitRoom(t, app, "example.setup-controllers")
	app.SetPadInfo(7, PadInfo{Name: "Xbox 360 Controller", GUID: testPadGUID, Vendor: 0x045e, Product: 0x028e,
		Family: gfx.PromptXbox, Recognised: true, Player: 1})
	app.AttachInput(InputGamepad, 7)

	wantFooter := []string{string(gfx.PromptRune(gfx.PromptXbox, gfx.PromptWest)), "Choose",
		string(gfx.PromptRune(gfx.PromptXbox, gfx.PromptNorth)), "Back"}
	snap := waitFor(t, app, "saved controller mapping", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-controllers" && roomTextRun(s, wantFooter...) && roomTextHas(s, "custom button mapping")
	})
	if !roomTextHas(snap, "Wired  ·  Xbox layout  ·  custom button mapping") {
		t.Fatal("controller description still claims the printed layout")
	}
}

func TestFirstRunControllersTestedBadge(t *testing.T) {
	for _, tc := range []struct {
		name string
		safe float64
	}{
		{"full-1280x720", 0},
		{"max-safe-area", maxSafeAreaPct},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := startFirstRun(t, t.TempDir(), 1280, 720)
			if tc.safe > 0 {
				app.SetSafeAreaPct(tc.safe)
			}
			waitRoom(t, app, "example.setup-controllers")
			app.SetPadInfo(7, PadInfo{
				Name: "USB gamepad", GUID: "0300cb231f08000001e4000010010000",
				Vendor: 0x081f, Product: 0xe401, Family: gfx.PromptGeneric, Recognised: true, Tested: true, Player: 1,
			})
			app.AttachInput(InputGamepad, 7)
			snap := waitFor(t, app, "tested controller badge", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-controllers" && roomTextHas(s, "PLAYER 1 IS READY") && roomTextHas(s, "TESTED")
			})

			var nameOp, testedOp rooms.Op
			for _, op := range snap.Room.Frame.Ops {
				if op.Kind != rooms.OpText {
					continue
				}
				switch op.Text {
				case "USB gamepad":
					nameOp = op
				case "TESTED":
					testedOp = op
				}
			}
			if nameOp.Text == "" || testedOp.Text == "" {
				t.Fatalf("missing name (%q) or Tested (%q) op", nameOp.Text, testedOp.Text)
			}
			testedW := float32(gfx.MeasureTextWeight(testedOp.Text, testedOp.Size, testedOp.Face))
			testedH := float32(gfx.TextHeightWeight(testedOp.Size, testedOp.Face))
			if testedOp.X <= nameOp.X || testedOp.X < 0 || testedOp.X+testedW > float32(snap.Room.Width) ||
				testedOp.Y < 0 || testedOp.Y+testedH > float32(snap.Room.Height) {
				t.Fatalf("Tested op %+v out of bounds relative to %+v in %dx%d", testedOp, nameOp, snap.Room.Width, snap.Room.Height)
			}
			for _, hit := range snap.Room.Frame.Hits {
				if testedOp.X < hit.X+hit.W && testedOp.X+testedW > hit.X &&
					testedOp.Y < hit.Y+hit.H && testedOp.Y+testedH > hit.Y {
					t.Errorf("Tested text %+v overlaps button %+v", testedOp, hit)
				}
			}

			app.DetachInput(InputGamepad, 7)
			app.SetPadInfo(9, PadInfo{
				Name: "Xbox 360 Controller", GUID: testPadGUID,
				Vendor: 0x045e, Product: 0x028e, Family: gfx.PromptXbox, Recognised: true, Player: 1,
			})
			app.AttachInput(InputGamepad, 9)
			waitFor(t, app, "untested controller clears badge", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-controllers" && roomTextHas(s, "Xbox 360 Controller") && !roomTextHas(s, "TESTED")
			})
		})
	}
}

// roomTextRun reports whether the room drew texts, in order, as consecutive
// text ops: the setup footer draws each prompt glyph apart from its words.
func roomTextRun(s Snapshot, texts ...string) bool {
	var ops []string
	for _, op := range s.Room.Frame.Ops {
		if op.Kind == rooms.OpText {
			ops = append(ops, op.Text)
		}
	}
	for i := 0; i+len(texts) <= len(ops); i++ {
		match := true
		for j, text := range texts {
			if ops[i+j] != text {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
