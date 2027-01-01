//go:build linux

package tenfoot

import (
	"fmt"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localhid"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"golang.org/x/sys/unix"
)

// yieldedDirection is a still-held hat/stick direction at the time the
// fixture is moved. Button is before user remapping, while code is the
// remapped core key used for suppression and per-player tracking.
type yieldedDirection struct {
	button     Button
	code       remoteinput.Code
	suppressed bool
	forwarded  bool
}

// Snapshot while the old player's held and suppression records still exist.
// Menu-only analog axes use in.axes, not in.hatHeld; their existing menu hold
// is unaffected by a port reassignment and must not be pressed a second time.
func (in *nativeInput) yieldedDirections(app *App) []yieldedDirection {
	if app == nil || in.player == noLocalPlayer || len(in.hatHeld) == 0 {
		return nil
	}
	var result []yieldedDirection
	seen := map[Button]bool{}
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, button := range in.hatHeld {
		if button == ButtonNone || seen[button] {
			continue
		}
		seen[button] = true
		e := remoteinput.Event{Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Code: LogicalFromButton(button)}
		if in.remap != nil {
			e = in.remap.Apply(e)
		}
		key := padKey{uint8(in.player), e.Code}
		_, sent := in.padHeld[key]
		_, tracked := app.playPadHeld[key]
		// Never synthesize a Select/Start press or a swallowed transition
		// event on the new port. Swallow its eventual release there too.
		suppressed := app.playPadSuppressed[key] || app.sessionDisplayBusy || app.sessionDisplayUncertain ||
			app.stopPhase == "stopping" || app.retryStopLock || app.playHIDFailClosedLocked() ||
			e.Code == remoteinput.ButtonSelect || e.Code == remoteinput.ButtonStart
		coreOwns := app.needsSessionDisplayLocked() && app.session.State == "active" && !app.roomDuringPlay
		result = append(result, yieldedDirection{button: button, code: e.Code, suppressed: suppressed, forwarded: sent && tracked && coreOwns})
	}
	return result
}

// Restore only directions the active machine was already seeing. The
// release/departure of the old player is sent before this is called. A
// portless fixture cannot send to a machine, and ports do not auto-compact.
func (in *nativeInput) restoreYieldedDirections(app *App, directions []yieldedDirection) {
	if app == nil || in.player == noLocalPlayer {
		return
	}
	for _, direction := range directions {
		if direction.suppressed {
			app.mu.Lock()
			if app.needsSessionDisplayLocked() && app.session.State == "active" {
				if app.playPadSuppressed == nil {
					app.playPadSuppressed = make(map[padKey]bool)
				}
				app.playPadSuppressed[padKey{uint8(in.player), direction.code}] = true
			}
			app.mu.Unlock()
			continue
		}
		if direction.forwarded {
			in.button(app, direction.button, 1, time.Now())
		}
	}
}

// mouseMotion gathers one mouse's reports while its buttons stay the same.
type mouseMotion struct {
	x, y    int32
	buttons uint8
	pending bool
}

func (m *mouseMotion) add(app *App, fd int, event remoteinput.Event) {
	dx, dy, buttons, _ := remoteinput.MouseVector(event)
	x, y := m.x+int32(dx), m.y+int32(dy)
	if m.pending && (buttons != m.buttons || x != int32(int16(x)) || y != int32(int16(y))) {
		m.flush(app, fd)
		x, y = int32(dx), int32(dy)
	}
	*m = mouseMotion{x: x, y: y, buttons: buttons, pending: true}
}

func (m *mouseMotion) flush(app *App, fd int) {
	if m.pending {
		app.HandlePlayMouseReport(fd, int16(m.x), int16(m.y), m.buttons)
	}
	*m = mouseMotion{}
}

func (ins *nativeInputs) heldKeysIOCTL() func(int, uintptr, []byte) (int, error) {
	if ins.heldKeys != nil {
		return ins.heldKeys
	}
	return nativeKeyboardBitmapIOCTL
}

