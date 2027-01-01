package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/localfeed"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const hardwareRoomID = "example.hardware"
const systemRoomID = "example.system"

// coreRoomID is the core screen a v1 family tile on Home opens.
const coreRoomID = "example.core"

// catalogRoomID is Get More.
const catalogRoomID = "example.catalog"

// gameInfoRoomID is the Game info screen the GAMES Home opens on a game.
const gameInfoRoomID = "example.game-info"
const maxPendingPlayHID = 128

func sessionHasCoreInterface(session hostclient.SessionResult, id string, major uint16) bool {
	if session.CorePackage == nil {
		return false
	}
	for _, iface := range session.CorePackage.ActiveInterfaces {
		if iface.ID == id && iface.Major == major {
			return true
		}
	}
	return false
}

func (s roomServices) Hardware(ctx context.Context) (hostclient.HardwareSnapshot, error) {
	if s.client == nil {
		return hostclient.HardwareSnapshot{}, fmt.Errorf("host API is unavailable")
	}
	mark := s.client.changes.mark()
	snap, err := s.client.Hardware(ctx)
	if err != nil {
		// A host busy with a library change of ours can miss the read's
		// deadline. Keep the last known status instead of "unavailable".
		if last, ok := s.client.changes.hardwareDuring(mark); ok && ctx.Err() == nil {
			return last, nil
		}
		return snap, err
	}
	if snap.ExpansionSelection == nil {
		// Older hosts omit the advertisement. A paired kit must not offer a
		// save the listener will reject. An unpaired host keeps saving.
		allowed := !s.client.paired
		snap.ExpansionSelection = &allowed
	}
	s.client.changes.keepHardware(snap)
	return snap, nil
}

func (s roomServices) SelectCoreEntryExpansion(ctx context.Context, gameID, packageID, expectedID, expansionID string) (hostclient.CoreEntryExpansion, error) {
	if s.client == nil {
		return hostclient.CoreEntryExpansion{}, fmt.Errorf("host API is unavailable")
	}
	return s.client.SelectCoreEntryExpansion(ctx, gameID, packageID, expectedID, expansionID)
}

func (a *App) resumeRoomSessionLocked() {
	if !a.roomDuringPlay || a.tapePickerBusy {
		return
	}
	if a.kitSessionDisplayPlaneLocked() && a.launcherDisplayFocusedLocked() {
		a.beginSessionDisplayLocked(a.sessionReturnDisplayLocked(), false)
		return
	}
	a.finishRoomSessionResumeLocked()
}

func (a *App) finishRoomSessionResumeLocked() {
	a.closeGuestKeyboardLocked()
	a.suppressHeldPlayKeysLocked()
	a.suppressHeldSessionPadLocked()
	a.closeTapePickerLocked()
	a.closeRoomOverlaysLocked()
	a.roomDuringPlay = false
	a.repeat.Clear()
	a.hold.Clear()
	a.syncGPUParkLocked()
}

func (a *App) roomSessionMatchesLocked(action rooms.Action) bool {
	s := a.session
	b := action.MediaBinding
	if s.State == "active" && s.ID == action.SessionID && s.GameID == action.GameID && s.FlightID == action.FlightID &&
		s.Target == b.Target && s.TargetID == b.TargetID && s.CorePackage != nil &&
		s.CorePackage.PackageID == b.PackageID && s.CorePackage.Generation == b.Generation {
		a.roomSessionNotice = ""
		return true
	}
	a.roomSessionNotice = "The running machine changed. Review the refreshed setup."
	a.status = a.roomSessionNotice
	if a.room != nil {
		a.room.Resume()
		a.dropRoomNavActionsLocked()
	}
	return false
}

// Physical Home remains a single-key chrome route even when a described
// keyboard is attached. The letter h keeps its ordinary core meaning. When no
// playing room can open (for example a menu-display kit running a package
// without the session-display plane), plain Home goes to the core and
// Ctrl+Home stops the session as the Select+Start hold does, so a keyboard
// alone can always stop play (#1561).
func (a *App) handlePlayingRoomKey(name string, down bool, now time.Time) bool {
	if a == nil || !strings.EqualFold(strings.TrimSpace(name), "home") {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.playingRoomKeyLocked(down, now, a.playCtrlHeldLocked())
}

// handlePlayingMenuKey is F12 with no media selector to open: the playing
// room, or Stop when no room can open (#1561).
func (a *App) handlePlayingMenuKey(down bool, now time.Time) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.playingRoomKeyLocked(down, now, true)
}

