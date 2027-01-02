package tenfoot

import (
	"errors"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

// Command is one focus-graph action from a gamepad, USB keyboard, or
// pointer activation (primary click maps onto the same Select/confirm path).
type Command int

const (
	CmdNone Command = iota
	CmdUp
	CmdDown
	CmdLeft
	CmdRight
	CmdSelect
	CmdBack
	CmdQuit
	CmdFilterPrev
	CmdFilterNext
	CmdSortCycle
	CmdSearch
	CmdViewPrev
	CmdViewNext
	CmdViewPicker
	CmdFavorite
	CmdStop
	CmdSafeAreaIn
	CmdSafeAreaOut
	CmdLayoutCycle
	CmdSettings
	CmdFilters
	CmdTab
	CmdTabPrev
	CmdHome
	CmdDetails
	// CmdNextDisk puts in the next disk of the running title's set (Shift+F12).
	CmdNextDisk
)

// Button is a gamepad-first control, independent of SDL.
type Button int

const (
	ButtonNone Button = iota
	ButtonDPadUp
	ButtonDPadDown
	ButtonDPadLeft
	ButtonDPadRight
	ButtonSouth
	ButtonEast
	ButtonStart
	ButtonBack
	ButtonWest
	ButtonNorth
	ButtonLeftShoulder
	ButtonRightShoulder
	// The triggers and stick clicks reach only a core that takes a pad with
	// its sticks. No menu reads them.
	ButtonLeftTrigger
	ButtonRightTrigger
	ButtonLeftStick
	ButtonRightStick
)

const (
	repeatDelay     = 280 * time.Millisecond
	repeatEvery     = 90 * time.Millisecond
	longPressMin    = 450 * time.Millisecond
	stickGate       = 16000
	stickHysteresis = 8000
)

// ButtonFromLogical maps a remapped remoteinput code onto a tenfoot Button.
func ButtonFromLogical(code remoteinput.Code) Button {
	switch code {
	case remoteinput.ButtonDPadUp:
		return ButtonDPadUp
	case remoteinput.ButtonDPadDown:
		return ButtonDPadDown
	case remoteinput.ButtonDPadLeft:
		return ButtonDPadLeft
	case remoteinput.ButtonDPadRight:
		return ButtonDPadRight
	case remoteinput.ButtonA:
		return ButtonSouth
	case remoteinput.ButtonB:
		return ButtonEast
	case remoteinput.ButtonX:
		return ButtonWest
	case remoteinput.ButtonY:
		return ButtonNorth
	case remoteinput.ButtonL:
		return ButtonLeftShoulder
	case remoteinput.ButtonR:
		return ButtonRightShoulder
	case remoteinput.ButtonStart:
		return ButtonStart
	case remoteinput.ButtonSelect:
		return ButtonBack
	case remoteinput.ButtonL2:
		return ButtonLeftTrigger
	case remoteinput.ButtonR2:
		return ButtonRightTrigger
	case remoteinput.ButtonL3:
		return ButtonLeftStick
	case remoteinput.ButtonR3:
		return ButtonRightStick
	default:
		return ButtonNone
	}
}

// LogicalFromButton is the inverse of ButtonFromLogical.
func LogicalFromButton(button Button) remoteinput.Code {
	switch button {
	case ButtonDPadUp:
		return remoteinput.ButtonDPadUp
	case ButtonDPadDown:
		return remoteinput.ButtonDPadDown
	case ButtonDPadLeft:
		return remoteinput.ButtonDPadLeft
	case ButtonDPadRight:
		return remoteinput.ButtonDPadRight
	case ButtonSouth:
		return remoteinput.ButtonA
	case ButtonEast:
		return remoteinput.ButtonB
	case ButtonWest:
		return remoteinput.ButtonX
	case ButtonNorth:
		return remoteinput.ButtonY
	case ButtonLeftShoulder:
		return remoteinput.ButtonL
	case ButtonRightShoulder:
		return remoteinput.ButtonR
	case ButtonStart:
		return remoteinput.ButtonStart
	case ButtonBack:
		return remoteinput.ButtonSelect
	case ButtonLeftTrigger:
		return remoteinput.ButtonL2
	case ButtonRightTrigger:
		return remoteinput.ButtonR2
	case ButtonLeftStick:
		return remoteinput.ButtonL3
	case ButtonRightStick:
		return remoteinput.ButtonR3
	default:
		return 0
	}
}

// CommandFromLogical maps a remapped logical event onto a focus command.
// Axis samples stay on CommandFromStickHeld; this adapter covers buttons.
func CommandFromLogical(e remoteinput.Event) Command {
	if e.Kind != remoteinput.KindButton {
		return CmdNone
	}
	return CommandFromButton(ButtonFromLogical(e.Code))
}

// CommandFromButton maps a gamepad button to a focus command.
func CommandFromButton(button Button) Command {
	switch button {
	case ButtonDPadUp:
		return CmdUp
	case ButtonDPadDown:
		return CmdDown
	case ButtonDPadLeft:
		return CmdLeft
	case ButtonDPadRight:
		return CmdRight
	case ButtonSouth:
		return CmdSelect
	case ButtonEast:
		return CmdBack
	case ButtonBack:
		return CmdLayoutCycle
	case ButtonStart:
		return CmdQuit
	case ButtonWest:
		return CmdSortCycle
	case ButtonNorth:
		return CmdSearch
	case ButtonLeftShoulder:
		return CmdFilterPrev
	case ButtonRightShoulder:
		return CmdFilterNext
	default:
		return CmdNone
	}
}

// CommandFromStick maps a left-stick axis sample to a d-pad command.
func CommandFromStick(axisX, axisY int) Command {
	return CommandFromStickHeld(axisX, axisY, CmdNone)
}

// CommandFromStickHeld maps a left-stick sample, keeping the previous
// direction until the stick recenters or the other axis wins by stickHysteresis.
func CommandFromStickHeld(axisX, axisY int, held Command) Command {
	ax, ay := absAxis(axisX), absAxis(axisY)
	if ax < stickGate && ay < stickGate {
		return CmdNone
	}
	horizontal := ax >= ay
	switch held {
	case CmdLeft, CmdRight:
		if ay >= ax+stickHysteresis && ay >= stickGate {
			horizontal = false
		} else {
			horizontal = true
		}
	case CmdUp, CmdDown:
		if ax >= ay+stickHysteresis && ax >= stickGate {
			horizontal = true
		} else {
			horizontal = false
		}
	}
	if horizontal {
		if ax < stickGate {
			// Stay on the latched axis until recenter or a hysteresis switch.
			// Dropping the latch here made medium diagonals flip every frame.
			if held == CmdLeft || held == CmdRight {
				return held
			}
			return verticalStick(axisY)
		}
		if axisX < 0 {
			return CmdLeft
		}
		return CmdRight
	}
	if ay < stickGate {
		if held == CmdUp || held == CmdDown {
			return held
		}
		if axisX < 0 {
			return CmdLeft
		}
		return CmdRight
	}
	return verticalStick(axisY)
}

func verticalStick(axisY int) Command {
	if axisY < 0 {
		return CmdUp
	}
	return CmdDown
}

func absAxis(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Repeater emits held-direction repeats without blocking the frame loop.
// Methods synchronize frame-loop input with asynchronous session handoffs.
type Repeater struct {
	mu sync.Mutex
	// held is the existing aggregate legacy contributor (pads and ordinary
	// keyboard). Native v2 contributors retain per-incarnation ownership.
	held            Command
	heldSince       time.Time
	lastFire        time.Time
	legacyOrder     uint64
	nextOrder       uint64
	nativeExhausted bool
	native          map[nativeRepeatSource]*nativeRepeatHeld
}

type nativeRepeatSource struct {
	device [16]byte
	code   uint16
}
type nativeRepeatHeld struct {
	command     Command
	order       uint64
	since, last time.Time
}

const maxNativeRepeatSources = 16 * 255

func (r *Repeater) nextOrderLocked() (uint64, bool) {
	if r.nativeExhausted || r.nextOrder == ^uint64(0) {
		// Preserve the existing legacy lane, but fail closed for native v2.
		r.nativeExhausted = true
		r.native = nil
		return 0, false
	}
	r.nextOrder++
	return r.nextOrder, true
}

// Down records a newly pressed command. Repeat only applies to movement.
func (r *Repeater) Down(cmd Command, now time.Time) Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cmd == CmdNone {
		return CmdNone
	}
	if isHoldable(cmd) {
		order, _ := r.nextOrderLocked()
		r.held = cmd
		r.heldSince = now
		r.lastFire = now
		r.legacyOrder = order
	}
	return cmd
}

// Arm starts hold-repeat for cmd without emitting a focus move.
func (r *Repeater) Arm(cmd Command, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !isHoldable(cmd) {
		return
	}
	order, _ := r.nextOrderLocked()
	r.held = cmd
	r.heldSince = now
	r.lastFire = now
	r.legacyOrder = order
}

// Up clears a held movement command.
func (r *Repeater) Up(cmd Command) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held == cmd {
		r.held = CmdNone
	}
}