// resyncPad carries on after the kernel dropped a pad's reports. It reads off
// what is still queued, asks where the pad's keys and axes are now, and
// queues, as the pad would have reported them, the keys that changed and
// every axis. What was queued is older than the answer: played after it, a
// stick push would come behind the button pressed after it.
func (ins *nativeInputs) resyncPad(in *nativeInput) bool {
	var old [nativeEventSize * 64]byte
	for reads := 0; reads < 64; reads++ {
		if n, err := unix.Read(in.fd, old[:]); n <= 0 || err != nil {
			break
		}
	}
	keys, err := nativeKeyboardBitmap(in.fd, true, ins.heldKeysIOCTL())
	if err != nil {
		return false
	}
	var axes map[uint16]int32
	if ins.padAxes != nil {
		axes = ins.padAxes(in.fd)
	} else {
		axes = nativeAxisRest(in.fd, in.device)
	}
	in.pending = in.pending[:0]
	// Releases go first, so that a button let go never reads as held with
	// one pressed since.
	for code := range in.padDown {
		if !nativeHasKey(keys, int(code)) {
			in.pending = appendNativeEvent(in.pending, 1, code, 0)
		}
	}
	for code, value := range axes {
		in.pending = appendNativeEvent(in.pending, 3, code, value)
	}
	for code := uint16(256); int(code) < 8*len(keys); code++ {
		if nativeHasKey(keys, int(code)) && !in.padDown[code] {
			in.pending = appendNativeEvent(in.pending, 1, code, 1)
		}
	}
	in.pending = appendNativeEvent(in.pending, 0, 0, 0)
	return true
}

