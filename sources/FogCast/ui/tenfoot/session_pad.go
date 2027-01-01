package tenfoot

import (
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

func (a *App) coreOwnsPadInput() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.needsSessionDisplayLocked() && a.session.State == "active" && (!a.roomDuringPlay || a.sessionDisplayBusy)
}

// sessionKeypadLocked is a running machine with keypad ports, such as the
// ColecoVision. Its Select is the keypad * key, so Select stays with the machine.
func (a *App) sessionKeypadLocked() bool {
	p := a.session.CorePackage
	if p == nil {
		return false
	}
	ports, keypad := false, false
	for _, i := range p.ActiveInterfaces {
		if i.Major == 1 && i.Minor == 0 {
			ports = ports || i.ID == "fes.gamepad.ports"
			keypad = keypad || i.ID == "fes.keypad.ports"
		}
	}
	return ports && keypad
}

// sessionTakesSticksLocked is a running machine that takes a pad with its
// sticks (fes.gamepad.analog): the left stick is its stick and not its D-pad,
// and the triggers, stick clicks and second stick reach it.
func (a *App) sessionTakesSticksLocked() bool {
	p := a.session.CorePackage
	if p == nil {
		return false
	}
	for _, i := range p.ActiveInterfaces {
		if i.IsGamepadAnalog() {
			return true
		}
	}
	return false
}

func (a *App) sessionTakesSticks() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionTakesSticksLocked()
}

// sessionMenuOwnsPadInputLocked reports that launcher controls currently own
// the display and should receive Select instead of a keypad machine.
func (a *App) sessionMenuOwnsPadInputLocked() bool {
	return a.roomDuringPlay || a.launcherDisplayFocusedLocked() || a.firmwarePickerOpen || a.tapePickerOpen ||
		a.settingsOpen || a.settingsOSKOpenLocked() || a.detailOpen || a.coreLibrary.Open
}

// localPadCommand maps the Coleco keypad Select to menu confirmation only
// while launcher controls own input. During play it remains the keypad '*'.
func (a *App) localPadCommand(e remoteinput.Event) Command {
	if a != nil && e.Kind == remoteinput.KindButton && e.Code == remoteinput.ButtonSelect {
		a.mu.Lock()
		menuSelect := a.sessionKeypadLocked() && a.sessionMenuOwnsPadInputLocked()
		a.mu.Unlock()
		if menuSelect {
			return CmdSelect
		}
	}
	return CommandFromLogical(e)
}

func (a *App) suppressHeldSessionPadLocked() {
	if a.playPadSuppressed == nil {
		a.playPadSuppressed = make(map[padKey]bool)
	}
	for key := range a.playPadHeld {
		a.playPadSuppressed[key] = true
	}
	a.playPadSetupSince = [localControllerPorts]time.Time{}
}

// trackSetupHoldLocked times Select held alone on one pad while the machine
// has the pad. Another button on that pad makes Select part of a combination,
// which stays the machine's until Select comes up again.
func (a *App) trackSetupHoldLocked(e remoteinput.Event, down bool, now time.Time) {
	if e.Kind != remoteinput.KindButton || int(e.Player) >= len(a.playPadSetupSince) {
		return
	}
	since := &a.playPadSetupSince[e.Player]
	if e.Code != remoteinput.ButtonSelect {
		if down {
			*since = time.Time{}
		}
		return
	}
	if down && !since.IsZero() {
		return
	}
	*since = time.Time{}
	if !down || a.roomDuringPlay || a.sessionDisplayUncertain || !a.liveControlsOfferedLocked() || a.sessionKeypadLocked() {
		return
	}
	for key, held := range a.playPadHeld {
		if key.player == e.Player && key.code != e.Code && held.Kind == remoteinput.KindButton {
			return
		}
	}
	*since = now
}