func (a *App) playingRoomKeyLocked(down bool, now time.Time, stopWithoutRoom bool) bool {
	if a.session.State != "active" || a.sessionDisplayBusy || a.stopPhase == "stopping" || a.retryStopLock || a.tapePickerOpen || (a.roomDuringPlay && down) {
		return false
	}
	if !a.playMenuAvailableLocked() {
		if !stopWithoutRoom {
			return false
		}
		return a.stopWithoutRoomLocked(down, now)
	}
	if down {
		a.noteActivityLocked(now)
		a.openPlayMenuLocked()
	}
	return true
}

// playCtrlHeldLocked reports a physical Ctrl key held on the play keyboard,
// by HID usage (left 0xE0, right 0xE4) or by its play-keyboard name.
func (a *App) playCtrlHeldLocked() bool {
	return a.playKeyHeldLocked(playHeldKey("", 0xe0), playHeldKey("", 0xe4), playHeldKey("ctrl", 0))
}

func (a *App) playShiftHeldLocked() bool {
	return a.playKeyHeldLocked(playHeldKey("", 0xe1), playHeldKey("", 0xe5), playHeldKey("shift", 0))
}

func (a *App) playKeyHeldLocked(keys ...string) bool {
	for held := range a.playKeyHeld {
		for _, key := range keys {
			if held.key == key {
				return true
			}
		}
	}
	return false
}

// RequestRoomlessStop is a pad Guide press on a host session no playing room
// can open. It takes the Select+Start exit, as F12 and Ctrl+Home do there (#1561).
// It reports whether the press was used.
func (a *App) RequestRoomlessStop(now time.Time) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session.State != "active" || a.sessionDisplayBusy || a.stopPhase == "stopping" || a.retryStopLock || a.tapePickerOpen || a.roomDuringPlay {
		return false
	}
	if a.playMenuAvailableLocked() {
		return false
	}
	return a.stopWithoutRoomLocked(true, now)
}

// stopWithoutRoomLocked stops an active host session that has no playing room
// on the down edge, releasing the kit lease like the Select+Start hold.
func (a *App) stopWithoutRoomLocked(down bool, now time.Time) bool {
	if a.firmwarePickerOpen {
		return false
	}
	// Consume local Stop shortcuts without changing a foreign or unknown
	// session. A rejected Stop must not temporarily fence the owner's input.
	if a.kitHost && !a.kitHostOwnsActiveSessionLocked(now) {
		return true
	}
	if down {
		a.noteActivityLocked(now)
		a.startReleaseStopLocked()
	}
	return true
}

type playHIDKey struct {
	player uint8
	device remoteinput.Device
	kind   remoteinput.Kind
	code   remoteinput.Code
}

func (a *App) rememberPlayHIDLocked(event remoteinput.Event) {
	if event.Device == remoteinput.DeviceMouse {
		key := playHIDKey{device: remoteinput.DeviceMouse}
		delete(a.playHIDHeld, key)
		if event.Code != 0 {
			if a.playHIDHeld == nil {
				a.playHIDHeld = map[playHIDKey]remoteinput.Event{}
			}
			a.playHIDHeld[key] = remoteinput.MouseEvent(0, 0, uint8(event.Code))
		}
		return
	}
	key := playHIDKey{event.Player, event.Device, event.Kind, event.Code}
	if event.Action == remoteinput.ActionRelease || event.Kind == remoteinput.KindAxis && event.Value == 0 {
		delete(a.playHIDHeld, key)
		return
	}
	if a.playHIDHeld == nil {
		a.playHIDHeld = make(map[playHIDKey]remoteinput.Event)
	}
	a.playHIDHeld[key] = event
}

// queuePlayHIDLocked preserves press/release order, including releases queued
// when local input moves from the core to menu navigation.
func (a *App) queuePlayHIDLocked(events []remoteinput.Event) {
	a.queuePlayHIDBindingLocked(events, nil)
}