func (ins *nativeInputs) poll(app *App, now time.Time) (bool, error) {
	ins.maybeRescan(app, now)
	ins.syncProfiles(app)
	ins.applyPlayerPorts(app)
	if ins.localKeyboardGate != nil {
		// Snapshot queries touch only fds already owned by this poll loop.
		// The App permit is false until a future reviewed activation grants it.
		ins.localKeyboardGate.snapshotUI(
			func(fd int) ([]byte, error) { return nativeKeyboardBitmap(fd, false, nativeKeyboardBitmapIOCTL) },
			func(fd int) ([]byte, error) { return nativeKeyboardBitmap(fd, true, nativeKeyboardBitmapIOCTL) },
			func(in *nativeInput, held []uint16) {
				reconcileNativeKeyboardUI(in, ins.devices, held, true, func(Command) {})
			},
			func(in *nativeInput) { reconcileNativeKeyboardUI(in, ins.devices, nil, false, func(Command) {}) },
		)
		_, _ = ins.localKeyboardGate.snapshot(
			func(fd int) ([]byte, error) { return nativeKeyboardBitmap(fd, false, nativeKeyboardBitmapIOCTL) },
			func(fd int) ([]byte, error) { return nativeKeyboardBitmap(fd, true, nativeKeyboardBitmapIOCTL) },
			func(in *nativeInput, held []uint16) {
				reconcileNativeKeyboardUI(in, ins.devices, held, true, func(Command) {})
			},
			func(in *nativeInput) { reconcileNativeKeyboardUI(in, ins.devices, nil, false, func(Command) {}) },
		)
	}
devices:
	for _, in := range append([]*nativeInput(nil), ins.devices...) {
		if in.info.GUID != "" {
			ins.syncLearner(app, in)
		}
		// A machine needs where the mouse got to, not each step on the way, so
		// one read's reports with the same buttons go out as one.
		var motion mouseMotion
		// Bound draining so a noisy device cannot starve rendering or cancellation.
		for batch := 0; batch < 8; batch++ {
			var b [nativeEventSize * 32]byte
			n, err := unix.Read(in.fd, b[:])
			if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
				if ins.localKeyboardGate != nil && in.kind == InputKeyboard && in.localKeyboardID != (localhid.DeviceID{}) && len(in.pending) == 0 {
					_ = ins.localKeyboardGate.afterReadEAGAIN(in.localKeyboardID)
				}
				break
			}
			if err != nil {
				if ins.automatic {
					ins.drop(app, in)
					continue devices
				}
				return false, fmt.Errorf("%s input: %w", ins.label, err)
			}
			if n == 0 {
				if ins.automatic {
					ins.drop(app, in)
					continue devices
				}
				return false, fmt.Errorf("%s input: device closed", ins.label)
			}
			in.pending = append(in.pending, b[:n]...)
			for len(in.pending) >= nativeEventSize {
				typ, code, value := decodeNativeEvent(in.pending[:nativeEventSize])
				in.pending = in.pending[nativeEventSize:]
				if handled, quit, _ := ins.gatedKeyboardRecord(in, typ, code, value, now); handled {
					if quit {
						return true, nil
					}
					continue
				}
				if ins.localKeyboardGate != nil && in.kind == InputNone && typ == 1 && code < 256 {
					ins.localKeyboardGate.fault(nativeFaultCapability)
					continue
				}
				if typ == 0 && code == 3 && in.kind == InputMouse && in.mapper != nil {
					// The kernel dropped reports. What was lost is only motion;
					// the buttons are read again. That also takes the button
					// events still queued, so the ones already read are older
					// than the answer and go too.
					if keys, err := nativeKeyboardBitmap(in.fd, true, ins.heldKeysIOCTL()); err == nil {
						in.pending = in.pending[:0]
						motion.add(app, in.fd, in.mapper.ResyncMouse(nativeHasKey(keys, 272), nativeHasKey(keys, 273)))
						continue
					}
				}
				if typ == 0 && code == 3 && in.kind == InputGamepad && in.mapper != nil && ins.resyncPad(in) {
					continue
				}
				if typ == 0 && code == 3 {
					if ins.automatic {
						ins.drop(app, in)
						continue devices
					}
					return false, fmt.Errorf("%s input: evdev dropped events; restart to resynchronise", ins.label)
				}
				if in.info.GUID != "" {
					ins.syncLearner(app, in)
				}
				if in.kind == InputGamepad && typ == 1 {
					if in.padDown == nil {
						in.padDown = map[uint16]bool{}
					}
					if value != 0 {
						in.padDown[code] = true
					} else {
						delete(in.padDown, code)
					}
				}
				if in.learner != nil {
					if source, ok := in.learner.Feed(typ, code, value); ok {
						app.NoteInput(InputGamepad, in.fd)
						app.LearnPadSource(in.fd, source, now)
					}
					continue
				}
				if in.kind == InputMouse && in.mapper != nil {
					if event, ok := in.mapper.Map(typ, code, value); ok {
						motion.add(app, in.fd, event)
					}
					if in.mapper.MouseFault() {
						if ins.automatic {
							ins.drop(app, in)
							continue devices
						}
						return false, fmt.Errorf("%s input: mouse report exceeds signed16 range", ins.label)
					}
					continue
				}
				if typ == 1 {
					guide := code == 316
					if in.mapper != nil {
						guide = in.mapper.Guide(code)
					}
					if in.mapper != nil && !guide {
						if ins.padEvents(app, in, in.mapper.Events(typ, code, value), now) {
							return true, nil
						}
						continue
					}
					if guide {
						session := app.Snapshot().Session
						if value == 1 {
							if command := sessionGuideCommand(session); command != CmdNone {
								app.Press(command, now)
							} else if app.coreOwnsPadInput() {
								app.NoteInput(InputGamepad, in.fd)
								app.RequestRoomlessStop(now)
							} else {
								app.NoteInput(InputGamepad, in.fd)
								in.setButton(code, CmdSettings, true)
							}
						} else if app.coreOwnsPadInput() {
							if value != 0 {
								app.NoteInput(InputGamepad, in.fd)
							}
						} else if value == 0 {
							in.setButton(code, CmdSettings, false)
						}
					} else if button := nativeButton(code); button != ButtonNone {
						in.button(app, button, value, now)
					} else if code < 256 {
						if ins.key(app, in, code, value, now) {
							return true, nil
						}
					}
				} else if typ == 3 {
					if in.mapper != nil {
						in.sticksMoved = true
						if ins.padEvents(app, in, in.mapper.Events(typ, code, value), now) {
							return true, nil
						}
					} else if code == 16 || code == 17 {
						in.hat(app, code, value, now)
					}
				}
				// Preserve quick down/up pairs even when drained in one render frame.
				if (typ == 1 && code >= 256) || (typ == 3 && in.mapper == nil && (code == 16 || code == 17)) {
					if ins.applyButtons(app, now) {
						return true, nil
					}
				}
			}
		}
		motion.flush(app, in.fd)
	}
	if app.coreOwnsPadInput() {
		if !ins.menuSuppressed {
			ins.dropMenuEdges(app)
			ins.menuSuppressed = true
			// A stick already pushed when play begins is the machine's now.
			for _, in := range ins.devices {
				if in != nil {
					in.sticksMoved = true
				}
			}
		}
		ins.sendSticks(app, now)
		return false, nil
	}
	if ins.menuSuppressed {
		ins.dropMenuEdges(app)
		ins.menuSuppressed = false
	}
	ins.restSticks(app, now)
	return ins.applyButtons(app, now), nil
}

