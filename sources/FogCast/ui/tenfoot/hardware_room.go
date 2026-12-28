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
const colecoArcadeRoomID = "example.coleco-arcade"

// gameInfoRoomID is the Game info screen the GAMES Home opens on a game.
const gameInfoRoomID = "example.game-info"
const colecoCoreID = "fes.coleco"
const maxPendingPlayHID = 128
const colecoCartridgeSessionStatus = "Coleco cartridges are fixed for this launch. Stop and choose another title from the library."
const colecoSelectorUnavailableStatus = "The Coleco title selector is unavailable."
const colecoRunningDestinationStatus = "The running Coleco cartridge is fixed."
const colecoRunningDestinationAction = "Stop to choose another title."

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

func (a *App) colecoSessionLocked() bool {
	// Another ColecoVision core, such as a MiSTer port, has no hardware room.
	if a.session.CorePackage != nil {
		return a.session.CorePackage.CoreID == colecoCoreID ||
			sessionHasCoreInterface(a.session, "fes.expansion.coleco-bus", 2)
	}
	return a.session.System == string(protocol.SystemColecoVision)
}

func (a *App) playingRoomIDLocked() string {
	if a.colecoSessionLocked() {
		if !a.sessionLiveMediaOfferedLocked() {
			return colecoArcadeRoomID
		}
		return hardwareRoomID
	}
	return a.playingSetupRoomLocked()
}

func playingRoomLabel(session SessionSnapshot) string {
	if session.Coleco && !session.MediaSelector {
		return "Coleco selector"
	}
	return "Hardware room"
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

func (a *App) playingHardwareRoomAvailableLocked() bool {
	if !a.liveControlsOfferedLocked() || a.session.State != "active" || a.sessionDisplayBusy || a.stopPhase == "stopping" || a.retryStopLock {
		return false
	}
	if a.needsSessionDisplayLocked() && (a.sessionLiveMediaOfferedLocked() || (a.guestKeyTap != nil && a.guestKeyboardMachineLocked() != "")) {
		return true
	}
	if a.colecoSessionLocked() {
		if a.roomsIndex == nil {
			return false
		}
		pack, ok := a.roomsIndex.Find(colecoArcadeRoomID)
		return ok && pack.Valid()
	}
	if a.roomsIndex == nil {
		return false
	}
	if a.playingSetupCoreLocked() == "" {
		// The package lookup chooses the room on Confirm, without depending
		// on a filtered shelf or disabling controls while metadata loads.
		for _, id := range []string{hardwareRoomID, systemRoomID} {
			if pack, ok := a.roomsIndex.Find(id); ok && pack.Valid() {
				return true
			}
		}
		return false
	}
	pack, ok := a.roomsIndex.Find(a.playingSetupRoomLocked())
	return ok && pack.Valid()
}

// On a kit, open the active machine's media selector directly. A Coleco
// format-4 session opens its catalog because its cartridge is ROM-linked.
// Both routes preserve the running session and kit lease.
const playingHardwareRoomStatus = "Hardware room · the machine is still running"
const playingColecoSelectorStatus = "Coleco title selector · the machine is still running"

// The captured launch or exact active package identifies the running model.
// A filtered or reloading shelf is not a source of live session identity.
// A running package with an active cassette unit the hardware room serves
// plays there: fes.media.zx81-tape (the ZX81 shell models), whatever its core
// id, or the fes.media.blob cassette of an older fes.simple-computer package
// whose catalog family is zx81, which the room's tape picker also loads. The
// generic blob alone is not a ZX81 tape (the SMS package declares the same ABI
// and blob), so without a zx81 catalog entry such a core uses the system room.
func (a *App) playingSetupRoomLocked() string {
	if core := a.playingSetupCoreLocked(); core != "" && a.hardwareRoomCassetteSessionLocked(core, a.playingSetupSession) {
		return hardwareRoomID
	}
	return systemRoomID
}

func (a *App) playingSetupCoreLocked() string {
	if samePlayHIDSession(a.playingSetupSession, a.session) {
		return a.playingSetupCoreID
	}
	return ""
}

func (a *App) clearPlayingSetupLocked() {
	a.playingSetupRequest++
	if a.playingSetupCancel != nil {
		a.playingSetupCancel()
	}
	a.playingSetupSession = hostclient.SessionResult{}
	a.playingSetupCoreID, a.playingSetupPending, a.playingSetupCancel = "", false, nil
	a.playingSetupRoom = nil
}

func (a *App) rememberPlayingSetupLocked(coreID string) {
	a.clearPlayingSetupLocked()
	a.playingSetupSession = a.session
	if a.session.CorePackage != nil {
		value := *a.session.CorePackage
		a.playingSetupSession.CorePackage = &value
	}
	a.playingSetupCoreID = coreID
	a.playingSetupRoom = a.room
}

// An adopted session may have no captured launch row. Read its exact active
// package without changing input focus or display, and discard a stale reply.
func (a *App) resolvePlayingSetupLocked() {
	if a.playingSetupPending && samePlayHIDSession(a.playingSetupSession, a.session) {
		return
	}
	if a.client == nil || a.session.CorePackage == nil || protocol.ValidateDigest(a.session.CorePackage.PackageID) != nil {
		a.status = "The running machine's package is unavailable. Return to play and retry."
		return
	}
	a.rememberPlayingSetupLocked("")
	prior := a.playingSetupSession
	request := a.playingSetupRequest
	a.playingSetupPending = true
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	a.playingSetupCancel = cancel
	client := a.client
	a.status = "Reading the running machine's package…"
	go func() {
		defer cancel()
		pkg, err := client.CorePackage(ctx, prior.CorePackage.PackageID)
		a.mu.Lock()
		defer a.mu.Unlock()
		if request != a.playingSetupRequest || !samePlayHIDSession(prior, a.session) || !samePlayHIDSession(prior, a.playingSetupSession) {
			return
		}
		a.playingSetupPending, a.playingSetupCancel = false, nil
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			a.status = "The running machine's package could not be read. Return to play and retry."
			return
		}
		a.playingSetupCoreID = pkg.Descriptor.Core.ID
		a.playingSetupRoom = nil
		a.openPlayingHardwareRoomLocked()
	}()
}

