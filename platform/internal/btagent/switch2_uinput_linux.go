//go:build linux

package btagent

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	sw2UIDevCreate  uintptr = 0x00005501
	sw2UIDevDestroy uintptr = 0x00005502
	sw2UISetEvBit   uintptr = 0x40045564
	sw2UISetKeyBit  uintptr = 0x40045565
	sw2UISetAbsBit  uintptr = 0x40045567

	sw2BusBluetooth uint16 = 0x0005
	sw2EvSyn        uint16 = 0
	sw2EvKey        uint16 = 1
	sw2EvAbs        uint16 = 3
	sw2SynReport    uint16 = 0

	sw2AbsX  uint16 = 0
	sw2AbsY  uint16 = 1
	sw2AbsRX uint16 = 3
	sw2AbsRY uint16 = 4

	sw2TimevalSize = int(unsafe.Sizeof(unix.Timeval{}))
)

var switch2KeyBindings = []struct {
	mask uint32
	code uint16
}{
	{sw2BtnB, 304},       // BTN_SOUTH
	{sw2BtnA, 305},       // BTN_EAST
	{sw2BtnX, 307},       // BTN_NORTH
	{sw2BtnY, 308},       // BTN_WEST
	{sw2BtnL, 310},       // BTN_TL
	{sw2BtnR, 311},       // BTN_TR
	{sw2BtnZL, 312},      // BTN_TL2
	{sw2BtnZR, 313},      // BTN_TR2
	{sw2BtnMinus, 314},   // BTN_SELECT
	{sw2BtnPlus, 315},    // BTN_START
	{sw2BtnHome, 316},    // BTN_MODE
	{sw2BtnCapture, 167}, // KEY_RECORD
	{sw2BtnLStick, 317},  // BTN_THUMBL
	{sw2BtnRStick, 318},  // BTN_THUMBR
	{sw2BtnUp, 544},      // BTN_DPAD_UP
	{sw2BtnDown, 545},    // BTN_DPAD_DOWN
	{sw2BtnLeft, 546},    // BTN_DPAD_LEFT
	{sw2BtnRight, 547},   // BTN_DPAD_RIGHT
}

var switch2Axes = []uint16{sw2AbsX, sw2AbsY, sw2AbsRX, sw2AbsRY}

type switch2UInputIoctl func(fd, request, value uintptr) error

func realSwitch2UInputIoctl(fd, request, value uintptr) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, request, value)
	if errno != 0 {
		return errno
	}
	return nil
}

type switch2UInputGamepad struct {
	file    *os.File
	ioctl   switch2UInputIoctl
	write   func([]byte) (int, error)
	created bool
	mu      sync.Mutex
	keys    map[uint16]int32
	axes    map[uint16]int32
}

func openSwitch2UInputGamepad(path string) (switch2Gamepad, error) {
	if path == "" {
		path = "/dev/uinput"
	}
	return createSwitch2UInputGamepad(path, realSwitch2UInputIoctl)
}

func createSwitch2UInputGamepad(path string, ioctl switch2UInputIoctl) (*switch2UInputGamepad, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	pad := &switch2UInputGamepad{
		file:  f,
		ioctl: ioctl,
		write: f.Write,
		keys:  map[uint16]int32{},
		axes:  map[uint16]int32{},
	}
	for _, ev := range []uint16{sw2EvSyn, sw2EvKey, sw2EvAbs} {
		if err := ioctl(f.Fd(), sw2UISetEvBit, uintptr(ev)); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("uinput evbit %d: %w", ev, err)
		}
	}
	for _, b := range switch2KeyBindings {
		if err := ioctl(f.Fd(), sw2UISetKeyBit, uintptr(b.code)); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("uinput keybit %d: %w", b.code, err)
		}
	}
	for _, ax := range switch2Axes {
		if err := ioctl(f.Fd(), sw2UISetAbsBit, uintptr(ax)); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("uinput absbit %d: %w", ax, err)
		}
	}
	if _, err := f.Write(switch2UInputDescriptor()); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("uinput descriptor: %w", err)
	}
	if err := ioctl(f.Fd(), sw2UIDevCreate, 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("uinput UI_DEV_CREATE: %w", err)
	}
	pad.created = true
	return pad, nil
}