// tickSetupHoldLocked opens the running machine's controls for a pad whose
// Select has been held alone long enough. Taking the display releases what the
// machine still sees held, and the later release of Select closes nothing.
func (a *App) tickSetupHoldLocked(now time.Time) {
	for player, since := range a.playPadSetupSince {
		if since.IsZero() || now.Sub(since) < sessionSetupHold {
			continue
		}
		a.playPadSetupSince[player] = time.Time{}
		if a.roomDuringPlay || a.sessionDisplayBusy || a.sessionDisplayUncertain || a.stopPhase == "stopping" || a.retryStopLock ||
			a.playHIDFailClosedLocked() || a.playPadSuppressed[padKey{uint8(player), remoteinput.ButtonSelect}] {
			continue
		}
		a.openPlayingHardwareRoomLocked()
	}
}

// sessionPadLocked reuses the existing kit-local input source for a library
// session. Select is the machine's button; held alone it opens the controls
// (tickSetupHoldLocked), and Select+Start keeps its priority as the Stop
// chord. While the launcher has the display Select changes over on release:
// back to play, or into the controls again after a lost answer. Navigation
// never reaches the machine.
func (a *App) sessionPadLocked(e remoteinput.Event, now time.Time) (bool, []remoteinput.Event) {
	if (!a.needsSessionDisplayLocked() && !(a.kitHost && a.localFeed != nil)) || a.session.State != "active" {
		return false, nil
	}
	if remoteinput.SticksOnly(e) && !a.sessionTakesSticksLocked() {
		// Nothing reads it: not this machine and no menu.
		return true, nil
	}
	if a.playPadHeld == nil {
		a.playPadHeld = make(map[padKey]remoteinput.Event)
	}
	key := padKey{e.Player, e.Code}
	down := e.Action == remoteinput.ActionPress || e.Kind == remoteinput.KindAxis && e.Value != 0
	if down {
		a.playPadHeld[key] = e
	} else {
		delete(a.playPadHeld, key)
	}
	a.trackSetupHoldLocked(e, down, now)
	// A failed Stop retains the display binding. B may return that plane
	// while the retry-Stop lock continues to block other controller input.
	if a.sessionDisplayUncertain && !a.sessionDisplayBusy && a.stopPhase != "stopping" && !a.playHIDFailClosedLocked() &&
		e.Code == remoteinput.ButtonB && down && !a.playPadSuppressed[key] {
		a.beginSessionDisplayLocked(a.sessionReturnDisplayLocked(), false)
		return true, nil
	}
	if a.playHIDFailClosedLocked() || a.stopPhase == "stopping" || a.retryStopLock {
		a.playPadChordSince = time.Time{}
		a.suppressHeldSessionPadLocked()
		if !down {
			delete(a.playPadSuppressed, key)
		}
		// Each pad's Select and Start still follow the hardware, so a later
		// lone press cannot complete a pair that was let go meanwhile.
		if e.Kind == remoteinput.KindButton {
			a.playPadPair.set(e.Player, e.Code, down)
		}
		return true, nil
	}
	pair := e.Kind == remoteinput.KindButton && (e.Code == remoteinput.ButtonSelect || e.Code == remoteinput.ButtonStart)
	if pair {
		wasChord := a.playPadPair.at(e.Player).held() || a.playPadChordFired
		if a.playPadPair.press(e.Player, e.Code, down, &a.playPadChordSince, now) {
			a.suppressPadLocked(e.Player)
			// Start may already have reached the core before Select. Release
			// it now, and never replay a swallowed chord press.
			return true, []remoteinput.Event{
				{Player: e.Player, Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: remoteinput.ButtonStart, Action: remoteinput.ActionRelease},
				{Player: e.Player, Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: remoteinput.ButtonSelect, Action: remoteinput.ActionRelease},
			}
		}
		if !a.playPadPair.anyDown() {
			a.playPadChordFired = false
		}
		if wasChord {
			if !down {
				delete(a.playPadSuppressed, key)
			}
			return true, nil
		}
		if e.Code == remoteinput.ButtonSelect {
			if a.sessionKeypadLocked() && a.sessionMenuOwnsPadInputLocked() {
				if a.playPadSuppressed[key] {
					if !down {
						delete(a.playPadSuppressed, key)
					}
					return true, nil
				}
				if !down {
					delete(a.playPadSuppressed, key)
				}
				return false, nil
			}
			if !a.liveControlsOfferedLocked() || a.sessionKeypadLocked() {
				if a.playPadSuppressed[key] {
					if !down {
						delete(a.playPadSuppressed, key)
					}
					return true, nil
				}
				return true, []remoteinput.Event{e}
			}
			if a.roomDuringPlay || a.sessionDisplayUncertain {
				if !down && !a.playPadSuppressed[key] && !a.sessionDisplayBusy {
					if a.roomDuringPlay {
						a.resumeRoomSessionLocked()
					} else {
						a.openPlayingHardwareRoomLocked()
					}
				}
				if !down {
					delete(a.playPadSuppressed, key)
				}
				return true, nil
			}
		}
	}
	if a.playPadSuppressed[key] {
		if !down {
			delete(a.playPadSuppressed, key)
			if e.Kind == remoteinput.KindAxis {
				// A stick the machine heard pushed must hear it rest, or it
				// stays pushed until the stick moves again.
				return true, []remoteinput.Event{e}
			}
		}
		return true, nil
	}
	if a.sessionDisplayBusy || a.sessionDisplayUncertain || a.stopPhase == "stopping" || a.retryStopLock || a.playHIDFailClosedLocked() {
		if down {
			if a.playPadSuppressed == nil {
				a.playPadSuppressed = make(map[padKey]bool)
			}
			a.playPadSuppressed[key] = true
		}
		return true, nil
	}
	if a.roomDuringPlay {
		// Start remains chord-only on the kit, never the menu's Quit.
		return e.Code == remoteinput.ButtonStart, nil
	}
	if a.amigaMouseShoulderLocked(e) {
		mask := uint8(1)
		if e.Code == remoteinput.ButtonR {
			mask = 2
		}
		a.playMouseButtonLocked(padMouseSource, mask, down)
		return true, nil
	}
	return true, []remoteinput.Event{e}
}

