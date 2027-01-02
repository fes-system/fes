package protocol

import (
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
)

const (
	InputVersion     uint8 = 1
	InputTypeInput   uint8 = 1
	InputTypePing    uint8 = 2
	InputTypePong    uint8 = 3
	InputTypeReceipt uint8 = 4
	// InputTypeTap asks a capable target bridge to send both HID edges. Its
	// ServerMonoNS field carries the expected target core generation, while
	// Value is the fixed hold duration in milliseconds.
	InputTypeTap uint8 = 5
	// InputTypeTapChord carries a nonzero HID modifier mask in Reserved.
	InputTypeTapChord uint8 = 6
	// A DS sample is one atomic absolute position. ServerMonoNS carries
	// the attached generation, as it does for HID taps.
	InputDeviceNDSTouch uint8 = 3
	InputKindNDSTouch   uint8 = 5
	// PING and RECEIPT use the same flag bit for different purposes.
	InputFlagReceiptRequested uint16 = 1
	InputFlagReceiptRejected  uint16 = 1
	// A tap probe is made only for an explicit tap. Older bridges reject the
	// unknown flag before any input is sent.
	InputFlagTapProbe          uint16 = 2
	InputFlagTapSupported      uint16 = 2
	InputFlagTapChordProbe     uint16 = 4
	InputFlagTapChordSupported uint16 = 4
	// InputFlagReceiptRefused on a tap or chord RECEIPT tells the host that the
	// target sink refused the tap before any press reached the device and kept
	// the input stream open.
	InputFlagReceiptRefused uint16 = 8
	InputTapHoldMS          int32  = 60
	InputCodeButtonC        uint16 = 108
	InputCodeButtonX        uint16 = 109
	InputCodeButtonY        uint16 = 110
	InputCodeButtonL        uint16 = 111
	InputCodeButtonR        uint16 = 112
	// A pad with sticks (fes.gamepad.analog) also has its triggers and stick
	// clicks. Only a core that declares the interface takes these codes.
	InputCodeButtonL2 uint16 = 113
	InputCodeButtonR2 uint16 = 114
	InputCodeButtonL3 uint16 = 115
	InputCodeButtonR3 uint16 = 116
	inputMagic               = "MSTR"
	inputHeaderSize          = 16
	inputPayloadSize         = 32
)

type InputHeader struct {
	Type    uint8
	Flags   uint16
	Session uint64
}
type InputFrame struct {
	Header       InputHeader
	Seq          uint32
	ClientMonoNS uint64
	ServerMonoNS uint64
	Player       uint8
	Device       uint8
	Kind         uint8
	Action       uint8
	Code         uint16
	Reserved     uint16
	Value        int32
}

func EncodeInputFrame(f InputFrame) ([]byte, error) {
	if !validInputFrame(f) {
		return nil, fmt.Errorf("invalid input frame")
	}
	b := make([]byte, 4+inputHeaderSize+inputPayloadSize)
	binary.LittleEndian.PutUint32(b, uint32(len(b)-4))
	copy(b[4:8], inputMagic)
	b[8] = InputVersion
	b[9] = f.Header.Type
	binary.LittleEndian.PutUint16(b[10:], f.Header.Flags)
	binary.LittleEndian.PutUint64(b[12:], f.Header.Session)
	p := b[20:]
	binary.LittleEndian.PutUint32(p, f.Seq)
	binary.LittleEndian.PutUint64(p[4:], f.ClientMonoNS)
	binary.LittleEndian.PutUint64(p[12:], f.ServerMonoNS)
	p[20] = f.Player
	p[21] = f.Device
	p[22] = f.Kind
	p[23] = f.Action
	binary.LittleEndian.PutUint16(p[24:], f.Code)
	binary.LittleEndian.PutUint16(p[26:], f.Reserved)
	binary.LittleEndian.PutUint32(p[28:], uint32(f.Value))
	return b, nil
}

func DecodeInputFrame(r io.Reader, max uint32) (InputFrame, error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return InputFrame{}, err
	}
	if n > max || n != inputHeaderSize+inputPayloadSize {
		return InputFrame{}, fmt.Errorf("invalid frame length %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return InputFrame{}, err
	}
	if string(b[:4]) != inputMagic || b[4] != InputVersion {
		return InputFrame{}, fmt.Errorf("invalid frame header")
	}
	f := InputFrame{Header: InputHeader{Type: b[5], Flags: binary.LittleEndian.Uint16(b[6:]), Session: binary.LittleEndian.Uint64(b[8:])}}
	p := b[16:]
	f.Seq = binary.LittleEndian.Uint32(p)
	f.ClientMonoNS = binary.LittleEndian.Uint64(p[4:])
	f.ServerMonoNS = binary.LittleEndian.Uint64(p[12:])
	f.Player = p[20]
	f.Device = p[21]
	f.Kind = p[22]
	f.Action = p[23]
	f.Code = binary.LittleEndian.Uint16(p[24:])
	f.Reserved = binary.LittleEndian.Uint16(p[26:])
	f.Value = int32(binary.LittleEndian.Uint32(p[28:]))
	if !validInputFrame(f) {
		return InputFrame{}, fmt.Errorf("invalid input fields")
	}
	return f, nil
}

// NDSTouch decodes one physical 1280x720 HDMI position or a neutral release.
func (f InputFrame) NDSTouch() (x, y int, down, ok bool) {
	x, y = int(uint16(f.Value)), int(uint32(f.Value)>>16)
	down = f.Code == 1
	ok = f.Player == 0 && f.Device == InputDeviceNDSTouch && f.Kind == InputKindNDSTouch &&
		f.Action == 2 && f.Code <= 1 && x < 1280 && y < 720 && (down || f.Value == 0)
	return
}

