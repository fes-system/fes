// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type programInputBase struct{ presents int }

func (*programInputBase) Next(context.Context) (tenfoot.PlatformInput, error) {
	return tenfoot.PlatformInput{At: time.Now()}, nil
}
func (b *programInputBase) Present(context.Context, tenfoot.Snapshot) error { b.presents++; return nil }

func TestProgramInputKeyboardReturnChord(t *testing.T) {
	for _, modifiers := range []byte{0x05, 0x14, 0x41, 0x50} {
		t.Run(fmt.Sprintf("modifiers-%02x", modifiers), func(t *testing.T) {
			f, b, c := backendFixture(t)
			source := &programKeyboardReports{}
			p, err := NewProgramInputPlatform(&programInputBase{}, b, source)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			play, err := c.Launch(ctx, "native-0")
			if err != nil {
				t.Fatal(err)
			}
			chord := []byte{modifiers, 0, 0x29, 0, 0, 0, 0, 0}
			// Held across launch, rollover and a missing report cannot arm it.
			source.reports = [][]byte{chord, chord, {0, 0, 1, 0, 0, 0, 0, 0}}
			frame, err := p.Next(ctx)
			if err != nil || len(frame.Commands) != 0 || f.cpu.keyboardRows != ([9]uint16{}) {
				t.Fatal("held launch chord escaped fence", frame, err)
			}
			// Ordinary Escape goes to the core. Adding modifiers to an already
			// held Escape is not a fresh return command.
			source.reports = [][]byte{make([]byte, 8), {0, 0, 0x29, 0, 0, 0, 0, 0}, chord}
			frame, err = p.Next(ctx)
			if err != nil || len(frame.Commands) != 0 || f.cpu.keyboardRows[2] != 1<<9 {
				t.Fatal("ordinary core Escape became return", frame, err)
			}
			source.reports = [][]byte{make([]byte, 8), {0, 0, 4, 0, 0, 0, 0, 0}}
			if _, err := p.Next(ctx); err != nil {
				t.Fatal(err)
			}
			if f.cpu.keyboardRows[0] != 1<<4 {
				t.Fatal("core press missing")
			}
			source.reports = [][]byte{chord, chord, {0, 0, 5, 0, 0, 0, 0, 0}}
			frame, err = p.Next(ctx)
			if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdStop || f.cpu.keyboardRows != ([9]uint16{}) || f.s.Status().State != ProgramRunning {
				t.Fatal("return must neutralize then request App Stop", frame, err, f.s.Status())
			}
			polls, calls := source.polls, f.cpu.calls
			frame, err = p.Next(ctx)
			if err != nil || len(frame.Commands) != 0 || source.polls != polls || f.cpu.calls != calls {
				t.Fatal("return repeated before App handled Stop", frame, err)
			}
			if _, err := c.StopExpectedStamped(ctx, play, hostclient.ClientStamp{}); err != nil {
				t.Fatal(err)
			}
			source.reports = [][]byte{chord}
			frame, err = p.Next(ctx)
			if err != nil || len(frame.Commands) != 0 {
				t.Fatal("held return leaked into menu", frame, err)
			}
			if _, err := c.Launch(ctx, "native-1"); err != nil {
				t.Fatal(err)
			}
			source.reports = [][]byte{chord, make([]byte, 8), {0, 0, 5, 0, 0, 0, 0, 0}}
			frame, err = p.Next(ctx)
			if err != nil || len(frame.Commands) != 0 || f.cpu.keyboardRows[0] != 1<<5 {
				t.Fatal("return latch or key state leaked into replacement", frame, err)
			}
		})
	}
}