// sendSticks tells a machine that takes sticks where each pad's sticks are
// now, once for all the pad reported since the last call. The pad's own dead
// zone handling is for menus and D-pad cores; the machine gets the whole
// travel outside a small rest zone.
func (ins *nativeInputs) sendSticks(app *App, now time.Time) {
	asked, takes := false, false
	for _, in := range ins.devices {
		if in == nil || !in.sticksMoved {
			continue
		}
		in.sticksMoved = false
		if !asked {
			asked, takes = true, app.sessionTakesSticks()
		}
		if !takes || in.mapper == nil || in.player == noLocalPlayer {
			continue
		}
		stick, _ := in.mapper.Sticks()
		var at [4]int32
		at[0], at[1] = StickTravel(stick[0], stick[1])
		at[2], at[3] = StickTravel(stick[2], stick[3])
		for i, code := range stickAxes {
			if at[i] == in.stickSent[i] {
				continue
			}
			in.stickSent[i] = at[i]
			e := remoteinput.Event{Player: uint8(in.player), Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindAxis,
				Code: code, Action: remoteinput.ActionAbsolute, Value: at[i]}
			if in.padHeld == nil {
				in.padHeld = make(map[padKey]remoteinput.Event)
			}
			if at[i] != 0 {
				in.padHeld[padKey{e.Player, code}] = e
			} else {
				delete(in.padHeld, padKey{e.Player, code})
			}
			if app.HandleLocalPad(e, now) && at[i] != 0 {
				app.NoteInput(InputGamepad, in.fd)
			}
		}
	}
}

// restSticks brings every stick the machine heard pushed back to rest once
// the launcher has the pad, as a hand leaving the stick would. A stick still
// pushed when play returns is sent again then.
func (ins *nativeInputs) restSticks(app *App, now time.Time) {
	var rest []remoteinput.Event
	for _, in := range ins.devices {
		if in == nil || in.stickSent == [4]int32{} {
			continue
		}
		for i, code := range stickAxes {
			if in.stickSent[i] == 0 {
				continue
			}
			key := padKey{uint8(in.player), code}
			delete(in.padHeld, key)
			if in.player != noLocalPlayer {
				rest = append(rest, remoteinput.Event{Player: key.player, Device: remoteinput.DeviceGamepad,
					Kind: remoteinput.KindAxis, Code: code, Action: remoteinput.ActionAbsolute})
			}
		}
		in.stickSent = [4]int32{}
	}
	if len(rest) == 0 {
		return
	}
	app.mu.Lock()
	for _, e := range rest {
		key := padKey{e.Player, e.Code}
		delete(app.playPadHeld, key)
		delete(app.playPadSuppressed, key)
	}
	feed := app.localFeed
	forward := localPadForwardLocked(app)
	app.mu.Unlock()
	if forward && feed != nil {
		for _, e := range rest {
			_ = feed.Send(e, now)
		}
	}
}

