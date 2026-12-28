package remoteinput

import (
	"fmt"
	"math"
	"sort"

	"github.com/fes-system/fes/sources/software/protocol"
)

type Device uint8

const (
	DeviceKeyboard Device = iota
	DeviceGamepad
	DeviceMouse
	DeviceNDSTouch Device = Device(protocol.InputDeviceNDSTouch)
)

type Kind uint8

const (
	KindKey Kind = iota
	KindButton
	KindAxis
	KindSystem
	KindRelative
	KindNDSTouch Kind = Kind(protocol.InputKindNDSTouch)
)

type Action uint8

const (
	ActionRelease Action = iota
	ActionPress
	ActionAbsolute
	ActionRelative
)

type Code uint16

const (
	KeyEscape       Code = 1
	KeyA            Code = 2
	KeyLeft         Code = 3
	KeyRight        Code = 4
	KeyUp           Code = 5
	KeyDown         Code = 6
	ButtonDPadUp    Code = 100
	ButtonDPadDown  Code = 101
	ButtonDPadLeft  Code = 102
	ButtonDPadRight Code = 103
	ButtonA         Code = 104
	ButtonB         Code = 105
	ButtonStart     Code = 106
	ButtonSelect    Code = 107
	ButtonC         Code = Code(protocol.InputCodeButtonC)
	ButtonX         Code = Code(protocol.InputCodeButtonX)
	ButtonY         Code = Code(protocol.InputCodeButtonY)
	ButtonL         Code = Code(protocol.InputCodeButtonL)
	ButtonR         Code = Code(protocol.InputCodeButtonR)
	ButtonL2        Code = Code(protocol.InputCodeButtonL2)
	ButtonR2        Code = Code(protocol.InputCodeButtonR2)
	ButtonL3        Code = Code(protocol.InputCodeButtonL3)
	ButtonR3        Code = Code(protocol.InputCodeButtonR3)

	AxisLeftX Code = 200
	AxisLeftY Code = 201
	// The second stick, for a core that declares fes.gamepad.analog.
	AxisRightX Code = 202
	AxisRightY Code = 203

	Keypad0    Code = 120
	Keypad9    Code = 129
	KeypadStar Code = 130
	KeypadHash Code = 131
)

type Event struct {
	// Player is a zero-based logical controller port. Omitted means port 0.
	Player uint8
	Device Device
	Kind   Kind
	Action Action
	Code   Code
	Value  int32
}

// ValidNDSTouch checks the launcher sample before it reaches the bridge.
// A press carries x in Value bits 0..15 and y in 16..31, with Code 1.
// A release has both Value and Code zero.
func ValidNDSTouch(e Event) bool {
	frame := protocol.InputFrame{Player: e.Player, Device: uint8(e.Device), Kind: uint8(e.Kind), Action: uint8(e.Action), Code: uint16(e.Code), Value: e.Value}
	_, _, _, ok := frame.NDSTouch()
	return ok
}

// MouseEvent carries one transient vector and a complete left/right snapshot.
func MouseEvent(dx, dy int16, buttons uint8) Event {
	return Event{Device: DeviceMouse, Kind: KindRelative, Action: ActionRelative,
		Code: Code(buttons), Value: int32(uint32(uint16(dx)) | uint32(uint16(dy))<<16)}
}

func MouseVector(e Event) (dx, dy int16, buttons uint8, ok bool) {
	ok = e.Player == 0 && e.Device == DeviceMouse && e.Kind == KindRelative && e.Action == ActionRelative && e.Code <= 3
	return int16(e.Value), int16(uint32(e.Value) >> 16), uint8(e.Code), ok
}

type Snapshot struct {
	Mouse        bool
	MouseButtons uint8
	Pressed      []Code
	Axes         map[Code]int16
}
type State struct {
	mouse        bool
	mouseButtons uint8
	second       *State
	pressed      map[Code]bool
	axes         map[Code]int16
}