func (a *App) queuePlayHIDBindingLocked(events []remoteinput.Event, binding *localfeed.Binding) {
	if a.kitV2InputDisabled {
		return
	}
	if a.kitSDLKeyboardGuestBlockedLocked() || a.delegatedV2Active || a.nativeUIOnlyInFlight != 0 {
		filtered := make([]remoteinput.Event, 0, len(events))
		for _, event := range events {
			if event.Device != remoteinput.DeviceKeyboard && event.Kind != remoteinput.KindKey {
				filtered = append(filtered, event)
			}
		}
		events = filtered
	}
	if len(events) == 0 || a.client == nil {
		return
	}
	if a.pairedDSLocked() {
		a.ndsControlButtonsLocked(events, ndsKeyboard)
		return
	}
	previous := a.playHIDTail
	if a.playHIDContext == nil {
		parent := a.ctx
		if parent == nil {
			parent = context.Background()
		}
		a.playHIDContext, a.playHIDCancel = context.WithCancel(parent)
	}
	parent, epoch := a.playHIDContext, a.playHIDEpoch
	done := make(chan struct{})
	a.playHIDTail = done
	a.playHIDPending++
	client := a.client
	var feed localPadSender
	if a.needsSessionDisplayLocked() || a.kitHost {
		feed = a.localFeed
	}
	go func() {
		defer close(done)
		defer func() {
			a.mu.Lock()
			if a.playHIDEpoch == epoch {
				a.playHIDPending--
			}
			a.mu.Unlock()
		}()
		if previous != nil {
			// Even a cancelled queue element must remain behind its prior
			// in-flight write. Otherwise its tail can close early and let a
			// successor cross a focus or session transition.
			<-previous
		}
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		for _, event := range events {
			if ctx.Err() != nil {
				return
			}
			if feed != nil {
				if binding != nil {
					if bound, ok := feed.(boundLocalKeyboard); ok {
						_ = bound.SendBound(ctx, event, time.Now(), *binding)
					}
				} else {
					_ = feed.Send(event, time.Now())
				}
			} else {
				_ = client.SendCoreKey(ctx, event)
			}
		}
	}()
}

// samePlayHIDSession compares runtime input identities only when both
// observations carry one. The agent omits the identity during any coordinator
// transition and after a failed or slow runtime read, so a missing identity is
// unobserved, not a new runtime. applySessionLocked keeps the last identity
// across that gap, so a later different identity still ends the session.
func samePlayHIDSession(a, b hostclient.SessionResult) bool {
	if a.ID != b.ID || a.State != b.State || a.Target != b.Target || a.TargetID != b.TargetID || a.GameID != b.GameID || a.FlightID != b.FlightID || a.InputAgentInstance != b.InputAgentInstance || a.CoreKeyboard != b.CoreKeyboard || a.CoreKeyboardHID != b.CoreKeyboardHID {
		return false
	}
	if (a.RuntimeInput != nil && a.RuntimeInput.Validate() != nil) || (b.RuntimeInput != nil && b.RuntimeInput.Validate() != nil) ||
		(a.RuntimeInput != nil && b.RuntimeInput != nil && *a.RuntimeInput != *b.RuntimeInput) {
		return false
	}
	if a.CorePackage == nil || b.CorePackage == nil {
		return a.CorePackage == b.CorePackage
	}
	return a.CorePackage.PackageID == b.CorePackage.PackageID && a.CorePackage.Generation == b.CorePackage.Generation
}

// runtimeInputRetention is the session observation window. A kept identity
// that no observation has reported for longer no longer admits input.
const runtimeInputRetention = 5 * time.Second

// runtimeInputMatchesSession applies the host client's decode rule: a
// described identity names the active package generation; a development
// identity has no package.
func runtimeInputMatchesSession(identity protocol.RuntimeInputIdentity, s hostclient.SessionResult) bool {
	if s.State != "active" || identity.Validate() != nil {
		return false
	}
	switch identity.Kind {
	case protocol.RuntimeInputDescribed:
		return s.CorePackage != nil && s.CorePackage.PackageID == identity.PackageID && s.CorePackage.Generation == identity.Generation
	case protocol.RuntimeInputDevelopment:
		return s.Development && s.CorePackage == nil
	}
	return false
}

// retainSessionRuntimeInput keeps the current runtime identity when an
// otherwise identical observation omits it. It never labels a changed
// session, package or generation with the old runtime.
func retainSessionRuntimeInput(current, next hostclient.SessionResult) (hostclient.SessionResult, bool) {
	if next.ErrorCode != "" || next.RuntimeInput != nil || current.RuntimeInput == nil ||
		!runtimeInputMatchesSession(*current.RuntimeInput, next) || !samePlayHIDSession(current, next) {
		return next, false
	}
	identity := *current.RuntimeInput
	next.RuntimeInput = &identity
	return next, true
}