func TestProgramInputKeyboardReturnNeutralizationFailure(t *testing.T) {
	f, b, c := backendFixture(t)
	source := &programKeyboardReports{}
	p, err := NewProgramInputPlatform(&programInputBase{}, b, source)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatal(err)
	}
	source.reports = [][]byte{make([]byte, 8), {1, 0, 4, 0, 0, 0, 0, 0}}
	if _, err := p.Next(ctx); err != nil {
		t.Fatal(err)
	}
	f.cpu.failKeyboardAt = f.cpu.keyboardWrites + 2
	source.reports = [][]byte{{5, 0, 0x29, 0, 0, 0, 0, 0}}
	frame, err := p.Next(ctx)
	if err == nil || len(frame.Commands) != 0 || f.s.Status().State != ProgramRebootRequired || f.lease.r.Active {
		t.Fatal("failed neutralization requested normal return", frame, err, f.s.Status())
	}
	calls, polls := f.cpu.calls, source.polls
	if _, err := p.Next(ctx); err == nil || f.cpu.calls != calls || source.polls != polls {
		t.Fatal("failed return input retried", err)
	}
}
func TestProgramInputRoutesMenuAndCoreAcrossReturn(t *testing.T) {
	f, b, c := backendFixture(t)
	source := &programKeyboardReports{}
	base := &programInputBase{}
	p, err := NewProgramInputPlatform(base, b, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewProgramInputPlatform(base, b, source); !errors.Is(err, ErrProgramBusy) {
		t.Fatal("duplicate source owner", err)
	}
	ctx := context.Background()
	source.reports = [][]byte{make([]byte, 8), {0, 0, 40, 0, 0, 0, 0, 0}}
	frame, err := p.Next(ctx)
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdSelect || f.cpu.keyboardWrites != 0 {
		t.Fatal("menu route", frame, err)
	}
	play, err := c.Launch(ctx, "native-0")
	if err != nil {
		t.Fatal(err)
	}
	source.reports = [][]byte{{0, 0, 40, 0, 0, 0, 0, 0}, make([]byte, 8), {0, 0, 22, 0, 0, 0, 0, 0}, make([]byte, 8)}
	frame, err = p.Next(ctx)
	if err != nil || len(frame.Commands) != 0 || frame.Text != "" || f.cpu.keyboardWrites != 11 || f.cpu.keyboardRows != ([9]uint16{}) {
		t.Fatal("core keys became shortcuts or lost releases", frame, err, f.cpu.keyboardWrites)
	}
	old := p.keyboard
	oldSession := p.session
	if _, err := c.StopExpectedStamped(ctx, play, hostclient.ClientStamp{}); err != nil {
		t.Fatal(err)
	}
	source.reports = [][]byte{{0, 0, 20, 0, 0, 0, 0, 0}}
	frame, err = p.Next(ctx)
	if err != nil || len(frame.Commands) != 0 || frame.Text != "" {
		t.Fatal("held core Q leaked into menu", frame, err)
	}
	source.reports = [][]byte{make([]byte, 8), {0, 0, 20, 0, 0, 0, 0, 0}}
	frame, err = p.Next(ctx)
	if err != nil || len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdQuit {
		t.Fatal("fresh menu key missing", frame, err)
	}
	play, err = c.Launch(ctx, "native-1")
	if err != nil {
		t.Fatal(err)
	}
	source.reports = [][]byte{make([]byte, 8), {0, 0, 4, 0, 0, 0, 0, 0}}
	if _, err = p.Next(ctx); err != nil {
		t.Fatal(err)
	}
	calls := f.cpu.calls
	if err := old.Disconnect(ctx); !errors.Is(err, ErrProgramSession) || f.cpu.calls != calls {
		t.Fatal("old input changed new core", err)
	}
	staleCleanup := &ProgramInputPlatform{backend: b, session: oldSession, keyboard: old}
	if err := staleCleanup.park(ctx); !errors.Is(err, ErrProgramSession) || f.cpu.calls != calls {
		t.Fatal("stale input cleanup parked replacement", err)
	}
	if f.cpu.keyboardRows[0] != 1<<4 {
		t.Fatal("new play lost key")
	}
	if err := p.Present(ctx, tenfoot.Snapshot{}); err != nil || base.presents != 1 {
		t.Fatal("present hook lost", err)
	}
}
func TestProgramInputSourceFailureParksOnlyOwnedPlay(t *testing.T) {
	for _, loseClose := range []bool{false, true} {
		t.Run(map[bool]string{false: "closed", true: "failed-close"}[loseClose], func(t *testing.T) {
			f, b, c := backendFixture(t)
			source := &programKeyboardReports{}
			p, err := NewProgramInputPlatform(&programInputBase{}, b, source)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := c.Launch(ctx, "native-0"); err != nil {
				t.Fatal(err)
			}
			source.reports = [][]byte{make([]byte, 8), {0, 0, 4, 0, 0, 0, 0, 0}}
			if _, err := p.Next(ctx); err != nil {
				t.Fatal(err)
			}
			source.err = errors.New("USB retired")
			f.cpu.loseClose = loseClose
			if _, err := p.Next(ctx); !errors.Is(err, source.err) {
				t.Fatal("failure hidden", err)
			}
			expected := ProgramParked
			if loseClose {
				expected = ProgramRebootRequired
			}
			if f.s.Status().State != expected || f.lease.r.Active {
				t.Fatal("input failure released or left running", f.s.Status())
			}
			calls, polls := f.cpu.calls, source.polls
			if _, err := p.Next(ctx); !errors.Is(err, source.err) {
				t.Fatal(err)
			}
			if result, err := c.Launch(ctx, "native-1"); err == nil && result.ErrorCode == "" {
				t.Fatal("failed input admitted launch")
			}
			if f.cpu.calls != calls || source.polls != polls {
				t.Fatal("failed source/control retried")
			}
		})
	}
}
func TestProgramInputReadyFailureAndBusyAdmission(t *testing.T) {
	f, b, c := backendFixture(t)
	source := &programKeyboardReports{}
	p, err := NewProgramInputPlatform(&programInputBase{}, b, source)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Next(ctx); !errors.Is(err, context.Canceled) || source.polls != 0 {
		t.Fatal("canceled input polled", err)
	}
	b.operation.Lock()
	_, err = p.Next(context.Background())
	b.operation.Unlock()
	if err != nil || source.polls != 0 {
		t.Fatal("transition consumed input", err)
	}
	for range 10 {
		source.reports = append(source.reports, make([]byte, 8))
	}
	if _, err := p.Next(context.Background()); err != nil || source.polls != 8 || len(source.reports) != 2 {
		t.Fatal("unbounded keyboard poll", err)
	}
	source.reports = nil
	source.err = errors.New("USB source failed in menu")
	calls := f.cpu.calls
	if _, err := p.Next(context.Background()); !errors.Is(err, source.err) {
		t.Fatal(err)
	}
	result, err := c.Launch(context.Background(), "native-0")
	if err == nil && result.ErrorCode == "" {
		t.Fatal("failed menu source allowed launch")
	}
	if f.cpu.calls != calls || f.s.Status().State != ProgramReady {
		t.Fatal("menu failure touched firmware")
	}
}

// The actual App consumes USB menu reports, executes real backend/service
// transitions, forwards held/released core snapshots, and returns three times.
type programInputApp struct {
	app           *tenfoot.App
	fixture       *serviceFixture
	source        *programKeyboardReports
	stage, cycles int
	fault         string
}

func (p *programInputApp) Next(ctx context.Context) (tenfoot.PlatformInput, error) {
	select {
	case <-ctx.Done():
		return tenfoot.PlatformInput{}, ctx.Err()
	case <-time.After(time.Millisecond):
	}
	frame := tenfoot.PlatformInput{At: time.Now()}
	view := p.app.Snapshot()
	switch p.stage {
	case 0:
		if launcherReady(view) && p.fixture.s.Status().State == ProgramReady {
			p.source.reports = [][]byte{make([]byte, 8), {0, 0, 40, 0, 0, 0, 0, 0}}
			p.stage = 1
		}
	case 1:
		if view.Session.State == "active" && p.fixture.s.Status().State == ProgramRunning {
			p.source.reports = [][]byte{{0, 0, 40, 0, 0, 0, 0, 0}, make([]byte, 8), {2, 0, 4, 0, 0, 0, 0, 0}, make([]byte, 8)}
			p.stage = 2
		}
	case 2:
		if p.fixture.cpu.keyboardRows != ([9]uint16{}) {
			return frame, errors.New("core release missing")
		}
		if p.fault != "" {
			p.source.err = errors.New("USB input failed during play")
			p.fixture.cpu.loseClose = p.fault == "close"
		} else {
			// Return through a real USB report; the fixture supplies no Stop.
			p.source.reports = [][]byte{{5, 0, 0x29, 0, 0, 0, 0, 0}}
		}
		p.stage = 3
	case 3:
		if view.Session.State == "idle" && p.fixture.s.Status().State == ProgramReady {
			p.cycles++
			p.stage = 0
			if p.cycles == 3 {
				frame.Commands = []tenfoot.Command{tenfoot.CmdQuit}
			}
		}
	}
	return frame, nil
}
func (*programInputApp) Present(context.Context, tenfoot.Snapshot) error { return nil }
func TestProgramInputFullTenfootUSBLaunchAndReturn(t *testing.T) {
	for _, fault := range []string{"", "source", "close"} {
		t.Run(map[string]string{"": "cycles", "source": "input-failure", "close": "closure-failure"}[fault], func(t *testing.T) {
			f, b, _ := backendFixture(t)
			client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 10 * time.Second})
			app := tenfoot.NewApp(client, 640, 480)
			if err := app.SetPreferenceStore(nativePreferences{}); err != nil {
				t.Fatal(err)
			}
			useLauncherRoom(t, app, nil, b)
			device, err := gfx.NewSoftware(640, 480)
			if err != nil {
				t.Fatal(err)
			}
			defer device.Close()
			source := &programKeyboardReports{}
			base := &programInputApp{app: app, fixture: f, source: source, fault: fault}
			platform, err := NewProgramInputPlatform(base, b, source)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = tenfoot.RunPlatform(ctx, app, device, platform)
			if fault != "" {
				expected := ProgramParked
				if fault == "close" {
					expected = ProgramRebootRequired
				}
				if !errors.Is(err, source.err) || f.s.Status().State != expected || f.lease.r.Active {
					t.Fatalf("failure=%v status=%+v", err, f.s.Status())
				}
				return
			}
			if err != nil {
				t.Fatalf("%v stage=%d cycles=%d", err, base.stage, base.cycles)
			}
			if base.cycles != 3 || f.s.Status().Generation != 6 || !f.lease.r.Active || f.cpu.keyboardWrites != 39 {
				t.Fatalf("cycles=%d writes=%d state=%+v", base.cycles, f.cpu.keyboardWrites, f.s.Status())
			}

		})
	}
}

