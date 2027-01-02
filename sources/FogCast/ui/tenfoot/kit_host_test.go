package tenfoot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestKitHostUsesUnpairedHostInventoryInsteadOfEmbeddedCatalog(t *testing.T) {
	id := strings.Repeat("a", 64)
	pkg := localcores.Core{PackageID: id, CoreID: "fes.pong", Name: "Pong", Launchable: true}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/kit/local-cores" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-FogCast-Target-ID") != "" {
			t.Error("local host request carried launcher pairing credentials")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"cores": []localcores.Core{pkg}})
	}))
	defer host.Close()
	app, err := configuredTestApp(Options{
		GFX: "menu-display", KitHost: true, APIBase: host.URL,
		APIToken: "paired-token", TargetID: "paired-target",
		PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json"), Width: 1280, Height: 720,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Stop()
	if app.client.paired {
		t.Fatal("kit host was treated as paired or replaced by an embedded catalog")
	}
	cores, err := app.localCores.List(t.Context())
	if err != nil || len(cores) != 1 || cores[0].PackageID != id || cores[0].CoreID != "fes.pong" {
		t.Fatalf("host inventory = %+v, err = %v", cores, err)
	}
}

func TestKitHostStartupAndActiveSessionHoldDisplay(t *testing.T) {
	var available atomic.Bool
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/kit/local-cores":
			_, _ = w.Write([]byte(`{"cores":[]}`))
		case "/api/v1/session":
			if !available.Load() {
				http.Error(w, "starting", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"state":"idle"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer host.Close()
	app, err := configuredTestApp(Options{GFX: "menu-display", KitHost: true, APIBase: host.URL, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Stop()
	app.fetchSession(t.Context())
	if snap := app.Snapshot(); !snap.HostPresentsPaused || !snap.HostLateAdopt {
		t.Fatal("unavailable host allowed startup presentation")
	}
	if !app.HandlePlayHIDScancode("a", 4, true, time.Now()) {
		t.Fatal("unavailable host allowed startup input")
	}
	available.Store(true)
	app.fetchSession(t.Context())
	if app.Snapshot().HostPresentsPaused {
		t.Fatal("confirmed idle session kept startup display paused")
	}
	app.mu.Lock()
	app.session.State = "active"
	app.mu.Unlock()
	if snap := app.Snapshot(); !snap.HostPresentsPaused || !snap.HostLateAdopt {
		t.Fatal("active host session allowed presentation over machine pixels")
	}
	app.mu.Lock()
	app.sessionDisplay = protocol.SessionDisplayShown
	app.mu.Unlock()
	if app.Snapshot().HostPresentsPaused {
		t.Fatal("visible session plane did not allow presentation")
	}
}

func TestKitHostStartupWaitsForMenuBeforeOpeningHome(t *testing.T) {
	state := ""
	client := &http.Client{Transport: kitHostSessionTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/session" || state == "" {
			return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE"}}`), nil
		}
		return kitHostResponse(r, http.StatusOK, `{"state":"`+state+`"}`), nil
	})}
	app := newTestApp(NewClient("http://kit-host.invalid", client), 1280, 720)
	app.roomBudget = rooms.DefaultBudget()
	defer app.Stop()
	app.kitHost, app.hostPresentsPaused, app.hostAwaitStatus = true, true, true
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex([]rooms.Pack{testRoomPack(t, "main-menu", spinningRoomScript)}), "")
	app.SetHomeRoom("main-menu")
	app.showHomeLocked()
	for _, state = range []string{"", "launching", "active", "stopping"} {
		app.fetchSession(t.Context())
		app.tickRoomLocked(time.Now().Add(30 * time.Second))
		if app.room != nil || !app.roomStartup.until.IsZero() || app.homeRecovery.reopens != 0 {
			t.Fatalf("hidden Home ran with host state %q", state)
		}
	}
	state = "idle"
	ready := time.Now()
	app.fetchSession(t.Context())
	if !app.rootHomeLocked() || app.roomStartup.until.Before(ready.Add(roomStartupGrace)) {
		t.Fatal("first idle session did not start Home with a full retry window")
	}
	app.tickRoomLocked(time.Now())
	if !app.startupRetryPendingLocked() || !errors.Is(app.room.Err(), rooms.ErrBudget) {
		t.Fatalf("first visible timeout did not enter startup recovery: %+v", app.roomStartup)
	}
	first := app.roomStartup
	app.fetchSession(t.Context())
	if app.roomStartup != first {
		t.Fatal("a later session poll restarted Home or extended its deadline")
	}
}

func TestKitHostMenuBecomesReadyWhenHostSessionIsIdleWithoutTargetID(t *testing.T) {
	var available atomic.Bool
	httpClient := &http.Client{Transport: kitHostSessionTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/session":
			if !available.Load() {
				return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE","message":"host session starting"}}`), nil
			}
			return kitHostResponse(r, http.StatusOK, `{"state":"idle"}`), nil
		case "/api/v1/health":
			if !available.Load() {
				return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE","message":"target health starting"}}`), nil
			}
			return kitHostResponse(r, http.StatusOK, `{"ready":true,"target":{"reachable":true,"ready":true,"connection":{"state":"connected"}}}`), nil
		case "/api/v1/status":
			return kitHostResponse(r, http.StatusOK, `{"state":"idle"}`), nil
		default:
			return kitHostResponse(r, http.StatusNotFound, "not found"), nil
		}
	})}

	readyFile := filepath.Join(t.TempDir(), "launcher-ready.json")
	t.Setenv("FES_SOFTWARE_READY_FILE", readyFile)
	t.Setenv("FES_SOFTWARE_BUNDLE_ID", "test-bundle")
	app := newTestApp(NewClient("http://kit-host.invalid", httpClient), 1280, 720)
	app.kitHost, app.hostPresentsPaused, app.hostAwaitStatus = true, true, true
	logs := make(chan string, 16)
	app.kitMenuReadyLogf = func(format string, args ...any) { logs <- fmt.Sprintf(format, args...) }
	defer app.Stop()
	rec := &recordingMenu{}
	dev, err := gfx.NewMenuDisplayWithPresenter(rec)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	dev.SetChangeDriven(true)
	app.SetMenuDisplay(dev)
	diagCtx, stopDiagnostics := context.WithCancel(t.Context())
	defer stopDiagnostics()
	go app.pollKitMenuReadiness(diagCtx)
	if line := awaitKitMenuReadinessLog(t, logs, "host_session_seen=false", "host_health_seen=false", "host_await_status=true", "host_presents_paused=true", "runtime_status_known=false"); !strings.Contains(line, "elapsed=") {
		t.Fatalf("startup diagnostic omitted elapsed time: %s", line)
	}
	var hold presentHold

	// The host cannot prove that HDMI is idle while its session endpoint is
	// unavailable, so the initial display frame is suppressed and readiness stays off.
	app.fetchSession(t.Context())
	awaitKitMenuReadinessLog(t, logs, "host_session_error=", "503 TARGET_UNAVAILABLE")
	app.fetchHealth(t.Context())
	awaitKitMenuReadinessLog(t, logs, "host_health_error=", "503 TARGET_UNAVAILABLE")
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); !skip || err != nil {
		t.Fatalf("unavailable host session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	if readiness := dev.ReadinessDiagnostic(); readiness.Ready || readiness.HasPresented {
		t.Fatalf("unavailable host session produced menu readiness: %+v", readiness)
	}
	if _, err := os.Stat(readyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unavailable agent wrote launcher readiness: %v", err)
	}

	// A late session observation establishes idle. The kit host needs no
	// target ID to resume menu presentation; target ID is outside this predicate.
	available.Store(true)
	app.fetchSession(t.Context())
	app.fetchHealth(t.Context())
	app.mu.Lock()
	targetID := app.health.Connection.TargetID
	app.mu.Unlock()
	if targetID != "" {
		t.Fatalf("offline fixture unexpectedly supplied a target ID: %q", targetID)
	}
	if snap := app.Snapshot(); snap.HostPresentsPaused || snap.HostLateAdopt {
		t.Fatalf("confirmed idle session left the menu held: %+v", snap)
	}
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); skip || err != nil {
		t.Fatalf("confirmed idle session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	ctx, cancel := context.WithTimeout(t.Context(), testwait.Timeout)
	defer cancel()
	if err := dev.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	readiness := dev.ReadinessDiagnostic()
	if !readiness.Ready || !readiness.HasPresented || !readiness.StatusKnown || !readiness.Available || readiness.Generation != readiness.PresentedGen || readiness.LastErr != "" {
		t.Fatalf("idle menu did not satisfy readiness: %+v", readiness)
	}
	data, err := os.ReadFile(readyFile)
	if err != nil || !strings.Contains(string(data), `"bundle_id":"test-bundle"`) {
		t.Fatalf("launcher readiness file %q, err=%v", data, err)
	}
}

func TestKitHostNeverReportsMenuReadyWhenSessionEndpointStaysUnavailable(t *testing.T) {
	httpClient := &http.Client{Transport: kitHostSessionTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/session":
			return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE","message":"agent unavailable"}}`), nil
		case "/api/v1/health":
			return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE","message":"target unavailable"}}`), nil
		case "/api/v1/status":
			return kitHostResponse(r, http.StatusOK, `{"state":"idle"}`), nil
		default:
			return kitHostResponse(r, http.StatusNotFound, "not found"), nil
		}
	})}

	readyFile := filepath.Join(t.TempDir(), "launcher-ready.json")
	t.Setenv("FES_SOFTWARE_READY_FILE", readyFile)
	t.Setenv("FES_SOFTWARE_BUNDLE_ID", "test-bundle")
	app := newTestApp(NewClient("http://kit-host.invalid", httpClient), 1280, 720)
	app.kitHost, app.hostPresentsPaused, app.hostAwaitStatus = true, true, true
	logs := make(chan string, 16)
	app.kitMenuReadyLogf = func(format string, args ...any) { logs <- fmt.Sprintf(format, args...) }
	defer app.Stop()
	rec := &recordingMenu{}
	dev, err := gfx.NewMenuDisplayWithPresenter(rec)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	dev.SetChangeDriven(true)
	app.SetMenuDisplay(dev)
	diagCtx, stopDiagnostics := context.WithCancel(t.Context())
	defer stopDiagnostics()
	go app.pollKitMenuReadiness(diagCtx)
	if line := awaitKitMenuReadinessLog(t, logs, "host_session_seen=false", "host_health_seen=false", "host_await_status=true", "host_presents_paused=true", "runtime_status_known=false"); !strings.Contains(line, "elapsed=") {
		t.Fatalf("startup diagnostic omitted elapsed time: %s", line)
	}
	var hold presentHold

	app.fetchSession(t.Context())
	awaitKitMenuReadinessLog(t, logs, "host_session_error=", "503 TARGET_UNAVAILABLE")
	app.fetchHealth(t.Context())
	awaitKitMenuReadinessLog(t, logs, "host_health_error=", "503 TARGET_UNAVAILABLE")
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); !skip || err != nil {
		t.Fatalf("unavailable host session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	readiness := dev.ReadinessDiagnostic()
	if readiness.Ready || readiness.HasPresented || readiness.LastErr != "" {
		t.Fatalf("stuck startup reported readiness or presented a frame: %+v", readiness)
	}
	if calls, _, _ := rec.snapshot(); calls != 0 {
		t.Fatalf("stuck startup presented %d frames", calls)
	}
	if _, err := os.Stat(readyFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stuck startup wrote launcher readiness: %v", err)
	}
}

type kitHostSessionTransport func(*http.Request) (*http.Response, error)

func (f kitHostSessionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func kitHostResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: request,
	}
}