func runtimeInputReportFresh(at, now time.Time) bool {
	return !at.IsZero() && !now.Before(at) && now.Sub(at) <= runtimeInputRetention
}

// sessionRuntimeInputFreshLocked bounds input authority from a kept identity
// to the observation window. A reported identity is as fresh as the session
// observation that carried it.
func (a *App) sessionRuntimeInputFreshLocked(now time.Time) bool {
	return !a.sessionRuntimeInputRetained || runtimeInputReportFresh(a.sessionRuntimeInputReportedAt, now)
}

func (a *App) cancelPlayHIDLocked() {
	a.playKeyAdmitted = nil
	a.playKeyPendingRelease = nil
	a.playMice = nil
	if a.playHIDCancel != nil {
		a.playHIDCancel()
	}
	a.playHIDContext, a.playHIDCancel = nil, nil
	// Keep the old tail until it drains. A successor must not overtake a
	// write that had already left the cancelled session's queue.
	a.playHIDHeld = nil
	a.playHIDPending = 0
	a.playHIDEpoch++
}

func (a *App) releasePlayHIDLocked() {
	if a.delegatedV2Active {
		// Neutralization belongs to the acknowledged v2 source. Merely
		// enqueueing a legacy key-up cannot prove that source is neutral.
		a.requestNativeKeyboardQuarantineLocked(nativeFaultAuthority)
	}
	a.playKeyAdmitted = nil
	a.playKeyPendingRelease = nil
	a.playMice = nil
	boundKeyboard := a.kitHost && a.session.CoreKeyboardHID && a.needsSessionDisplayLocked()
	binding, bound := a.localKeyboardBindingLocked()
	foreign := a.playHIDFailClosedLocked()
	var keyboard []remoteinput.Event
	events := make([]remoteinput.Event, 0, len(a.playHIDHeld))
	for _, event := range a.playHIDHeld {
		if (a.delegatedV2Active || a.nativeUIOnlyInFlight != 0 || a.kitSDLKeyboardGuestBlockedLocked()) &&
			(event.Device == remoteinput.DeviceKeyboard || event.Kind == remoteinput.KindKey) {
			continue
		}
		if boundKeyboard && event.Device == remoteinput.DeviceKeyboard {
			if bound {
				event.Action = remoteinput.ActionRelease
				event.Value = 0
				keyboard = append(keyboard, event)
			}
			continue
		}
		if foreign {
			continue
		}
		if event.Device == remoteinput.DeviceMouse {
			events = append(events, remoteinput.MouseEvent(0, 0, 0))
			continue
		}
		event.Action = remoteinput.ActionRelease
		event.Value = 0
		if event.Kind == remoteinput.KindAxis {
			event.Action = remoteinput.ActionAbsolute
		}
		events = append(events, event)
	}
	a.playHIDHeld = nil
	if bound {
		a.queuePlayHIDBindingLocked(keyboard, &binding)
	}
	a.queuePlayHIDLocked(events)
}

// playMenuWord names the control that opens the play menu.
func playMenuWord(session SessionSnapshot, kind InputKind) string {
	switch {
	case kind == InputKeyboard || kind == InputMouse:
		return "F12"
	case session.MenuGuide:
		return "GUIDE"
	case session.OverPlay:
		return "hold SELECT"
	}
	return "SELECT"
}

func playMenuButton(snap Snapshot) (rectI, bool) {
	if !snap.GPUParked || !snap.Session.PlayMenu || snap.TapePicker.Open || snap.OSK.Open {
		return rectI{}, false
	}
	w := min(360, snap.Screen.contentWidth()-32)
	return rectI{X: snap.Screen.contentLeft() + 16, Y: snap.Screen.contentTop() + snap.Screen.contentHeight() - 62, W: w, H: 46}, w > 0
}

func drawPlayMenuButton(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	button, ok := playMenuButton(snap)
	if !ok {
		return
	}
	fillRect(dev, float32(button.X), float32(button.Y), float32(button.W), float32(button.H), 48, 84, 103, 255)
	drawLabel(dev, labels, used, "np-hardware", button.X+14, button.Y+11, button.W-28, 18, snap.padHint("Menu · "+playMenuWord(snap.Session, snap.Affinity)))
}
