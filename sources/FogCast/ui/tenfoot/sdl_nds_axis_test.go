//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"image"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

// Exercise SDL's signed joystick trigger mapping and player selection before
// checking the reports destined for the paired launcher input stream.
func TestSDLNDSGamepadStylus(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !initSDLGamepadSubsystem() {
		if os.Getenv("FOGCAST_REQUIRE_SDL3") == "1" {
			t.Fatal(sdlError())
		}
		t.Skip(sdlError())
	}
	defer quitSDLGamepadSubsystem()
	a := ndsInputFixture(t, nil)
	ctx := ndsInputQueue(a)
	pads := newSDLPadSet()
	defer pads.close()
	first, remove, err := attachVirtualSDLPadForTest(a, pads)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	second, cleanup, err := attachVirtualSDLPadForTest(a, pads)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	sdlPadForTest(pads, first).remap, err = profileRemap(inputmap.Profile{Preset: inputmap.PresetSwapAB})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	held := map[Command]bool{}
	poll := func() []ndsReport {
		t.Helper()
		now = now.Add(32 * time.Millisecond)
		if pollGamepads(a, pads, held, nil, now) || len(held) != 0 || ctx.Err() != nil {
			t.Fatal("lost DS play", held, ctx.Err())
		}
		got := a.nds.pen.pending
		a.nds.pen.pending = nil
		return got
	}
	expect := func(want ...ndsReport) {
		t.Helper()
		if got := poll(); !slices.Equal(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	axes := func(id uint32, x, y int16, down bool) {
		t.Helper()
		if err := setVirtualSDLRightAxesForTest(pads, id, x, y, down); err != nil {
			t.Fatal(err)
		}
	}
	axes(first, 0, 0, false)
	axes(second, 0, 0, false)
	expect() // arm on a neutral sample
	axes(second, -32768, 32767, true)
	expect() // hold player two's stick and trigger throughout
	axes(first, 0, 0, true)
	expect(ndsReport{point: image.Pt(128, 96)})
	if err := setVirtualSDLButtonForTest(pads, first, remoteinput.ButtonA, true); err != nil {
		t.Fatal(err)
	}
	expect(ndsReport{button: remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionPress)})
	axes(first, 32767, 0, true)
	right := poll()
	if len(right) != 1 || !right[0].motion || right[0].point.X <= 128 || right[0].point.Y != 96 {
		t.Fatalf("right drag: %+v", right)
	}
	axes(first, 0, -32768, true)
	up := poll()
	if len(up) != 1 || !up[0].motion || up[0].point.X != right[0].point.X || up[0].point.Y >= 96 {
		t.Fatalf("up drag: %+v after %+v", up, right)
	}
	axes(first, 0, 0, false)
	expect(ndsReport{lift: true})
	if err := setVirtualSDLButtonForTest(pads, first, remoteinput.ButtonA, false); err != nil {
		t.Fatal(err)
	}
	expect(ndsReport{button: remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionRelease)})
	expect()
}