func awaitKitMenuReadinessLog(t *testing.T, logs <-chan string, fragments ...string) string {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	var observed []string
	for {
		select {
		case line := <-logs:
			observed = append(observed, line)
			matched := true
			for _, fragment := range fragments {
				if !strings.Contains(line, fragment) {
					matched = false
					break
				}
			}
			if matched {
				return line
			}
		case <-deadline.C:
			t.Fatalf("no readiness diagnostic contained %q; observed %q", fragments, observed)
		}
	}
}

func TestKitHostStartupAndActiveSessionDoNotPresentOverGame(t *testing.T) {
	rec := &recordingMenu{}
	dev, err := gfx.NewMenuDisplayWithPresenter(rec)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	dev.SetChangeDriven(true)
	app := newTestApp(nil, 1280, 720)
	defer app.Stop()
	app.SetMenuDisplay(dev)
	app.kitHost, app.hostPresentsPaused, app.hostAwaitStatus = true, true, true
	var hold presentHold
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); !skip || err != nil {
		t.Fatalf("unknown startup session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	if calls, _, _ := rec.snapshot(); calls != 0 {
		t.Fatalf("unknown session presented %d frames", calls)
	}
	app.mu.Lock()
	app.hostAwaitStatus, app.hostPresentsPaused = false, false
	app.mu.Unlock()
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); skip || err != nil {
		t.Fatalf("confirmed idle session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	ctx, cancel := context.WithTimeout(context.Background(), testwait.Timeout)
	defer cancel()
	if err := dev.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	before, _, _ := rec.snapshot()
	if before != 1 {
		t.Fatalf("idle presented %d frames, want 1", before)
	}
	app.mu.Lock()
	app.session.State = "active"
	app.mu.Unlock()
	if skip, err := hold.skip(t.Context(), dev, app.Snapshot()); !skip || err != nil {
		t.Fatalf("active session: skip=%v err=%v", skip, err)
	}
	dev.Present()
	if calls, _, _ := rec.snapshot(); calls != before {
		t.Fatalf("active session presented %d extra frames", calls-before)
	}
}

func TestKitHostWaitsForDisplayHandoffBeforeLaunching(t *testing.T) {
	var launches atomic.Int32
	eventSeen := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/debug/ui-events":
			_, _ = io.WriteString(w, `{"count":1}`)
			select {
			case eventSeen <- struct{}{}:
			default:
			}
		case "/api/v1/session/launch":
			launches.Add(1)
			http.Error(w, "unexpected launch", http.StatusInternalServerError)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.menuDisplay = &gfx.MenuDisplay{}
	app.mu.Lock()
	app.startLaunchGameLocked(hostclient.Game{ID: "game", Title: "Game", State: "available", RootOnline: true, Launchable: true})
	app.mu.Unlock()
	// Telemetry may arrive while display handoff is pending. Wait for it so
	// that legitimate UI traffic cannot be mistaken for an early launch.
	select {
	case <-eventSeen:
	case <-time.After(testwait.Timeout):
		t.Fatal("launch telemetry did not arrive")
	}
	if !app.Snapshot().HostPresentsPaused || launches.Load() != 0 {
		t.Fatal("host launch was not held for the display")
	}
	app.completeHostLaunchHandoff(errors.New("display unavailable"))
	if launches.Load() != 0 || app.Snapshot().HostPresentsPaused || app.Snapshot().Launch.Phase != "error" {
		t.Fatal("failed display handoff did not abort the launch")
	}
}

func TestKitHostLostLaunchReplyWaitsForHostStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/session/launch" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if r.URL.Path == "/api/v1/session" {
			_, _ = w.Write([]byte(`{"state":"idle"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.menuDisplay = &gfx.MenuDisplay{}
	app.mu.Lock()
	app.startLaunchGameLocked(hostclient.Game{ID: "game", Title: "Game", State: "available", RootOnline: true, Launchable: true})
	app.mu.Unlock()
	app.completeHostLaunchHandoff(nil)
	deadline := time.Now().Add(testwait.Timeout)
	for app.Snapshot().Launch.Phase == "launching" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !app.Snapshot().HostPresentsPaused {
		t.Fatal("lost launch reply resumed presents before reconciliation")
	}
	app.fetchSession(context.Background())
	if app.Snapshot().HostPresentsPaused {
		t.Fatal("confirmed idle session did not resume presents")
	}
}

func TestKitHostPreparesCartridgeBeforeLaunchingHostEntry(t *testing.T) {
	packageID := strings.Repeat("b", 64)
	started := make(chan struct{})
	release := make(chan struct{})
	launched := make(chan string, 1)
	var prepares atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/local-core-entry":
			var req struct {
				PackageIDs []string `json:"package_ids"`
				GameID     string   `json:"game_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.PackageIDs[0] != packageID || req.GameID != "cartridge" {
				t.Errorf("preparation request = %+v", req)
			}
			prepares.Add(1)
			close(started)
			<-release
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "fes.sms", PackageID: packageID})
		case "/api/v1/games/prepared":
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Game", State: "available", RootOnline: true, Launchable: true})
		case "/api/v1/session/launch":
			var req struct {
				GameID string `json:"game_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			launched <- req.GameID
			_, _ = w.Write([]byte(`{"state":"active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.mu.Lock()
	app.startKitHostEntryLocked([]string{packageID}, "cartridge", "Game", false, false, protocol.KitHostModel{})
	app.mu.Unlock()
	select {
	case <-started:
	case <-time.After(testwait.Timeout):
		t.Fatal("host preparation did not start")
	}
	app.mu.Lock()
	app.startKitHostEntryLocked([]string{packageID}, "cartridge", "Game", false, false, protocol.KitHostModel{})
	app.mu.Unlock()
	close(release)
	select {
	case gameID := <-launched:
		if gameID != "prepared" || prepares.Load() != 1 {
			t.Fatalf("launched %q after %d preparations", gameID, prepares.Load())
		}
	case <-time.After(testwait.Timeout):
		t.Fatal("prepared host entry was not launched")
	}
}

// A disc is copied to the kit before its entry is made, with the progress in
// the menu's status line.
func TestKitHostCopiesTheDiscBeforeItsEntry(t *testing.T) {
	var mu sync.Mutex
	var order []string
	note := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, step)
	}
	release, launched := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/session/disc":
			_, _ = w.Write([]byte(`{"game_id":"cd32-disc","done_bytes":42,"total_bytes":100}`))
		case "POST /api/v1/session/disc":
			note("disc")
			<-release
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/v1/library/local-core-entry":
			note("entry")
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "fes.amiga-cd32", PackageID: strings.Repeat("b", 64)})
		case "GET /api/v1/games/prepared":
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Game", State: "available", RootOnline: true, Launchable: true})
		case "POST /api/v1/session/launch":
			note("launch")
			_, _ = w.Write([]byte(`{"state":"active"}`))
			close(launched)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.mu.Lock()
	app.startKitHostEntryLocked([]string{strings.Repeat("b", 64)}, "cd32-disc", "Disc", true, false, protocol.KitHostModel{})
	app.mu.Unlock()
	status := ""
	for deadline := time.Now().Add(testwait.Timeout); !strings.Contains(status, "42%") && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		app.mu.Lock()
		status = app.status
		app.mu.Unlock()
	}
	if !strings.Contains(status, "42%") {
		t.Errorf("status %q shows no progress", status)
	}
	close(release)
	select {
	case <-launched:
	case <-time.After(testwait.Timeout):
		t.Fatal("the disc was not launched")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, []string{"disc", "entry", "launch"}) {
		t.Errorf("order %v", order)
	}
}