// syncLearner starts reading a pad's raw controls once Settings ›
// Controllers maps it step by step and the pad has nothing held, so the
// press that started mapping comes up through the menus. When mapping ends
// it stops, and keys still down then come up unseen.
func (ins *nativeInputs) syncLearner(app *App, in *nativeInput) {
	learning := app.PadLearning(in.fd)
	switch {
	case learning && in.learner == nil:
		if len(in.padHeld) > 0 || len(in.controls) > 0 || len(in.hatHeld) > 0 || len(in.axes) > 0 {
			return
		}
		var rest map[uint16]int32
		if ins.kindOf == nil {
			rest = nativeAxisRest(in.fd, in.device)
		}
		in.learner = controller.NewLearner(in.device, rest)
	case !learning && in.learner != nil:
		if in.mapper != nil {
			for _, code := range in.learner.HeldKeys() {
				in.mapper.Suppress(code)
			}
		}
		in.learner = nil
	}
}

func sessionGuideCommand(session SessionSnapshot) Command {
	if !session.HardwareRoom {
		return CmdNone
	}
	if session.CartridgeSwap && !session.ControlsOpen {
		return CmdSearch
	}
	return CmdHome
}

func (ins *nativeInputs) dropMenuEdges(app *App) {
	if ins == nil {
		return
	}
	for _, in := range ins.devices {
		if in == nil {
			continue
		}
		in.controls = nil
		in.axes = nil
		in.menuSelectDown = false
		in.menuSelectPending = false
		in.menuStartDown = false
		in.menuStartPending = false
		in.menuChordFired = false
		in.menuDeferred = nil
	}
	for cmd := range ins.held {
		app.Release(cmd)
		delete(ins.held, cmd)
	}
}

func nativeButton(code uint16) Button {
	switch code {
	case 304:
		return ButtonSouth
	case 305:
		return ButtonEast
	case 307:
		return ButtonNorth
	case 308:
		return ButtonWest
	case 310:
		return ButtonLeftShoulder
	case 311:
		return ButtonRightShoulder
	case 314:
		return ButtonBack
	case 315:
		return ButtonStart
	case 544:
		return ButtonDPadUp
	case 545:
		return ButtonDPadDown
	case 546:
		return ButtonDPadLeft
	case 547:
		return ButtonDPadRight
	}
	return ButtonNone
}

func (in *nativeInput) setButton(control uint16, cmd Command, down bool) {
	if in.controls == nil {
		in.controls = map[uint16]Command{}
	}
	if down {
		in.controls[control] = cmd
	} else {
		delete(in.controls, control)
	}
}

func (ins *nativeInputs) applyButtons(app *App, now time.Time) bool {
	if ins.held == nil {
		ins.held = map[Command]bool{}
	}
	pressed := map[Command]bool{}
	controlsPressed := map[Command]bool{}
	var deferred []Command
	for _, in := range ins.devices {
		if in == nil {
			continue
		}
		for _, cmd := range in.controls {
			pressed[cmd] = true
			controlsPressed[cmd] = true
		}
		if len(in.menuDeferred) > 0 {
			deferred = append(deferred, in.menuDeferred...)
			in.menuDeferred = nil
		}
	}
	for _, cmd := range deferred {
		pressed[cmd] = true
		if !controlsPressed[cmd] {
			delete(ins.held, cmd)
		}
	}
	quit := applyPressed(app, pressed, ins.held, now)
	for _, cmd := range deferred {
		if !controlsPressed[cmd] && ins.held[cmd] {
			app.Release(cmd)
			delete(ins.held, cmd)
		}
	}
	return quit
}

// padEvents takes what a pad's mapping reads from one evdev event: the
// stick or hat it moves and the buttons it presses or releases, including
// buttons a mapping puts on an axis or a hat direction.
func (ins *nativeInputs) padEvents(app *App, in *nativeInput, events []remoteinput.Event, now time.Time) bool {
	for _, e := range events {
		switch e.Kind {
		case remoteinput.KindButton:
			value := int32(0)
			if e.Action == remoteinput.ActionPress {
				value = 1
			}
			in.button(app, ButtonFromLogical(e.Code), value, now)
		case remoteinput.KindAxis:
			in.axis(app, e.Code, e.Value, now)
		}
	}
	return len(events) > 0 && ins.applyButtons(app, now)
}

// menuSettingsChordControl tracks an active Select+Start Settings chord in
// in.controls separately from single physical evdev button codes.
const menuSettingsChordControl uint16 = 0xffff