type programReportFunc func() ([]byte, error)

func (f programReportFunc) PollKeyboard() ([]byte, error) { return f() }
func (f programReportFunc) PollKeyboardInto(dst []byte) (int, error) {
	r, err := f()
	if err != nil || r == nil {
		return 0, err
	}
	if len(r) == 0 || len(r) > len(dst) {
		return 0, errors.New("invalid keyboard report length")
	}
	return copy(dst, r), nil
}
func TestProgramInputCanceledReportUsesFreshOwnedCleanup(t *testing.T) {
	f, b, c := backendFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := 0
	source := programReportFunc(func() ([]byte, error) {
		polls++
		if polls == 1 {
			return make([]byte, 8), nil
		}
		cancel()
		return []byte{0, 0, 4, 0, 0, 0, 0, 0}, nil
	})
	p, err := NewProgramInputPlatform(&programInputBase{}, b, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if f.s.Status().State != ProgramParked || f.lease.r.Active || polls != 2 {
		t.Fatal("canceled input bypassed owned cleanup", f.s.Status())
	}
	calls := f.cpu.calls
	if _, err := p.Next(context.Background()); err == nil || polls != 2 || f.cpu.calls != calls {
		t.Fatal("canceled source retried")
	}
}

type readyKeyboardSource struct {
	ready   chan struct{}
	reports [][]byte
}

func (s *readyKeyboardSource) PollKeyboard() ([]byte, error) {
	if len(s.reports) == 0 {
		return nil, nil
	}
	r := s.reports[0]
	s.reports = s.reports[1:]
	return r, nil
}
func (s *readyKeyboardSource) PollKeyboardInto(dst []byte) (int, error) {
	r, err := s.PollKeyboard()
	if err != nil || r == nil {
		return 0, err
	}
	if len(r) == 0 || len(r) > len(dst) {
		return 0, errors.New("invalid keyboard report length")
	}
	return copy(dst, r), nil
}
func (s *readyKeyboardSource) Ready() <-chan struct{} { return s.ready }

type readyGamepadSource struct {
	ready   chan struct{}
	reports [][]byte
}

func (s *readyGamepadSource) PollGamepad() ([]byte, error) {
	if len(s.reports) == 0 {
		return nil, nil
	}
	r := s.reports[0]
	s.reports = s.reports[1:]
	return r, nil
}
func (s *readyGamepadSource) PollGamepadInto(dst []byte) (int, error) {
	r, err := s.PollGamepad()
	if err != nil || r == nil {
		return 0, err
	}
	if len(r) == 0 || len(r) > len(dst) {
		return 0, errors.New("invalid gamepad report length")
	}
	return copy(dst, r), nil
}
func (s *readyGamepadSource) Ready() <-chan struct{} { return s.ready }

func TestProgramInputWakesSerialPlatformOnUSBReady(t *testing.T) {
	for _, kind := range []string{"keyboard", "gamepad"} {
		t.Run(kind, func(t *testing.T) {
			f, b, _ := backendFixture(t)
			serialBase, err := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			// Keep UART Ready channel separate to verify both channels coexist.
			serialBase.SetReady(make(chan struct{}, 1))
			usbReady := make(chan struct{}, 1)
			var p *ProgramInputPlatform
			if kind == "keyboard" {
				src := &readyKeyboardSource{ready: usbReady}
				p, err = NewProgramInputPlatform(serialBase, b, src)
			} else {
				src := &readyGamepadSource{ready: usbReady}
				p, err = NewProgramGamepadPlatform(serialBase, b, src, gamepadDescriptor(t), input.GamepadButtons{Confirm: 1, Back: 2}, gamepadKeys())
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			// First Next sets p.last = now.
			if _, err := p.Next(ctx); err != nil {
				t.Fatal(err)
			}
			// Signal USB Ready immediately so the second Next wakes without
			// waiting for the full 50 ms frame delay.
			usbReady <- struct{}{}
			start := time.Now()
			if _, err := p.Next(ctx); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(start); elapsed >= 35*time.Millisecond {
				t.Fatalf("Next waited %v instead of waking on USB Ready", elapsed)
			}
		})
	}
}
