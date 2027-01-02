package tenfoot

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func rawDeviceID(n byte) (id localhid.DeviceID) { id[0] = n; return }

func TestNativeUIRawBoundarySuppressesPerDeviceUntilRelease(t *testing.T) {
	var l nativeKeyboardUIRawLedger
	b := nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{
		{ID: rawDeviceID(1), Held: []uint16{29, 113}}, {ID: rawDeviceID(2)},
	}}
	if err := l.replace(b); err != nil {
		t.Fatal(err)
	}
	if l.ctrlHeld() {
		t.Fatal("snapshot-held Ctrl acted as a new press")
	}
	if err := l.edge(rawDeviceID(1), 29, false, false); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(rawDeviceID(1), 29, true, true); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(rawDeviceID(2), 29, true, true); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(rawDeviceID(1), 29, false, false); err != nil {
		t.Fatal(err)
	}
	if !l.ctrlHeld() {
		t.Fatal("release of one keyboard cleared another keyboard's Ctrl")
	}
	l.retire(rawDeviceID(1))
	if !l.ctrlHeld() {
		t.Fatal("retiring one keyboard cleared another")
	}
	l.quarantine()
	if l.ctrlHeld() {
		t.Fatal("quarantined hold remained admitted")
	}
	if err := l.edge(rawDeviceID(2), 29, false, false); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(rawDeviceID(2), 29, true, true); err != nil {
		t.Fatal(err)
	}
	if !l.ctrlHeld() {
		t.Fatal("fresh post-release Ctrl did not arm")
	}
}

func TestNativeUIRawUnknownAndInvalidBoundaryFailClosed(t *testing.T) {
	var l nativeKeyboardUIRawLedger
	id := rawDeviceID(1)
	if err := l.addUnknown(id); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(id, 29, true, true); err != nil {
		t.Fatal(err)
	}
	if l.ctrlHeld() {
		t.Fatal("unknown held Ctrl was assumed up")
	}
	if err := l.edge(id, 29, false, false); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(id, 29, true, true); err != nil {
		t.Fatal(err)
	}
	if !l.ctrlHeld() {
		t.Fatal("post-release Ctrl did not arm")
	}
	bad := nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id, Held: []uint16{113, 113}}}}
	if err := l.replace(bad); err == nil || !l.ctrlHeld() {
		t.Fatal("invalid snapshot changed existing ledger")
	}
	l.retire(id)
	if err := l.addUnknown(rawDeviceID(2)); err != nil {
		t.Fatal(err)
	}
	if err := l.edge(rawDeviceID(2), 29, true, true); err != nil {
		t.Fatal(err)
	}
	if l.ctrlHeld() {
		t.Fatal("replacement inherited an armed key")
	}
}

type uiOnlyTransport func(*http.Request) (*http.Response, error)

func (f uiOnlyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func blockingStopClient(t *testing.T) (*Client, <-chan string, func()) {
	t.Helper()
	called := make(chan string, 1)
	release := make(chan struct{})
	var once sync.Once
	releaseFn := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	client := NewClient("http://example.invalid", &http.Client{
		Transport: uiOnlyTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/api/v1/session/stop" {
				return nil, errors.New("offline test")
			}
			select {
			case called <- r.URL.Path:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return nil, errors.New("offline test")
		}),
	})
	return client, called, releaseFn
}

