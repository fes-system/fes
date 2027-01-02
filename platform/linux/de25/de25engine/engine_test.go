// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeFPGA struct {
	verifyErr        error
	leaseErr         error
	sawLeaseDeadline bool
	stageErr         error
	applyErr         error
	removeErr        error
	state            string
	stateErr         error
	staged           map[string][]byte
	overlays         map[string][]byte
	leased           bool
}

func newFakeFPGA() *fakeFPGA {
	return &fakeFPGA{
		state:    "operating",
		staged:   make(map[string][]byte),
		overlays: make(map[string][]byte),
	}
}

func (f *fakeFPGA) VerifyBoardModel() error { return f.verifyErr }
func (f *fakeFPGA) AcquireLease(ctx context.Context) error {
	_, f.sawLeaseDeadline = ctx.Deadline()
	if f.leaseErr != nil {
		return f.leaseErr
	}
	f.leased = true
	return nil
}
func (f *fakeFPGA) ReleaseLease() error {
	f.leased = false
	return nil
}
func (f *fakeFPGA) StageFirmware(name string, rbf []byte) error {
	if f.stageErr != nil {
		return f.stageErr
	}
	f.staged[name] = append([]byte(nil), rbf...)
	return nil
}
func (f *fakeFPGA) ApplyOverlay(name string, dtbo []byte) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.overlays[name] = append([]byte(nil), dtbo...)
	return nil
}
func (f *fakeFPGA) RemoveOverlay(name string) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	delete(f.overlays, name)
	return nil
}
func (f *fakeFPGA) State() (string, error) { return f.state, f.stateErr }

type fakeShell struct {
	startErr    error
	quiesceErr  error
	buttons     uint16
	portButtons [4]uint16
	analog      [4][4]int8
	analogCalls int
	osdOpen     bool
	osdCalls    int
	started     bool
	quiesced    bool
	discStops   int
	cartridge   mistershell.Cartridge
	extension   string
	arcadeCalls int
	neogeoCalls int
	n64Calls    int
	options     []protocol.CoreOption
}

func (s *fakeShell) PadActions() map[string]string {
	return map[string]string{"a": "Shoot", "l2": "PAUSE", "r2": "TEST", "l3": "SERVICE", "b": "bad\nlabel"}
}
func (s *fakeShell) CoreName() string { return "TEST" }
func (s *fakeShell) Start(context.Context) error {
	s.started = true
	return s.startErr
}
func (s *fakeShell) WaitVideoReady(context.Context) error { return nil }
func (s *fakeShell) Quiesce(context.Context) error {
	s.quiesced = true
	return s.quiesceErr
}
func (s *fakeShell) StopDisc() {
	s.discStops++
}
func (s *fakeShell) SetButtons(_ context.Context, mask uint16) error {
	s.buttons = mask
	s.portButtons[0] = mask
	return nil
}
func (s *fakeShell) SetButtonsForPort(_ context.Context, port uint8, mask uint16) error {
	if port == 0 {
		s.buttons = mask
	}
	s.portButtons[port] = mask
	return nil
}
func (s *fakeShell) SetAnalog(_ context.Context, port uint8, lx, ly, rx, ry int8) error {
	s.analog[port] = [4]int8{lx, ly, rx, ry}
	s.analogCalls++
	return nil
}
func (s *fakeShell) SetOsd(_ context.Context, open bool) error {
	s.osdOpen = open
	s.osdCalls++
	return nil
}
func (s *fakeShell) LoadCartridge(_ context.Context, cartridge mistershell.Cartridge, extension string, _ mistershell.OptionResolver) error {
	s.cartridge = cartridge
	s.extension = extension
	return nil
}
func (s *fakeShell) LoadArcade(context.Context, []byte, []byte) error {
	s.arcadeCalls++
	return nil
}
func (s *fakeShell) LoadNeoGeo(context.Context, []byte) error {
	s.neogeoCalls++
	return nil
}
func (s *fakeShell) LoadN64(_ context.Context, cartridge mistershell.Cartridge, extension string, _ mistershell.OptionResolver) (mistershell.N64Game, error) {
	s.cartridge = cartridge
	s.extension = extension
	s.n64Calls++
	return mistershell.N64Game{}, nil
}
func (s *fakeShell) CoreOptions(context.Context) ([]protocol.CoreOption, error) {
	return append([]protocol.CoreOption(nil), s.options...), nil
}
func (s *fakeShell) SetCoreOption(_ context.Context, id, value uint) ([]protocol.CoreOption, error) {
	for i := range s.options {
		if s.options[i].ID == id {
			if value >= uint(len(s.options[i].Values)) {
				return nil, errors.New("value out of range")
			}
			s.options[i].Value = value
			return append([]protocol.CoreOption(nil), s.options...), nil
		}
	}
	return nil, errors.New("unknown option")
}
func (s *fakeShell) ReadBackup(context.Context) ([]byte, error) { return []byte("BACKUP"), nil }
func (s *fakeShell) ReadAudioCapturePCM([]int16, bool) (int, prshell.AudioCaptureStatus) {
	return 0, prshell.AudioCaptureUnavailable
}
func (s *fakeShell) ReadUart(int) ([]byte, bool, error) { return nil, false, nil }