func switch2UInputDescriptor() []byte {
	const (
		nameBytes = 80
		absCount  = 64
		idOffset  = nameBytes
		absMax    = 92
		absMin    = absMax + absCount*4
		userDev   = absMin + 3*absCount*4
	)
	desc := make([]byte, userDev)
	copy(desc[:nameBytes], switch2ProName)
	binary.LittleEndian.PutUint16(desc[idOffset:], sw2BusBluetooth)
	binary.LittleEndian.PutUint16(desc[idOffset+2:], nintendoVendorID)
	binary.LittleEndian.PutUint16(desc[idOffset+4:], switch2ProProductID)
	binary.LittleEndian.PutUint16(desc[idOffset+6:], 0x0100)
	var absMaxVal int32 = 32767
	var absMinVal int32 = -32767
	for _, ax := range switch2Axes {
		binary.LittleEndian.PutUint32(desc[absMax+int(ax)*4:], uint32(absMaxVal))
		binary.LittleEndian.PutUint32(desc[absMin+int(ax)*4:], uint32(absMinVal))
	}
	return desc
}

func encodeInputEvent(eventType, code uint16, value int32) []byte {
	rec := make([]byte, sw2TimevalSize+8)
	binary.LittleEndian.PutUint16(rec[sw2TimevalSize:], eventType)
	binary.LittleEndian.PutUint16(rec[sw2TimevalSize+2:], code)
	binary.LittleEndian.PutUint32(rec[sw2TimevalSize+4:], uint32(value))
	return rec
}

func (g *switch2UInputGamepad) writeBatch(records []byte) error {
	if len(records) == 0 {
		return nil
	}
	records = append(records, encodeInputEvent(sw2EvSyn, sw2SynReport, 0)...)
	write := g.write
	if write == nil {
		write = g.file.Write
	}
	n, err := write(records)
	if err != nil {
		return err
	}
	if n != len(records) {
		return io.ErrShortWrite
	}
	return nil
}

func (g *switch2UInputGamepad) Update(rep switch2InputReport, leftX, leftY, rightX, rightY int32) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.file == nil {
		return errors.New("switch2 uinput closed")
	}
	var batch []byte
	for _, b := range switch2KeyBindings {
		val := int32(0)
		if rep.Buttons&b.mask != 0 {
			val = 1
		}
		if g.keys[b.code] != val {
			g.keys[b.code] = val
			batch = append(batch, encodeInputEvent(sw2EvKey, b.code, val)...)
		}
	}
	axes := [4]struct {
		code uint16
		val  int32
	}{
		{sw2AbsX, leftX},
		{sw2AbsY, leftY},
		{sw2AbsRX, rightX},
		{sw2AbsRY, rightY},
	}
	for _, ax := range axes {
		if g.axes[ax.code] != ax.val {
			g.axes[ax.code] = ax.val
			batch = append(batch, encodeInputEvent(sw2EvAbs, ax.code, ax.val)...)
		}
	}
	return g.writeBatch(batch)
}

func (g *switch2UInputGamepad) ReleaseAll() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.file == nil {
		return nil
	}
	var batch []byte
	for code, v := range g.keys {
		if v != 0 {
			g.keys[code] = 0
			batch = append(batch, encodeInputEvent(sw2EvKey, code, 0)...)
		}
	}
	for code, v := range g.axes {
		if v != 0 {
			g.axes[code] = 0
			batch = append(batch, encodeInputEvent(sw2EvAbs, code, 0)...)
		}
	}
	return g.writeBatch(batch)
}

func (g *switch2UInputGamepad) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.file == nil {
		return nil
	}
	var destroyErr error
	if g.created && g.ioctl != nil {
		destroyErr = g.ioctl(g.file.Fd(), sw2UIDevDestroy, 0)
		g.created = false
	}
	closeErr := g.file.Close()
	g.file = nil
	return errors.Join(destroyErr, closeErr)
}
