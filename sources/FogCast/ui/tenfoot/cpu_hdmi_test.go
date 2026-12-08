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

	"github.com/DeanoC/FogCast/hostclient"
	"github.com/DeanoC/FogCast/internal/testwait"
	"github.com/DeanoC/FogCast/protocol"
	"github.com/DeanoC/FogCast/ui/gfx"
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

	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Off" {
		t.Fatalf("initial mode = %q", got)
	}
	focusSettingsRow(t, app, "cpu-hdmi-mode", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "cpu-hdmi-mode").Value; got != "Beam" {
		t.Fatalf("after select mode = %q", got)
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
	if saved["cpu_hdmi_mode"] != "beam" || saved["cpu_hdmi_crt"] != "scanlines" || saved["cpu_hdmi_scale"] != "nearest" {
		t.Fatalf("persisted prefs mismatch: %#v", saved)
	}
}

func TestCpuHdmiSessionDispatchSuppressesSurroundAndRestartsOnChange(t *testing.T) {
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

	// Switch to DE25 pc386 capture-capable session with surround suppressed.
	next := cpuHdmiKitSession()
	mu.Lock()
	activeSession = next
	mu.Unlock()
	app.mu.Lock()
	app.invalidateSessionDisplayLocked()
	app.session = next
	if app.surroundOfferedLocked() {
		app.mu.Unlock()
		t.Fatal("surround must be suppressed while CPU HDMI mode is active")
	}
	app.syncSurroundLocked()
	app.syncCpuHdmiLocked()
	app.mu.Unlock()

	awaitAction("start", "none")

	// Wait until idle so the next change observes appliedKey != desiredKey cleanly.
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

	// Switching CRT preset stops previous worker and restarts with new CRT preset.
	app.mu.Lock()
	app.setCpuHdmiCRTLocked("crt_full", false)
	app.mu.Unlock()
	awaitAction("stop", "")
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

	// Switching mode back to off stops CPU HDMI and re-enables surround offer.
	app.mu.Lock()
	app.setCpuHdmiModeLocked("off", false)
	offered := app.surroundOfferedLocked()
	surround, failed, desired, dispCap := app.surround, app.surroundFailed, app.cpuHdmiDesiredLocked(), hostclient.SessionDisplayCapable(app.session.CorePackage)
	app.mu.Unlock()
	if !offered {
		t.Fatalf("surround should be offered again after CPU HDMI mode turns off (surround=%v failed=%v desired=%v dispCap=%v)", surround, failed, desired, dispCap)
	}
	awaitAction("stop", "")
}
