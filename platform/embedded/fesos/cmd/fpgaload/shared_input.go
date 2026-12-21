//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/input"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/usbcontrol"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The backend serializes report polls and transition callbacks. These local
// counters distinguish successful polling calls from delivered reports. An
// idle keyboard can NAK every request. Neither counter grants authority.
type programUSBMetrics struct {
	reports atomic.Uint64
	polls   atomic.Uint64
}

var sharedInputMetrics programUSBMetrics

func (m *programUSBMetrics) count(report []byte, err error) ([]byte, error) {
	if err == nil {
		m.polls.Add(1)
		if report != nil {
			m.reports.Add(1)
		}
	}
	return report, err
}
func (m *programUSBMetrics) countInto(n int, err error) (int, error) {
	if err == nil {
		m.polls.Add(1)
		if n > 0 {
			m.reports.Add(1)
		}
	}
	return n, err
}
func (m *programUSBMetrics) boundary(ctx context.Context, source input.PollingControl, pause bool) error {
	var err error
	phase := "resume"
	if pause {
		phase = "pause"
		err = source.PausePolling(ctx)
	} else {
		err = source.ResumePolling(ctx)
	}
	if err != nil {
		return err
	}
	r, valid := programUSBClient.LastReceipt()
	v := programService.Status()
	if !valid || !r.Active || !r.Confirmed || r.Generation != 2 || r.Owner != v.Owner ||
		(v.State != nativefabric.ProgramReady && v.State != nativefabric.ProgramRunning) {
		return errors.New("shared USB boundary lost owned input or native session")
	}
	fmt.Printf("FES_NATIVE_SHARED_USB INPUT phase=%s state=%s native_generation=%d owner=%x generation=%d reports=%d polls=%d\n", phase, v.State, v.Generation, r.Owner, r.Generation, m.reports.Load(), m.polls.Load())
	return nil
}

type programInputDiagnostics struct {
	modeName atomic.Pointer[string]
	snap     atomic.Pointer[agentapi.InputDiagnosticsSnapshot]
	metrics  *programUSBMetrics
}

var sharedInputDiagnostics = programInputDiagnostics{metrics: &sharedInputMetrics}

func (d *programInputDiagnostics) setMode(mode string) {
	if d == nil {
		return
	}
	m := mode
	d.modeName.Store(&m)
	d.store(agentapi.InputDiagnosticsSnapshot{Mode: mode})
}

func (d *programInputDiagnostics) mode() string {
	if d == nil {
		return ""
	}
	if p := d.modeName.Load(); p != nil {
		return *p
	}
	return ""
}

func (d *programInputDiagnostics) store(s agentapi.InputDiagnosticsSnapshot) {
	if d == nil {
		return
	}
	cp := s
	d.snap.Store(&cp)
}

func (d *programInputDiagnostics) InputDiagnostics() agentapi.InputDiagnosticsSnapshot {
	if d == nil {
		return agentapi.InputDiagnosticsSnapshot{}
	}
	var out agentapi.InputDiagnosticsSnapshot
	if cur := d.snap.Load(); cur != nil {
		out = *cur
	}
	if out.Mode == "" {
		out.Mode = d.mode()
	}
	if d.metrics != nil {
		out.Polls = d.metrics.polls.Load()
		out.Reports = d.metrics.reports.Load()
	}
	return out
}

type sharedProgramKeyboard struct {
	source  *usbcontrol.Source
	metrics *programUSBMetrics
}

func (s *sharedProgramKeyboard) PollKeyboard() ([]byte, error) {
	r, e := s.source.PollKeyboard()
	return s.metrics.count(r, e)
}
func (s *sharedProgramKeyboard) PollKeyboardInto(dst []byte) (int, error) {
	n, e := s.source.PollKeyboardInto(dst)
	return s.metrics.countInto(n, e)
}
func (s *sharedProgramKeyboard) PausePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.source, true)
}
func (s *sharedProgramKeyboard) ResumePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.source, false)
}
func (s *sharedProgramKeyboard) Ready() <-chan struct{} {
	return s.source.Ready()
}

