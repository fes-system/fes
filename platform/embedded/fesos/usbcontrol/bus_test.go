// SPDX-License-Identifier: GPL-3.0-or-later
package usbcontrol

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

type busTestPipe struct {
	addr      uint8
	ep        usb.EndpointDescriptor
	polls     int
	writes    int
	doneCalls int
	intervals int
	closes    int
}

func (p *busTestPipe) DeviceAddress() uint8             { return p.addr }
func (p *busTestPipe) Endpoint() usb.EndpointDescriptor { return p.ep }
func (p *busTestPipe) PollInto([]byte) (int, error)     { p.polls++; return 0, nil }
func (p *busTestPipe) Write([]byte) error               { p.writes++; return nil }
func (p *busTestPipe) WriteDone() (bool, error)         { p.doneCalls++; return true, nil }
func (p *busTestPipe) SetIntervalOverride(time.Duration) { p.intervals++ }
func (p *busTestPipe) Close() error                     { p.closes++; return nil }

type busTestHost struct {
	irqTestDriver
	services   int
	ctrlCalls  int
	openPipes  int
	lastPipe   *busTestPipe
	serviceErr error
	devices    []usb.BusDevice
	events     []usb.HostEvent
}

func (b *busTestHost) Service() error {
	b.services++
	return b.serviceErr
}
func (b *busTestHost) NextEvent() (usb.HostEvent, bool) {
	if len(b.events) == 0 {
		return usb.HostEvent{}, false
	}
	ev := b.events[0]
	b.events = b.events[1:]
	return ev, true
}
func (b *busTestHost) Devices() []usb.BusDevice { return b.devices }
func (b *busTestHost) ControlTransfer(uint8, byte, byte, uint16, uint16, []byte) (int, error) {
	b.ctrlCalls++
	return 0, nil
}
func (b *busTestHost) OpenPipe(addr uint8, ep usb.EndpointDescriptor) (usb.Pipe, error) {
	b.openPipes++
	b.lastPipe = &busTestPipe{addr: addr, ep: ep}
	return b.lastPipe, nil
}

