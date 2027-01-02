// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"context"
	"image"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

type ndsReport struct {
	button remoteinput.Event
	point  image.Point
	// A motion can replace another pending motion, never a press or lift.
	motion, lift bool
}

type ndsStroke struct {
	lidOnly bool // The only confirmed hold is the lid. Cleared on any new input.
	mouse   int
	pad     bool
	down    bool
	buttons map[remoteinput.Code]uint8
	pending []ndsReport
	cancel  context.CancelFunc // nil while waiting for the previous claim to drain
	retired bool
	contact time.Time // last confirmed position while touching, owned by the worker
}

func (p *ndsStroke) retire() {
	p.retired = true
	p.down, p.lidOnly = false, false
	clear(p.buttons)
	p.pending = nil
	if p.cancel != nil {
		p.cancel()
	}
}

func (v *ndsPreview) cancelPen() {
	if v.pen != nil {
		v.pen.retire()
		v.cursor = ndsCursor{}
	}
}

func (a *App) ndsInputBoundLocked(v *ndsPreview, now time.Time) bool {
	return v != nil && !a.ndsUnfocused && a.nds == v && !v.shown.IsZero() && v.screen == a.screen &&
		a.ndsReadyLocked(now) && v.matches(a)
}

func (a *App) ndsPenReadyLocked(v *ndsPreview, now time.Time) bool {
	return a.ndsInputBoundLocked(v, now) && now.Sub(v.shown) < ndsFrameAge
}

// A sleeping DS stops sending new frames. Keep one confirmed lid hold
// on its original stream. Nothing except its release may be queued.
func (a *App) ndsKeepLidLocked(v *ndsPreview, now time.Time) bool {
	return v != nil && v.pen != nil && v.pen.lidOnly && a.ndsInputBoundLocked(v, now)
}

// The host atomically claims the input session. The last session poll can
// still describe our own previous stroke after the server confirmed its lift.
func (a *App) ndsInputLocked(v *ndsPreview) *ndsStroke {
	if v.pen == nil || v.pen.retired {
		// Focus or video can return while the old worker is confirming
		// its final lift. It will start this fresh queue after closing.
		idle := v.pen == nil
		v.pen = &ndsStroke{buttons: make(map[remoteinput.Code]uint8)}
		if idle {
			a.startNDSPenLocked(v)
		}
	}
	return v.pen
}

func (a *App) startNDSPenLocked(v *ndsPreview) {
	ctx, cancel := context.WithCancel(a.ctx)
	v.pen.cancel = cancel
	v.failed = false
	go a.runNDSPen(ctx, v, v.pen)
}

func (p *ndsStroke) push(e ndsReport) {
	if e.button.Code != remoteinput.ButtonL3 || e.button.Action != remoteinput.ActionRelease {
		p.lidOnly = false
	}
	n := len(p.pending)
	if e.motion && n != 0 && p.pending[n-1].motion {
		p.pending[n-1] = e
	} else if n >= maxPendingPlayHID {
		p.retire()
	} else {
		p.pending = append(p.pending, e)
	}
}

const (
	ndsKeyboard uint8 = 1 << iota
	ndsGamepad
)