type sharedProgramGamepad struct {
	source  *usbcontrol.GamepadSource
	metrics *programUSBMetrics
}

func (s *sharedProgramGamepad) PollGamepad() ([]byte, error) {
	r, e := s.source.PollGamepad()
	return s.metrics.count(r, e)
}
func (s *sharedProgramGamepad) PollGamepadInto(dst []byte) (int, error) {
	n, e := s.source.PollGamepadInto(dst)
	return s.metrics.countInto(n, e)
}
func (s *sharedProgramGamepad) PausePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.source, true)
}
func (s *sharedProgramGamepad) ResumePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.source, false)
}
func (s *sharedProgramGamepad) Ready() <-chan struct{} {
	return s.source.Ready()
}

type sharedProgramMulti struct {
	hub         *usbhub.Hub
	metrics     *programUSBMetrics
	diag        *programInputDiagnostics
	initialized bool
	lastKB      int
	lastMouse   int
	lastPad     int
	lastBTGen   uint64
	lastPads    int
	lastPadMeta [usbhub.MaxGamepadDevices]struct {
		id      int
		player  uint8
		vendor  uint16
		product uint16
	}
	padBuf [usbhub.MaxGamepadDevices]usbhub.GamepadDevice
}

func (s *sharedProgramMulti) syncDiagnostics() {
	if s == nil || s.diag == nil || s.hub == nil {
		return
	}
	kb, mouse, pad := s.hub.WiredCounts()
	btGen := s.hub.BluetoothGeneration()
	nPads := s.hub.GamepadDevicesInto(s.padBuf[:])
	changed := !s.initialized || kb != s.lastKB || mouse != s.lastMouse || pad != s.lastPad || btGen != s.lastBTGen || nPads != s.lastPads
	if !changed {
		for i := 0; i < nPads; i++ {
			dev := &s.padBuf[i]
			prev := &s.lastPadMeta[i]
			if dev.ID != prev.id || uint8(dev.Player) != prev.player || dev.Vendor != prev.vendor || dev.Product != prev.product {
				changed = true
				break
			}
		}
	}
	if !changed {
		return
	}
	s.initialized = true
	s.lastKB, s.lastMouse, s.lastPad = kb, mouse, pad
	s.lastBTGen, s.lastPads = btGen, nPads
	for i := 0; i < nPads; i++ {
		s.lastPadMeta[i].id = s.padBuf[i].ID
		s.lastPadMeta[i].player = uint8(s.padBuf[i].Player)
		s.lastPadMeta[i].vendor = s.padBuf[i].Vendor
		s.lastPadMeta[i].product = s.padBuf[i].Product
	}

	snap := agentapi.InputDiagnosticsSnapshot{
		Mode:           s.diag.mode(),
		WiredKeyboards: kb,
		WiredMice:      mouse,
		WiredGamepads:  pad,
	}
	if nPads > 0 {
		snap.Gamepads = make([]agentapi.InputGamepadSnapshot, 0, nPads)
		for i := 0; i < nPads; i++ {
			dev := s.padBuf[i]
			var vendor, product string
			if dev.Vendor != 0 || dev.Product != 0 {
				vendor = fmt.Sprintf("%04x", dev.Vendor)
				product = fmt.Sprintf("%04x", dev.Product)
			}
			snap.Gamepads = append(snap.Gamepads, agentapi.InputGamepadSnapshot{
				ID:        dev.ID,
				Name:      dev.Name,
				Vendor:    vendor,
				Product:   product,
				Kind:      dev.Kind.String(),
				Bluetooth: dev.Bluetooth,
				Player:    dev.Player,
			})
		}
	}
	bt := s.hub.BluetoothSnapshot()
	btSnap := &agentapi.BluetoothDiagnosticsSnapshot{
		DongleConnected: bt.DongleConnected,
		DongleName:      bt.DongleName,
		PairingActive:   bt.PairingActive,
		ConnectedCount:  bt.ConnectedCount,
		BondedCount:     len(bt.Devices),
		BondsPending:    bt.BondsPending,
		BondsSaveFailed: bt.BondsSaveFailed,
	}
	if len(bt.Devices) > 0 {
		btSnap.Devices = make([]agentapi.BluetoothDeviceSnapshot, 0, len(bt.Devices))
		for _, d := range bt.Devices {
			btSnap.Devices = append(btSnap.Devices, agentapi.BluetoothDeviceSnapshot{
				Address:   d.Address,
				Name:      d.Name,
				Kind:      d.Kind.String(),
				Connected: d.Connected,
				Slot:      d.Slot,
			})
		}
	}
	snap.Bluetooth = btSnap
	s.diag.store(snap)
}