// Physical kit mice use nonnegative evdev descriptors. Keeping the pad in
// the same button union lets either device click while the other holds.
const padMouseSource = -1

func (a *App) amigaMouseShoulderLocked(e remoteinput.Event) bool {
	return e.Player == 0 && e.Kind == remoteinput.KindButton &&
		(e.Code == remoteinput.ButtonL || e.Code == remoteinput.ButtonR) &&
		a.session.CoreMouse && desktopProfiles[a.machineArtLocked()].family == "amiga"
}

func (a *App) tickSessionPadLocked(now time.Time) {
	if a.session.State != "active" {
		return
	}
	a.tickSetupHoldLocked(now)
	if a.playPadChordFired || a.playPadChordSince.IsZero() || now.Sub(a.playPadChordSince) < sessionStopChordHold {
		return
	}
	a.playPadChordFired = true
	// Select+Start ends the library session. It is not the rooms Soft-stop:
	// idle cleanup must release this kit's grant and stop renewal.
	if !a.kitHost || a.kitHostOwnsActiveSessionLocked(now) {
		a.startReleaseStopLocked()
	}
}

// kitHostOwnsActiveSessionLocked requires fresh matching lease and session
// observations before a kit-host shortcut can request a release Stop.
func (a *App) kitHostOwnsActiveSessionLocked(now time.Time) bool {
	fresh := func(observed time.Time) bool {
		return !observed.IsZero() && !now.Before(observed) && now.Sub(observed) <= 5*time.Second
	}
	if !a.kitHost || !a.healthHave || !fresh(a.healthObservedAt) || !fresh(a.sessionObservedAt) || a.hostUnreachable || !a.health.Ready || !a.health.TargetReachable ||
		!a.kitLeaseHave || a.kitLease.Unavailable || a.kitLease.ErrorCode != "" {
		return false
	}
	connection := a.health.Connection
	return connection.State == "active" && connection.LeaseOwned &&
		a.kitLease.State == "active" &&
		connection.TargetID != "" && connection.TargetID == a.session.TargetID &&
		fullLocalIdentity(connection.LeaseGeneration) && connection.LeaseGeneration == a.kitLease.Generation &&
		(a.kitID == "" || a.kitID == connection.TargetID)
}
