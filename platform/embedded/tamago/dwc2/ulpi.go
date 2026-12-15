// SPDX-License-Identifier: GPL-3.0-or-later
package dwc2

import (
	"errors"
	"fmt"
	"runtime"
	"time"
)

const (
	gpvndctl    uint32 = 0x34
	ulpiRequest uint32 = 1 << 25
	ulpiBusy    uint32 = 1 << 26
	ulpiDone    uint32 = 1 << 27
	ulpiError   uint32 = 1 << 31

	usb3320OTGControl uint8 = 0x0a
	usb3320IntStatus  uint8 = 0x13
)

// ErrNoVBUS indicates the USB3320 ULPI PHY does not report valid session/VBUS
// comparators before EL3 USB confirmation, so firmware confirmation would fail.
var ErrNoVBUS = errors.New("dwc2: USB3320 VBUS not valid")

func readULPIReg(io Registers, addr uint8) (uint8, error) {
	if io == nil {
		return 0, errors.New("dwc2: register interface required")
	}
	if addr > 0x3f {
		return 0, fmt.Errorf("dwc2: invalid ULPI register %#02x", addr)
	}
	v := io.Read32(gpvndctl)
	if v&(ulpiRequest|ulpiBusy|ulpiError) != 0 {
		return 0, fmt.Errorf("dwc2: ULPI viewport busy or in error reg=%#02x val=%#08x", addr, v)
	}
	io.Write32(gpvndctl, ulpiRequest|(uint32(addr)<<16))
	const addrMask = uint32(0x3f<<16 | 1<<22 | ulpiError)
	wantAddr := uint32(addr) << 16
	for range 10000 {
		v = io.Read32(gpvndctl)
		if v&(ulpiRequest|ulpiBusy) == 0 && v&ulpiDone != 0 {
			if v&addrMask != wantAddr {
				return 0, fmt.Errorf("dwc2: ULPI viewport address/error mismatch reg=%#02x val=%#08x", addr, v)
			}
			return uint8(v), nil
		}
		runtime.Gosched()
	}
	return 0, fmt.Errorf("dwc2: ULPI read timed out reg=%#02x val=%#08x", addr, v)
}

func usb3320VBUSReady(otg, intSts uint8) bool {
	return otg&0x9e == 6 && otg&0x60 != 0 && intSts&14 == 6
}

// CheckUSB3320VBUS polls the USB3320 OTG control (0x0a) and interrupt status
// (0x13) registers over GPVNDCTL until valid VBUS/session state is observed or
// budget elapses.
func CheckUSB3320VBUS(io Registers, budget time.Duration) (otg, intSts uint8, err error) {
	if io == nil {
		return 0, 0, errors.New("dwc2: register interface required")
	}
	start := io.Now()
	end := start.Add(budget)
	for {
		otg, err = readULPIReg(io, usb3320OTGControl)
		if err != nil {
			return otg, intSts, err
		}
		intSts, err = readULPIReg(io, usb3320IntStatus)
		if err != nil {
			return otg, intSts, err
		}
		if usb3320VBUSReady(otg, intSts) {
			return otg, intSts, nil
		}
		now := io.Now()
		if !now.Before(end) {
			return otg, intSts, ErrNoVBUS
		}
		stepEnd := now.Add(5 * time.Millisecond)
		if end.Before(stepEnd) {
			stepEnd = end
		}
		for io.Now().Before(stepEnd) {
			runtime.Gosched()
		}
	}
}
