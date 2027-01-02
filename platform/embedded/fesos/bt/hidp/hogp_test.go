// SPDX-License-Identifier: GPL-3.0-or-later
package hidp

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/bt/l2cap"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

func TestHOGPKeyboardMouseAndXboxGamepadReports(t *testing.T) {
	bus := newHIDPMockBus()
	tr, err := hci.Open(bus, bus.dev)
	if err != nil {
		t.Fatalf("hci.Open: %v", err)
	}
	now := time.Unix(1700000000, 0)
	sess, err := NewSession(tr, l2cap.NewBondStore(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	var (
		gotKbd     []byte
		gotMouseDX int8
		gotMouseDY int8
		gotMouseB  uint8
		gotPad     controllers.State
		slotEvents []bool
	)
	sess.OnSlotChanged = func(_ uint8, connected bool, _ controllers.Kind, _ string) {
		slotEvents = append(slotEvents, connected)
	}
	sess.OnSlotKeyboardReport = func(_ uint8, r []byte) {
		gotKbd = append([]byte(nil), r...)
	}
	sess.OnSlotMouseReport = func(_ uint8, dx, dy int8, buttons uint8) {
		gotMouseDX, gotMouseDY, gotMouseB = dx, dy, buttons
	}
	sess.OnGamepadState = func(_ uint8, _ controllers.Kind, st controllers.State) {
		gotPad = st
	}

	// Keyboard on handle 0x0051.
	sess.onHOGPReady(0x0051, l2cap.BDAddr{1}, "BLE Kbd", controllers.KindUnknown)
	kbdReport := []byte{0x02, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00}
	sess.onHOGPReport(0x0051, 0, l2cap.HOGPReportKeyboard, kbdReport)
	if !bytes.Equal(gotKbd, kbdReport) {
		t.Fatalf("keyboard report = %x, want %x", gotKbd, kbdReport)
	}

	// Mouse on handle 0x0052.
	sess.onHOGPReady(0x0052, l2cap.BDAddr{2}, "BLE Mouse", controllers.KindMouse)
	sess.onHOGPReport(0x0052, 0, l2cap.HOGPReportMouse, []byte{0x01, 0xfb, 0x07})
	if gotMouseB != 0x01 || gotMouseDX != -5 || gotMouseDY != 7 {
		t.Fatalf("mouse report = (btn=%#x dx=%d dy=%d), want (0x1, -5, 7)", gotMouseB, gotMouseDX, gotMouseDY)
	}

	// Xbox Series BLE gamepad on handle 0x0053.
	sess.onHOGPReady(0x0053, l2cap.BDAddr{3}, "Xbox Wireless Controller", controllers.KindGenericHID)
	var xb [16]byte
	binary.LittleEndian.PutUint16(xb[0:2], 65535) // LeftX full right
	binary.LittleEndian.PutUint16(xb[2:4], 0)     // LeftY full up
	binary.LittleEndian.PutUint16(xb[4:6], 32768) // RightX center
	binary.LittleEndian.PutUint16(xb[6:8], 32768) // RightY center
	binary.LittleEndian.PutUint16(xb[8:10], 1023) // LT full
	binary.LittleEndian.PutUint16(xb[10:12], 0)   // RT released
	xb[12] = 1                                    // Hat North
	xb[13] = 0x01 | 0x40                          // A + LB
	xb[14] = 0x08                                 // Menu/Start
	xb[15] = 0x01                                 // Share/Capture
	sess.onHOGPReport(0x0053, 1, l2cap.HOGPReportGamepad, xb[:])
	wantBtns := controllers.ButtonDPadUp | controllers.ButtonSouth | controllers.ButtonL1 | controllers.ButtonL2 | controllers.ButtonStart | controllers.ButtonCapture
	if gotPad.Buttons != wantBtns || gotPad.LeftX != 32767 || gotPad.LeftY != -32768 || gotPad.LeftTrigger != 255 {
		t.Fatalf("Xbox BLE state mismatch: %+v (wantBtns=%#x)", gotPad, wantBtns)
	}

	// Disconnect neutralizes active gamepad and announces slot loss.
	sess.onDisconnect(0x0053, l2cap.BDAddr{3})
	if !gotPad.Neutral() {
		t.Fatalf("expected neutral gamepad after disconnect, got %+v", gotPad)
	}
	if len(slotEvents) != 4 || slotEvents[3] {
		t.Fatalf("unexpected slotEvents: %v", slotEvents)
	}
}