func TestBusHostActualCFirmwareLifecycleIRQAndPause(t *testing.T) {
	var nilBus *BusHost
	if err := nilBus.Service(); !errors.Is(err, ErrRetired) {
		t.Fatalf("nil BusHost Service=%v", err)
	}
	if err := nilBus.EnableIRQ(nil, 125); !errors.Is(err, ErrRetired) {
		t.Fatalf("nil BusHost EnableIRQ=%v", err)
	}
	nilBus.DisableIRQ()
	if nilBus.Ready() != nil || nilBus.IRQCount() != 0 {
		t.Fatal("nil BusHost returned non-zero IRQ state")
	}

	p := newRPC(t)
	ctx := context.Background()
	c, err := New(ctx, p, 17)
	if err != nil {
		t.Fatal(err)
	}

	drv := &busTestHost{
		irqTestDriver: irqTestDriver{ready: make(chan struct{}, 1), count: 7},
		devices: []usb.BusDevice{
			{Address: 2, Speed: usb.SpeedHigh},
		},
		events: []usb.HostEvent{
			{Kind: usb.DeviceAttached, Device: usb.BusDevice{Address: 2, Speed: usb.SpeedHigh}},
		},
	}
	bus, err := OpenBus(ctx, c, func() (usb.BusHost, error) {
		v, ok := c.LastReceipt()
		if !ok || !v.Active || v.Confirmed {
			t.Fatal("driver opened before acquire", v)
		}
		p.model(t, 0)
		return drv, nil
	})
	if err != nil {
		t.Fatalf("OpenBus: %v", err)
	}

	// Verify GICv3 IRQ wiring uses guarded receipt predicate and exposes Ready/IRQCount.
	if err := bus.EnableIRQ(nil, 125); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	if drv.guard == nil || !drv.guard() {
		t.Fatal("IRQ guard did not validate active confirmed lease")
	}
	if bus.Ready() != drv.ready || bus.IRQCount() != 7 {
		t.Fatalf("unexpected Ready/IRQCount: %v %d", bus.Ready(), bus.IRQCount())
	}

	// Verify BusHost operations while active.
	if err := bus.Service(); err != nil || drv.services != 1 {
		t.Fatalf("Service: err=%v services=%d", err, drv.services)
	}
	if ev, ok := bus.NextEvent(); !ok || ev.Kind != usb.DeviceAttached || ev.Device.Address != 2 {
		t.Fatalf("NextEvent: ok=%t ev=%+v", ok, ev)
	}
	if devs := bus.Devices(); len(devs) != 1 || devs[0].Address != 2 {
		t.Fatalf("Devices: %+v", devs)
	}
	if _, err := bus.ControlTransfer(2, 0x20, 0, 0, 0, nil); err != nil || drv.ctrlCalls != 1 {
		t.Fatalf("ControlTransfer: err=%v calls=%d", err, drv.ctrlCalls)
	}
	pipe, err := bus.OpenPipe(2, usb.EndpointDescriptor{Address: 0x81, TransferType: usb.TransferInterrupt, MaxPacketSize: 16})
	if err != nil || drv.openPipes != 1 || pipe == nil || pipe.DeviceAddress() != 2 || pipe.Endpoint().Address != 0x81 {
		t.Fatalf("OpenPipe: err=%v opens=%d pipe=%v", err, drv.openPipes, pipe)
	}
	rawPipe := drv.lastPipe
	var rx [16]byte
	if _, err := pipe.PollInto(rx[:]); err != nil || rawPipe.polls != 1 {
		t.Fatalf("pipe.PollInto active: err=%v polls=%d", err, rawPipe.polls)
	}
	if err := pipe.Write(rx[:4]); err != nil || rawPipe.writes != 1 {
		t.Fatalf("pipe.Write active: err=%v writes=%d", err, rawPipe.writes)
	}
	if ok, err := pipe.WriteDone(); !ok || err != nil || rawPipe.doneCalls != 1 {
		t.Fatalf("pipe.WriteDone active: ok=%t err=%v calls=%d", ok, err, rawPipe.doneCalls)
	}
	pipe.SetIntervalOverride(time.Millisecond)
	if rawPipe.intervals != 1 {
		t.Fatalf("pipe.SetIntervalOverride active: intervals=%d", rawPipe.intervals)
	}

	// PausePolling blocks control/pipe operations (including retained pipe Close!) and makes Service a no-op.
	if err := bus.PausePolling(ctx); err != nil || !drv.paused {
		t.Fatalf("PausePolling: err=%v paused=%t", err, drv.paused)
	}
	if err := bus.Service(); err != nil || drv.services != 1 {
		t.Fatalf("Service while paused ran driver: err=%v services=%d", err, drv.services)
	}
	if _, err := bus.ControlTransfer(2, 0x20, 0, 0, 0, nil); !errors.Is(err, ErrTransition) {
		t.Fatalf("ControlTransfer while paused=%v, want ErrTransition", err)
	}
	if err := pipe.Close(); !errors.Is(err, ErrTransition) || rawPipe.closes != 0 {
		t.Fatalf("retained pipe.Close while paused touched hardware: err=%v closes=%d", err, rawPipe.closes)
	}
	if _, err := pipe.PollInto(rx[:]); !errors.Is(err, ErrTransition) || rawPipe.polls != 1 {
		t.Fatalf("retained pipe.PollInto while paused touched hardware: err=%v polls=%d", err, rawPipe.polls)
	}
	if err := bus.ResumePolling(ctx); err != nil || drv.paused {
		t.Fatalf("ResumePolling: err=%v paused=%t", err, drv.paused)
	}

	// Close pauses polling, stops EL3 lease, and disables/retires IRQ.
	copied := *bus
	if err := copied.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pipe.Close(); !errors.Is(err, ErrRetired) || rawPipe.closes != 0 {
		t.Fatalf("retained pipe.Close after BusHost.Close touched hardware: err=%v closes=%d", err, rawPipe.closes)
	}
	if !drv.paused || drv.enabled || drv.retires+drv.disables == 0 {
		t.Fatalf("Close did not drain/disable driver: paused=%t enabled=%t disables=%d retires=%d",
			drv.paused, drv.enabled, drv.disables, drv.retires)
	}
	if drv.guard() {
		t.Fatal("IRQ guard still true after Close")
	}
	if err := bus.Service(); !errors.Is(err, ErrRetired) {
		t.Fatalf("Service after Close=%v, want ErrRetired", err)
	}
	if p.metrics[2] != 0 {
		t.Fatalf("firmware metrics not stopped: %+v", p.metrics)
	}
}