// The keys Z, X, C and V are the DS's A, B, X and Y. A pad's buttons go by
// place, so these are its right, bottom, top and left ones. Q and E are the
// two shoulders.
func (a *App) ndsKey(name string, down bool) (remoteinput.Event, bool) {
	var code remoteinput.Code
	switch name {
	case "return", "space", "z":
		code = remoteinput.ButtonB
	case "x":
		code = remoteinput.ButtonA
	case "c":
		code = remoteinput.ButtonY
	case "v":
		code = remoteinput.ButtonX
	case "q":
		code = remoteinput.ButtonL
	case "e":
		code = remoteinput.ButtonR
	case "l":
		code = remoteinput.ButtonL3
	case "m":
		code = remoteinput.ButtonR3
	default:
		return remoteinput.Event{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	action := remoteinput.ActionRelease
	if down {
		action = remoteinput.ActionPress
	}
	return remoteinput.Event{Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: code, Action: action}, a.pairedDSLocked()
}

// An old stream may have ended while a key was held. Its physical
// contributors must never mask or prolong a fresh press on another key.
func (a *App) ndsKeyboardReadyLocked(e remoteinput.Event) bool {
	v := a.nds
	now := time.Now()
	ready := a.ndsPenReadyLocked(v, now)
	if !ready && v != nil {
		if a.ndsKeepLidLocked(v, now) {
			return e.Code == remoteinput.ButtonL3 && e.Action == remoteinput.ActionRelease
		}
		v.cancelPen()
	}
	if !ready || v.pen == nil || v.pen.buttons[e.Code]&ndsKeyboard == 0 {
		key := playHIDKey{e.Player, e.Device, e.Kind, e.Code}
		for k, held := range a.playKeyAdmitted {
			if held == key {
				delete(a.playKeyAdmitted, k)
			}
		}
		delete(a.playHIDHeld, key)
	}
	return ready
}

func (a *App) ndsButtonsLocked(events []remoteinput.Event) {
	a.ndsControlButtonsLocked(events, ndsGamepad)
}

func (a *App) ndsControlButtonsLocked(events []remoteinput.Event, source uint8) {
	v := a.nds
	now := time.Now()
	ready := a.ndsPenReadyLocked(v, now)
	if !ready && !a.ndsKeepLidLocked(v, now) {
		if v != nil {
			v.cancelPen()
		}
		return
	}
	for _, e := range events {
		if !ready && (e.Code != remoteinput.ButtonL3 || e.Action != remoteinput.ActionRelease) {
			continue
		}
		if e.Player != 0 || e.Device != remoteinput.DeviceGamepad || e.Kind != remoteinput.KindButton || e.Value != 0 {
			continue
		}
		if e.Action == remoteinput.ActionPress {
			p := a.ndsInputLocked(v)
			first := p.buttons[e.Code] == 0
			p.buttons[e.Code] |= source
			if first {
				p.push(ndsReport{button: e})
			}
		} else if p := v.pen; e.Action == remoteinput.ActionRelease && p != nil && p.buttons[e.Code]&source != 0 {
			p.buttons[e.Code] &^= source
			if p.buttons[e.Code] == 0 {
				delete(p.buttons, e.Code)
				p.push(ndsReport{button: e})
			}
		}
	}
}

// A drag leaving the touch panel ends there. A new contact always requires
// a fresh press on a presented frame.
func (a *App) ndsPointer(mouse, x, y int, button, down bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.nds
	if v == nil {
		return false
	}
	point, inside := ndsPosition(v.screen, x, y)
	now := time.Now()
	if !a.ndsPenReadyLocked(v, now) {
		if !a.ndsKeepLidLocked(v, now) {
			v.cancelPen()
		}
		return false
	}
	if p := v.pen; p != nil && p.down {
		if p.pad || p.mouse != mouse {
			return inside
		}
		if inside {
			p.push(ndsReport{point: point, motion: true})
		}
		if !inside || button && !down {
			p.push(ndsReport{lift: true})
			p.down = false
		}
		return true
	}
	if !inside {
		return false
	}
	v.cursor = ndsCursor{}
	if button && down {
		p := a.ndsInputLocked(v)
		p.mouse, p.down, p.pad = mouse, true, false
		p.push(ndsReport{point: point})
	}
	return true
}

func (a *App) releaseNDSPen(mouse int, all bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.nds
	if v == nil || v.pen == nil {
		return
	}
	p := v.pen
	if !all && (!p.down || p.pad || p.mouse != mouse) {
		return
	}
	if all || !a.ndsPenReadyLocked(v, time.Now()) {
		v.cancelPen()
		return
	}
	// Unplugging the mouse ends only its own stroke. Keyboard and
	// controller buttons still belong to the same live input stream.
	p.push(ndsReport{lift: true})
	p.down = false
}

func (a *App) runNDSPen(ctx context.Context, v *ndsPreview, pen *ndsStroke) {
	defer pen.cancel()
	err := a.driveNDSInput(ctx, v, pen)
	a.mu.Lock()
	defer a.mu.Unlock()
	if !pen.contact.IsZero() && err == context.Canceled {
		// RunNDSInput confirmed the final lift while closing the stream.
		// A fresh queue may already be waiting for this same screen.
		v.lifted = time.Now()
	}
	next := v.pen
	v.pen = nil
	v.failed = err != nil && err != context.Canceled
	// Idle close can leave fresh reports on this queue. Cancellation
	// may only pass a separate queue admitted after retirement. A lost
	// receipt or a change of binding discards either handover.
	idle := err == nil && ctx.Err() == nil
	resumed := pen.retired && next != pen && !v.failed
	if (idle || resumed) && next != nil && !next.retired && len(next.pending) > 0 && a.ndsPenReadyLocked(v, time.Now()) {
		v.pen = next
		a.startNDSPenLocked(v)
	} else if !idle {
		v.cursor = ndsCursor{}
	}
}

func (a *App) driveNDSInput(ctx context.Context, v *ndsPreview, pen *ndsStroke) error {
	client := a.client
	open := func(ctx context.Context, path string, body io.Reader) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL()+path, body)
		if err != nil {
			return nil, err
		}
		req.Close = true
		req.Header.Set("Content-Type", "application/x-ndjson")
		resp, err := client.PreviewHTTPClient().Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, hostclient.ErrNDSPenSession
		}
		return resp, nil
	}
	// Cover the handshake, every receipt and final lift. A held button or
	// stationary contact refreshes before the launcher's one-second idle limit.
	timeout := time.AfterFunc(time.Second, pen.cancel)
	defer timeout.Stop()
	return hostclient.RunNDSInput(ctx, v.session.Input.SessionID, open, func(input *hostclient.NDSInput) error {
		tick := time.NewTicker(8 * time.Millisecond)
		defer tick.Stop()
		var last image.Point
		// A guest polling once per VBlank needs both edges of a tap.
		// Leave just over one nominal 16.7 ms frame after each receipt.
		const pollGap = 20 * time.Millisecond
		changed := make(map[remoteinput.Code]time.Time)
		var sent time.Time
		for {
			a.mu.Lock()
			now := time.Now()
			if ctx.Err() == nil && !a.ndsPenReadyLocked(v, now) && !a.ndsKeepLidLocked(v, now) {
				v.cancelPen()
			}
			if ctx.Err() != nil {
				a.mu.Unlock()
				return context.Canceled
			}
			pending := len(pen.pending) > 0
			idle := !pending && !pen.down && len(pen.buttons) == 0
			var e ndsReport
			if pending {
				e = pen.pending[0]
				switch {
				case e.button.Kind == remoteinput.KindButton:
					pending = now.Sub(changed[e.button.Code]) >= pollGap
				case e.lift:
					pending = now.Sub(pen.contact) >= 50*time.Millisecond
				case !e.motion:
					pending = now.Sub(v.lifted) >= pollGap
				}
				if pending {
					pen.pending = pen.pending[1:]
				}
			}
			a.mu.Unlock()
			if idle && time.Since(sent) >= 80*time.Millisecond {
				return nil
			}
			var err error
			switch {
			case pending && e.button.Kind == remoteinput.KindButton:
				err = input.Button(e.button, v.session.CoreKeyboardHID)
			case pending && e.lift:
				err = input.Lift()
			case pending:
				if e.motion && last == e.point {
					continue
				}
				err = input.Touch(e.point)
				last = e.point
			case !sent.IsZero() && time.Since(sent) >= 300*time.Millisecond:
				err = input.KeepAlive()
			default:
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
					continue
				}
			}
			if err != nil {
				return err
			}
			if pending {
				a.mu.Lock()
				switch {
				case e.button.Kind == remoteinput.KindButton:
					changed[e.button.Code] = time.Now()
				case e.lift:
					pen.contact = time.Time{}
					v.lifted = time.Now()
				default:
					pen.contact = time.Now()
				}
				// Holds reflect all queued changes. Only trust them after the
				// last report was confirmed on this exact transport.
				pen.lidOnly = len(pen.pending) == 0 && !pen.down && len(pen.buttons) == 1 && pen.buttons[remoteinput.ButtonL3] != 0
				a.mu.Unlock()
			}
			timeout.Reset(time.Second)
			sent = time.Now()
		}
	})
}
