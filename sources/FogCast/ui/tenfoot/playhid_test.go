package tenfoot

import (
	"encoding/json"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/internal/playhid"
	"github.com/fes-system/fes/sources/software/internal/zx81keys"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestConsumePlayHIDDoesNotStealAffinity(t *testing.T) {
	t.Parallel()
	app := pointerCatalog(6)
	app.NoteInput(InputGamepad, 3)
	app.session = hostclient.SessionResult{
		State: "active",
		Input: &hostclient.SessionInput{State: "attached", Ready: true},
	}
	if !app.ForwardsPlayHID() {
		t.Fatal("expected play HID handoff")
	}
	if app.ForwardsCoreKeyboard() {
		t.Fatal("native play is not fes.keyboard")
	}
	if !app.ConsumePlayHID() {
		t.Fatal("play HID should consume sofa keys")
	}
	if got := app.Affinity(); got.Kind != InputGamepad || got.ID != 3 {
		t.Fatalf("play-session keyboard stole %#v", got)
	}
	if got := app.Snapshot().Grid.Focus; got != 0 {
		t.Fatalf("play-session keyboard stole focus %d", got)
	}
}

func TestConsumePlayHIDEscKeepsSessionWithoutStealingAffinity(t *testing.T) {
	t.Parallel()
	var stops, hidHits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session/stop":
			stops.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"idle"}`))
		case "/api/v1/session/input/event":
			hidHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := pointerCatalog(6)
	app.client = NewClient(server.URL, server.Client())
	app.NoteInput(InputGamepad, 3)
	app.session = hostclient.SessionResult{
		State: "active",
		Input: &hostclient.SessionInput{State: "attached", Ready: true},
	}
	now := time.Now()
	if !app.HandlePlayHIDKey("escape", true, now) {
		t.Fatal("Esc must stay on the play HID chrome path")
	}
	if app.Snapshot().Session.Stopping {
		t.Fatal("Esc stopped the attached session")
	}
	if hidHits.Load() != 0 {
		t.Fatalf("Esc posted play HID %d times", hidHits.Load())
	}
	if got := app.Affinity(); got.Kind != InputGamepad || got.ID != 3 {
		t.Fatalf("Esc stole affinity %#v", got)
	}
}

func TestConsumePlayHIDLetterSStaysZX81NotStop(t *testing.T) {
	t.Parallel()
	var stops, hidHits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session/stop":
			stops.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"idle"}`))
		case "/api/v1/session/input/event":
			hidHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := pointerCatalog(4)
	app.client = NewClient(server.URL, server.Client())
	app.NoteInput(InputGamepad, 1)
	app.session = hostclient.SessionResult{
		State:        "active",
		CoreKeyboard: true,
		Input:        &hostclient.SessionInput{State: "attached", Ready: true},
	}
	if !app.HandlePlayHIDKey("s", true, time.Now()) {
		t.Fatal("letter s must stay on the play HID path")
	}
	waitSnapshot(t, app, func(Snapshot) bool { return hidHits.Load() == 1 })
	if stops.Load() != 0 {
		t.Fatalf("ZX81 letter s stopped the session, stops=%d", stops.Load())
	}
	if app.Snapshot().Session.Stopping {
		t.Fatal("ZX81 letter s must not chrome-stop")
	}
	if got := app.Affinity(); got.Kind != InputGamepad || got.ID != 1 {
		t.Fatalf("letter s stole affinity %#v", got)
	}
}

func TestHandlePlayHIDKeyNativeEncodesGamepadNotZX81(t *testing.T) {
	t.Parallel()
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/input/event" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Event *remoteinput.Event `json:"event"`
		}
		if json.Unmarshal(body, &payload) != nil || payload.Event == nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		got.Store(*payload.Event)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	app := pointerCatalog(4)
	app.client = NewClient(server.URL, server.Client())
	app.session = hostclient.SessionResult{
		State: "active",
		Input: &hostclient.SessionInput{State: "attached", Ready: true},
	}
	if app.ForwardsCoreKeyboard() {
		t.Fatal("native play is not fes.keyboard")
	}
	if !app.HandlePlayHIDKey("up", true, time.Now()) {
		t.Fatal("native up must be consumed")
	}
	waitSnapshot(t, app, func(Snapshot) bool { return got.Load() != nil })
	event, _ := got.Load().(remoteinput.Event)
	if event.Device != remoteinput.DeviceGamepad || event.Kind != remoteinput.KindButton || event.Code != remoteinput.ButtonDPadUp {
		t.Fatalf("native up = %+v", event)
	}
	if event.Code == zx81keys.Letter('W') || event.Code >= 200 && event.Code < 256 {
		t.Fatalf("native up mis-routed as ZX81/axis %d", event.Code)
	}
	if !playhid.ChromeStop("backspace") {
		t.Fatal("Backspace remains chrome stop")
	}
}

