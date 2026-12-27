//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

// Exercise SDL, the saved profile and the shared pen queue. The paired
// transport test drains that queue through the real HTTP client.
func TestSDLNDSGamepad(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !initSDLGamepadSubsystem() {
		if os.Getenv("FOGCAST_REQUIRE_SDL3") == "1" {
			t.Fatal(sdlError())
		}
		t.Skip(sdlError())
	}
	defer quitSDLGamepadSubsystem()
	a := NewApp(NewClient("http://unused", launcherHTTPClient("test", "paired")), 1280, 720)
	a.ctx, a.cancel = context.WithCancel(t.Context())
	defer a.cancel()
	// Focus may already have left before launch.
	dispatchSyntheticSDL(a, int(evFocusLost), 0)
	if !a.ndsUnfocused {
		t.Fatal("missed initial focus loss")
	}
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("b", 64), Generation: 17}
	a.session = hostclient.SessionResult{Target: "bench", TargetID: "paired", ID: "game", State: "active", RuntimeInput: &id,
		Input: &hostclient.SessionInput{State: "attached", SessionID: "ab"},
		CorePackage: &hostclient.SessionCorePackage{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, PackageID: id.PackageID, Generation: id.Generation,
			ABI: hostclient.SessionCoreABI{ID: protocol.ComputerABIID, Major: 1}, ActiveInterfaces: []hostclient.SessionCoreInterface{{ID: protocol.NDSLoaderInterface, Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.fabric.de25-hps-window", Major: 1}}},
	}
	a.gpuParked, a.kitLeaseHave = true, true
	a.kitLease = KitLeaseStatus{State: "held", Generation: "same", Owner: "fogcast@host", TargetReachable: true, TargetReady: false}
	canceled := false
	present := func() {
		now := time.Now()
		a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
		a.nds = &ndsPreview{session: a.session, lease: a.kitLease.Generation, screen: a.screen, shown: now, pen: &ndsStroke{buttons: make(map[remoteinput.Code]uint8), cancel: func() { canceled = true }}}
		canceled = false
	}
	pads := newSDLPadSet()
	defer pads.close()
	first, remove, err := attachVirtualSDLPadForTest(a, pads)
	if err != nil {
		t.Fatal(err)
	}
	remove = sync.OnceFunc(remove)
	defer remove()
	second, cleanup, err := attachVirtualSDLPadForTest(a, pads)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	present()
	held := map[Command]bool{}
	button := func(pad uint32, code remoteinput.Code, down bool) {
		t.Helper()
		if err := setVirtualSDLButtonForTest(pads, pad, code, down); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(want ...remoteinput.Event) {
		t.Helper()
		if !a.nds.shown.IsZero() {
			now := time.Now()
			a.nds.shown, a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now, now
		}
		if quit := pollGamepads(a, pads, held, nil, time.Now()); quit || a.stopPhase != "idle" || a.roomDuringPlay || a.inputBusy {
			t.Fatalf("DS controls escaped to launcher: quit=%v phase=%s room=%v busy=%v", quit, a.stopPhase, a.roomDuringPlay, a.inputBusy)
		}
		got := a.nds.pen.pending
		if len(got) != len(want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		for i, e := range want {
			if got[i].button != e {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		}
		a.nds.pen.pending = nil
	}
	down := func(c remoteinput.Code) remoteinput.Event {
		return remoteinput.EventForCode(c, remoteinput.ActionPress)
	}
	up := func(c remoteinput.Code) remoteinput.Event {
		return remoteinput.EventForCode(c, remoteinput.ActionRelease)
	}
	// A pending DS POST has no active session yet. Neither a Start tap
	// deferred by the Settings chord nor a direct press may quit. Also
	// cover the deferred release after a failed launch.
	active := a.session
	a.session = hostclient.SessionResult{}
	a.launch = LaunchSnapshot{Phase: "launching", ndsRetry: &hostclient.Game{ID: "beacon"}}
	for _, combo := range []bool{false, true} {
		sdlPadForTest(pads, first).settingsCombo = combo
		button(first, remoteinput.ButtonStart, true)
		poll()
		button(first, remoteinput.ButtonStart, false)
		poll()
	}
	button(first, remoteinput.ButtonStart, true)
	poll()
	a.launch.Phase = "error"
	button(first, remoteinput.ButtonStart, false)
	poll()
	a.launch.Phase = "launching"
	button(first, remoteinput.ButtonStart, true)
	poll()
	a.launch = LaunchSnapshot{Phase: "ok"}
	a.session = active
	poll()
	dispatchSyntheticSDL(a, int(evFocusGained), 0)
	poll() // Ignore Start until it has come up.
	button(first, remoteinput.ButtonStart, false)
	poll()
	entry := sdlPadForTest(pads, first)
	entry.settingsCombo = true
	entry.remap, err = profileRemap(inputmap.Profile{Preset: inputmap.PresetSwapAB})
	if err != nil {
		t.Fatal(err)
	}
	button(second, remoteinput.ButtonStart, true)
	button(second, remoteinput.ButtonB, true)
	poll()
	for _, code := range sdlNDSCodes {
		logical := code
		switch code {
		case remoteinput.ButtonA:
			logical = remoteinput.ButtonB
		case remoteinput.ButtonB:
			logical = remoteinput.ButtonA
		}
		button(first, code, true)
		poll(down(logical))
		poll() // no repeat
		button(first, code, false)
		poll(up(logical))
	}
	// The keyboard already holds B. Releasing it must not also release
	// the remapped A while the gamepad is still down.
	a.mu.Lock()
	a.ndsControlButtonsLocked([]remoteinput.Event{down(remoteinput.ButtonB)}, ndsKeyboard)
	a.mu.Unlock()
	button(first, remoteinput.ButtonA, true)
	poll(down(remoteinput.ButtonB))
	a.mu.Lock()
	a.ndsControlButtonsLocked([]remoteinput.Event{up(remoteinput.ButtonB)}, ndsKeyboard)
	a.mu.Unlock()
	poll()
	button(first, remoteinput.ButtonA, false)
	poll(up(remoteinput.ButtonB))
	button(second, remoteinput.ButtonStart, false)
	button(second, remoteinput.ButtonB, false)
	poll()
	// With the shortcut disabled the buttons remain independent.
	entry.settingsCombo = false
	button(first, remoteinput.ButtonSelect, true)
	poll(down(remoteinput.ButtonSelect))
	button(first, remoteinput.ButtonStart, true)
	poll(down(remoteinput.ButtonStart))
	button(first, remoteinput.ButtonSelect, false)
	poll(up(remoteinput.ButtonSelect))
	button(first, remoteinput.ButtonStart, false)
	poll(up(remoteinput.ButtonStart))
	entry.settingsCombo = true
	button(first, remoteinput.ButtonX, true)
	poll(down(remoteinput.ButtonX))
	pads.ndsFocus(a, false)
	if !canceled {
		t.Fatal("focus loss left old stream active")
	}
	pads.ndsFocus(a, true)
	present()
	poll()
	button(first, remoteinput.ButtonX, false)
	poll()
	button(first, remoteinput.ButtonB, true)
	poll(down(remoteinput.ButtonA))
	a.nds.shown = time.Time{}
	poll()
	if !canceled {
		t.Fatal("stale frame left old stream active")
	}
	a.session.Input = &hostclient.SessionInput{State: "attached", SessionID: "ac"}
	present()
	poll()
	button(first, remoteinput.ButtonB, false)
	poll()
	button(first, remoteinput.ButtonStart, true)
	poll(down(remoteinput.ButtonStart))
	// A new press can cross the previous stream's idle cutoff. The pen
	// worker hands those buttons to its successor without changing plays.
	next := *a.nds.pen
	a.nds.pen = &next
	poll()
	remove()
	poll(up(remoteinput.ButtonStart))
	if canceled || len(a.nds.pen.buttons) != 0 {
		t.Fatal("detach left buttons down or canceled other contributors")
	}

	// A secondary pad still held at handoff must not quit the launcher.
	sdlPadForTest(pads, second).settingsCombo = false
	button(second, remoteinput.ButtonStart, true)
	poll()
	a.session = hostclient.SessionResult{}
	a.gpuParked = false
	poll()
	button(second, remoteinput.ButtonStart, false)
	poll()
	button(second, remoteinput.ButtonStart, true)
	if !pollGamepads(a, pads, held, nil, time.Now()) {
		t.Fatal("ordinary Start did not return after neutral")
	}
}

func TestSDLNDSKeyboardQuit(t *testing.T) {
	for _, state := range []string{"launching", "detached", "stopping", "retry", "browsing", "active"} {
		t.Run(state, func(t *testing.T) {
			a := ndsInputFixture(t, nil)
			active := a.session
			switch state {
			case "launching", "browsing":
				a.session = hostclient.SessionResult{}
				a.gpuParked = false
				if state == "launching" {
					a.launch = LaunchSnapshot{Phase: "launching", ndsRetry: &hostclient.Game{ID: "beacon"}}
				}
			case "detached":
				a.session.Input = nil
			case "stopping":
				a.stopPhase, a.stopExpected = "stopping", active
			case "retry":
				a.session = hostclient.SessionResult{}
				a.stopPhase, a.stopExpected, a.retryStopLock = "error", active, true
			}
			key := func(down bool) bool {
				return dispatchSyntheticSDLKey(a, 1, int('q'), 0x14, down, time.Now())
			}
			ndsInputQueue(a)
			if quit := key(true); quit != (state == "browsing") {
				t.Fatalf("Q quit = %v", quit)
			}
			if state == "browsing" {
				return
			}
			if state != "active" {
				// Input can attach or recover before the physical release.
				a.launch, a.session, a.gpuParked = LaunchSnapshot{}, active, true
				a.stopPhase, a.retryStopLock = "idle", false
				if key(false) || len(a.nds.pen.pending) != 0 {
					t.Fatal("blocked Q reached the game")
				}
				if key(true) {
					t.Fatal("fresh Q quit during play")
				}
			}
			if key(false) {
				t.Fatal("Q release quit during play")
			}
			if got := a.nds.pen.pending; len(got) != 2 ||
				got[0].button != remoteinput.EventForCode(remoteinput.ButtonL, remoteinput.ActionPress) ||
				got[1].button != remoteinput.EventForCode(remoteinput.ButtonL, remoteinput.ActionRelease) {
				t.Fatalf("expected one DS L press and release, got %+v", got)
			}
		})
	}
}

func TestSDLNDSSleepPad(t *testing.T) {
	for _, scenario := range []string{"release", "disconnect with keyboard", "lease changed", "lost focus", "unconfirmed"} {
		t.Run(scenario, func(t *testing.T) {
			a := ndsInputFixture(t, nil)
			ctx := ndsInputQueue(a)
			pad := new(sdlPad)
			state := &sdlNDSPad{}
			poll := func(codes ...remoteinput.Code) {
				t.Helper()
				if !state.route(a, sdlNDSSample{pad: pad, keys: sdlNDSKeysFor(codes)}, map[Command]bool{}, len(codes) > 0, time.Now()) {
					t.Fatal("input escaped paired DS")
				}
			}
			poll()
			poll(remoteinput.ButtonL3)
			p := a.nds.pen
			if len(p.pending) != 1 || p.pending[0].button.Code != remoteinput.ButtonL3 {
				t.Fatal("missing lid press")
			}
			if scenario == "disconnect with keyboard" {
				a.handlePlayHIDScancode(1, "l", 15, true, time.Now())
			}
			p.pending = nil
			p.lidOnly = scenario != "unconfirmed"
			a.nds.shown = time.Now().Add(-2 * ndsFrameAge)
			if scenario == "lease changed" {
				a.kitLease.Generation = "new"
			}
			if scenario == "lost focus" {
				a.ndsUnfocused = true
			}
			poll(remoteinput.ButtonL3, remoteinput.ButtonR3)
			if scenario == "unconfirmed" || scenario == "lease changed" || scenario == "lost focus" {
				if ctx.Err() == nil {
					t.Fatal("input hold survived")
				}
				return
			}
			if ctx.Err() != nil || len(p.pending) != 0 {
				t.Fatal("stale frame changed controls")
			}
			if scenario == "disconnect with keyboard" {
				state.resetLocked(a)
				if ctx.Err() != nil || len(p.pending) != 0 || p.buttons[remoteinput.ButtonL3] != ndsKeyboard {
					t.Fatal("disconnect released keyboard lid hold")
				}
				a.handlePlayHIDScancode(1, "l", 15, false, time.Now())
			} else {
				poll()
			}
			if ctx.Err() != nil || len(p.pending) != 1 || p.pending[0].button != remoteinput.EventForCode(remoteinput.ButtonL3, remoteinput.ActionRelease) {
				t.Fatal("missing final lid release", p.pending)
			}
		})
	}
}
