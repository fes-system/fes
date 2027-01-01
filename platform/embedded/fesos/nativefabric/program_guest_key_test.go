// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func guestKeyFixture(t *testing.T) (*serviceFixture, *ProgramMultiInputPlatform, *fakeMultiSource) {
	t.Helper()
	f, b, client := backendFixture(t)
	src := newFakeMultiSource()
	src.setPadDevices(usbhub.GamepadDevice{ID: 1, Name: "Controller", Kind: controllers.KindXInput, Player: 1})
	cfg := multiTestConfig()
	cfg.App = tenfoot.NewApp(tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b}), 1280, 720)
	p, err := NewProgramMultiInputPlatform(&programInputBase{}, b, src, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.App.SetGuestKeyTap(p.TapGuestKey)
	if _, err := client.Launch(t.Context(), "native-0"); err != nil {
		t.Fatal(err)
	}
	s := b.service.state
	s.view.Identity.CoreID = "fes.c64"
	s.view.Identity.ABI = protocol.ComputerABIID
	s.view.Identity.Major = 1
	s.sessionDisplayBackendOpen = func(context.Context, *programService, ProgramServiceStatus) (sessionDisplayBackend, error) {
		return &fakeSessionDisplayBackend{}, nil
	}
	s.activeDesc.Interfaces = []corepackage.Interface{
		{ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1},
		{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1},
		{ID: cg.FesComputerInterfaceKeyboardHidID, Major: 1},
	}
	b.publish()
	multiNext(t, p, "arm on neutral input")
	return f, p, src
}

func TestGuestKeyRequiresBoundFocusedHIDAndReleases(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	ctx := t.Context()
	s := p.backend.service.state
	pkg, gen := s.view.Identity.PackageID, s.view.Generation
	writes := f.cpu.keyboardWrites
	reject := func(id string, gen uint64, usage, mod uint8) {
		t.Helper()
		if err := p.TapGuestKey(ctx, id, gen, usage, mod); !errors.Is(err, ErrProgramSession) || f.cpu.keyboardWrites != writes {
			t.Fatalf("rejected tap touched hardware or got wrong error: %v, writes %d", err, f.cpu.keyboardWrites)
		}
	}
	reject(pkg, gen, 4, 0)
	s.sessionDisplay.state = protocol.SessionDisplayFocused
	reject(pkg, gen, 4, 0) // before the physical input fence
	multiNext(t, p, "focus")
	reject(strings.Repeat("b", 64), gen, 4, 0)
	reject(pkg, gen+1, 4, 0)
	reject(pkg, gen, 0, 0)
	reject(pkg, gen, 3, 1)
	reject(pkg, gen, 0x80, 0)
	src.keys([8]byte{0, 0, 0x14}, [8]byte{})
	multiNext(t, p, "physical q must not quit a focused game")
	src.keys([8]byte{0, 0, 0x1b}, [8]byte{})
	multiNext(t, p, "physical x", tenfoot.CmdSortCycle)
	if err := p.TapGuestKey(ctx, pkg, gen, 0x1f, 2); err != nil {
		t.Fatal(err)
	}
	if err := p.TapGuestKey(ctx, pkg, gen, 0, 3); err != nil {
		t.Fatal(err)
	}
	if f.cpu.keyboardWrites != writes+6 || f.cpu.keyboardRows != ([9]uint16{}) || !p.backend.service.SessionDisplayFocused() {
		t.Fatalf("guest keys or navigation leaked: writes=%d rows=%x", f.cpu.keyboardWrites-writes, f.cpu.keyboardRows)
	}
	writes = f.cpu.keyboardWrites
	s.activeDesc.Interfaces = s.activeDesc.Interfaces[:2]
	reject(pkg, gen, 4, 0)
	s.activeDesc.Interfaces = s.activeDesc.Interfaces[:3]
	s.sessionDisplay.state = protocol.SessionDisplayShown
	reject(pkg, gen, 4, 0)
}

func TestGuestKeyCancelReleasesShiftChord(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var got [][9]uint16
	write := func(io context.Context, rows [9]uint16) error {
		got = append(got, rows)
		if len(got) == 2 {
			cancel()
		}
		return io.Err()
	}
	err := tapHIDRows(ctx, write, 0x1f, 2)
	want := [][9]uint16{{8: 2}, {1: 1 << 15, 8: 2}, {}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("modifier, key or release wrong: got %x err=%v", got, err)
	}
}