// Clear drops any armed hold-repeat.
func (r *Repeater) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held = CmdNone
	r.native = nil
}

// Held returns the currently armed movement command.
func (r *Repeater) Held() Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, selected := r.selectedNativeLocked()
	if selected != nil {
		return selected.command
	}
	return r.held
}

// LegacyHeld is the aggregate pad/ordinary-keyboard repeat contributor. Pad
// rearming must not treat an independently held native key as a pad release.
func (r *Repeater) LegacyHeld() Command { r.mu.Lock(); defer r.mu.Unlock(); return r.held }

func (r *Repeater) selectedNativeLocked() (nativeRepeatSource, *nativeRepeatHeld) {
	var key nativeRepeatSource
	var selected *nativeRepeatHeld
	order := r.legacyOrder
	if r.held == CmdNone {
		order = 0
	}
	for candidate, hold := range r.native {
		if hold.order > order {
			key, selected, order = candidate, hold, hold.order
		}
	}
	return key, selected
}

// DownNative contributes an exact physical key without changing the legacy
// contributor. Up/retirement reselects a survivor without emitting a click.
func (r *Repeater) DownNative(device [16]byte, code uint16, cmd Command, now time.Time) (Command, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if device == [16]byte{} || code == 0 || code >= 256 {
		return CmdNone, errors.New("invalid native repeat source")
	}
	if r.nativeExhausted {
		return CmdNone, errors.New("native repeat order exhausted")
	}
	if cmd == CmdNone {
		return CmdNone, nil
	}
	if !isHoldable(cmd) {
		return cmd, nil
	}
	key := nativeRepeatSource{device: device, code: code}
	if r.native[key] != nil || len(r.native) >= maxNativeRepeatSources {
		return CmdNone, errors.New("duplicate or excessive native repeat source")
	}
	order, ok := r.nextOrderLocked()
	if !ok {
		return CmdNone, errors.New("native repeat order exhausted")
	}
	if r.native == nil {
		r.native = make(map[nativeRepeatSource]*nativeRepeatHeld)
	}
	r.native[key] = &nativeRepeatHeld{command: cmd, order: order, since: now, last: now}
	return cmd, nil
}

