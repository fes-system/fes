//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSMouseRemovalDuringPlay(t *testing.T) {
	a := ndsInputFixture(t, nil)
	ctx := ndsInputQueue(a)
	p := a.nds.pen
	a.handlePlayHIDScancode(1, "z", 29, true, time.Now())
	held := remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionPress)
	a.ndsButtonsLocked([]remoteinput.Event{held})
	r := ndsLCDs(a.screen)
	if !a.ndsPointer(7, r.Min.X, r.Max.Y-1, true, true) || !p.down || len(p.pending) != 3 {
		t.Fatal("missing initial mixed hold", p)
	}
	p.pending = nil
	dispatchSyntheticSDL(a, int(evMouseRemoved), 8)
	if !p.down || ctx.Err() != nil || len(p.pending) != 0 {
		t.Fatal("another device disturbed the pen")
	}
	dispatchSyntheticSDL(a, int(evMouseRemoved), 7)
	if ctx.Err() != nil || p.down || !slices.Equal(p.pending, []ndsReport{{lift: true}}) ||
		p.buttons[remoteinput.ButtonA] != ndsKeyboard || p.buttons[remoteinput.ButtonB] != ndsGamepad {
		t.Fatal("mouse removal dropped another device's held button or failed to lift", ctx.Err(), p)
	}
	p.pending = nil
	a.handlePlayHIDScancode(1, "z", 29, false, time.Now())
	held.Action = remoteinput.ActionRelease
	a.ndsButtonsLocked([]remoteinput.Event{held})
	if !slices.Equal(p.pending, []ndsReport{{button: remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionRelease)}, {button: held}}) {
		t.Fatal("lost release", p.pending)
	}

	if !a.ndsPointer(9, r.Min.X, r.Max.Y-1, true, true) || !p.down {
		t.Fatal("missing second contact")
	}
	a.nds.shown = time.Now().Add(-ndsFrameAge)
	dispatchSyntheticSDL(a, int(evMouseRemoved), 9)
	if ctx.Err() == nil {
		t.Fatal("stale input stream survived mouse removal")
	}
}