func TestKitHostReattachedTitleLookupDoesNotBlockOrOverwriteReplacement(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstResponded := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/games/first":
			close(firstStarted)
			<-releaseFirst
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "first", Title: "Old title"})
			close(firstResponded)
		case "/api/v1/games/second":
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "second", Title: "Current title"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.mu.Lock()
	app.applySessionLocked(hostclient.SessionResult{ID: "first-session", State: "active", GameID: "first"})
	app.mu.Unlock()
	select {
	case <-firstStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("title lookup did not start")
	}
	// The first lookup remains blocked while the replacement is installed.
	app.mu.Lock()
	app.applySessionLocked(hostclient.SessionResult{ID: "second-session", State: "active", GameID: "second"})
	app.mu.Unlock()
	deadline := time.Now().Add(testwait.Timeout)
	for app.Snapshot().Session.Title != "Current title" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := app.Snapshot().Session.Title; got != "Current title" {
		t.Fatalf("replacement title = %q", got)
	}
	close(releaseFirst)
	select {
	case <-firstResponded:
	case <-time.After(testwait.Timeout):
		t.Fatal("stale lookup did not return")
	}
	// Give the client goroutine an opportunity to process the late response.
	time.Sleep(20 * time.Millisecond)
	if got := app.Snapshot().Session.Title; got != "Current title" {
		t.Fatalf("stale lookup overwrote replacement title: %q", got)
	}
}