func (r *Repeater) UpNative(device [16]byte, code uint16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.native, nativeRepeatSource{device: device, code: code})
}

func (r *Repeater) RetireNative(device [16]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.native {
		if key.device == device {
			delete(r.native, key)
		}
	}
}

func (r *Repeater) ClearNative() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.native = nil
}

// Tick returns a movement command when the hold repeat interval elapses.
func (r *Repeater) Tick(now time.Time) Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, selected := r.selectedNativeLocked()
	if selected != nil {
		if now.Sub(selected.since) < repeatDelay || now.Sub(selected.last) < repeatEvery {
			return CmdNone
		}
		selected.last = now
		return selected.command
	}
	if !isHoldable(r.held) {
		return CmdNone
	}
	if now.Sub(r.heldSince) < repeatDelay {
		return CmdNone
	}
	if now.Sub(r.lastFire) < repeatEvery {
		return CmdNone
	}
	r.lastFire = now
	return r.held
}

func isHoldable(cmd Command) bool {
	switch cmd {
	case CmdUp, CmdDown, CmdLeft, CmdRight:
		return true
	default:
		return false
	}
}

// applyPressed updates hold/repeat from this frame's pressed commands.
// After a dual-direction hold/release, a still-held direction is re-armed so
// navigation repeat continues (Repeater tracks only one command). Re-arm does
// not call Press: that would walk focus and restart repeat after South/East.
func applyPressed(app *App, pressed, held map[Command]bool, now time.Time) bool {
	// Rooms own Select/X/Y, so only Back keeps its long-press (Home) there.
	gateBack := !app.SettingsOpen() && !app.AttractActive() && !app.OSKOpen() && app.browseHoldEnabled()
	gate := gateBack && !app.RoomOpen()
	for cmd := range held {
		if !pressed[cmd] {
			if app.AttractActive() {
				app.DismissAttract(now)
				app.hold.Cancel(cmd)
				app.Release(cmd)
				delete(held, cmd)
				continue
			}
			if !app.browseHoldEnabled() {
				app.hold.Cancel(cmd)
				app.Release(cmd)
				delete(held, cmd)
				continue
			}
			if fired := app.hold.Release(cmd, now); fired != CmdNone {
				app.Press(fired, now)
			}
			app.Release(cmd)
			delete(held, cmd)
		}
	}
	for cmd := range pressed {
		if cmd == CmdNone || held[cmd] {
			continue
		}
		if cmd == CmdQuit {
			// The kit launcher is supervised: exiting it just restarts the UI.
			// Never let a controller Start edge exit it, even while the host's
			// session observation is stale or a foreign run is starting.
			app.mu.Lock()
			kitHost := app.kitHost
			app.mu.Unlock()
			if kitHost {
				held[cmd] = true
				continue
			}
			return true
		}
		holdGate := gate
		if cmd == CmdBack {
			holdGate = gateBack
		}
		if app.hold.Begin(cmd, now, holdGate) {
			app.NoteActivity(now)
			held[cmd] = true
			continue
		}
		app.Press(cmd, now)
		held[cmd] = true
	}
	if !pressed[app.repeat.LegacyHeld()] {
		for cmd := range held {
			if !isHoldable(cmd) {
				continue
			}
			app.repeat.Arm(cmd, now)
			break
		}
	}
	return false
}

