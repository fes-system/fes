// Command de25-menu-back presses Back (KEY_ESC) once on a DE25 kit's MENU.
//
// The exact-head runner copies it to the kit and runs it only when the restored
// MENU shows the Tenfoot "Room failed: Home" overlay, whose recovery is "B
// reopens Home". It creates a uinput keyboard, taps KEY_ESC once, and destroys
// the device. It takes no arguments.
//
// The MENU's automatic input discovery (nativeKindFromKeys) only opens a device
// as a keyboard when it advertises KEY_A (30), KEY_Z (44) and KEY_ENTER (28).
// The device advertises those three so the MENU opens it, but it never emits
// them: the only events it writes are the KEY_ESC press and release.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	uiSetEvbit   = 0x40045564
	uiSetKeybit  = 0x40045565
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
	evSyn        = 0
	evKey        = 1
	keyEsc       = 1
	keyEnter     = 28
	keyA         = 30
	keyZ         = 44
)

// advertisedKeys are the key capabilities the device reports. Only keyEsc is
// ever emitted.
var advertisedKeys = []uintptr{keyEsc, keyEnter, keyA, keyZ}

func ioctl(f *os.File, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); e != 0 {
		return fmt.Errorf("ioctl %#x: %v", req, e)
	}
	return nil
}

func emit(f *os.File, typ, code uint16, value int32) error {
	var b bytes.Buffer
	b.Write(make([]byte, unsafe.Sizeof(syscall.Timeval{})))
	binary.Write(&b, binary.LittleEndian, typ)
	binary.Write(&b, binary.LittleEndian, code)
	binary.Write(&b, binary.LittleEndian, value)
	_, err := f.Write(b.Bytes())
	return err
}

func run() error {
	if len(os.Args) != 1 {
		return fmt.Errorf("usage: de25-menu-back (no arguments)")
	}
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	steps := [][2]uintptr{{uiSetEvbit, evKey}, {uiSetEvbit, evSyn}}
	for _, key := range advertisedKeys {
		steps = append(steps, [2]uintptr{uiSetKeybit, key})
	}
	for _, step := range steps {
		if err := ioctl(f, step[0], step[1]); err != nil {
			return err
		}
	}
	// Legacy struct uinput_user_dev: name[80], input_id{4*u16}, ff_effects_max u32, 4*64 i32 abs arrays.
	dev := make([]byte, 80+8+4+4*64*4)
	copy(dev, "FES MENU Back (de25-menu-back)")
	binary.LittleEndian.PutUint16(dev[80:], 0x03) // BUS_USB
	binary.LittleEndian.PutUint16(dev[82:], 0x1209)
	binary.LittleEndian.PutUint16(dev[84:], 0x4b43)
	binary.LittleEndian.PutUint16(dev[86:], 1)
	if _, err := f.Write(dev); err != nil {
		return err
	}
	if err := ioctl(f, uiDevCreate, 0); err != nil {
		return err
	}
	defer ioctl(f, uiDevDestroy, 0)
	time.Sleep(time.Second) // let the MENU open the new device
	for _, e := range [][3]int32{{evKey, keyEsc, 1}, {evSyn, 0, 0}} {
		if err := emit(f, uint16(e[0]), uint16(e[1]), e[2]); err != nil {
			return err
		}
	}
	time.Sleep(80 * time.Millisecond)
	for _, e := range [][3]int32{{evKey, keyEsc, 0}, {evSyn, 0, 0}} {
		if err := emit(f, uint16(e[0]), uint16(e[1]), e[2]); err != nil {
			return err
		}
	}
	time.Sleep(500 * time.Millisecond)
	fmt.Println("pressed Back (KEY_ESC) once")
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "de25-menu-back:", err)
		os.Exit(1)
	}
}
