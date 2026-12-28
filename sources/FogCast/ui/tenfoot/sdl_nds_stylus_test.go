//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSStickPen(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ctx := ndsInputQueue(a)
	v := a.nds
	p := v.pen
	now := v.shown
	state := sdlNDSPad{}
	pad := &sdlPad{}
	poll := func(dt time.Duration, x, y, trigger int) {
		t.Helper()
		// Advance the stick timer without moving session observations
		// into the future relative to the real mouse callbacks.
		now = time.Now()
		state.stylus.last = now.Add(-dt)
		state.stylus.moved = state.stylus.moved.Add(-dt)
		v.shown = now
		a.sessionObservedAt, a.healthObservedAt, a.sessionRuntimeInputReportedAt = now, now, now
		if !state.route(a, sdlNDSSample{pad: pad, x: x, y: y, trigger: trigger}, map[Command]bool{}, false, now) {
			t.Fatal("DS lost the pad")
		}
	}
	check := func(want ...ndsReport) {
		t.Helper()
		if !slices.Equal(p.pending, want) {
			t.Fatalf("got %+v, want %+v", p.pending, want)
		}
		p.pending = nil
	}
	// Do not turn a trigger held before the first frame into a down event.
	poll(0, 0, 0, 32767)
	poll(10*time.Millisecond, 7200, -7200, 32767)
	poll(10*time.Millisecond, 0, 0, 0)
	if v.cursor.visible || p.down {
		t.Fatal("noisy axis or carried press")
	}
	check()
	poll(time.Second, 32767, 0, 0)
	if !v.cursor.visible || v.cursor.point != image.Pt(140, 96) {
		t.Fatal("poll delay", v.cursor)
	}
	check()
	poll(0, 0, 0, 16384)
	poll(time.Millisecond, 0, 0, 12000)
	check(ndsReport{point: image.Pt(140, 96)})
	if !p.down || !p.pad || !v.cursor.pressed {
		t.Fatal("missing trigger press")
	}
	// Mouse events, including removal, cannot move or lift an active pad.
	rect := ndsLCDs(v.screen)
	a.ndsPointer(0, rect.Min.X, rect.Max.Y-1, true, false)
	a.releaseNDSPen(0, false)
	if ctx.Err() != nil || !p.down {
		t.Fatal("mouse canceled trigger")
	}
	for i := 0; i < 16; i++ {
		poll(50*time.Millisecond, 32767, -32768, 14000)
	}
	poll(time.Millisecond, 0, 0, 8192)
	check(ndsReport{point: image.Pt(255, 0), motion: true}, ndsReport{lift: true})
	if v.cursor.pressed || p.down {
		t.Fatal("missing trigger lift")
	}
	poll(3100*time.Millisecond, 0, 0, 0)
	if v.cursor.visible {
		t.Fatal("idle cursor covered the guest")
	}
	// A new mouse stroke owns the pointer through trigger movement.
	if !a.ndsPointer(0, rect.Min.X, rect.Max.Y-1, true, true) {
		t.Fatal("mouse down")
	}
	poll(0, -32768, 32767, 32767)
	check(ndsReport{point: image.Pt(0, 191)})
	if !p.down || p.pad {
		t.Fatal("pad replaced mouse")
	}
	a.ndsPointer(0, rect.Min.X-1, rect.Max.Y-1, false, false)
	poll(0, 0, 0, 32767)
	check(ndsReport{lift: true})
	poll(0, 0, 0, 0)
	// A held keyboard key survives a gamepad disconnect.
	key := remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress)
	a.ndsControlButtonsLocked([]remoteinput.Event{key}, ndsKeyboard)
	poll(0, 0, 0, 32767)
	state.resetLocked(a)
	check(ndsReport{button: key}, ndsReport{point: image.Pt(255, 0)}, ndsReport{lift: true})
	if ctx.Err() != nil || p.down || p.buttons[remoteinput.ButtonA] != ndsKeyboard || v.cursor.visible {
		t.Fatal("pad cleanup lost keyboard or pointer")
	}
}

func TestNDSStickStale(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ctx := ndsInputQueue(a)
	v, p := a.nds, a.nds.pen
	sample := sdlNDSSample{pad: &sdlPad{}}
	state := sdlNDSPad{}
	poll := func() { state.route(a, sample, map[Command]bool{}, false, time.Now()) }
	poll()
	sample.trigger = 32767
	poll()
	if !p.down || !v.cursor.pressed {
		t.Fatal("missing contact")
	}
	v.shown = time.Now().Add(-ndsFrameAge)
	poll()
	if ctx.Err() == nil || v.cursor.visible {
		t.Fatal("stale contact")
	}
	ndsInputQueue(a)
	poll()
	poll()
	if a.nds.pen.down || len(a.nds.pen.pending) != 0 {
		t.Fatal("replayed held contact after frame recovery")
	}
}

func TestNDSStickDuringSleep(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ndsInputQueue(a)
	v, p := a.nds, a.nds.pen
	sample := sdlNDSSample{pad: &sdlPad{}}
	state := sdlNDSPad{}
	poll := func() { state.route(a, sample, map[Command]bool{}, false, time.Now()) }
	poll()
	sample.keys = sdlNDSKeysFor([]remoteinput.Code{remoteinput.ButtonL3})
	poll()
	p.pending = nil
	p.lidOnly = true
	v.shown = time.Now().Add(-2 * ndsFrameAge)
	sample.trigger = 32767
	poll()
	sample.keys = sdlNDSKeys{}
	poll()
	if len(p.pending) != 1 || p.pending[0].button != remoteinput.EventForCode(remoteinput.ButtonL3, remoteinput.ActionRelease) {
		t.Fatal("missing lid release")
	}
	p.lidOnly = false
	p.pending = nil
	v.shown = time.Now()
	poll()
	if len(p.pending) != 0 {
		t.Fatal("held trigger touched after waking")
	}
	sample.trigger = 0
	poll()
	sample.trigger = 32767
	poll()
	if len(p.pending) != 1 || !p.down {
		t.Fatal("release did not rearm the trigger")
	}
}