func (s *sharedProgramMulti) Service() error {
	err := s.hub.Service()
	if err == nil {
		s.metrics.polls.Add(1)
	}
	s.syncDiagnostics()
	return err
}
func (s *sharedProgramMulti) ServiceFast() error {
	err := s.hub.ServiceFast()
	if err == nil {
		s.metrics.polls.Add(1)
	}
	s.syncDiagnostics()
	return err
}
func (s *sharedProgramMulti) NextKeyboardReport() ([8]byte, bool) {
	rep, ok := s.hub.NextKeyboardReport()
	if ok {
		s.metrics.reports.Add(1)
	}
	return rep, ok
}
func (s *sharedProgramMulti) NextGamepadUpdate() (usbhub.GamepadUpdate, bool) {
	upd, ok := s.hub.NextGamepadUpdate()
	if ok {
		s.metrics.reports.Add(1)
	}
	return upd, ok
}
func (s *sharedProgramMulti) NextMouseUpdate() (usbhub.MouseUpdate, bool) {
	upd, ok := s.hub.NextMouseUpdate()
	if ok {
		s.metrics.reports.Add(1)
	}
	return upd, ok
}
func (s *sharedProgramMulti) GamepadGeneration() uint64 { return s.hub.GamepadGeneration() }
func (s *sharedProgramMulti) GamepadDevicesInto(dst []usbhub.GamepadDevice) int {
	return s.hub.GamepadDevicesInto(dst)
}
func (s *sharedProgramMulti) KeyboardNeutral() bool { return s.hub.KeyboardNeutral() }
func (s *sharedProgramMulti) GamepadNeutral() bool  { return s.hub.GamepadNeutral() }
func (s *sharedProgramMulti) MouseNeutral() bool    { return s.hub.MouseNeutral() }
func (s *sharedProgramMulti) SetGameplayActive(active bool) error {
	return s.hub.SetGameplayActive(active)
}
func (s *sharedProgramMulti) StartPairing(d time.Duration) error { return s.hub.StartPairing(d) }
func (s *sharedProgramMulti) StopPairing() error                 { return s.hub.StopPairing() }
func (s *sharedProgramMulti) PairingActive() bool                { return s.hub.PairingActive() }
func (s *sharedProgramMulti) PairingRemaining() time.Duration    { return s.hub.PairingRemaining() }
func (s *sharedProgramMulti) BluetoothSnapshot() usbhub.BluetoothSnapshot {
	return s.hub.BluetoothSnapshot()
}
func (s *sharedProgramMulti) BluetoothGeneration() uint64 { return s.hub.BluetoothGeneration() }
func (s *sharedProgramMulti) ForgetBluetoothDevice(address string) error {
	return s.hub.ForgetBluetoothDevice(address)
}
func (s *sharedProgramMulti) SetPlayerPort(padID int, player int) error {
	err := s.hub.SetPlayerPort(padID, player)
	if err == nil {
		s.syncDiagnostics()
	}
	return err
}
func (s *sharedProgramMulti) ClearPlayerPort(padID int) error {
	err := s.hub.ClearPlayerPort(padID)
	if err == nil {
		s.syncDiagnostics()
	}
	return err
}
func (s *sharedProgramMulti) SaveBondsIfDirty(ctx context.Context) (bool, error) {
	return s.hub.SaveBondsIfDirty(ctx)
}
func (s *sharedProgramMulti) PausePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.hub, true)
}
func (s *sharedProgramMulti) ResumePolling(ctx context.Context) error {
	return s.metrics.boundary(ctx, s.hub, false)
}
func (s *sharedProgramMulti) Ready() <-chan struct{} { return s.hub.Ready() }

