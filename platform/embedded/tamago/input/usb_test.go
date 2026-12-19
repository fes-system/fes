package input

import (
	"errors"
	"reflect"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/usb"
)

type reportQueue struct {
	reports [][]byte
	err     error
}

func (r *reportQueue) PollKeyboard() ([]byte, error) {
	if len(r.reports) == 0 {
		return nil, r.err
	}
	v := r.reports[0]
	r.reports = r.reports[1:]
	return v, nil
}
func (r *reportQueue) PollKeyboardInto(dst []byte) (int, error) {
	v, err := r.PollKeyboard()
	if err != nil || v == nil {
		return 0, err
	}
	if len(v) == 0 || len(v) > len(dst) {
		return 0, errors.New("invalid report length")
	}
	return copy(dst, v), nil
}
func report(modifier, usage byte) []byte { return []byte{modifier, 0, usage, 0, 0, 0, 0, 0} }

func TestUSBRealEdgesAndMapping(t *testing.T) {
	source := &reportQueue{reports: [][]byte{report(0, 79), report(0, 79), report(0, 0), report(0, 79), report(0, 0), report(2, 15), report(0, 0)}}
	keyboard, err := NewUSBKeyboard(source)
	if err != nil {
		t.Fatal(err)
	}
	got, err := keyboard.Poll()
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{{Key: "right"}, {Key: "right"}, {Key: "l", Text: "L"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events=%+v want=%+v", got, want)
	}
}
func TestUSBPollBoundAndError(t *testing.T) {
	source := &reportQueue{}
	for i := 0; i < 9; i++ {
		source.reports = append(source.reports, report(0, 0))
	}
	keyboard, _ := NewUSBKeyboard(source)
	if _, err := keyboard.Poll(); err != nil {
		t.Fatal(err)
	}
	if len(source.reports) != 1 {
		t.Fatalf("drained unbounded reports: %d", len(source.reports))
	}
	sentinel := errors.New("disconnected")
	source.err = sentinel
	if _, err := keyboard.Poll(); !errors.Is(err, sentinel) {
		t.Fatalf("error=%v", err)
	}
	if _, err := NewUSBKeyboard(nil); err == nil {
		t.Fatal("nil source accepted")
	}
}
func TestUSBShiftTabAndRollover(t *testing.T) {
	source := &reportQueue{reports: [][]byte{report(2, 43)}}
	keyboard, _ := NewUSBKeyboard(source)
	got, err := keyboard.Poll()
	if err != nil || len(got) != 1 || got[0].Key != "shift-tab" {
		t.Fatalf("events=%v error=%v", got, err)
	}
	source.reports = [][]byte{report(0, 1)}
	if events, err := keyboard.Poll(); err != nil || len(events) != 0 {
		t.Fatalf("rollover produced actions or stopped input: %v %v", events, err)
	}
	source.reports = [][]byte{report(2, 43)}
	got, err = keyboard.Poll()
	if err != nil || len(got) != 0 {
		t.Fatalf("rollover lost prior held state: %v %v", got, err)
	}
}

func TestUSBPressZeroAllocs(t *testing.T) {
	samples := []usb.KeyEvent{
		{Usage: 4, Pressed: true},
		{Usage: 4, Pressed: true, Modifiers: 2},
		{Usage: 30, Pressed: true, Modifiers: 2},
		{Usage: 40, Pressed: true},
		{Usage: 43, Pressed: true, Modifiers: 2},
		{Usage: 45, Pressed: true, Modifiers: 2},
	}
	allocs := testing.AllocsPerRun(50, func() {
		for _, s := range samples {
			ev, ok := USBKeyPress(s)
			if !ok || ev.Key == "" {
				t.Fatalf("USBKeyPress(%+v) failed", s)
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("USBKeyPress allocated %.2f objects/batch, want 0", allocs)
	}
}

func TestUSBKeyToTerminalBytes(t *testing.T) {
	cases := []struct {
		ev   usb.KeyEvent
		want string
		ok   bool
	}{
		{usb.KeyEvent{Usage: 4, Pressed: false}, "", false},
		{usb.KeyEvent{Usage: 4, Pressed: true}, "a", true},
		{usb.KeyEvent{Usage: 4, Pressed: true, Modifiers: 0x02}, "A", true},
		{usb.KeyEvent{Usage: 6, Pressed: true, Modifiers: 0x01}, "\x03", true},  // Ctrl-C
		{usb.KeyEvent{Usage: 7, Pressed: true, Modifiers: 0x01}, "\x04", true},  // Ctrl-D
		{usb.KeyEvent{Usage: 15, Pressed: true, Modifiers: 0x10}, "\x0c", true}, // Ctrl-L
		{usb.KeyEvent{Usage: 48, Pressed: true, Modifiers: 0x01}, "\x1d", true}, // Ctrl-]
		{usb.KeyEvent{Usage: 40, Pressed: true}, "\r", true},
		{usb.KeyEvent{Usage: 42, Pressed: true}, "\x7f", true},
		{usb.KeyEvent{Usage: 76, Pressed: true}, "\x1b[3~", true},
		{usb.KeyEvent{Usage: 82, Pressed: true}, "\x1b[A", true},
		{usb.KeyEvent{Usage: 81, Pressed: true}, "\x1b[B", true},
		{usb.KeyEvent{Usage: 79, Pressed: true}, "\x1b[C", true},
		{usb.KeyEvent{Usage: 80, Pressed: true}, "\x1b[D", true},
	}
	for _, tc := range cases {
		got, ok := USBKeyToTerminalBytes(tc.ev)
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("USBKeyToTerminalBytes(%+v) = (%q, %v), want (%q, %v)", tc.ev, got, ok, tc.want, tc.ok)
		}
	}
}

func TestUSBKeyboardPollTerminalBytes(t *testing.T) {
	src := &reportQueue{reports: [][]byte{
		report(0, 0x14), // 'q'
		report(0, 0x28), // Enter
		report(0, 0x29), // Escape -> closeConsole
	}}
	kb, err := NewUSBKeyboard(src)
	if err != nil {
		t.Fatal(err)
	}
	raw, closeConsole, err := kb.PollTerminalBytes()
	if err != nil || !closeConsole || string(raw) != "q\r" {
		t.Fatalf("PollTerminalBytes got raw=%q close=%v err=%v, want \"q\\r\", true, nil", raw, closeConsole, err)
	}
}
