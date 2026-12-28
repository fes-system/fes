//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"image"
	"slices"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// The SDL poller applied the controller profile. Fold duplicate logical
// buttons so releasing one contributor leaves the other held.
var sdlNDSCodes = [...]remoteinput.Code{
	remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadRight,
	remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonX, remoteinput.ButtonY,
	remoteinput.ButtonL, remoteinput.ButtonR, remoteinput.ButtonStart, remoteinput.ButtonSelect,
	remoteinput.ButtonL3, remoteinput.ButtonR3,
}

type sdlNDSKeys [len(sdlNDSCodes)]bool

func sdlNDSKeysFor(buttons []remoteinput.Code) (keys sdlNDSKeys) {
	for i, code := range sdlNDSCodes {
		keys[i] = slices.Contains(buttons, code)
	}
	return
}

type sdlNDSSample struct {
	x, y, trigger int
	pad           *sdlPad
	keys          sdlNDSKeys
	stop          bool
}

// Only the first player owns the DS. Never let a held button cross into
// a different play, a new input source, or a launcher command.
type sdlNDSPad struct {
	stylus           sdlNDSStylus
	pad              *sdlPad
	view             *ndsPreview
	held             sdlNDSKeys
	armed, consuming bool
	play             hostclient.SessionResult
	stopArmed        bool
}

func (s *sdlPadSet) ndsFocus(a *App, focused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ndsUnfocused = !focused
	if !focused && s != nil {
		s.nds.resetLocked(a)
	}
}

func (s *sdlNDSPad) sendLocked(a *App, keys sdlNDSKeys) {
	if s.held == keys {
		return
	}
	var changes []remoteinput.Event
	// Release before pressing the next direction.
	for _, down := range []bool{false, true} {
		for i, code := range sdlNDSCodes {
			if s.held[i] != keys[i] && keys[i] == down {
				action := remoteinput.ActionRelease
				if down {
					action = remoteinput.ActionPress
				}
				changes = append(changes, remoteinput.EventForCode(code, action))
			}
		}
	}
	a.ndsButtonsLocked(changes)
	// An idle HTTP stream can finish between a new press and its release.
	// The pen queue owns that handover. Track the physical state across it.
	s.held = keys
}

func (s *sdlNDSPad) releaseKeysLocked(a *App) {
	if v := s.view; v != nil {
		if p := v.pen; p != nil && p.pad && p.down {
			if a.ndsPenReadyLocked(v, time.Now()) {
				p.push(ndsReport{lift: true})
				p.down = false
			} else {
				v.cancelPen()
			}
		}
		v.cursor = ndsCursor{}
	}
	s.stylus = sdlNDSStylus{}
	if s.held != (sdlNDSKeys{}) && s.view != nil {
		now := time.Now()
		if a.ndsPenReadyLocked(s.view, now) || a.ndsKeepLidLocked(s.view, now) {
			s.sendLocked(a, sdlNDSKeys{})
		} else {
			// The old stream's close releases its keys. Never open a replacement
			// stream to deliver a release for an old play.
			s.view.cancelPen()
		}
	}
	s.view, s.held, s.armed = nil, sdlNDSKeys{}, false
}

func (s *sdlNDSPad) resetLocked(a *App) {
	s.releaseKeysLocked(a)
	*s = sdlNDSPad{consuming: s.consuming}
}

// Q is DS L even while the input stream cannot accept a press.
func (a *App) sdlNDSOwnsQuit() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.launch.Phase == "launching" && a.launch.ndsRetry != nil ||
		a.sessionStopOfferedLocked() && a.pairedDSLocked() ||
		a.playHIDInputBlockedLocked() && a.pairedDSPlayLocked(a.stopExpected)
}

