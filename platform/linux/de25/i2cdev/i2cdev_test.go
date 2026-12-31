// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package i2cdev

import (
	"context"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"golang.org/x/sys/unix"
)

type fakeI2COps struct {
	openErr    map[string]error
	regs       map[uint8]map[uint8]uint8
	opened     []string
	closed     int
	nextFD     int
	lastMsgs   []Message
	failAddr   map[uint8]bool
	transferFn func(fd int, msgs []Message) error
}

func newFakeI2COps() *fakeI2COps {
	return &fakeI2COps{
		openErr:  make(map[string]error),
		regs:     make(map[uint8]map[uint8]uint8),
		failAddr: make(map[uint8]bool),
	}
}

func (f *fakeI2COps) Open(path string) (int, error) {
	f.opened = append(f.opened, path)
	if err := f.openErr[path]; err != nil {
		return -1, err
	}
	f.nextFD++
	return f.nextFD, nil
}

func (f *fakeI2COps) Close(int) error {
	f.closed++
	return nil
}

func (f *fakeI2COps) Transfer(fd int, msgs []Message) error {
	f.lastMsgs = msgs
	if f.transferFn != nil {
		return f.transferFn(fd, msgs)
	}
	if len(msgs) == 1 && msgs[0].Flags&MsgRD != 0 {
		if f.failAddr[uint8(msgs[0].Addr)] {
			return unix.EREMOTEIO
		}
		msgs[0].Buf[0] = 0
		return nil
	}
	if len(msgs) == 1 && msgs[0].Flags == 0 {
		addr := uint8(msgs[0].Addr)
		if f.failAddr[addr] {
			return unix.EREMOTEIO
		}
		if f.regs[addr] == nil {
			f.regs[addr] = make(map[uint8]uint8)
		}
		reg := msgs[0].Buf[0]
		for i, b := range msgs[0].Buf[1:] {
			f.regs[addr][reg+uint8(i)] = b
		}
		return nil
	}
	if len(msgs) == 2 && msgs[0].Flags == 0 && msgs[1].Flags&MsgRD != 0 {
		addr := uint8(msgs[0].Addr)
		if f.failAddr[addr] {
			return unix.EREMOTEIO
		}
		reg := msgs[0].Buf[0]
		for i := range msgs[1].Buf {
			msgs[1].Buf[i] = f.regs[addr][reg+uint8(i)]
		}
		return nil
	}
	return unix.EINVAL
}

func TestOpenFirstAndTransfers(t *testing.T) {
	ops := newFakeI2COps()
	ops.openErr["/dev/i2c-0"] = unix.ENOENT
	ops.regs[adv7513.MainMapAddr7Bit] = map[uint8]uint8{
		adv7513.RegChipRevision: 0x13,
	}
	ops.transferFn = func(_ int, msgs []Message) error {
		// Fail i2c-1 (fd==1) to verify fallback to i2c-2.
		if len(msgs) == 2 && ops.nextFD == 1 {
			return unix.EREMOTEIO
		}
		ops.transferFn = nil
		return ops.Transfer(0, msgs)
	}

	ctx := context.Background()
	bus, path, rev, err := OpenFirstWithOps(ctx, nil, adv7513.MainMapAddr7Bit, adv7513.RegChipRevision, ops)
	if err != nil {
		t.Fatalf("OpenFirstWithOps: %v", err)
	}
	if path != "/dev/i2c-2" || rev != 0x13 {
		t.Fatalf("got path=%q rev=%#x, want /dev/i2c-2 0x13", path, rev)
	}
	defer func() { _ = bus.Close() }()

	if err := bus.Probe(ctx, adv7513.MainMapAddr7Bit); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if err := bus.WriteReg(ctx, adv7513.MainMapAddr7Bit, 0x10, []byte{0xaa, 0xbb}); err != nil {
		t.Fatalf("WriteReg: %v", err)
	}
	dst := make([]byte, 2)
	if err := bus.ReadReg(ctx, adv7513.MainMapAddr7Bit, 0x10, dst); err != nil {
		t.Fatalf("ReadReg: %v", err)
	}
	if dst[0] != 0xaa || dst[1] != 0xbb {
		t.Fatalf("ReadReg got %x, want aabb", dst)
	}
	if err := bus.WriteRegByte(ctx, adv7513.MainMapAddr7Bit, 0x20, 0x55); err != nil {
		t.Fatalf("WriteRegByte: %v", err)
	}
	if got, err := bus.ReadRegByte(ctx, adv7513.MainMapAddr7Bit, 0x20); err != nil || got != 0x55 {
		t.Fatalf("ReadRegByte=(%#x,%v)", got, err)
	}

	if err := bus.Probe(ctx, 0x80); !errors.Is(err, ErrInvalidAddr) {
		t.Fatalf("expected ErrInvalidAddr, got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := bus.Probe(cancelled, 0x39); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := bus.ReadReg(ctx, 0x39, 0x00, nil); !errors.Is(err, ErrInvalidTransfer) {
		t.Fatalf("expected ErrInvalidTransfer, got %v", err)
	}

	if _, err := Open("/nonexistent/fes-i2c-test"); err == nil {
		t.Fatal("expected error opening nonexistent i2c node")
	}
	if _, _, _, err := OpenFirst(ctx, []string{"/nonexistent/fes-i2c-test"}, 0x39, 0x00); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := bus.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := bus.Probe(ctx, 0x39); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

func TestADV7513Integration(t *testing.T) {
	ops := newFakeI2COps()
	ops.regs[adv7513.MainMapAddr7Bit] = map[uint8]uint8{
		adv7513.RegChipRevision: 0x13,
		adv7513.RegStatus:       adv7513.StatusHPD | adv7513.StatusMonitorSense,
		adv7513.RegPllStatus:    adv7513.PllLocked,
		adv7513.RegInt0:         adv7513.Int0EDIDReady,
		adv7513.RegVicDetected:  4 << 2,
	}
	edidBlock := make([]byte, 128)
	copy(edidBlock[:8], []byte{0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00})
	// Checksum so edid.Parse accepts block 0.
	var sum byte
	for i := 0; i < 127; i++ {
		sum += edidBlock[i]
	}
	edidBlock[127] = -sum
	ops.regs[adv7513.DefaultEDIDMapAddr] = make(map[uint8]uint8)
	for i, b := range edidBlock {
		ops.regs[adv7513.DefaultEDIDMapAddr][uint8(i)] = b
	}

	bus, err := OpenWithOps("/dev/i2c-0", ops)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bus.Close() }()

	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatalf("adv7513.New: %v", err)
	}
	ctx := context.Background()
	if rev, err := dev.ChipRevision(ctx); err != nil || rev != 0x13 {
		t.Fatalf("ChipRevision=(%#x,%v)", rev, err)
	}
	if err := dev.PowerUp(ctx, true); err != nil {
		t.Fatalf("PowerUp: %v", err)
	}
	st, err := dev.Status(ctx)
	if err != nil || !st.HPD || !st.MonitorSense || !st.PLLLocked || !st.PoweredUp || st.DetectedVIC != 4 {
		t.Fatalf("Status=(%+v,%v)", st, err)
	}
	parsed, raw, err := dev.ReadEDID(ctx)
	if err != nil || parsed == nil || len(raw) != 128 {
		t.Fatalf("ReadEDID=(parsed=%v len=%d err=%v)", parsed != nil, len(raw), err)
	}
}
