package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func cpuHdmiKitSession() hostclient.SessionResult {
	return hostclient.SessionResult{
		ID: "host-session", State: "active", GameID: "fpga-pc386", Target: "kit-a", TargetID: "target-a",
		CorePackage: &hostclient.SessionCorePackage{
			PackageID:  strings.Repeat("b", 64),
			Generation: 15,
			ABI:        hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{
				{ID: "fes.video.session-display", Major: 1, Minor: 0},
				{ID: "fes.memory.hps-ddr", Major: 1, Minor: 0},
				{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			},
		},
	}
}

func TestCpuHdmiSettingsCycleAndPersist(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 1)
	prefsPath := filepath.Join(t.TempDir(), "tenfoot.json")
	app.SetPrefsPath(prefsPath)

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(snap Snapshot) bool { return snap.Settings.Open && !snap.Settings.Loading })

	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Beam" {
		t.Fatalf("initial mode = %q", got)
	}
	focusSettingsRow(t, app, "cpu-hdmi-mode", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Stripe" {
		t.Fatalf("after select mode = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Frame" {
		t.Fatalf("after second select mode = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Beam" {
		t.Fatalf("after wrap select mode = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Stripe" {
		t.Fatalf("after fourth select mode = %q", got)
	}
	focusSettingsRow(t, app, "cpu-hdmi-crt", now)
	app.HandleCommand(CmdRight, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-crt").Value; got != "Scanlines" {
		t.Fatalf("after right crt = %q", got)
	}
	focusSettingsRow(t, app, "cpu-hdmi-scale", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-scale").Value; got != "Nearest" {
		t.Fatalf("after select scale = %q", got)
	}

	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["cpu_hdmi_mode"] != "stripe" || saved["cpu_hdmi_crt"] != "scanlines" || saved["cpu_hdmi_scale"] != "nearest" {
		t.Fatalf("persisted prefs mismatch: %#v", saved)
	}
}

func TestCpuHdmiSessionDispatchKeepsSurroundAndRestartsOnChange(t *testing.T) {
	gotReq := make(chan protocol.CpuHdmiRequest, 8)
	var mu sync.Mutex
	var activeSession hostclient.SessionResult
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session/display":
			mu.Lock()
			sess := activeSession
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           sess.ID,
				"state":        sess.State,
				"game_id":      sess.GameID,
				"flight_id":    sess.FlightID,
				"target":       sess.Target,
				"target_id":    sess.TargetID,
				"core_package": sess.CorePackage,
			})
			return
		case "/api/v1/session/cpu-hdmi":
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var req protocol.CpuHdmiRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			gotReq <- req
			state := "running"
			if req.Action == "stop" {
				state = "stopped"
			}
			_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{
				State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes,
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)

	app, _ := kitDisplayApp(t, server)
	app.mu.Lock()
	mu.Lock()
	activeSession = app.session
	mu.Unlock()
	app.menuDisplay = &gfx.MenuDisplay{}
	app.mu.Unlock()
	app.SetSurround(true)
	app.SetCpuHdmiMode("beam")
	app.SetCpuHdmiScale("bilinear")
	app.SetCpuHdmiCRT("none")

	awaitAction := func(wantAction, wantCRT string) {
		t.Helper()
		select {
		case req := <-gotReq:
			if req.Action != wantAction || req.CRT != wantCRT {
				t.Fatalf("got req %+v want action=%s crt=%s", req, wantAction, wantCRT)
			}
		case <-time.After(testwait.Timeout):
			t.Fatalf("timed out waiting for cpu-hdmi %s crt=%s", wantAction, wantCRT)
		}
	}

	// Non-capture session must leave TV surround offered and send no CPU HDMI calls.
	app.mu.Lock()
	if !app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("non-capture session lost surround offer")
	}
	app.mu.Unlock()

	// Switch to DE25 pc386 capture-capable session with surround remaining offered.
	next := cpuHdmiKitSession()
	mu.Lock()
	activeSession = next
	mu.Unlock()
	app.mu.Lock()
	app.invalidateSessionDisplayLocked()
	app.session = next
	if !app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("surround should remain offered while CPU HDMI mode is active")
	}
	app.syncSurroundLocked()
	app.syncCpuHdmiLocked()
	app.mu.Unlock()

	awaitAction("start", "none")

	// Wait until idle so subsequent checks observe cpuHdmiBusy == false cleanly.
	deadline := time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.cpuHdmiBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for initial cpu-hdmi start completion")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Opening focused launcher room / overlay must NOT stop CPU HDMI.
	app.mu.Lock()
	app.openPlayingHardwareRoomLocked()
	app.sessionDisplay = protocol.SessionDisplayFocused
	app.syncCpuHdmiLocked()
	busyAfterFocus := app.cpuHdmiBusy
	app.mu.Unlock()
	if busyAfterFocus {
		t.Fatal("opening focused room unexpectedly restarted or stopped CPU HDMI")
	}
	select {
	case req := <-gotReq:
		t.Fatalf("unexpected cpu-hdmi request on focused overlay transition: %+v", req)
	case <-time.After(20 * time.Millisecond):
	}

	// Switching CRT preset reconfigures in place via a single start request.
	app.mu.Lock()
	app.setCpuHdmiCRTLocked("crt_full", false)
	app.mu.Unlock()
	awaitAction("start", "crt_full")

	deadline = time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.cpuHdmiBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for crt restart completion")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// When CPU HDMI fails during an active session, surround offer returns without sending an extra request.
	app.mu.Lock()
	app.cpuHdmiFailed = true
	app.syncCpuHdmiLocked()
	offered := app.surroundOfferedLocked()
	surround, failed, desired, dispCap := app.surround, app.surroundFailed, app.cpuHdmiDesiredLocked(), hostclient.SessionDisplayCapable(app.session.CorePackage)
	app.mu.Unlock()
	if !offered {
		t.Fatalf("surround should be offered again after CPU HDMI fails (surround=%v failed=%v desired=%v dispCap=%v)", surround, failed, desired, dispCap)
	}
	select {
	case req := <-gotReq:
		t.Fatalf("unexpected cpu-hdmi request after failure: %+v", req)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestCpuHdmiKeepsRunningAcrossSurroundAndFocusedOverlay(t *testing.T) {
	cpuReqs := make(chan protocol.CpuHdmiRequest, 4)
	displayReqs := make(chan protocol.SessionDisplayRequest, 4)
	sess := cpuHdmiKitSession()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session/display":
			var req protocol.SessionDisplayRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			displayReqs <- req
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":           sess.ID,
				"state":        sess.State,
				"game_id":      sess.GameID,
				"flight_id":    sess.FlightID,
				"target":       sess.Target,
				"target_id":    sess.TargetID,
				"core_package": sess.CorePackage,
			})
		case "/api/v1/session/cpu-hdmi":
			var req protocol.CpuHdmiRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			cpuReqs <- req
			state := "running"
			if req.Action == "stop" {
				state = "stopped"
			}
			_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	app, _ := kitDisplayApp(t, server)
	app.mu.Lock()
	app.session = sess
	app.menuDisplay = &gfx.MenuDisplay{}
	app.surround = true
	app.sessionDisplay = protocol.SessionDisplayShown
	override := true
	app.displaySurroundOverride = &override
	app.setCpuHdmiModeLocked("beam", false)
	if app.displaySurroundOverride == nil || !*app.displaySurroundOverride {
		app.mu.Unlock()
		t.Fatal("displaySurroundOverride should be preserved when enabling CPU HDMI")
	}
	app.mu.Unlock()

	select {
	case req := <-cpuReqs:
		if req.Action != "start" || req.Mode != "beam" {
			t.Fatalf("got first cpu req %+v want beam start", req)
		}
	case <-time.After(testwait.Timeout):
		t.Fatal("timed out waiting for cpu-hdmi beam start")
	}
	deadline := time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.cpuHdmiBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cpuHdmiBusy to clear")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Transitioning through external focused and return display updates keeps CPU HDMI active.
	app.mu.Lock()
	app.beginSessionDisplayLocked(protocol.SessionDisplayFocused, false)
	app.mu.Unlock()
	select {
	case req := <-displayReqs:
		if req.Visible == nil || !*req.Visible ||
			(req.Focus != "" && req.Focus != protocol.SessionFocusLauncher) {
			t.Fatalf("expected focused display req, got %+v", req)
		}
	case <-time.After(testwait.Timeout):
		t.Fatal("timed out waiting for focused display req")
	}
	deadline = time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.sessionDisplayBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for sessionDisplayBusy to clear")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case req := <-cpuReqs:
		t.Fatalf("CPU HDMI should not stop when opening focused overlay: %+v", req)
	case <-time.After(20 * time.Millisecond):
	}

	// Legacy "off" normalizes to "beam" while keeping CPU HDMI running without dispatching stop.
	app.mu.Lock()
	app.setCpuHdmiModeLocked("off", false)
	mode := app.cpuHdmiMode
	desired := app.cpuHdmiDesiredLocked()
	app.mu.Unlock()
	if mode != "beam" || !desired {
		t.Fatalf("legacy off set mode=%q desired=%v, want beam/true", mode, desired)
	}
	select {
	case req := <-cpuReqs:
		t.Fatalf("unexpected cpu-hdmi request on idempotent beam normalization: %+v", req)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestCpuHdmiLegacyOffPreferenceNormalizesToBeam(t *testing.T) {
	cpuReqs := make(chan protocol.CpuHdmiRequest, 4)
	sess := cpuHdmiKitSession()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/cpu-hdmi" {
			http.NotFound(w, r)
			return
		}
		var req protocol.CpuHdmiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		cpuReqs <- req
		_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{State: "running"})
	}))
	t.Cleanup(server.Close)

	app, _ := kitDisplayApp(t, server)
	app.SetCpuHdmiMode("off")
	app.mu.Lock()
	if app.cpuHdmiMode != "beam" {
		t.Fatalf("legacy off preference = %q, want beam", app.cpuHdmiMode)
	}
	app.session = sess
	app.menuDisplay = &gfx.MenuDisplay{}
	app.syncCpuHdmiLocked()
	app.mu.Unlock()

	select {
	case req := <-cpuReqs:
		if req.Action != "start" || req.Mode != "beam" {
			t.Fatalf("expected start in beam mode for legacy off pref, got %+v", req)
		}
	case <-time.After(testwait.Timeout):
		t.Fatal("timed out waiting for cpu-hdmi start")
	}
	deadline := time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.cpuHdmiBusy
		app.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cpuHdmiBusy to clear")
		}
		time.Sleep(5 * time.Millisecond)
	}

	app.mu.Lock()
	app.syncCpuHdmiLocked()
	app.mu.Unlock()
	select {
	case req := <-cpuReqs:
		t.Fatalf("unexpected duplicate start request: %+v", req)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestCpuHdmiRetriesTransientBusyAndSucceeds(t *testing.T) {
	prevDelay := transientBusyRetryDelay
	transientBusyRetryDelay = 5 * time.Millisecond
	defer func() { transientBusyRetryDelay = prevDelay }()

	var mu sync.Mutex
	attempts := 0
	sess := cpuHdmiKitSession()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/cpu-hdmi" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"BUSY","message":"busy"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{State: "running"})
	}))
	t.Cleanup(server.Close)

	app, _ := kitDisplayApp(t, server)
	app.mu.Lock()
	app.session = sess
	app.menuDisplay = &gfx.MenuDisplay{}
	app.syncCpuHdmiLocked()
	app.mu.Unlock()

	deadline := time.Now().Add(testwait.Timeout)
	for {
		app.mu.Lock()
		busy := app.cpuHdmiBusy
		failed := app.cpuHdmiFailed
		applied := app.cpuHdmiAppliedKey
		app.mu.Unlock()
		if !busy {
			if failed || applied == "" {
				t.Fatalf("cpu-hdmi failed=%v applied=%q, want success after transient 409 BUSY", failed, applied)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for cpuHdmiBusy to clear")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	gotAttempts := attempts
	mu.Unlock()
	if gotAttempts != 3 {
		t.Fatalf("attempts = %d, want 3", gotAttempts)
	}
}