func TestGuestKeyUncertainWriteRetiresTransport(t *testing.T) {
	for name, offset := range map[string]int{"modifier": 1, "press": 2, "release": 3} {
		t.Run(name, func(t *testing.T) {
			f, p, _ := guestKeyFixture(t)
			s := p.backend.service.state
			s.sessionDisplay.state = protocol.SessionDisplayFocused
			multiNext(t, p, "focus")
			f.cpu.failKeyboardAt = f.cpu.keyboardWrites + offset
			if err := p.TapGuestKey(t.Context(), s.view.Identity.PackageID, s.view.Generation, 4, 2); err == nil ||
				f.s.Status().State != ProgramRebootRequired || f.cpu.keyboardWrites != f.cpu.failKeyboardAt {
				t.Fatalf("uncertain write failed open: %v, %+v", err, f.s.Status())
			}
		})
	}
}

func TestGuestKeyboardPadHoldAndNavigation(t *testing.T) {
	f, p, src := guestKeyFixture(t)
	buttons := func(bits controllers.Button) {
		t.Helper()
		dev := src.padDevices[0]
		dev.Buttons = bits
		src.setPadDevices(dev)
		u := usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1, Buttons: uint32(bits)}, PadCount: 1}
		u.Pads[0] = usbhub.GamepadPadState{ID: 1, Player: 1, Buttons: bits}
		src.pads(u)
	}
	buttons(controllers.ButtonSelect)
	multiNext(t, p, "no live keyboard")
	if !p.pads[1].selectSince.IsZero() {
		t.Fatal("Select armed without a live keyboard")
	}
	buttons(0)
	multiNext(t, p, "release")
	app := p.cfg.App
	app.SetNativeSessionDisplay(true, f.s.SessionDisplayPicture)
	app.Start(t.Context())
	defer app.Stop()
	waitFor := func(name string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %s: %+v", name, app.Snapshot().Session)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitFor("Tenfoot session", app.GuestKeyboardAvailable)
	buttons(controllers.ButtonSelect)
	multiNext(t, p, "short Select")
	buttons(0)
	multiNext(t, p, "short release")
	buttons(controllers.ButtonSelect)
	multiNext(t, p, "hold Select")
	p.pads[1].selectSince = time.Now().Add(-2 * time.Second)
	buttons(controllers.ButtonSelect | controllers.ButtonNorth)
	buttons(controllers.ButtonSelect)
	multiNext(t, p, "late chord cancels hold")
	if !p.pads[1].selectSince.IsZero() {
		t.Fatal("combination rearmed hold without release")
	}
	buttons(0)
	buttons(controllers.ButtonSelect)
	multiNext(t, p, "fresh Select")
	if p.pads[1].selectSince.IsZero() {
		t.Fatal("Select did not start a hold")
	}
	p.pads[1].selectSince = time.Now().Add(-2 * time.Second)
	frame := multiNext(t, p, "hold without further reports", tenfoot.CmdHome)
	multiNext(t, p, "hold fires once")
	app.HandleCommand(frame.Commands[0], time.Now())
	waitFor("play menu", func() bool { return f.s.SessionDisplayFocused() && app.Snapshot().PlayMenu.Open })
	for m := app.Snapshot().PlayMenu; m.Rows[m.Index].Label != "Keyboard"; m = app.Snapshot().PlayMenu {
		if m.Index == len(m.Rows)-1 {
			t.Fatalf("no Keyboard row: %+v", m.Rows)
		}
		app.HandleCommand(tenfoot.CmdDown, time.Now())
	}
	app.HandleCommand(tenfoot.CmdSelect, time.Now())
	waitFor("focused keyboard", func() bool { return app.Snapshot().GuestKeyboard.Machine == "c64" })
	multiNext(t, p, "hold through focus transition")
	buttons(0)
	buttons(controllers.ButtonSouth)
	frame = multiNext(t, p, "choose RETURN", tenfoot.CmdSelect)
	writes := f.cpu.keyboardWrites
	app.HandleCommand(frame.Commands[0], time.Now())
	waitFor("key up", func() bool { return !app.Snapshot().GuestKeyboard.Busy })
	if k := app.Snapshot().GuestKeyboard; k.Status != "" || f.cpu.keyboardWrites != writes+2 {
		t.Fatalf("Tenfoot tap failed: %+v, writes=%d", k, f.cpu.keyboardWrites-writes)
	}
	buttons(0)
	buttons(controllers.ButtonWest)
	multiNext(t, p, "pad X", tenfoot.CmdSortCycle)
	if f.cpu.keyboardRows != ([9]uint16{}) {
		t.Fatalf("menu keys leaked: %x", f.cpu.keyboardRows)
	}
}