func TestEngineLifecycleAndValidation(t *testing.T) {
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	eng, err := New(Config{
		FPGA:         fpga,
		OpenShell:    func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay: func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:     func(string) ([]byte, error) { return []byte{1, 2, 3, 4}, nil },
		ReadTransmitter: func(context.Context) (*Transmitter, error) {
			return &Transmitter{HotPlug: true, RxSense: true, PLLLock: true, VIC: 16}, nil
		},
		RuntimeInstanceID: "0123456789abcdef0123456789abcdef",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	ctx := context.Background()

	st := eng.Status(ctx)
	if !st.OK || st.Protocol != 2 || st.State != "idle" || st.Execution != "none" || st.Generation != nil {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	if st.MenuDisplay == nil || st.MenuDisplay.Live == nil || st.MenuDisplay.Live.Transmitter == nil || st.MenuDisplay.Live.Transmitter.VIC != 16 {
		t.Fatalf("missing ADV7513 transmitter health: %+v", st.MenuDisplay)
	}

	// Load development RBF.
	loaded := eng.LoadDevelopmentRBF(ctx, "/tmp/test.rbf")
	if !loaded.OK || loaded.State != "running_development" || loaded.Execution != "development" || loaded.Generation == nil || *loaded.Generation != 1 {
		t.Fatalf("unexpected load response: %+v", loaded)
	}
	if !shell.started {
		t.Fatal("expected shell.Start to be called on LoadDevelopmentRBF")
	}
	if !fpga.leased || len(fpga.overlays) != 1 {
		t.Fatalf("expected leased FPGA and 1 overlay, leased=%v overlays=%d", fpga.leased, len(fpga.overlays))
	}
	if eng.InstanceID() != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected InstanceID %q", eng.InstanceID())
	}
	if data, overflow, uErr := eng.ReadUart(64); uErr != nil || overflow || len(data) != 0 {
		t.Fatalf("unexpected ReadUart result: data=%v overflow=%v err=%v", data, overflow, uErr)
	}

	// Busy when loading a second RBF without stopping.
	busy := eng.LoadDevelopmentRBF(ctx, "/tmp/test2.rbf")
	if busy.OK || busy.Error == nil || busy.Error.Code != "busy" {
		t.Fatalf("expected busy error, got %+v", busy)
	}

	// Stale generation rejected on set_controller.
	stale := eng.SetController(ctx, Request{Protocol: 2, Operation: "set_controller", ExpectedGeneration: 99, Buttons: 0x05})
	if stale.OK || stale.Error == nil || stale.Error.Code != "stale_revision" {
		t.Fatalf("expected stale_revision, got %+v", stale)
	}
	// Valid set_controller forwards buttons.
	ok := eng.SetController(ctx, Request{Protocol: 2, Operation: "set_controller", ExpectedGeneration: 1, Buttons: 0x0a})
	if !ok.OK || shell.buttons != 0x0a {
		t.Fatalf("expected buttons=0x0a, got ok=%v buttons=%#x", ok.OK, shell.buttons)
	}

	// Clean Stop returns to idle.
	stopped := eng.Stop(ctx)
	if !stopped.OK || stopped.State != "idle" || stopped.Execution != "none" || !shell.quiesced || fpga.leased || len(fpga.overlays) != 0 {
		t.Fatalf("unexpected stop result: %+v leased=%v overlays=%d", stopped, fpga.leased, len(fpga.overlays))
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestEngineStopFailureLatchesRebootRequired(t *testing.T) {
	fpga := newFakeFPGA()
	shell := &fakeShell{quiesceErr: errors.New("stuck")}
	eng, err := New(Config{
		FPGA:              fpga,
		OpenShell:         func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:      func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:          func(string) ([]byte, error) { return []byte{1, 2}, nil },
		RuntimeInstanceID: "abcdef0123456789abcdef0123456789",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if r := eng.LoadDevelopmentRBF(context.Background(), "/tmp/a.rbf"); !r.OK {
		t.Fatalf("load failed: %+v", r)
	}
	stopped := eng.Stop(context.Background())
	if stopped.OK || stopped.State != "reboot_required" || stopped.Error == nil || stopped.Error.Code != "idle_failed" || stopped.Error.Phase != "recovery" {
		t.Fatalf("expected reboot_required idle_failed/recovery, got %+v", stopped)
	}
	// Subsequent loads must remain refused.
	refused := eng.LoadDevelopmentRBF(context.Background(), "/tmp/b.rbf")
	if refused.OK || refused.Error == nil || refused.Error.Code != "idle_failed" {
		t.Fatalf("expected refused load after reboot_required, got %+v", refused)
	}
}

func TestEngineStartFailureRollsBack(t *testing.T) {
	fpga := newFakeFPGA()
	shell := &fakeShell{startErr: errors.New("boom")}
	eng, err := New(Config{
		FPGA:              fpga,
		OpenShell:         func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:      func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:          func(string) ([]byte, error) { return []byte{1, 2}, nil },
		RuntimeInstanceID: "fedcba9876543210fedcba9876543210",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	resp := eng.LoadDevelopmentRBF(context.Background(), "/tmp/fail.rbf")
	if resp.OK || resp.State != "idle" || resp.Error == nil || resp.Error.Code != "io_failed" || resp.Error.Phase != "lifecycle" {
		t.Fatalf("expected idle io_failed/lifecycle, got %+v", resp)
	}
	if !shell.started || !shell.quiesced || fpga.leased || len(fpga.overlays) != 0 {
		t.Fatalf("rollback incomplete: started=%v quiesced=%v leased=%v overlays=%d", shell.started, shell.quiesced, fpga.leased, len(fpga.overlays))
	}
}

func TestServeUnixRoundTrip(t *testing.T) {
	fpga := newFakeFPGA()
	eng, err := New(Config{
		FPGA:              fpga,
		BuildOverlay:      func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:          func(string) ([]byte, error) { return []byte{1, 2}, nil },
		RuntimeInstanceID: "11111111222222223333333344444444",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	sock := filepath.Join(t.TempDir(), "runtime.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ServeUnix(ctx, sock, eng)
	}()
	// Wait briefly for listener bind.
	var conn net.Conn
	for i := 0; i < 500; i++ {
		conn, err = net.Dial("unix", sock)
		if err == nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial unix failed: %v", err)
	}
	call := func(payload string) Response {
		c, dErr := net.Dial("unix", sock)
		if dErr != nil {
			t.Fatalf("dial: %v", dErr)
		}
		defer func() { _ = c.Close() }()
		if _, wErr := c.Write([]byte(payload + "\n")); wErr != nil {
			t.Fatalf("write: %v", wErr)
		}
		line, rErr := bufio.NewReader(c).ReadBytes('\n')
		if rErr != nil {
			t.Fatalf("read: %v", rErr)
		}
		var resp Response
		if uErr := json.Unmarshal(line, &resp); uErr != nil {
			t.Fatalf("unmarshal: %v", uErr)
		}
		return resp
	}
	_ = conn.Close()

	if r := call(`{"protocol":2,"operation":"status"}`); !r.OK || r.State != "idle" {
		t.Fatalf("status failed: %+v", r)
	}
	if r := call(`{"protocol":1,"operation":"status"}`); r.OK || r.Error == nil || r.Error.Code != "unsupported_protocol" {
		t.Fatalf("bad protocol not rejected: %+v", r)
	}
	if r := call(`{"protocol":2,"operation":"bogus_op"}`); r.OK || r.Error == nil || r.Error.Code != "unsupported_interface" {
		t.Fatalf("unknown op not rejected: %+v", r)
	}
	if r := call(`{"protocol":2,"operation":"load_development_rbf","rbf":"/tmp/a.rbf","programming_profile":"wrong"}`); r.OK || r.Error == nil || r.Error.Code != "unsupported_programming_profile" {
		t.Fatalf("wrong programming_profile not rejected: %+v", r)
	}
	if r := call(`{"protocol":2,"operation":"load_development_rbf","rbf":"/tmp/a.rbf","programming_profile":"development-contained-v1"}`); !r.OK || r.State != "running_development" {
		t.Fatalf("load_development_rbf failed: %+v", r)
	}
	// Hold an open client connection with no request data and ensure cancel still exits promptly.
	idleConn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial idle conn: %v", err)
	}
	defer func() { _ = idleConn.Close() }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeUnix returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeUnix did not exit promptly with an open unfinished client connection")
	}
}

func TestEnginePartialOverlayFailureLatchesRebootRequired(t *testing.T) {
	fpga := newFakeFPGA()
	fpga.applyErr = errors.New("search path clear failed")
	fpga.removeErr = errors.New("overlay busy")
	eng, err := New(Config{
		FPGA:              fpga,
		BuildOverlay:      func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:          func(string) ([]byte, error) { return []byte{1, 2}, nil },
		RuntimeInstanceID: "99999999888888887777777766666666",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	resp := eng.LoadDevelopmentRBF(context.Background(), "/tmp/partial.rbf")
	if resp.OK || resp.State != "reboot_required" || resp.Error == nil || resp.Error.Code != "idle_failed" || resp.Error.Phase != "recovery" {
		t.Fatalf("expected reboot_required idle_failed/recovery, got %+v", resp)
	}
	if !fpga.leased {
		t.Fatal("expected FPGA lease to stay held when overlay rollback fails")
	}
}

func TestAcquireLeaseHasDeadline(t *testing.T) {
	fpga := newFakeFPGA()
	fpga.leaseErr = context.DeadlineExceeded
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		ReadFile:       func(string) ([]byte, error) { return []byte("rbf"), nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	resp := eng.LoadDevelopmentRBF(context.Background(), "/tmp/test.rbf")
	if !fpga.sawLeaseDeadline {
		t.Fatal("expected AcquireLease to receive a context with a deadline")
	}
	if resp.OK || resp.Error == nil || resp.Error.Code != "busy" {
		t.Fatalf("expected busy error on lease deadline, got %+v", resp)
	}
}