func (a *App) openPlayingHardwareRoomLocked() {
	if !a.playingHardwareRoomAvailableLocked() {
		return
	}
	a.nativePadFenceMappingLocked()
	directMedia := a.needsSessionDisplayLocked() && a.sessionLiveMediaOfferedLocked()
	directKeys := !directMedia && a.guestKeyboardMachineLocked() != "" && a.guestKeyTap != nil
	if !a.colecoSessionLocked() && !directMedia && !directKeys && a.playingSetupCoreLocked() == "" && a.session.CorePackage != nil {
		if coreID := strings.TrimSpace(a.session.CorePackage.CoreID); coreID != "" {
			a.rememberPlayingSetupLocked(coreID)
			a.playingSetupRoom = nil
		} else {
			a.resolvePlayingSetupLocked()
			return
		}
	}
	if a.kitSessionDisplayPlaneLocked() && !a.launcherDisplayFocusedLocked() {
		a.beginSessionDisplayLocked(protocol.SessionDisplayFocused, false)
		return
	}
	if directMedia || directKeys {
		a.roomDuringPlay = true
		a.mediaControlsDirect = true
		a.syncGPUParkLocked()
		if directMedia {
			a.openTapePickerLocked()
		} else {
			a.openGuestKeyboardLocked()
		}
		return
	}
	a.openPlayingSetupLocked()
}

func (a *App) openPlayingSetupLocked() bool {
	a.releasePlayHIDLocked()
	a.suppressHeldPlayKeysLocked()
	a.repeat.Clear()
	a.hold.Clear()
	roomID := a.playingRoomIDLocked()
	coreID := a.playingSetupCoreLocked()
	gameID := a.session.GameID
	if roomID == colecoArcadeRoomID {
		// The title selector is catalog-scoped; do not seed its navigation with
		// a library game from the current fixed cartridge.
		coreID, gameID = "", ""
	}
	if a.room == nil {
		a.openRoomWithSelectionLocked(roomID, gameID, coreID)
	} else if a.room.ID() != roomID {
		a.openNestedRoomLocked(roomID, gameID, coreID)
	} else if roomID == systemRoomID || a.playingSetupRoom != a.room {
		a.openRoomWithSelectionLocked(roomID, gameID, coreID)
	} else {
		// Reused rooms retain focus but must refresh their pre-launch snapshot.
		a.room.SetOverlay(a.roomOverlayLocked())
		a.room.Resume()
		a.dropRoomNavActionsLocked()
	}
	if a.room == nil || a.room.ID() != roomID {
		return false
	}
	a.playingSetupRoom = a.room
	a.roomDuringPlay = true
	a.roomWasParked = false // This visit already loaded or resumed the room.
	a.syncGPUParkLocked()
	a.status = playingHardwareRoomStatus
	if roomID == colecoArcadeRoomID {
		a.status = playingColecoSelectorStatus
	}
	return true
}