func waitForStopCall(t *testing.T, called <-chan string) {
	t.Helper()
	select {
	case path := <-called:
		if path != "/api/v1/session/stop" {
			t.Fatalf("unexpected stop path %q", path)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stop request")
	}
}

func TestNativeUIOnlyStopQuarantinesWithoutLegacyKeyboardWrite(t *testing.T) {
	client, stopCalled, releaseStop := blockingStopClient(t)
	a := newTestApp(client, 1280, 720)
	defer a.Stop()
	defer releaseStop()
	id := rawDeviceID(1)
	a.mu.Lock()
	a.localCores = &fakeLocalCores{} // a kit, and a package without the display plane
	a.delegatedV2Active = true
	a.nativeKeyboardGeneration = 1
	a.nativeKeyboardWake = make(chan struct{}, 1)
	a.session = hostclient.SessionResult{
		ID:              "session-1",
		State:           "active",
		Target:          "kit",
		CoreKeyboardHID: true,
		CorePackage:     &hostclient.SessionCorePackage{PackageID: strings.Repeat("a", 64), Generation: 1},
	}
	if err := a.nativeUIRaw.replace(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	if err := a.nativeUIRaw.edge(id, 88, true, true); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	token := a.issueNativeUIActionLocked(1, id, 88, true, false)
	if token == 0 {
		a.mu.Unlock()
		t.Fatal("UI action token missing")
	}
	a.rememberPlayHIDLocked(remoteinput.Event{Device: remoteinput.DeviceKeyboard, Kind: remoteinput.KindKey, Code: remoteinput.KeyA, Action: remoteinput.ActionPress})
	a.mu.Unlock()
	if a.handleNativeKeyboardUIOnly(id, 88, "f12", hidKeyboardF12, true, token, time.Now()) {
		t.Fatal("F12 unexpectedly quit")
	}
	waitForStopCall(t, stopCalled)
	a.mu.Lock()
	phase, quarantine, active, tail := a.stopPhase, a.nativeKeyboardQuarantined, a.delegatedV2Active, a.playHIDTail
	a.mu.Unlock()
	if phase != "stopping" || !quarantine || !active || tail != nil {
		t.Fatalf("stop=%s quarantined=%v active=%v legacy-tail=%v", phase, quarantine, active, tail != nil)
	}
}

func TestNativeUIOnlyRejectsQuarantinedAndStaleActions(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	defer a.Stop()
	id := rawDeviceID(1)
	a.mu.Lock()
	a.delegatedV2Active, a.nativeKeyboardGeneration = true, 1
	a.session = hostclient.SessionResult{State: "active", CoreKeyboardHID: true}
	if err := a.nativeUIRaw.replace(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	if err := a.nativeUIRaw.edge(id, 88, true, true); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	old := a.issueNativeUIActionLocked(1, id, 88, true, false)
	a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
	a.mu.Unlock()
	a.handleNativeKeyboardUIOnly(id, 88, "f12", hidKeyboardF12, true, old, time.Now())
	a.mu.Lock()
	phase := a.stopPhase
	a.mu.Unlock()
	if phase == "stopping" {
		t.Fatal("quarantined UI token stopped the session")
	}

	a.mu.Lock()
	if err := a.nativeUIRaw.edge(id, 88, false, false); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	if err := a.nativeUIRaw.edge(id, 88, true, true); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	stale := a.issueNativeUIActionLocked(a.nativeKeyboardGeneration, id, 88, true, false)
	if err := a.nativeUIRaw.edge(id, 88, false, false); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	if err := a.nativeUIRaw.edge(id, 88, true, true); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	a.handleNativeKeyboardUIOnly(id, 88, "f12", hidKeyboardF12, true, stale, time.Now())
	a.mu.Lock()
	phase = a.stopPhase
	a.mu.Unlock()
	if phase == "stopping" {
		t.Fatal("old key revision authorized a later press")
	}
}

func TestNativeUIPhysicalReleaseRetiresRepeatWithoutDispatch(t *testing.T) {
	for _, delayedToken := range []bool{false, true} {
		t.Run(map[bool]string{false: "consumed", true: "stale-token"}[delayedToken], func(t *testing.T) {
			a := newTestApp(nil, 1280, 720)
			defer a.Stop()
			id := rawDeviceID(1)
			now := time.Unix(100, 0)
			a.mu.Lock()
			a.delegatedV2Active, a.nativeKeyboardGeneration = true, 1
			if err := a.replaceNativeUIRawLocked(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
				a.mu.Unlock()
				t.Fatal(err)
			}
			a.repeat.Down(CmdLeft, now) // surviving legacy pad
			if err := a.recordNativeUIRawLocked(id, 106, true, true); err != nil {
				a.mu.Unlock()
				t.Fatal(err)
			}
			if _, err := a.repeat.DownNative([16]byte(id), 106, CmdRight, now.Add(time.Millisecond)); err != nil {
				a.mu.Unlock()
				t.Fatal(err)
			}
			if err := a.recordNativeUIRawLocked(id, 106, false, false); err != nil {
				a.mu.Unlock()
				t.Fatal(err)
			}
			var token uint64
			if delayedToken {
				token = a.issueNativeUIActionLocked(1, id, 106, false, false)
				a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
			}
			a.mu.Unlock()
			if delayedToken {
				a.handleNativeKeyboardUIOnly(id, 106, "right", nativeHIDUsage(106), false, token, now)
			}
			if a.repeat.Held() != CmdLeft {
				t.Fatal("physical release left native repeat or removed pad")
			}
			if got := a.repeat.Tick(now.Add(repeatDelay + 2*time.Millisecond)); got != CmdLeft {
				t.Fatalf("surviving pad repeat=%v", got)
			}
		})
	}
}

func TestNativeUIOSKMovementUsesOnlySharedRepeater(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	defer a.Stop()
	id := rawDeviceID(1)
	now := time.Unix(100, 0)
	a.mu.Lock()
	a.delegatedV2Active, a.nativeKeyboardGeneration, a.settingsOpen = true, 1, true
	a.openKitNameOSKLocked()
	if err := a.replaceNativeUIRawLocked(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	if err := a.recordNativeUIRawLocked(id, 106, true, true); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	press := a.issueNativeUIActionLocked(1, id, 106, true, false)
	a.mu.Unlock()
	a.handleNativeKeyboardUIOnly(id, 106, "right", nativeHIDUsage(106), true, press, now)
	a.mu.Lock()
	afterPress := a.settingsOSKField.Snapshot().FocusID
	repeat := a.issueNativeUIActionLocked(1, id, 106, true, true)
	a.mu.Unlock()
	a.handleNativeKeyboardUIOnly(id, 106, "right", nativeHIDUsage(106), true, repeat, now.Add(repeatDelay))
	a.mu.Lock()
	afterRawRepeat := a.settingsOSKField.Snapshot().FocusID
	a.mu.Unlock()
	if afterRawRepeat != afterPress {
		t.Fatal("raw repeat moved OSK outside the shared arbiter")
	}
	if cmd := a.repeat.Tick(now.Add(repeatDelay + time.Millisecond)); cmd != CmdRight {
		t.Fatalf("shared repeat=%v", cmd)
	} else {
		a.HandleCommand(cmd, now.Add(repeatDelay+time.Millisecond))
	}
	a.mu.Lock()
	afterTick := a.settingsOSKField.Snapshot().FocusID
	a.mu.Unlock()
	if afterTick == afterPress {
		t.Fatal("shared repeat did not move OSK")
	}
}

// A room that takes typed text gets the delegated native keyboard's
// characters, Backspace and Enter, not their shortcuts.
func TestNativeUIRoomTextInputTakesKeys(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	defer a.Stop()
	a.roomsIndex = rooms.NewIndex([]rooms.Pack{testRoomPack(t, "community.typing", `
typed, done = "", false
function load() room.text_input(true) room.modal(true) end
function on_text(s) typed = typed .. s end
function on_input(cmd)
  if cmd == "backspace" then typed = string.sub(typed, 1, -2) return true end
  if cmd == "text_done" then done = true return true end
  return false
end
function draw() end
`)})
	id := rawDeviceID(1)
	now := time.Unix(100, 0)
	a.mu.Lock()
	a.openRoomLocked("community.typing")
	if a.room == nil {
		a.mu.Unlock()
		t.Fatalf("room did not open: %s", a.roomErr)
	}
	a.delegatedV2Active, a.nativeKeyboardGeneration = true, 1
	if err := a.replaceNativeUIRawLocked(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	key := func(code uint16, name string) {
		a.mu.Lock()
		if err := a.recordNativeUIRawLocked(id, code, true, true); err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
		token := a.issueNativeUIActionLocked(1, id, code, true, false)
		a.mu.Unlock()
		a.handleNativeKeyboardUIOnly(id, code, name, nativeHIDUsage(code), true, token, now)
		a.mu.Lock()
		if err := a.recordNativeUIRawLocked(id, code, false, true); err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
		up := a.issueNativeUIActionLocked(1, id, code, false, false)
		a.mu.Unlock()
		a.handleNativeKeyboardUIOnly(id, code, name, nativeHIDUsage(code), false, up, now)
	}
	key(35, "h") // H, the Home shortcut outside text entry
	key(23, "i") // I, Details
	key(14, "backspace")
	key(28, "return")
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.room == nil || a.room.ID() != "community.typing" {
		t.Fatal("a typed key acted as a shortcut and left the room")
	}
	if err := a.room.CheckGlobal(`typed == "h" and done`); err != nil {
		t.Fatalf("room text: %v", err)
	}
}

func TestNativeUIProgrammingShortcut(t *testing.T) {
	_, a, _ := newSurroundKit(t, programmingSession("spectrum"))
	programmingTestApp(a)
	waitFor(t, a, "playing", func(s Snapshot) bool { return s.Surround.Active && a.coreOwnsPadInput() })
	id := rawDeviceID(1)
	a.mu.Lock()
	a.delegatedV2Active = true
	a.nativeKeyboardGeneration = 1
	if err := a.nativeUIRaw.replace(nativeRawBoundary{Publisher: [16]byte{1}, Devices: []nativeRawDevice{{ID: id}}}); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	for _, code := range []uint16{29, 56, nativeKeyF12} {
		if err := a.nativeUIRaw.edge(id, code, true, true); err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
	}
	token := a.issueNativeUIActionLocked(1, id, nativeKeyF12, true, false)
	a.mu.Unlock()
	a.handleNativeKeyboardUIOnly(id, nativeKeyF12, "f12", nativeHIDUsage(nativeKeyF12), true, token, time.Now())
	waitFor(t, a, "native shortcut", func(s Snapshot) bool { return s.Programming.Machine == "spectrum" && a.coreOwnsPadInput() })
}
