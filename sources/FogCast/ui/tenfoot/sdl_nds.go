//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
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
	pad  *sdlPad
	keys sdlNDSKeys
	stop bool
}

// Only the first player owns the DS. Never let a held button cross into
// a different play, a new input source, or a launcher command.
type sdlNDSPad struct {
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
		if !s.consuming {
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
	if !a.ndsPenReadyLocked(a.nds, now) {
		// Keep the admitted lid contributor until its actual release.
		// Changes to other buttons cannot reach the sleeping guest.
		if s.view == a.nds && a.ndsKeepLidLocked(s.view, now) {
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
		return true
	}
	if sample.keys != s.held {
		a.noteActivityLocked(now)
		s.sendLocked(a, sample.keys)
	}
	return true
}