func (c Command) String() string {
	switch c {
	case CmdUp:
		return "up"
	case CmdDown:
		return "down"
	case CmdLeft:
		return "left"
	case CmdRight:
		return "right"
	case CmdSelect:
		return "select"
	case CmdBack:
		return "back"
	case CmdQuit:
		return "quit"
	case CmdFilterPrev:
		return "filter-prev"
	case CmdFilterNext:
		return "filter-next"
	case CmdSortCycle:
		return "sort"
	case CmdSearch:
		return "search"
	case CmdViewPrev:
		return "view-prev"
	case CmdViewNext:
		return "view-next"
	case CmdViewPicker:
		return "view-picker"
	case CmdFavorite:
		return "favorite"
	case CmdStop:
		return "stop"
	case CmdSafeAreaIn:
		return "safe-area-in"
	case CmdSafeAreaOut:
		return "safe-area-out"
	case CmdLayoutCycle:
		return "layout-cycle"
	case CmdSettings:
		return "settings"
	case CmdFilters:
		return "filters"
	case CmdTab:
		return "tab"
	case CmdNextDisk:
		return "next-disk"
	case CmdTabPrev:
		return "tab-prev"
	case CmdHome:
		return "home"
	case CmdDetails:
		return "details"
	default:
		return "none"
	}
}

func longPressCommand(cmd Command) Command {
	switch cmd {
	case CmdSelect:
		return CmdViewPicker
	case CmdSearch:
		return CmdFavorite
	case CmdSortCycle:
		return CmdFilters
	case CmdBack:
		return CmdHome
	default:
		return CmdNone
	}
}

type holdState struct {
	since time.Time
	long  bool
}

// HoldGate defers Select and Search so a long press can fire a second command.
// Its methods are safe for concurrent use: the frame loop calls Begin/Tick
// while the session poll and attract fetch may Clear.
type HoldGate struct {
	mu      sync.Mutex
	pending map[Command]holdState
}

func (g *HoldGate) Begin(cmd Command, now time.Time, gate bool) bool {
	if !gate || longPressCommand(cmd) == CmdNone {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending == nil {
		g.pending = map[Command]holdState{}
	}
	g.pending[cmd] = holdState{since: now}
	return true
}

func (g *HoldGate) Cancel(cmd Command) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.pending, cmd)
}

func (g *HoldGate) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending = nil
}

func (g *HoldGate) Release(cmd Command, now time.Time) Command {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.pending[cmd]
	if !ok {
		return CmdNone
	}
	delete(g.pending, cmd)
	if state.long {
		return CmdNone
	}
	if now.Sub(state.since) >= longPressMin {
		return longPressCommand(cmd)
	}
	return cmd
}

func (g *HoldGate) Tick(now time.Time) Command {
	g.mu.Lock()
	defer g.mu.Unlock()
	for cmd, state := range g.pending {
		if state.long || now.Sub(state.since) < longPressMin {
			continue
		}
		state.long = true
		g.pending[cmd] = state
		if long := longPressCommand(cmd); long != CmdNone {
			return long
		}
	}
	return CmdNone
}