func TestKitHostReattachedTitleRetriesAfterHostFailure(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "game", Title: "Cartridge"})
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	session := hostclient.SessionResult{ID: "session", State: "active", GameID: "game"}
	app.mu.Lock()
	app.applySessionLocked(session)
	app.mu.Unlock()
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		finished := !app.sessionTitlePending && !app.sessionTitleNext.IsZero()
		app.mu.Unlock()
		if finished {
			break
		}
		time.Sleep(time.Millisecond)
	}
	app.mu.Lock()
	if app.sessionTitlePending || app.sessionTitleNext.IsZero() {
		app.mu.Unlock()
		t.Fatal("failed lookup did not schedule a retry")
	}
	app.sessionTitleNext = time.Time{}
	app.applySessionLocked(session)
	app.mu.Unlock()
	for app.Snapshot().Session.Title != "Cartridge" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := app.Snapshot().Session.Title; got != "Cartridge" || requests.Load() != 2 {
		t.Fatalf("title=%q requests=%d", got, requests.Load())
	}
}

func TestKitHostReattachedSessionWithoutGameIDDoesNotInventTitle(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.kitHost = true
	app.mu.Lock()
	app.applySessionLocked(hostclient.SessionResult{ID: "session", State: "active"})
	pending := app.sessionTitlePending
	app.mu.Unlock()
	if title := app.Snapshot().Session.Title; title != "" || pending || requests.Load() != 0 {
		t.Fatalf("title=%q pending=%v requests=%d", title, pending, requests.Load())
	}
}