func validInputFrame(f InputFrame) bool {
	if (f.Header.Type != InputTypeInput && f.Header.Type != InputTypePing && f.Header.Type != InputTypePong && f.Header.Type != InputTypeReceipt && f.Header.Type != InputTypeTap && f.Header.Type != InputTypeTapChord) ||
		f.Header.Session == 0 || f.Player > 3 || (f.Header.Type != InputTypeTapChord && f.Reserved != 0) {
		return false
	}
	switch f.Header.Type {
	case InputTypePing:
		if f.Header.Flags != 0 && f.Header.Flags != InputFlagReceiptRequested && f.Header.Flags != InputFlagTapProbe && f.Header.Flags != InputFlagTapChordProbe {
			return false
		}
	case InputTypeReceipt:
		if f.Header.Flags != 0 && f.Header.Flags != InputFlagReceiptRejected && f.Header.Flags != InputFlagReceiptRefused && f.Header.Flags != InputFlagTapSupported && f.Header.Flags != InputFlagTapSupported|InputFlagReceiptRejected && f.Header.Flags != InputFlagTapChordSupported && f.Header.Flags != InputFlagTapChordSupported|InputFlagReceiptRejected {
			return false
		}
	default:
		if f.Header.Flags != 0 {
			return false
		}
	}
	if f.Header.Type == InputTypeTap || f.Header.Type == InputTypeTapChord {
		return f.Player == 0 && f.Device == 0 && f.Kind == 0 && f.Action == 1 &&
			f.Code != 0 && f.Value == InputTapHoldMS && f.ServerMonoNS != 0 && f.Seq != 0 &&
			(f.Header.Type != InputTypeTapChord || f.Reserved > 0 && f.Reserved <= 255)
	}
	if f.Header.Type != InputTypeInput {
		if f.Player != 0 || f.Device != 0 || f.Kind != 0 || f.Action != 0 || f.Code != 0 || f.Reserved != 0 || f.Value != 0 {
			return false
		}
		if f.Header.Type == InputTypePing {
			return f.ServerMonoNS == 0
		}
		return f.ServerMonoNS != 0
	}
	if f.Device == InputDeviceNDSTouch {
		_, _, _, ok := f.NDSTouch()
		return ok && f.ServerMonoNS != 0 && f.Seq != 0
	}
	if f.Device == 2 {
		return f.Player == 0 && f.Kind == 4 && f.Action == 3 && f.Code <= 3
	}
	return f.Device <= 1 && f.Kind <= 2 && f.Action <= 2
}

type SequenceTracker struct {
	last uint32
	seen bool
}

// ObserveTransient rejects equal sequences because relative motion is additive.
func (s *SequenceTracker) ObserveTransient(seq uint32) (bool, bool) {
	if s.seen && seq <= s.last {
		return false, false
	}
	return s.Observe(seq)
}

func (s *SequenceTracker) Accept(seq uint32) bool {
	accepted, _ := s.Observe(seq)
	return accepted
}

// Observe accepts monotonic sequence numbers and reports forward gaps.
func (s *SequenceTracker) Observe(seq uint32) (accepted, gap bool) {
	if !s.seen || seq >= s.last {
		if s.seen && seq > s.last && seq-s.last > 1 {
			gap = true
		}
		s.last = seq
		s.seen = true
		return true, gap
	}
	return false, false
}

type SessionHello struct {
	Version uint8
	Session uint64
	Token   []byte
}
type SessionGuard struct {
	Version uint8
	Session uint64
	Token   []byte
}

func (g SessionGuard) Validate(h SessionHello) error {
	if h.Version != g.Version || h.Session != g.Session || len(h.Token) != len(g.Token) || subtle.ConstantTimeCompare(h.Token, g.Token) != 1 {
		return fmt.Errorf("session validation failed")
	}
	return nil
}

type StateSnapshot struct {
	Pressed []uint16
	Axes    map[uint16]int16
}
type InputState struct {
	pressed map[uint16]bool
	axes    map[uint16]int16
}

func NewInputState() *InputState {
	return &InputState{pressed: map[uint16]bool{}, axes: map[uint16]int16{}}
}
func (s *InputState) Apply(f InputFrame) error {
	if f.Header.Type != InputTypeInput {
		return fmt.Errorf("unsupported control frame")
	}
	if s.pressed == nil {
		s.pressed = make(map[uint16]bool)
	}
	if s.axes == nil {
		s.axes = make(map[uint16]int16)
	}
	if f.Kind == 0 {
		if f.Action == 1 {
			s.pressed[f.Code] = true
		} else if f.Action == 0 {
			delete(s.pressed, f.Code)
		} else {
			return fmt.Errorf("invalid key action")
		}
		return nil
	}
	if f.Kind == 2 && f.Action == 2 {
		s.axes[f.Code] = int16(f.Value)
		return nil
	}
	return fmt.Errorf("unsupported state event")
}
func (s *InputState) Pressed(c uint16) bool { return s.pressed[c] }
func (s *InputState) ApplySnapshot(x StateSnapshot) {
	s.pressed = map[uint16]bool{}
	for _, c := range x.Pressed {
		s.pressed[c] = true
	}
	s.axes = map[uint16]int16{}
	for c, v := range x.Axes {
		s.axes[c] = v
	}
}