type programDevInputProxy struct {
	target atomic.Pointer[nativefabric.VirtualMultiSource]
}

func (p *programDevInputProxy) set(v *nativefabric.VirtualMultiSource) {
	if p != nil {
		p.target.Store(v)
	}
}

func (p *programDevInputProxy) unavailable() *protocol.APIError {
	return &protocol.APIError{
		Code:    protocol.CodeUnavailable,
		Message: "virtual input source requires USB multi input mode",
	}
}

func (p *programDevInputProxy) DevInputStatus(ctx context.Context) (agentapi.DevInputStatus, *protocol.APIError) {
	if p == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	v := p.target.Load()
	if v == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	return v.DevInputStatus(ctx)
}

func (p *programDevInputProxy) DevInputKeyboard(ctx context.Context, req agentapi.DevKeyboardRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	if p == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	v := p.target.Load()
	if v == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	return v.DevInputKeyboard(ctx, req)
}

func (p *programDevInputProxy) DevInputGamepad(ctx context.Context, req agentapi.DevGamepadRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	if p == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	v := p.target.Load()
	if v == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	return v.DevInputGamepad(ctx, req)
}

func (p *programDevInputProxy) DevInputMouse(ctx context.Context, req agentapi.DevMouseRequest) (agentapi.DevInputStatus, *protocol.APIError) {
	if p == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	v := p.target.Load()
	if v == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	return v.DevInputMouse(ctx, req)
}

func (p *programDevInputProxy) DevInputReset(ctx context.Context) (agentapi.DevInputStatus, *protocol.APIError) {
	if p == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	v := p.target.Load()
	if v == nil {
		return agentapi.DevInputStatus{}, p.unavailable()
	}
	return v.DevInputReset(ctx)
}

type programRemoteInputProxy struct {
	target atomic.Pointer[nativefabric.RemoteInputBridge]
}

func (p *programRemoteInputProxy) set(b *nativefabric.RemoteInputBridge) {
	if p != nil {
		p.target.Store(b)
	}
}

func (p *programRemoteInputProxy) bridge() (*nativefabric.RemoteInputBridge, error) {
	if p == nil {
		return nil, errors.New("remote input is unavailable")
	}
	b := p.target.Load()
	if b == nil {
		return nil, errors.New("remote input is unavailable")
	}
	return b, nil
}

func (p *programRemoteInputProxy) Attach(ctx context.Context, spec agentapi.RemoteInputSpec) (*agentapi.LocalKeyboardBinding, error) {
	b, err := p.bridge()
	if err != nil {
		return nil, err
	}
	return b.Attach(ctx, spec)
}

func (p *programRemoteInputProxy) GrantLocalKeyboard(ctx context.Context, session uint64, binding agentapi.LocalKeyboardBinding) error {
	b, err := p.bridge()
	if err != nil {
		return err
	}
	return b.GrantLocalKeyboard(ctx, session, binding)
}

func (p *programRemoteInputProxy) Detach(ctx context.Context, session uint64) error {
	b, err := p.bridge()
	if err != nil {
		return err
	}
	return b.Detach(ctx, session)
}

func (p *programRemoteInputProxy) ValidateStream(session uint64) error {
	b, err := p.bridge()
	if err != nil {
		return err
	}
	return b.ValidateStream(session)
}

func (p *programRemoteInputProxy) ServeStream(ctx context.Context, session uint64, conn net.Conn, buffered *bufio.Reader) error {
	b, err := p.bridge()
	if err != nil {
		return err
	}
	return b.ServeStream(ctx, session, conn, buffered)
}