// handleMenuSettingsChord turns Select+Start into CmdSettings in menus when
// enabled on the pad (default on pads without a Guide button). Select and Start
// are deferred on press so neither cycles layout or quits while starting a
// chord; a solo tap replays its command on release instead. Returns true when
// the event has been handled or suppressed by the chord state machine.
func (in *nativeInput) handleMenuSettingsChord(app *App, e remoteinput.Event, down bool) bool {
	if !in.settingsCombo || e.Kind != remoteinput.KindButton {
		return false
	}
	var downState, pendingState *bool
	var otherDown bool
	switch e.Code {
	case remoteinput.ButtonSelect:
		downState, pendingState, otherDown = &in.menuSelectDown, &in.menuSelectPending, in.menuStartDown
	case remoteinput.ButtonStart:
		downState, pendingState, otherDown = &in.menuStartDown, &in.menuStartPending, in.menuSelectDown
	default:
		return false
	}
	var releaseTap bool
	if down {
		*downState = true
		if !otherDown && !in.menuChordFired {
			*pendingState = true
		}
	} else {
		if !*downState && !*pendingState && !in.menuChordFired {
			return false
		}
		wasPending := *pendingState
		*downState = false
		*pendingState = false
		releaseTap = wasPending && !in.menuChordFired
	}
	if in.menuSelectDown && in.menuStartDown {
		for k, cmd := range in.controls {
			if cmd == CmdLayoutCycle || cmd == CmdQuit {
				delete(in.controls, k)
			}
		}
		in.menuSelectPending = false
		in.menuStartPending = false
		in.menuChordFired = true
		in.setButton(menuSettingsChordControl, CmdSettings, true)
		app.NoteInput(InputGamepad, in.fd)
		return true
	}
	if in.menuChordFired {
		in.setButton(menuSettingsChordControl, CmdSettings, false)
		if !in.menuSelectDown && !in.menuStartDown {
			in.menuChordFired = false
		}
		return true
	}
	if releaseTap {
		if cmd := app.localPadCommand(e); cmd != CmdNone {
			if in.player == noLocalPlayer && !app.portlessPadReachesMenu(e.Code) {
				return true
			}
			in.menuDeferred = append(in.menuDeferred, cmd)
			app.NoteInput(InputGamepad, in.fd)
		}
		return true
	}
	return true
}

func (in *nativeInput) button(app *App, button Button, value int32, now time.Time) {
	if value == 2 || button == ButtonNone {
		return
	}
	app.NotePadButton(in.fd, LogicalFromButton(button), value != 0)
	e := remoteinput.Event{
		Device: remoteinput.DeviceGamepad,
		Kind:   remoteinput.KindButton,
		Code:   LogicalFromButton(button),
		Action: remoteinput.ActionRelease,
	}
	if value != 0 {
		e.Action = remoteinput.ActionPress
	}
	if in.remap != nil {
		e = in.remap.Apply(e)
	}
	if in.player == noLocalPlayer {
		if remoteinput.SticksOnly(e) {
			return
		}
		// Both controller ports belong to other pads. This pad never reaches
		// a machine. It presses menu controls only where a pad with a port
		// would, and its releases always clear them. Keypad Select follows the
		// focused launcher's confirmation mapping too.
		if value == 0 || app.portlessPadReachesMenu(e.Code) {
			if in.handleMenuSettingsChord(app, e, value != 0) {
				return
			}
			in.setButton(uint16(button), app.localPadCommand(e), value != 0)
		}
		if value != 0 {
			app.NoteInput(InputGamepad, in.fd)
		}
		return
	}
	e.Player = uint8(in.player)
	if remoteinput.SticksOnly(e) && !app.sessionTakesSticks() {
		// A trigger or a stick click: no menu reads it, and a machine that
		// takes no sticks would refuse it.
		return
	}
	key := padKey{e.Player, e.Code}
	if value != 0 {
		shared := in.holding(key)
		if in.padSent == nil {
			in.padSent = make(map[Button]padKey)
		}
		in.padSent[button] = key
		if shared {
			return
		}
	} else if sent, ok := in.padSent[button]; ok {
		// Release what this button pressed, even if the profile changed.
		key = sent
		e.Code = sent.code
		delete(in.padSent, button)
		if in.holding(key) {
			return
		}
	}
	if in.padHeld == nil {
		in.padHeld = make(map[padKey]remoteinput.Event)
	}
	if value != 0 {
		in.padHeld[key] = e
	} else {
		delete(in.padHeld, key)
	}
	if app.HandleLocalPad(e, now) {
		if value != 0 {
			app.NoteInput(InputGamepad, in.fd)
		}
		return
	}
	if remoteinput.SticksOnly(e) {
		// The launcher has the pad over a machine that takes these.
		return
	}
	if in.handleMenuSettingsChord(app, e, value != 0) {
		return
	}
	in.setButton(uint16(button), app.localPadCommand(e), value != 0)
	if value != 0 {
		app.NoteInput(InputGamepad, in.fd)
	}
}