func TestKitHostReattachesAfterHostAndLauncherRestart(t *testing.T) {
	var available atomic.Bool
	var stops atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session":
			if !available.Load() {
				http.Error(w, "host restarting", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"id":"session-1","state":"active","target":"kit","target_id":"kit-1","core_package":{"package_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","generation":7}}`))
		case "/api/v1/session/stop":
			stops.Add(1)
			_, _ = w.Write([]byte(`{"state":"idle"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer host.Close()
	newLauncher := func() *App {
		app, err := configuredTestApp(Options{GFX: "menu-display", KitHost: true, APIBase: host.URL, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	assertAttached := func(app *App) {
		t.Helper()
		app.fetchSession(t.Context())
		app.mu.Lock()
		session := app.session
		waiting := app.hostAwaitStatus
		app.mu.Unlock()
		if waiting || session.State != "active" || session.ID != "session-1" || !packageStopIdentity(session) || !app.Snapshot().HostPresentsPaused {
			t.Fatalf("session not safely reattached: %+v waiting=%v", session, waiting)
		}
	}
	available.Store(true)
	app := newLauncher()
	assertAttached(app)
	available.Store(false)
	app.fetchSession(t.Context())
	if app.Snapshot().Session.State != "active" || !app.Snapshot().HostPresentsPaused {
		t.Fatal("host outage discarded the running session or resumed display")
	}
	available.Store(true)
	assertAttached(app)
	app.Stop()
	newApp := newLauncher()
	defer newApp.Stop()
	assertAttached(newApp)
	if stops.Load() != 0 {
		t.Fatal("reattachment stopped the running session")
	}
}

func TestKitHostStartupAcceptsTerminalSessionStates(t *testing.T) {
	for _, tc := range []struct {
		state           string
		waiting, paused bool
	}{
		{"idle", false, false},
		{"active", false, true},
		{"failed", false, false},
		{"launching", true, true},
		{"stopping", true, true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/session" {
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"state": tc.state})
			}))
			defer host.Close()
			app, err := configuredTestApp(Options{GFX: "menu-display", KitHost: true, APIBase: host.URL, PrefsPath: filepath.Join(t.TempDir(), "tenfoot.json")})
			if err != nil {
				t.Fatal(err)
			}
			defer app.Stop()
			app.fetchSession(t.Context())
			app.mu.Lock()
			waiting := app.hostAwaitStatus
			app.mu.Unlock()
			if waiting != tc.waiting || app.Snapshot().HostPresentsPaused != tc.paused {
				t.Fatalf("state %s: waiting=%v paused=%v", tc.state, waiting, app.Snapshot().HostPresentsPaused)
			}
		})
	}
}