func TestBusHostActualCFirmwareFaultRetiresLease(t *testing.T) {
	p := newRPC(t)
	ctx := context.Background()
	c, err := New(ctx, p, 17)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("controller fault")
	drv := &busTestHost{serviceErr: boom}
	bus, err := OpenBus(ctx, c, func() (usb.BusHost, error) {
		p.model(t, 0)
		return drv, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Service(); !errors.Is(err, boom) {
		t.Fatalf("Service err=%v, want %v", err, boom)
	}
	if err := bus.Service(); !errors.Is(err, ErrRetired) {
		t.Fatalf("post-fault Service err=%v, want ErrRetired", err)
	}
	if _, err := bus.OpenPipe(2, usb.EndpointDescriptor{}); !errors.Is(err, ErrRetired) {
		t.Fatalf("post-fault OpenPipe err=%v, want ErrRetired", err)
	}
	if err := bus.Close(ctx); !errors.Is(err, boom) {
		t.Fatalf("Close err=%v, want joined %v", err, boom)
	}
}

func TestBusHostNilFactoryAndUnsupportedIRQ(t *testing.T) {
	ctx := context.Background()
	tr := &irqMockTransport{owner: 17}
	c, err := New(ctx, tr, 17)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBus(ctx, c, nil); !errors.Is(err, ErrTransition) {
		t.Fatalf("nil factory err=%v", err)
	}
	// Plain usb.BusHost without guarded IRQ returns gic.ErrUnsupported.
	type plainBus struct{ usb.BusHost }
	b, err := OpenBus(ctx, c, func() (usb.BusHost, error) { return plainBus{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnableIRQ(nil, 125); !errors.Is(err, gic.ErrUnsupported) {
		t.Fatalf("plain BusHost EnableIRQ=%v, want ErrUnsupported", err)
	}
	if b.HasInFlightSplit() {
		t.Fatal("plain BusHost HasInFlightSplit = true, want false")
	}
	if err := b.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

type splitBusTestHost struct {
	busTestHost
	inFlightSplit    bool
	activeSplit      bool
	serviceFastCnt   int
	serviceFastErr   error
	serviceSplitsCnt int
	serviceSplitsErr error
}

func (b *splitBusTestHost) HasInFlightSplit() bool { return b.inFlightSplit }
func (b *splitBusTestHost) HasActiveSplit() bool   { return b.activeSplit }
func (b *splitBusTestHost) ServiceFast() error {
	b.serviceFastCnt++
	return b.serviceFastErr
}
func (b *splitBusTestHost) ServiceInFlightSplits() error {
	b.serviceSplitsCnt++
	return b.serviceSplitsErr
}

func TestBusHostHasInFlightSplitForwardsStateAndRespectsPauseAndClose(t *testing.T) {
	ctx := context.Background()
	p := newRPC(t)
	c, err := New(ctx, p, 17)
	if err != nil {
		t.Fatal(err)
	}
	drv := &splitBusTestHost{}
	bus, err := OpenBus(ctx, c, func() (usb.BusHost, error) {
		p.model(t, 0)
		return drv, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bus.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = true while false in driver")
	}
	drv.inFlightSplit = true
	if !bus.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = false while true in active driver")
	}
	if err := bus.PausePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if bus.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = true while polling paused")
	}
	if err := bus.ResumePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if !bus.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = false after resume")
	}
	if err := bus.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if bus.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = true after Close")
	}
}

func TestBusHostActiveSplitDrainForwardsAndRespectsPauseAndClose(t *testing.T) {
	ctx := context.Background()
	p := newRPC(t)
	c, err := New(ctx, p, 17)
	if err != nil {
		t.Fatal(err)
	}
	drv := &splitBusTestHost{}
	bus, err := OpenBus(ctx, c, func() (usb.BusHost, error) {
		p.model(t, 0)
		return drv, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bus.HasActiveSplit() {
		t.Fatal("HasActiveSplit = true while false in driver")
	}
	drv.activeSplit = true
	if !bus.HasActiveSplit() {
		t.Fatal("HasActiveSplit = false while true in active driver")
	}
	if err := bus.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits: %v", err)
	}
	if drv.serviceSplitsCnt != 1 {
		t.Fatalf("serviceSplitsCnt = %d, want 1", drv.serviceSplitsCnt)
	}
	if err := bus.PausePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if bus.HasActiveSplit() {
		t.Fatal("HasActiveSplit = true while polling paused")
	}
	if err := bus.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits while paused: %v", err)
	}
	if drv.serviceSplitsCnt != 1 {
		t.Fatalf("serviceSplitsCnt incremented while paused: got %d want 1", drv.serviceSplitsCnt)
	}
	if err := bus.ResumePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if !bus.HasActiveSplit() {
		t.Fatal("HasActiveSplit = false after resume")
	}
	if err := bus.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if bus.HasActiveSplit() {
		t.Fatal("HasActiveSplit = true after Close")
	}
	if err := bus.ServiceInFlightSplits(); !errors.Is(err, ErrRetired) {
		t.Fatalf("ServiceInFlightSplits after Close = %v, want ErrRetired", err)
	}
}

func TestBusHostServiceFastRespectsLeaseAndPause(t *testing.T) {
	ctx := context.Background()
	p := newRPC(t)
	c, err := New(ctx, p, 17)
	if err != nil {
		t.Fatal(err)
	}
	drv := &splitBusTestHost{}
	bus, err := OpenBus(ctx, c, func() (usb.BusHost, error) {
		p.model(t, 0)
		return drv, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.ServiceFast(); err != nil {
		t.Fatalf("ServiceFast: %v", err)
	}
	if drv.serviceFastCnt != 1 || drv.services != 0 {
		t.Fatalf("ServiceFast counts = (fast=%d, full=%d), want (1, 0)", drv.serviceFastCnt, drv.services)
	}
	if err := bus.PausePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bus.ServiceFast(); err != nil {
		t.Fatalf("ServiceFast while paused: %v", err)
	}
	if drv.serviceFastCnt != 1 {
		t.Fatalf("ServiceFast incremented while paused: got %d want 1", drv.serviceFastCnt)
	}
	if err := bus.ResumePolling(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bus.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bus.ServiceFast(); !errors.Is(err, ErrRetired) {
		t.Fatalf("ServiceFast after Close = %v, want ErrRetired", err)
	}

	// Fallback when underlying usb.BusHost does not implement ServiceFast.
	p2 := newRPC(t)
	c2, err := New(ctx, p2, 17)
	if err != nil {
		t.Fatal(err)
	}
	basicDrv := &busTestHost{}
	basicBus, err := OpenBus(ctx, c2, func() (usb.BusHost, error) {
		p2.model(t, 0)
		return basicDrv, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := basicBus.ServiceFast(); err != nil {
		t.Fatalf("fallback ServiceFast: %v", err)
	}
	if basicDrv.services != 1 {
		t.Fatalf("fallback ServiceFast called Service %d times, want 1", basicDrv.services)
	}
}