func (s *sdlNDSPad) route(a *App, sample sdlNDSSample, commands map[Command]bool, active bool, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	play := a.session
	if a.retryStopLock {
		play = a.stopExpected
	}
	paired := a.pairedDSPlayLocked(play) && a.sessionStopOfferedLocked()
	if paired {
		delete(commands, CmdQuit)
	}
	if !paired || a.sessionMenuOwnsPadInputLocked() || a.console.open || a.textEntryOpenLocked() {
		// From DS confirmation until the launch reply, Start belongs to
		// the incoming play. The ordinary launcher maps it to Quit.
		loading := a.launch.Phase == "launching" && a.launch.ndsRetry != nil
		if !s.consuming && !loading {
			return false
		}
		s.resetLocked(a)
		// Consume the release poll too. The ordinary Settings chord may have
		// deferred a solo Start or Select command until this very release.
		s.consuming = active
		clear(commands)
		return true
	}
	clear(commands)
	s.consuming = true
	if sample.pad == nil || a.ndsUnfocused || a.stopPhase == "stopping" {
		s.resetLocked(a)
		return true
	}
	if s.pad != sample.pad || !samePlayHIDSession(s.play, play) {
		s.resetLocked(a)
		s.pad, s.play = sample.pad, play
	}
	// Stop belongs to the displayed play, even without a current frame.
	// Capture it under the same lock. Require neutral before a new attempt.
	if sample.stop {
		if s.stopArmed && packageStopIdentity(play) {
			s.resetLocked(a)
			a.noteActivityLocked(now)
			a.startStopLocked()
		}
		return true
	}
	neutral := sample.keys == (sdlNDSKeys{})
	if neutral {
		s.stopArmed = true
	}
	// The SDL frame timestamp predates event processing. Check freshness
	// under the lock so a concurrent status update cannot look future-dated.
	checked := time.Now()
	if !a.ndsPenReadyLocked(a.nds, checked) {
		// Keep the admitted lid contributor until its actual release.
		// Changes to other buttons cannot reach the sleeping guest.
		if s.view == a.nds && a.ndsKeepLidLocked(s.view, checked) {
			// A trigger held during sleep must come up before the first touch.
			s.stylus.held = sample.trigger > ndsTriggerRelease
			s.stylus.last = now
			s.view.cursor = ndsCursor{}
			s.sendLocked(a, sample.keys)
			return true
		}
		s.releaseKeysLocked(a)
		return true
	}
	if s.view != a.nds {
		s.releaseKeysLocked(a)
		s.view = a.nds
	}
	if !s.armed {
		s.armed = neutral
		s.stylus = sdlNDSStylus{x: 128, y: 96, last: now, held: sample.trigger > ndsTriggerRelease}
		return true
	}
	s.stylus.poll(a, s.view, sample, now)
	if sample.keys != s.held {
		a.noteActivityLocked(now)
		s.sendLocked(a, sample.keys)
	}
	return true
}

// Integrate travel in native LCD pixels, independent of preview size or
// network frame rate. A delayed poll must not fling the pen across the LCD.
type sdlNDSStylus struct {
	x, y  float64
	last  time.Time
	held  bool
	moved time.Time
}

const (
	ndsTriggerRelease = 8192
	ndsTriggerPress   = 16384
)

func ndsStickSpeed(axis int) float64 {
	const dead = 7200
	strength := float64(max(0, max(axis, -axis)-dead)) / (32768 - dead)
	speed := 240 * strength * strength
	if axis < 0 {
		return -speed
	}
	return speed
}

func (s *sdlNDSStylus) poll(a *App, v *ndsPreview, sample sdlNDSSample, now time.Time) {
	dt := max(0, min(now.Sub(s.last), 50*time.Millisecond)).Seconds()
	s.last = now
	// Hysteresis prevents an uneven hold from becoming repeated taps.
	held := sample.trigger >= ndsTriggerPress || s.held && sample.trigger > ndsTriggerRelease
	press := held && !s.held
	s.held = held
	p := v.pen
	if p != nil && p.down && !p.pad {
		// Ignore a trigger pressed during a mouse stroke until released.
		return
	}
	dx, dy := ndsStickSpeed(sample.x), ndsStickSpeed(sample.y)
	contact := p != nil && p.pad && p.down
	if !contact && !press && dx == 0 && dy == 0 {
		if now.Sub(s.moved) > 3*time.Second {
			v.cursor = ndsCursor{}
		}
		return
	}
	s.moved = now
	s.x = min(255, max(0, s.x+dx*dt))
	s.y = min(191, max(0, s.y+dy*dt))
	pos := image.Pt(int(s.x+.5), int(s.y+.5))
	next := ndsCursor{point: pos, visible: true, pressed: press || contact && held}
	if v.cursor != next {
		a.noteActivityLocked(now)
	}
	if press {
		p = a.ndsInputLocked(v)
		p.pad, p.down = true, true
		p.push(ndsReport{point: pos})
	} else if contact {
		if pos != v.cursor.point {
			p.push(ndsReport{point: pos, motion: true})
		}
		if !held {
			p.push(ndsReport{lift: true})
			p.down = false
		}
	}
	v.cursor = next
}