func TestKitHostRoomConfirmPreparesAndLaunchesHostEntry(t *testing.T) {
	packageID := strings.Repeat("b", 64)
	nesPackage := strings.Repeat("c", 64)
	zxPackage := strings.Repeat("d", 64)
	cases := []struct{ name, script, wantPackage, wantGame string }{
		{"core", `function load() destination.set{kind="core",package_id="` + packageID + `",core_id="fes.pong",label="Pong",launchable=true} end function draw() end`, packageID, ""},
		{"cartridge", `function load() destination.set{kind="game",label="Game",matches={{id="cartridge",title="Game",system="sms",state="available",launchable=false}}} end function draw() end`, packageID, "cartridge"},
		// Any system's cartridge goes to the installed core the catalog says plays it.
		{"port cartridge", `function load() destination.set{kind="game",label="Game",matches={{id="cartridge",title="Game",system="nes",state="available",launchable=false}}} end function draw() end`, nesPackage, "cartridge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/library/local-core-entry":
					var req struct {
						PackageIDs []string `json:"package_ids"`
						GameID     string   `json:"game_id"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PackageIDs[0] != tc.wantPackage || req.GameID != tc.wantGame {
						t.Errorf("prepare request %+v: %v", req, err)
					}
					requests <- "prepare"
					_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "picked.core", PackageID: tc.wantPackage})
				case "/api/v1/games/prepared":
					_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Pong", State: "available", RootOnline: true, Launchable: true})
				case "/api/v1/session/launch":
					var req struct {
						GameID string `json:"game_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					if req.GameID != "prepared" {
						t.Errorf("launched game %q", req.GameID)
					}
					requests <- "launch"
					_, _ = w.Write([]byte(`{"state":"active"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			pack := testRoomPack(t, "core-confirm", tc.script)
			room, err := rooms.New(pack, rooms.Options{Width: 1280, Height: 720})
			if err != nil {
				t.Fatal(err)
			}
			defer room.Close()
			if err := room.Load(); err != nil {
				t.Fatal(err)
			}
			app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			defer app.Stop()
			app.SetCoreRecords([]corecatalog.CoreRecord{
				{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.sms", System: "sms", Origin: corecatalog.OriginFESNative}},
				{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes", Origin: corecatalog.OriginMiSTerPort}},
			})
			app.SetKitLocal(&fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: packageID, Cartridge: true}, {CoreID: "mister.nes", PackageID: nesPackage, Cartridge: true}, {CoreID: "fes.zx81", PackageID: zxPackage}}}, &fakePadFeed{})
			app.kitHost, app.room = true, room
			app.HandleCommand(CmdSelect, time.Now())
			for _, want := range []string{"prepare", "launch"} {
				select {
				case got := <-requests:
					if got != want {
						t.Fatalf("got %s, want %s", got, want)
					}
				case <-time.After(testwait.Timeout):
					t.Fatalf("waiting for %s; status=%q destination=%+v", want, app.Snapshot().Status, app.Snapshot().Room.Destination)
				}
			}
		})
	}
}

// A system installed after the launcher read its inventory (first-run setup,
// Get More) starts a cartridge from the system view on the first press. A
// refused start says why on that view.
func TestSystemViewStartsACartridgeOnACoreInstalledSinceTheInventoryRead(t *testing.T) {
	nesPackage := strings.Repeat("c", 64)
	for _, tc := range []struct {
		name    string
		now     []localcores.Core
		listErr error
		want    string // the refusal, empty when the game starts
	}{
		{"installed since", []localcores.Core{{CoreID: "mister.nes", PackageID: nesPackage, Cartridge: true}}, nil, ""},
		{"still missing", nil, nil, "No NES core is installed."},
		{"unreadable", nil, localcores.ErrUnavailable, "Could not check the installed cores. Press Start again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/library/local-core-entry":
					var req struct {
						PackageIDs []string `json:"package_ids"`
						GameID     string   `json:"game_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					requests <- "prepare " + req.GameID + " " + req.PackageIDs[0]
					_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "mister.nes", PackageID: nesPackage})
				case "/api/v1/games/prepared":
					_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Game", State: "available", RootOnline: true, Launchable: true})
				case "/api/v1/session/launch":
					requests <- "launch"
					_, _ = w.Write([]byte(`{"state":"active"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			pack := testRoomPack(t, coreRoomID, `
function load() destination.set{kind="game",label="Game",matches={{id="cartridge",title="Game",system="nes",state="available",launchable=false}}} end
function on_input(cmd) if cmd == "select" then session.launch_cartridge("cartridge", "mister.nes") return true end end
function draw() end`)
			room, err := rooms.New(pack, rooms.Options{Width: 1280, Height: 720})
			if err != nil {
				t.Fatal(err)
			}
			defer room.Close()
			if err := room.Load(); err != nil {
				t.Fatal(err)
			}
			app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			defer app.Stop()
			app.SetCoreRecords([]corecatalog.CoreRecord{{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes", Origin: corecatalog.OriginMiSTerPort}}})
			local := &fakeLocalCores{}
			app.SetKitLocal(local, &fakePadFeed{})
			app.kitHost, app.room = true, room
			local.mu.Lock()
			local.cores, local.listErr = tc.now, tc.listErr
			local.mu.Unlock()
			room.Input("select")
			app.mu.Lock()
			app.applyRoomActionsLocked()
			app.mu.Unlock()
			if tc.want != "" {
				waitFor(t, app, "the refusal in the footer", func(s Snapshot) bool { return roomFooterStatus(s) == tc.want })
				select {
				case got := <-requests:
					t.Fatalf("refused start sent %q", got)
				default:
				}
				return
			}
			for _, want := range []string{"prepare cartridge " + nesPackage, "launch"} {
				select {
				case got := <-requests:
					if got != want {
						t.Fatalf("got %s, want %s", got, want)
					}
				case <-time.After(testwait.Timeout):
					t.Fatalf("waiting for %s; status=%q", want, app.Snapshot().Status)
				}
			}
		})
	}
}

// Only a core that boots one cartridge image plays scanned folder games: a
// tape machine of the same system is not offered.
func TestCartridgeCoreSkipsCoresWithoutACartridge(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	defer app.Stop()
	app.SetCoreRecords([]corecatalog.CoreRecord{
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.zx81", System: "zx81", Origin: corecatalog.OriginFESNative}},
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes", Origin: corecatalog.OriginMiSTerPort}},
	})
	app.mu.Lock()
	app.localInstallKnown = true
	app.localInstalled = map[string]string{"fes.zx81": strings.Repeat("a", 64), "mister.nes": strings.Repeat("b", 64)}
	app.localCartridges = map[string]string{"mister.nes": strings.Repeat("b", 64)}
	_, zx := app.cartridgeCoreLocked("zx81")
	nes, ok := app.cartridgeCoreLocked("NES")
	app.mu.Unlock()
	if zx || !ok || nes != strings.Repeat("b", 64) {
		t.Fatalf("zx81 offered=%v; nes=%q ok=%v", zx, nes, ok)
	}
}

// A Game Boy core whose catalog entry takes .gbc files plays the games of the
// Game Boy Color folder too; one that takes .gb alone does not.
func TestCartridgeCorePlaysASecondSystemByItsFileTypes(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	for _, tc := range []struct {
		extensions []string
		color      bool
	}{{[]string{".gbc", ".gb"}, true}, {[]string{".gb"}, false}} {
		app := newTestApp(nil, 1280, 720)
		app.SetCoreRecords([]corecatalog.CoreRecord{{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{
			CoreID: "mister.gameboy", System: "gb", Origin: corecatalog.OriginMiSTerPort,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: tc.extensions},
		}}})
		app.mu.Lock()
		app.localInstallKnown = true
		app.localInstalled = map[string]string{"mister.gameboy": pkg}
		app.localCartridges = map[string]string{"mister.gameboy": pkg}
		mono, monoOK := app.cartridgeCoreLocked("gb")
		_, color := app.cartridgeCoreLocked("gbc")
		_, named := app.cartridgePackageLocked("mister.gameboy", "gbc")
		_, other := app.cartridgeCoreLocked("gba")
		app.mu.Unlock()
		app.Stop()
		if !monoOK || mono != pkg || color != tc.color || named != tc.color || other {
			t.Fatalf("%v: gb=%v gbc=%v named=%v gba=%v", tc.extensions, monoOK, color, named, other)
		}
	}
}

// With the catalog's rows, a CD32 disc goes to the CD32 and a floppy to the
// Amiga 1200, though both cores are of the system "amiga".
func TestCartridgeCoreSortsAmigaDiscsFromFloppies(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	defer app.Stop()
	row := func(id string, extensions ...string) corecatalog.CoreRecord {
		return corecatalog.CoreRecord{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{
			CoreID: id, System: "amiga", Origin: corecatalog.OriginFESNative,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: extensions},
		}}
	}
	app.SetCoreRecords([]corecatalog.CoreRecord{row("fes.amiga-1200", ".adf"), row("fes.amiga-cd32", ".iso", ".cue")})
	a1200, cd32 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	app.mu.Lock()
	defer app.mu.Unlock()
	app.localInstallKnown = true
	app.localCartridges = map[string]string{"fes.amiga-1200": a1200, "fes.amiga-cd32": cd32}
	if pkg, ok := app.cartridgeCoreLocked("amiga-cd32"); !ok || pkg != cd32 {
		t.Errorf("disc: %q, %v", pkg, ok)
	}
	if pkg, ok := app.cartridgeCoreLocked("amiga"); !ok || pkg != a1200 {
		t.Errorf("floppy: %q, %v", pkg, ok)
	}
	if _, ok := app.cartridgePackageLocked("fes.amiga-cd32", "amiga"); ok {
		t.Error("the CD32 was offered a floppy")
	}
	if _, ok := app.cartridgePackageLocked("fes.amiga-1200", "amiga-cd32"); ok {
		t.Error("the Amiga 1200 was offered a disc")
	}
}

// Play offers the host every installed core of the game's system, the one the
// player chose first: only the host knows which of them take the file.
func TestCartridgeCoresPutTheChosenCoreFirst(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	defer app.Stop()
	row := func(id string) corecatalog.CoreRecord {
		return corecatalog.CoreRecord{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: id, System: "amiga", Origin: corecatalog.OriginFESNative}}
	}
	app.SetCoreRecords([]corecatalog.CoreRecord{row("fes.amiga"), row("fes.amiga-1200"), row("fes.amiga-600")})
	a500, a1200, a600 := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	app.mu.Lock()
	defer app.mu.Unlock()
	app.localInstallKnown = true
	app.localCartridges = map[string]string{"fes.amiga": a500, "fes.amiga-1200": a1200, "fes.amiga-600": a600}
	for chosen, want := range map[string][]string{
		"": {a500, a1200, a600}, "fes.amiga-600": {a600, a500, a1200}, "fes.gone": {a500, a1200, a600},
	} {
		if got := app.cartridgeCoresLocked("amiga", chosen); !slices.Equal(got, want) {
			t.Errorf("chosen %q: %v", chosen, got)
		}
	}
}

// The system view's Start names its model: that core's package plays a
// cartridge only when it boots one and its catalog system is the game's.
func TestCartridgePackageNamesTheChosenCore(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	defer app.Stop()
	app.SetCoreRecords([]corecatalog.CoreRecord{
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.nes", System: "nes", Origin: corecatalog.OriginFESNative}},
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes", Origin: corecatalog.OriginMiSTerPort}},
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.zx81", System: "zx81", Origin: corecatalog.OriginFESNative}},
	})
	native, port := strings.Repeat("a", 64), strings.Repeat("b", 64)
	app.mu.Lock()
	app.localInstallKnown = true
	app.localInstalled = map[string]string{"fes.nes": native, "mister.nes": port, "fes.zx81": strings.Repeat("c", 64)}
	app.localCartridges = map[string]string{"fes.nes": native, "mister.nes": port}
	got, ok := app.cartridgePackageLocked("mister.nes", "nes")
	_, wrongSystem := app.cartridgePackageLocked("mister.nes", "sms")
	_, tape := app.cartridgePackageLocked("fes.zx81", "zx81")
	app.mu.Unlock()
	if !ok || got != port || wrongSystem || tape {
		t.Fatalf("port=%q ok=%v wrong system=%v tape=%v", got, ok, wrongSystem, tape)
	}
}
