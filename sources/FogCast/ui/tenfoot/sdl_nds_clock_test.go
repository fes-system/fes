//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

// SDL timestamps each frame before pumping events. A fresh observation of
// the same play may arrive while pumping, or a displayed frame may expire.
func TestNDSGamepadConcurrentObservation(t *testing.T) {
	for _, scenario := range []string{"drag", "sleep", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := ndsInputFixture(t, nil)
				ctx := ndsInputQueue(a)
				p := a.nds.pen
				sample := sdlNDSSample{pad: &sdlPad{}}
				state := sdlNDSPad{}
				poll := func(at time.Time) { state.route(a, sample, map[Command]bool{}, false, at) }
				poll(time.Now())
				touch := scenario != "sleep"
				code := remoteinput.ButtonA
				if scenario == "sleep" {
					code = remoteinput.ButtonL3
				} else {
					sample.trigger = ndsTriggerPress
				}
				sample.keys = sdlNDSKeysFor([]remoteinput.Code{code})
				poll(time.Now())
				if p.buttons[code] != ndsGamepad || p.down != touch {
					t.Fatal("missing initial hold", p)
				}
				p.pending = nil
				if scenario == "sleep" {
					p.lidOnly = true
					time.Sleep(2 * ndsFrameAge)
				}
				frameStart := time.Now()
				if scenario == "expired" {
					time.Sleep(ndsFrameAge)
					poll(frameStart)
					if ctx.Err() == nil {
						t.Fatal("old SDL timestamp kept stale input alive")
					}
					return
				}
				time.Sleep(time.Millisecond)
				a.sessionObservedAt, a.sessionRuntimeInputReportedAt = time.Now(), time.Now()
				poll(frameStart)
				if ctx.Err() != nil || p.buttons[code] != ndsGamepad || p.down != touch || len(p.pending) != 0 {
					t.Fatalf("newer status released the held pad: %+v", p.pending)
				}
			})
		})
	}
}