// holding reports whether a held button already holds key on the port.
func (in *nativeInput) holding(key padKey) bool {
	for _, sent := range in.padSent {
		if sent == key {
			return true
		}
	}
	return false
}

func (in *nativeInput) localHat(app *App, code uint16, value int32, now time.Time) {
	button := ButtonNone
	if code == 16 {
		if value < 0 {
			button = ButtonDPadLeft
		} else if value > 0 {
			button = ButtonDPadRight
		}
	} else if value < 0 {
		button = ButtonDPadUp
	} else if value > 0 {
		button = ButtonDPadDown
	}
	if in.hatHeld == nil {
		in.hatHeld = map[uint16]Button{}
	}
	prev := in.hatHeld[code]
	if prev == button {
		return
	}
	if prev != ButtonNone {
		in.button(app, prev, 0, now)
	}
	if button == ButtonNone {
		delete(in.hatHeld, code)
		return
	}
	in.hatHeld[code] = button
	in.button(app, button, 1, now)
}

func (in *nativeInput) localAxis(app *App, code remoteinput.Code, value int32, now time.Time) {
	axisCode := uint16(16)
	if code == remoteinput.AxisLeftY {
		axisCode = 17
	}
	direction := int32(0)
	if value < 0 {
		direction = -1
	} else if value > 0 {
		direction = 1
	}
	in.localHat(app, axisCode, direction, now)
}

func (in *nativeInput) hat(app *App, code uint16, value int32, now time.Time) {
	in.localHat(app, code, value, now)
}

func (in *nativeInput) axis(app *App, code remoteinput.Code, value int32, now time.Time) {
	right := code == remoteinput.AxisRightX || code == remoteinput.AxisRightY
	if app.coreOwnsPadInput() {
		if in.mapper != nil && in.player != noLocalPlayer && app.sessionTakesSticks() {
			// The machine takes the stick as a stick (sendSticks), so only
			// the pad's D-pad hat presses its D-pad.
			_, hat := in.mapper.Sticks()
			in.localHat(app, 16, hat[0], now)
			in.localHat(app, 17, hat[1], now)
			return
		}
		if !right {
			in.localAxis(app, code, value, now)
		}
		return
	}
	if right {
		// No menu reads the second stick.
		return
	}
	if in.axes == nil {
		in.axes = map[uint16]Command{}
	}
	axisX, axisY := int(value), 0
	if code == remoteinput.AxisLeftY {
		axisX, axisY = 0, int(value)
	}
	old := in.axes[uint16(code)]
	cmd := CommandFromStickHeld(axisX, axisY, old)
	if cmd != old {
		in.button(app, nativeDirectionButton(old), 0, now)
		if cmd == CmdNone {
			// A stick at rest holds nothing.
			delete(in.axes, uint16(code))
		} else {
			in.axes[uint16(code)] = cmd
		}
		in.button(app, nativeDirectionButton(cmd), 1, now)
	}
}

func nativeDirectionButton(cmd Command) Button {
	switch cmd {
	case CmdUp:
		return ButtonDPadUp
	case CmdDown:
		return ButtonDPadDown
	case CmdLeft:
		return ButtonDPadLeft
	case CmdRight:
		return ButtonDPadRight
	default:
		return ButtonNone
	}
}