// beginColecoCartridgeControlsLocked opens the kit display plane as a direct
// cartridge picker. The running Coleco room is a separate Home/F12 route.
func (a *App) beginColecoCartridgeControlsLocked() bool {
	if !a.needsSessionDisplayLocked() || !a.colecoCartridgeOfferedLocked() || a.sessionLiveMediaOfferedLocked() {
		return false
	}
	a.nativePadFenceMappingLocked()
	a.roomDuringPlay = true
	a.mediaControlsDirect = true
	a.syncGPUParkLocked()
	return true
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
	a.mediaControlsDirect = false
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
// alone can always stop play (#1561). A Coleco session keeps its selector
// status instead.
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
	if !a.playingHardwareRoomAvailableLocked() {
		if a.colecoSessionLocked() {
			if down {
				a.noteActivityLocked(now)
				a.status = colecoSelectorUnavailableStatus
			}
			return true
		}
		if !stopWithoutRoom {
			return false
		}
		return a.stopWithoutRoomLocked(down, now)
	}
	if down {
		a.noteActivityLocked(now)
		a.openPlayingHardwareRoomLocked()
	}
	return true
}

// playCtrlHeldLocked reports a physical Ctrl key held on the play keyboard,
// by HID usage (left 0xE0, right 0xE4) or by its play-keyboard name.
func (a *App) playCtrlHeldLocked() bool {
	for held := range a.playKeyHeld {
		for _, key := range []string{playHeldKey("", 0xe0), playHeldKey("", 0xe4), playHeldKey("ctrl", 0)} {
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
	if a.playingHardwareRoomAvailableLocked() || a.colecoSessionLocked() {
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

// hardwareRoomWord names the control that opens a running machine's controls.
func hardwareRoomWord(session SessionSnapshot, kind InputKind) string {
	switch {
	case kind == InputKeyboard:
		return "Home or F12"
	case kind == InputMouse:
		return "Home"
	case session.KeypadSelect:
		return "GUIDE"
	case session.SelectHold && !session.ControlsOpen:
		return "hold SELECT"
	}
	return "SELECT"
}

func hardwareRoomButton(snap Snapshot) (rectI, bool) {
	if !snap.GPUParked || !snap.Session.HardwareRoom || snap.TapePicker.Open || snap.OSK.Open {
		return rectI{}, false
	}
	w := min(360, snap.Screen.contentWidth()-32)
	return rectI{X: snap.Screen.contentLeft() + 16, Y: snap.Screen.contentTop() + snap.Screen.contentHeight() - 62, W: w, H: 46}, w > 0
}

func drawHardwareRoomButton(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	button, ok := hardwareRoomButton(snap)
	if !ok {
		return
	}
	fillRect(dev, float32(button.X), float32(button.Y), float32(button.W), float32(button.H), 48, 84, 103, 255)
	drawLabel(dev, labels, used, "np-hardware", button.X+14, button.Y+11, button.W-28, 18, snap.padHint(playingRoomLabel(snap.Session)+" · "+hardwareRoomWord(snap.Session, snap.Affinity)))
}

func (a *App) hardwareRoomCassetteSessionLocked(coreID string, session hostclient.SessionResult) bool {
	tape := protocol.Zx81TapeInterface()
	if sessionHasCoreInterface(session, tape.ID, tape.Major) {
		return true
	}
	return session.CorePackage != nil && session.CorePackage.ABI.ID == "fes.simple-computer" &&
		sessionHasCoreInterface(session, "fes.media.blob", 1) &&
		a.coreInfo.InFamily(coreID, zx81FamilyID)
}