func TestSendPlayHIDFailClosedOnForeignLease(t *testing.T) {
	t.Parallel()
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/input/event" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Event *remoteinput.Event `json:"event"`
		}
		if json.Unmarshal(body, &payload) != nil || payload.Event == nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	app := pointerCatalog(4)
	app.client = NewClient(server.URL, server.Client())
	app.session = hostclient.SessionResult{
		State:        "active",
		CoreKeyboard: true,
		Input:        &hostclient.SessionInput{State: "attached", Ready: true},
	}
	event := remoteinput.Event{Device: remoteinput.DeviceKeyboard, Kind: remoteinput.KindKey, Action: remoteinput.ActionPress, Code: zx81keys.Letter('J')}
	if !app.SendPlayHID(event) {
		t.Fatal("ours should send")
	}
	waitSnapshot(t, app, func(Snapshot) bool { return hits.Load() == 1 })

	app.kitLeaseHave = true
	app.kitLease = KitLeaseStatus{State: "held", Owner: "kit-hostless", Purpose: "offline-cache-hit-launch"}
	if app.SendPlayHID(event) {
		t.Fatal("hostless lease must fail closed")
	}
	app.kitLease = KitLeaseStatus{State: "busy", Owner: "caster"}
	if app.SendPlayHID(event) {
		t.Fatal("busy lease must fail closed")
	}
	app.kitLeaseHave = false
	app.healthHave = true
	app.health = hostclient.HealthResult{Connection: hostclient.TargetConnection{State: "recovery-required"}}
	if app.SendPlayHID(event) {
		t.Fatal("recovery-required connection must fail closed")
	}
	if hits.Load() != 1 {
		t.Fatalf("foreign HID leaked %d posts", hits.Load())
	}
}

func TestPlaySessionMouseDoesNotStealNativeAffinity(t *testing.T) {
	t.Parallel()
	app := pointerCatalog(6)
	now := time.Now()
	app.NoteInput(InputGamepad, 9)
	app.session = hostclient.SessionResult{
		State: "active",
		Input: &hostclient.SessionInput{State: "attached", Ready: true},
	}
	x, y := cellCenter(t, app, 2)
	app.PointerMoveFrom(7, x, y, now)
	app.PointerClickFrom(7, x, y, now)
	if got := app.Affinity(); got.Kind != InputGamepad || got.ID != 9 {
		t.Fatalf("play-session mouse stole %#v", got)
	}
	if got := app.Snapshot().Grid.Focus; got != 0 {
		t.Fatalf("play-session mouse stole focus %d", got)
	}
}

func TestKeyboardHIDSessionForwardsEscBackspaceAsUsages(t *testing.T) {
	t.Parallel()
	var stops atomic.Int64
	codes := make(chan remoteinput.Event, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/session/stop":
			stops.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"idle"}`))
		case "/api/v1/session/input/event":
			var body struct {
				Event remoteinput.Event `json:"event"`
			}
			data, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(data, &body)
			codes <- body.Event
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := pointerCatalog(4)
	app.client = NewClient(server.URL, server.Client())
	app.session = hostclient.SessionResult{
		State:           "active",
		CoreKeyboardHID: true,
		Input:           &hostclient.SessionInput{State: "attached", Ready: true},
	}
	if !app.ForwardsCoreKeyboard() {
		t.Fatal("HID session must keep pointer browse off the core keyboard")
	}
	for _, key := range []struct {
		name  string
		usage uint8
	}{{"escape", 0x29}, {"backspace", 0x2a}, {"/", 0x38}, {"a", 0x04}} {
		if !app.HandlePlayHIDScancode(key.name, key.usage, true, time.Now()) {
			t.Fatalf("%s not consumed", key.name)
		}
		select {
		case got := <-codes:
			usage, ok := hidkeys.Usage(got.Code)
			if !ok || usage != key.usage || got.Device != remoteinput.DeviceKeyboard || got.Action != remoteinput.ActionPress {
				t.Fatalf("%s posted %+v", key.name, got)
			}
		case <-time.After(testwait.Timeout):
			t.Fatalf("%s not forwarded", key.name)
		}
	}
	if stops.Load() != 0 || app.Snapshot().Session.Stopping {
		t.Fatal("HID Esc/Backspace stopped the session")
	}
	// Without HID, Esc stays in play; Backspace remains stop chrome.
	app.session.CoreKeyboardHID = false
	if !app.HandlePlayHIDScancode("escape", 0x29, true, time.Now()) || app.Snapshot().Session.Stopping {
		t.Fatal("non-HID Esc stopped the session")
	}
	if !app.HandlePlayHIDScancode("backspace", 0x2a, true, time.Now()) || !app.Snapshot().Session.Stopping {
		t.Fatal("non-HID Backspace lost its stop chrome")
	}
}

func TestSessionHintUsesTheKeyboardRoute(t *testing.T) {
	app := pointerCatalog(4)
	app.NoteInput(InputKeyboard, 1)
	app.session = hostclient.SessionResult{State: "active", Input: &hostclient.SessionInput{State: "attached", Ready: true}}
	if hint := app.Snapshot().HeaderHint(); !strings.Contains(hint, "Backspace stop") {
		t.Fatalf("legacy keyboard hint = %q", hint)
	}
	app.session.CoreKeyboardHID = true
	if hint := app.Snapshot().HeaderHint(); !strings.Contains(hint, "Select+Start stop") || strings.Contains(hint, "Backspace stop") {
		t.Fatalf("HID keyboard hint = %q", hint)
	}
	app.retryStopLock = true
	if hint := app.Snapshot().HeaderHint(); !strings.Contains(hint, "retry Stop") {
		t.Fatalf("retry hint = %q", hint)
	}
}