func (s *State) Apply(e Event) error {
	if e.Device == DeviceMouse {
		_, _, buttons, ok := MouseVector(e)
		if !ok {
			return fmt.Errorf("invalid relative mouse event")
		}
		s.mouse, s.mouseButtons = true, buttons
		return nil
	}
	if e.Player > 1 || (e.Player != 0 && e.Device != DeviceGamepad) {
		return fmt.Errorf("unsupported controller port")
	}
	if e.Player == 1 {
		if s.second == nil {
			s.second = &State{}
		}
		e.Player = 0
		return s.second.Apply(e)
	}
	if e.Device > DeviceGamepad || e.Kind > KindAxis || e.Action > ActionAbsolute {
		return fmt.Errorf("unsupported input event")
	}
	if s.pressed == nil {
		s.pressed = make(map[Code]bool)
	}
	if s.axes == nil {
		s.axes = make(map[Code]int16)
	}
	if e.Kind == KindAxis {
		if e.Code < AxisLeftX || e.Code > AxisRightY {
			return fmt.Errorf("unsupported axis code %d", e.Code)
		}
		if e.Action != ActionAbsolute {
			return fmt.Errorf("axis action must be absolute")
		}
		s.axes[e.Code] = clampAxis(e.Value)
		return nil
	}
	if e.Action == ActionPress {
		s.pressed[e.Code] = true
	} else if e.Action == ActionRelease {
		delete(s.pressed, e.Code)
	} else {
		return fmt.Errorf("non-axis event cannot be absolute")
	}
	return nil
}
func (s *State) Pressed(c Code) bool { return s.pressed[c] }
func (s *State) ReleaseAll() {
	s.mouse, s.mouseButtons = false, 0
	s.pressed = make(map[Code]bool)
	s.axes = make(map[Code]int16)
	s.second = nil
}
func (s *State) SnapshotForPlayer(player uint8) Snapshot {
	if player == 0 {
		return s.Snapshot()
	}
	if player == 1 && s.second != nil {
		return s.second.Snapshot()
	}
	return Snapshot{}
}
func (s *State) Snapshot() Snapshot {
	p := make([]Code, 0, len(s.pressed))
	for c := range s.pressed {
		p = append(p, c)
	}
	sort.Slice(p, func(i, j int) bool { return p[i] < p[j] })
	a := make(map[Code]int16, len(s.axes))
	for c, v := range s.axes {
		a[c] = v
	}
	return Snapshot{Pressed: p, Axes: a, Mouse: s.mouse, MouseButtons: s.mouseButtons}
}
func clampAxis(v int32) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}
	if v < math.MinInt16 {
		return math.MinInt16
	}
	return int16(v)
}
func NormalizeKeyboard(key string, pressed bool) (Event, error) {
	m := map[string]Code{"Escape": KeyEscape, "a": KeyA, "ArrowLeft": KeyLeft, "ArrowRight": KeyRight, "ArrowUp": KeyUp, "ArrowDown": KeyDown}
	c, ok := m[key]
	if !ok {
		return Event{}, fmt.Errorf("unsupported keyboard key %q", key)
	}
	return Event{Device: DeviceKeyboard, Kind: KindKey, Action: action(pressed), Code: c}, nil
}

// SticksOnly reports a pad control that only a core taking a pad with its
// sticks reads: the second stick, a trigger or a stick click. The left stick
// is not one, since every core's D-pad follows it.
func SticksOnly(e Event) bool {
	if e.Device != DeviceGamepad {
		return false
	}
	switch e.Code {
	case ButtonL2, ButtonR2, ButtonL3, ButtonR3:
		return e.Kind == KindButton
	case AxisRightX, AxisRightY:
		return e.Kind == KindAxis
	}
	return false
}

func NormalizeGamepad(button string, pressed bool) (Event, error) {
	m := map[string]Code{"dpad-up": ButtonDPadUp, "dpad-down": ButtonDPadDown, "dpad-left": ButtonDPadLeft, "dpad-right": ButtonDPadRight, "a": ButtonA, "b": ButtonB, "c": ButtonC, "x": ButtonX, "y": ButtonY, "l": ButtonL, "r": ButtonR, "start": ButtonStart, "select": ButtonSelect,
		"l2": ButtonL2, "r2": ButtonR2, "l3": ButtonL3, "r3": ButtonR3}
	c, ok := m[button]
	if !ok {
		return Event{}, fmt.Errorf("unsupported gamepad button %q", button)
	}
	return Event{Device: DeviceGamepad, Kind: KindButton, Action: action(pressed), Code: c}, nil
}
func NormalizeAxis(axis string, value int32) (Event, error) {
	m := map[string]Code{"left-x": AxisLeftX, "left-y": AxisLeftY, "right-x": AxisRightX, "right-y": AxisRightY}
	c, ok := m[axis]
	if !ok {
		return Event{}, fmt.Errorf("unsupported gamepad axis %q", axis)
	}
	return Event{Device: DeviceGamepad, Kind: KindAxis, Action: ActionAbsolute, Code: c, Value: int32(clampAxis(value))}, nil
}
func action(pressed bool) Action {
	if pressed {
		return ActionPress
	}
	return ActionRelease
}

// EventForCode reconstructs Device/Kind from a held code. Keyboard is 0–99,
// gamepad buttons 100–199, axes 200–255, and ZX81 matrix keys 256+.
func EventForCode(code Code, action Action) Event {
	event := Event{Code: code, Action: action}
	switch {
	case code < 100:
		event.Device = DeviceKeyboard
		event.Kind = KindKey
	case code < 200:
		event.Device = DeviceGamepad
		event.Kind = KindButton
	case code < 256:
		event.Device = DeviceGamepad
		event.Kind = KindAxis
	default:
		event.Device = DeviceKeyboard
		event.Kind = KindKey
	}
	return event
}
