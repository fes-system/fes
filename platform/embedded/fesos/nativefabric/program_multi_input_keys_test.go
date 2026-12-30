// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func TestProgrammingKeysDeliveredRowsAndBinding(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	v := f.s.Status()
	pkg, gen := v.Identity.PackageID, v.Generation
	var empty [9]uint16
	check := func(id string, g uint64, held, pressed, last [9]uint16) {
		t.Helper()
		h, down, chord := p.ProgrammingKeys(id, g)
		if h != held || down != pressed || chord != last {
			t.Fatalf("got held %x, pressed %x, last %x, want %x, %x, %x", h, down, chord, held, pressed, last)
		}
	}

	// Hold Shift and A while pressing B. Only B and Shift form the last chord.
	src.keys([8]byte{2, 0, 4}, [8]byte{2, 0, 4, 5})
	src.pads(usbhub.GamepadUpdate{State: usb.GamepadState{Buttons: 1, Hat: -1}})
	multiNext(t, p, "roll A to B while the pad maps to S")
	ab := [9]uint16{0: 1<<4 | 1<<5, 8: 2}
	b := [9]uint16{0: 1 << 5, 8: 2}
	if f.cpu.keyboardRows != combineRows(ab, [9]uint16{1: 1 << 6}) {
		t.Fatalf("expected keyboard plus pad at guest, got %x", f.cpu.keyboardRows)
	}
	check("other", gen, empty, empty, empty)
	check(pkg, gen+1, empty, empty, empty)
	check(pkg, gen, ab, ab, b)
	// The hub sends a neutral gamepad update on detach. The keyboard's
	// contribution is unchanged, so there is no new keyboard report.
	src.pads(usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}})
	multiNext(t, p, "detach controller with keyboard held")
	if f.cpu.keyboardRows != ab {
		t.Fatalf("guest keys after detach %x, want %x", f.cpu.keyboardRows, ab)
	}
	check(pkg, gen, ab, empty, b)
	src.keys([8]byte{2, 0, 4}, [8]byte{2}, [8]byte{})
	multiNext(t, p, "release the chord")
	check(pkg, gen, empty, empty, b)

	src.keys([8]byte{0, 0, 6}, [8]byte{}, [8]byte{0, 0, 7}, [8]byte{})
	multiNext(t, p, "two complete taps between frames")
	d := [9]uint16{0: 1 << 7}
	check(pkg, gen, empty, [9]uint16{0: 1<<6 | 1<<7}, d)
	check(pkg, gen, empty, empty, d)

	src.keys([8]byte{2, 0, 4}, [8]byte{}, [8]byte{0, 0, 0x34}, [8]byte{})
	multiNext(t, p, "Shift-A then plain apostrophe between frames")
	apostrophe := [9]uint16{3: 1 << 4}
	check(pkg, gen, empty, apostrophe, apostrophe)

	p.resetProgrammingKeys()
	check(pkg, gen, empty, empty, empty)
}

func TestProgrammingKeysRespectFocusNeutralizationAndFault(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	v := f.s.Status()
	checkEmpty := func() {
		t.Helper()
		h, down, last := p.ProgrammingKeys(v.Identity.PackageID, v.Generation)
		if h != ([9]uint16{}) || down != ([9]uint16{}) || last != ([9]uint16{}) {
			t.Fatalf("unexpected programming keys %x, %x, %x", h, down, last)
		}
	}
	p.cfg.App.NoteInput(tenfoot.InputGamepad, 1)
	src.keys([8]byte{0, 0, 4}, [8]byte{0, 0, 0x45})
	multiNext(t, p, "F12 neutralizes before opening menu", tenfoot.CmdHome)
	if got := p.cfg.App.Affinity().Kind; got != tenfoot.InputKeyboard {
		t.Fatalf("F12 opened with %v hints", got)
	}
	checkEmpty()
	src.keys([8]byte{}, [8]byte{0, 0, 5}, [8]byte{})
	multiNext(t, p, "keypress before focus")
	f.s.state.sessionDisplay.state = protocol.SessionDisplayFocused
	multiNext(t, p, "focus")
	checkEmpty()
	src.keys([8]byte{0, 0, 0x14}, [8]byte{})
	multiNext(t, p, "navigation in focused overlay")
	checkEmpty()
	f.s.state.sessionDisplay.state = protocol.SessionDisplayShown
	src.keys([8]byte{0, 0, 4}, [8]byte{})
	multiNext(t, p, "unfocus with key held behind release fence")
	checkEmpty()
	src.keys([8]byte{0, 0, 6}, [8]byte{})
	multiNext(t, p, "before boundary")
	p.backend.inputBoundary++
	multiNext(t, p, "new boundary")
	checkEmpty()
	f.cpu.failKeyboardAt = f.cpu.keyboardWrites + 1
	src.keys([8]byte{0, 0, 4})
	if _, err := p.Next(t.Context()); err == nil {
		t.Fatal("expected write failure")
	}
	checkEmpty()
}

func TestProgrammingKeysDevelopmentTap(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	virtual := NewVirtualMultiSource(src)
	defer virtual.Close()
	p.source = virtual
	v := f.s.Status()
	req := agentapi.DevKeyboardRequest{Action: "tap", Usage: 0x13, Modifiers: 2, HoldMS: 10}
	if _, err := virtual.DevInputKeyboard(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	multiNext(t, p, "Shift-P tapped before the next frame")
	held, down, last := p.ProgrammingKeys(v.Identity.PackageID, v.Generation)
	want := [9]uint16{1: 1 << 3, 8: 2}
	if held != ([9]uint16{}) || down != want || last != want || f.cpu.keyboardRows != held {
		t.Fatalf("got held %x, down %x, last %x, guest %x", held, down, last, f.cpu.keyboardRows)
	}
}

func TestProgrammingKeysConcurrentSampling(t *testing.T) {
	// Each bit rises once, so a press lost or double-counted while draining
	// cannot hide behind an earlier press of the same key.
	p := &ProgramMultiInputPlatform{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for usage := byte(4); usage <= 0x7f; usage++ {
			p.recordProgrammingKeys("guest", 1, bootReportToRows([8]byte{0, 0, usage}))
		}
		p.recordProgrammingKeys("guest", 1, [9]uint16{})
	}()
	var seen [9]uint16
	sample := func() {
		_, pressed, _ := p.ProgrammingKeys("guest", 1)
		for i, bits := range pressed {
			if seen[i]&bits != 0 {
				t.Fatalf("duplicate press in row %d: %x", i, seen[i]&bits)
			}
			seen[i] |= bits
		}
	}
	for range 128 {
		sample()
	}
	<-done
	sample()
	if seen != ([9]uint16{0xfff0, 0xffff, 0xffff, 0xffff, 0xffff, 0xffff, 0xffff, 0xffff}) {
		t.Fatalf("lost press: %x", seen)
	}
}

func TestProgrammingXReachesGuest(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	v := f.s.Status()
	src.keys([8]byte{0, 0, 0x1b}, [8]byte{})
	multiNext(t, p, "plain X")
	_, pressed, _ := p.ProgrammingKeys(v.Identity.PackageID, v.Generation)
	if pressed[1]&(1<<11) == 0 {
		t.Fatal("guest lost X")
	}
}
