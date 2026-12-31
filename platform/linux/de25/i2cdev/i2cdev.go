// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package i2cdev wraps Linux /dev/i2c-* I2C_RDWR transfers and implements adv7513.Bus.
package i2cdev

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"golang.org/x/sys/unix"
)

const (
	// IoctlRDWR is the Linux i2c-dev I2C_RDWR ioctl request code.
	IoctlRDWR uintptr = 0x0707
	// MsgRD selects a read transfer in i2c_msg.Flags.
	MsgRD uint16 = 0x0001
	// MaxAddr7Bit is the maximum legal 7-bit I2C slave address.
	MaxAddr7Bit uint8 = 0x7f
)

// DefaultBuses lists the standard DE25/HPS I2C device nodes probed by OpenFirst.
func DefaultBuses() []string {
	return []string{"/dev/i2c-0", "/dev/i2c-1", "/dev/i2c-2"}
}

var (
	// ErrClosed reports use of a closed I2C bus.
	ErrClosed = errors.New("i2cdev: bus is closed")
	// ErrInvalidAddr reports a slave address above 7 bits (>0x7f).
	ErrInvalidAddr = errors.New("i2cdev: invalid 7-bit I2C address")
	// ErrNotFound reports that OpenFirst did not detect the target device on any bus.
	ErrNotFound = errors.New("i2cdev: device not found on candidate buses")
	// ErrInvalidTransfer reports an empty or oversized I2C register transfer.
	ErrInvalidTransfer = errors.New("i2cdev: invalid transfer length")

	_ adv7513.Bus = (*Bus)(nil)
)

// Message represents a single I2C transaction segment passed to SysOps.Transfer.
type Message struct {
	Addr  uint16
	Flags uint16
	Buf   []byte
}

// SysOps abstracts Linux i2c-dev syscalls for unit testing.
type SysOps interface {
	Open(path string) (int, error)
	Close(fd int) error
	Transfer(fd int, msgs []Message) error
}

// Linux struct i2c_msg and struct i2c_rdwr_ioctl_data matching <linux/i2c.h>.
type i2cMsg struct {
	addr  uint16
	flags uint16
	len   uint16
	buf   *byte
}

type i2cRDWRData struct {
	msgs  *i2cMsg
	nmsgs uint32
}

type unixOps struct{}

func (unixOps) Open(path string) (int, error) {
	return unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
}

func (unixOps) Close(fd int) error {
	return unix.Close(fd)
}

func (unixOps) Transfer(fd int, msgs []Message) error {
	if len(msgs) == 0 {
		return ErrInvalidTransfer
	}
	raw := make([]i2cMsg, len(msgs))
	for i, m := range msgs {
		if len(m.Buf) > 0xffff {
			return ErrInvalidTransfer
		}
		var ptr *byte
		if len(m.Buf) > 0 {
			ptr = &m.Buf[0]
		}
		raw[i] = i2cMsg{
			addr:  m.Addr,
			flags: m.Flags,
			len:   uint16(len(m.Buf)),
			buf:   ptr,
		}
	}
	data := i2cRDWRData{
		msgs:  &raw[0],
		nmsgs: uint32(len(raw)),
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), IoctlRDWR, uintptr(unsafe.Pointer(&data)))
	for i := range msgs {
		runtime.KeepAlive(msgs[i].Buf)
	}
	runtime.KeepAlive(raw)
	runtime.KeepAlive(&data)
	if errno != 0 {
		return errno
	}
	return nil
}

// Bus holds an open /dev/i2c-* file descriptor and implements adv7513.Bus.
type Bus struct {
	mu  sync.Mutex
	fd  int
	ops SysOps
}

// Open opens path as an I2C bus using Linux syscalls.
func Open(path string) (*Bus, error) {
	return OpenWithOps(path, unixOps{})
}

// OpenWithOps opens path using ops.
func OpenWithOps(path string, ops SysOps) (*Bus, error) {
	if ops == nil {
		ops = unixOps{}
	}
	fd, err := ops.Open(path)
	if err != nil {
		return nil, fmt.Errorf("i2cdev: open %s: %w", path, err)
	}
	return &Bus{fd: fd, ops: ops}, nil
}

