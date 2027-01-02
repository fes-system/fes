// SPDX-License-Identifier: GPL-3.0-or-later
package hidp

import (
	"encoding/binary"
	"fmt"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/l2cap"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

func (s *Session) onHOGPReady(handle uint16, addr l2cap.BDAddr, name string, kind controllers.Kind) {
	slot := s.findOrAllocSlot(handle, addr, name, kind)
	if slot == nil {
		return
	}
	wasReady := slot.ready()
	slot.ctrlOpen = true
	slot.intrOpen = true
	slot.initStep = initStepDone
	slot.initWaitingAck = false
	slot.initAttempts = 0
	if !wasReady && s.OnSlotChanged != nil {
		s.OnSlotChanged(slot.Slot, true, slot.Kind, slot.Name)
	}
	if s.onTrace != nil {
		s.onTrace(fmt.Sprintf("hogp: ready slot=%d addr=%s kind=%s name=%q", slot.Slot, addr, slot.Kind, slot.Name))
	}
}

func (s *Session) onHOGPReport(handle uint16, reportID uint8, reportKind l2cap.HOGPReportKind, report []byte) {
	slot := s.findSlotByHandle(handle)
	if slot == nil || !slot.ready() || len(report) == 0 {
		return
	}
	if reportKind == l2cap.HOGPReportUnknown {
		switch {
		case slot.Kind == controllers.KindMouse:
			reportKind = l2cap.HOGPReportMouse
		case slot.Kind.IsGamepad():
			reportKind = l2cap.HOGPReportGamepad
		case len(report) == 8:
			reportKind = l2cap.HOGPReportKeyboard
		}
	}
	switch reportKind {
	case l2cap.HOGPReportKeyboard:
		if len(report) == 8 {
			s.emitKeyboardReport(slot.Slot, report)
		} else if len(report) == 9 && report[0] == reportID && reportID != 0 {
			s.emitKeyboardReport(slot.Slot, report[1:9])
		}

	case l2cap.HOGPReportMouse:
		if dx, dy, buttons, ok := parseBootMouseReport(report); ok {
			slot.MouseButtons = buttons
			s.emitMouseReport(slot.Slot, dx, dy, buttons)
		}

	case l2cap.HOGPReportGamepad:
		parsed := false
		if len(report) == 16 {
			parsed = ParseXboxBLEInput(report, &slot.State)
		} else if len(report) == 17 && report[0] == 0x01 {
			parsed = ParseXboxBLEInput(report[1:17], &slot.State)
		} else {
			parsed = parseGenericBLEGamepad(report, &slot.State)
		}
		if parsed {
			if s.onTrace != nil && !slot.firstReportLogged {
				slot.firstReportLogged = true
				s.onTrace(fmt.Sprintf("hogp: first_report slot=%d kind=%s id=%d len=%d", slot.Slot, slot.Kind, reportID, len(report)))
			}
			slot.State.TimestampNS = s.now().UnixNano()
			if s.OnGamepadState != nil {
				s.OnGamepadState(slot.Slot, slot.Kind, slot.State)
			}
		}
	}
}

// ParseXboxBLEInput decodes the 16-byte Xbox One S / Series X|S BLE HOGP
// input report (Report ID 0x01 payload, without the leading report ID byte).
func ParseXboxBLEInput(report []byte, out *controllers.State) bool {
	if len(report) != 16 || out == nil {
		return false
	}
	lx := int32(binary.LittleEndian.Uint16(report[0:2])) - 32768
	ly := int32(binary.LittleEndian.Uint16(report[2:4])) - 32768
	rx := int32(binary.LittleEndian.Uint16(report[4:6])) - 32768
	ry := int32(binary.LittleEndian.Uint16(report[6:8])) - 32768
	lt := binary.LittleEndian.Uint16(report[8:10]) & 0x03ff
	rt := binary.LittleEndian.Uint16(report[10:12]) & 0x03ff
	hat := report[12]
	b0 := report[13]
	b1 := report[14]
	b2 := report[15]

	var btns controllers.Button
	// D-Pad hat (1=N, 2=NE, 3=E, 4=SE, 5=S, 6=SW, 7=W, 8=NW; 0=neutral).
	switch hat {
	case 1:
		btns |= controllers.ButtonDPadUp
	case 2:
		btns |= controllers.ButtonDPadUp | controllers.ButtonDPadRight
	case 3:
		btns |= controllers.ButtonDPadRight
	case 4:
		btns |= controllers.ButtonDPadDown | controllers.ButtonDPadRight
	case 5:
		btns |= controllers.ButtonDPadDown
	case 6:
		btns |= controllers.ButtonDPadDown | controllers.ButtonDPadLeft
	case 7:
		btns |= controllers.ButtonDPadLeft
	case 8:
		btns |= controllers.ButtonDPadUp | controllers.ButtonDPadLeft
	}
	if b0&0x01 != 0 {
		btns |= controllers.ButtonSouth // A
	}
	if b0&0x02 != 0 {
		btns |= controllers.ButtonEast // B
	}
	if b0&0x08 != 0 {
		btns |= controllers.ButtonWest // X
	}
	if b0&0x10 != 0 {
		btns |= controllers.ButtonNorth // Y
	}
	if b0&0x40 != 0 {
		btns |= controllers.ButtonL1 // LB
	}
	if b0&0x80 != 0 {
		btns |= controllers.ButtonR1 // RB
	}
	if b1&0x04 != 0 {
		btns |= controllers.ButtonSelect // View
	}
	if b1&0x08 != 0 {
		btns |= controllers.ButtonStart // Menu
	}
	if b1&0x10 != 0 {
		btns |= controllers.ButtonHome // Xbox
	}
	if b1&0x20 != 0 {
		btns |= controllers.ButtonL3
	}
	if b1&0x40 != 0 {
		btns |= controllers.ButtonR3
	}
	if b2&0x01 != 0 {
		btns |= controllers.ButtonCapture // Share (Series X|S)
	}
	if lt >= 64 {
		btns |= controllers.ButtonL2
	}
	if rt >= 64 {
		btns |= controllers.ButtonR2
	}

	out.Buttons = btns
	out.LeftX = int16(lx)
	out.LeftY = int16(ly)
	out.RightX = int16(rx)
	out.RightY = int16(ry)
	out.LeftTrigger = uint8(lt >> 2)
	out.RightTrigger = uint8(rt >> 2)
	return true
}

func parseGenericBLEGamepad(report []byte, out *controllers.State) bool {
	if len(report) < 6 || out == nil {
		return false
	}
	var btns controllers.Button
	rawBtns := uint16(report[0]) | uint16(report[1])<<8
	if rawBtns&0x0001 != 0 {
		btns |= controllers.ButtonSouth
	}
	if rawBtns&0x0002 != 0 {
		btns |= controllers.ButtonEast
	}
	if rawBtns&0x0004 != 0 {
		btns |= controllers.ButtonWest
	}
	if rawBtns&0x0008 != 0 {
		btns |= controllers.ButtonNorth
	}
	if rawBtns&0x0010 != 0 {
		btns |= controllers.ButtonL1
	}
	if rawBtns&0x0020 != 0 {
		btns |= controllers.ButtonR1
	}
	if rawBtns&0x0040 != 0 {
		btns |= controllers.ButtonSelect
	}
	if rawBtns&0x0080 != 0 {
		btns |= controllers.ButtonStart
	}
	out.Buttons = btns
	out.LeftX = int16(int(report[2])-128) * 256
	out.LeftY = int16(int(report[3])-128) * 256
	out.RightX = int16(int(report[4])-128) * 256
	out.RightY = int16(int(report[5])-128) * 256
	return true
}
