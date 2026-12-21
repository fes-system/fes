// SPDX-License-Identifier: GPL-3.0-or-later
package dwc2

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type ulpiFakeRegs struct {
	mu      sync.Mutex
	now     time.Time
	step    time.Duration
	onRead  func(poll int) (otg, intSts uint8)
	lastVal uint32
	reads   int
}

func (r *ulpiFakeRegs) Read32(off uint32) uint32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if off != gpvndctl {
		return 0
	}
	return r.lastVal
}

func (r *ulpiFakeRegs) Write32(off, val uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if off != gpvndctl {
		return
	}
	addr := uint8((val >> 16) & 0x3f)
	otg, intSts := r.onRead(r.reads)
	if addr == usb3320IntStatus {
		r.reads++
		r.lastVal = ulpiDone | (uint32(addr) << 16) | uint32(intSts)
		return
	}
	if addr == usb3320OTGControl {
		r.lastVal = ulpiDone | (uint32(addr) << 16) | uint32(otg)
		return
	}
	r.lastVal = ulpiDone | (uint32(addr) << 16)
}

func (r *ulpiFakeRegs) Now() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.now
	if r.step > 0 {
		r.now = r.now.Add(r.step)
	}
	return t
}

func TestCheckUSB3320VBUSValid(t *testing.T) {
	for _, tc := range []struct {
		name   string
		otg    uint8
		intSts uint8
	}{
		{name: "drvvbus_connected", otg: 0x26, intSts: 0x06},
		{name: "drvvbus_ext_host_disconnect", otg: 0x46, intSts: 0x07},
	} {
		t.Run(tc.name, func(t *testing.T) {
			regs := &ulpiFakeRegs{
				now:    time.Unix(1, 0),
				step:   time.Millisecond,
				onRead: func(int) (uint8, uint8) { return tc.otg, tc.intSts },
			}
			otg, intSts, err := CheckUSB3320VBUS(regs, 50*time.Millisecond)
			if err != nil {
				t.Fatalf("expected valid VBUS, got err=%v", err)
			}
			if otg != tc.otg || intSts != tc.intSts {
				t.Fatalf("got otg=%#02x intSts=%#02x want %#02x/%#02x", otg, intSts, tc.otg, tc.intSts)
			}
		})
	}
}

func TestCheckUSB3320VBUSAbsentReturnsErrNoVBUS(t *testing.T) {
	for _, intSts := range []uint8{0x08, 0x09, 0x00} {
		regs := &ulpiFakeRegs{
			now:    time.Unix(1, 0),
			step:   5 * time.Millisecond,
			onRead: func(int) (uint8, uint8) { return 0x26, intSts },
		}
		otg, gotSts, err := CheckUSB3320VBUS(regs, 20*time.Millisecond)
		if !errors.Is(err, ErrNoVBUS) {
			t.Fatalf("intSts=%#02x expected ErrNoVBUS, got %v", intSts, err)
		}
		if otg != 0x26 || gotSts != intSts {
			t.Fatalf("unexpected register values otg=%#02x intSts=%#02x", otg, gotSts)
		}
	}
}

func TestCheckUSB3320VBUSRampsWithinBudget(t *testing.T) {
	regs := &ulpiFakeRegs{
		now:  time.Unix(1, 0),
		step: time.Millisecond,
		onRead: func(poll int) (uint8, uint8) {
			if poll < 3 {
				return 0x26, 0x08
			}
			return 0x26, 0x06
		},
	}
	otg, intSts, err := CheckUSB3320VBUS(regs, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("expected VBUS ramp within budget to succeed, got %v", err)
	}
	if otg != 0x26 || intSts != 0x06 {
		t.Fatalf("unexpected register values otg=%#02x intSts=%#02x", otg, intSts)
	}
}