// OpenFirst probes paths in order and returns the first bus where addr responds
// to a 1-byte register read at detectReg.
func OpenFirst(ctx context.Context, paths []string, addr, detectReg uint8) (*Bus, string, uint8, error) {
	return OpenFirstWithOps(ctx, paths, addr, detectReg, unixOps{})
}

// OpenFirstWithOps probes paths using ops and returns the first responding bus.
func OpenFirstWithOps(ctx context.Context, paths []string, addr, detectReg uint8, ops SysOps) (*Bus, string, uint8, error) {
	if err := validateAddr(addr); err != nil {
		return nil, "", 0, err
	}
	if len(paths) == 0 {
		paths = DefaultBuses()
	}
	if ops == nil {
		ops = unixOps{}
	}
	for _, path := range paths {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, "", 0, err
			}
		}
		bus, err := OpenWithOps(path, ops)
		if err != nil {
			continue
		}
		val, err := bus.ReadRegByte(ctx, addr, detectReg)
		if err != nil {
			_ = bus.Close()
			if ctx != nil && ctx.Err() != nil {
				return nil, "", 0, ctx.Err()
			}
			continue
		}
		return bus, path, val, nil
	}
	return nil, "", 0, fmt.Errorf("%w: addr=0x%02x reg=0x%02x", ErrNotFound, addr, detectReg)
}

func validateAddr(addr uint8) error {
	if addr > MaxAddr7Bit {
		return fmt.Errorf("%w: 0x%02x", ErrInvalidAddr, addr)
	}
	return nil
}

func checkCtx(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

// Close closes the underlying bus descriptor (idempotent).
func (b *Bus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fd < 0 {
		return nil
	}
	fd := b.fd
	b.fd = -1
	return b.ops.Close(fd)
}

func (b *Bus) transferLocked(msgs []Message) error {
	if b.fd < 0 {
		return ErrClosed
	}
	return b.ops.Transfer(b.fd, msgs)
}

// WriteReg writes reg followed by data in a single I2C write message.
func (b *Bus) WriteReg(ctx context.Context, addr, reg uint8, data []byte) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if err := validateAddr(addr); err != nil {
		return err
	}
	if len(data) > 0xfffe {
		return ErrInvalidTransfer
	}
	buf := make([]byte, 1+len(data))
	buf[0] = reg
	copy(buf[1:], data)

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.transferLocked([]Message{{Addr: uint16(addr), Buf: buf}}); err != nil {
		return fmt.Errorf("i2cdev: write reg 0x%02x@0x%02x: %w", reg, addr, err)
	}
	return nil
}

// ReadReg performs an atomic repeated-start write of reg followed by a read into dst.
func (b *Bus) ReadReg(ctx context.Context, addr, reg uint8, dst []byte) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if err := validateAddr(addr); err != nil {
		return err
	}
	if len(dst) == 0 || len(dst) > 0xffff {
		return ErrInvalidTransfer
	}
	regBuf := [1]byte{reg}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.transferLocked([]Message{
		{Addr: uint16(addr), Buf: regBuf[:]},
		{Addr: uint16(addr), Flags: MsgRD, Buf: dst},
	}); err != nil {
		return fmt.Errorf("i2cdev: read reg 0x%02x@0x%02x: %w", reg, addr, err)
	}
	return nil
}

// WriteRegByte writes a single byte to reg on addr.
func (b *Bus) WriteRegByte(ctx context.Context, addr, reg, val uint8) error {
	return b.WriteReg(ctx, addr, reg, []byte{val})
}

// ReadRegByte reads a single byte from reg on addr.
func (b *Bus) ReadRegByte(ctx context.Context, addr, reg uint8) (uint8, error) {
	var buf [1]byte
	if err := b.ReadReg(ctx, addr, reg, buf[:]); err != nil {
		return 0, err
	}
	return buf[0], nil
}

// Probe performs a 1-byte read from addr without modifying any device register.
func (b *Bus) Probe(ctx context.Context, addr uint8) error {
	if err := checkCtx(ctx); err != nil {
		return err
	}
	if err := validateAddr(addr); err != nil {
		return err
	}
	var buf [1]byte

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.transferLocked([]Message{{Addr: uint16(addr), Flags: MsgRD, Buf: buf[:]}}); err != nil {
		return fmt.Errorf("i2cdev: probe 0x%02x: %w", addr, err)
	}
	return nil
}
