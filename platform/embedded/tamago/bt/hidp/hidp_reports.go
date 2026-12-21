// SPDX-License-Identifier: GPL-3.0-or-later

package hidp

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/input/controllers"
)

func parseBootMouseReport(report []byte) (dx, dy int8, buttons uint8, ok bool) {
	switch {
	case len(report) >= 4 && len(report) <= 7 && report[0] == 0x02:
		return int8(report[2]), int8(report[3]), report[1] & 0x03, true
	case len(report) == 3:
		return int8(report[1]), int8(report[2]), report[0] & 0x03, true
	default:
		return 0, 0, 0, false
	}
}

func (s *Session) onHIDControl(handle uint16, payload []byte) {
	slot := s.findSlotByHandle(handle)
	if slot == nil || !slot.ready() || len(payload) < 1 {
		return
	}
	if s.onTrace != nil && slot.ctrlRxCount < 4 {
		slot.ctrlRxCount++
		s.onTrace(fmt.Sprintf("hidp: ctrl_rx slot=%d kind=%s hdr=%#02x len=%d", slot.Slot, slot.Kind, payload[0], len(payload)))
	}
	switch slot.Kind {
	case controllers.KindMouse:
		if slot.initStep == 0 && slot.initWaitingAck && (payload[0]&0xf0) == hidpHandshake {
			slot.initWaitingAck = false
			slot.initNextTry = time.Time{}
			if payload[0] == hidpHandshake {
				slot.initStep = 1
				slot.initAttempts = 0
				s.maybeInitController(slot)
			} else {
				slot.initAttempts = switchProMaxStepAttempts
			}
			return
		}
		if slot.initStep == 1 {
			if payload[0] == hidpDataInput {
				if dx, dy, buttons, ok := parseBootMouseReport(payload[1:]); ok {
					slot.initStep = initStepDone
					slot.initWaitingAck = false
					slot.initAttempts = 0
					slot.initNextTry = time.Time{}
					slot.MouseButtons = buttons
					s.emitMouseReport(slot.Slot, dx, dy, buttons)
				}
				return
			}
			if (payload[0] & 0xf0) == hidpHandshake {
				// Peer rejected GET_REPORT(Input); stop querying and wait for an interrupt report.
				slot.initStep = initStepDone
				slot.initWaitingAck = false
				slot.initAttempts = 0
				slot.initNextTry = time.Time{}
			}
		}

	case controllers.KindUnknown:
		// Handle SET_PROTOCOL(BOOT) handshake for boot keyboard fallback; gamepads use
		// feature reports whose responses don't gate input decoding here.
		if slot.initWaitingAck && (payload[0]&0xf0) == hidpHandshake {
			slot.initWaitingAck = false
			slot.initNextTry = time.Time{}
			if payload[0] == hidpHandshake {
				slot.initStep = initStepDone
				slot.initAttempts = 0
			} else {
				slot.initAttempts = switchProMaxStepAttempts
			}
		}
	}
}

func (s *Session) onHIDInterrupt(handle uint16, payload []byte) {
	if len(payload) < 2 || payload[0] != hidpDataInput {
		return
	}
	slot := s.findSlotByHandle(handle)
	if slot == nil || !slot.ready() {
		return
	}
	report := payload[1:]
	switch slot.Kind {
	case controllers.KindDualSense:
		if controllers.ParseDualSenseBT(report, &slot.State) {
			if s.onTrace != nil && !slot.firstReportLogged {
				slot.firstReportLogged = true
				s.onTrace(fmt.Sprintf("hidp: first_report slot=%d kind=%s id=%#02x len=%d", slot.Slot, slot.Kind, report[0], len(report)))
			}
			slot.State.TimestampNS = s.now().UnixNano()
			if s.OnGamepadState != nil {
				s.OnGamepadState(slot.Slot, slot.Kind, slot.State)
			}
		}

	case controllers.KindDualShock4:
		if controllers.ParseDualShock4BT(report, &slot.State) {
			if s.onTrace != nil && !slot.firstReportLogged {
				slot.firstReportLogged = true
				s.onTrace(fmt.Sprintf("hidp: first_report slot=%d kind=%s id=%#02x len=%d", slot.Slot, slot.Kind, report[0], len(report)))
			}
			slot.State.TimestampNS = s.now().UnixNano()
			if s.OnGamepadState != nil {
				s.OnGamepadState(slot.Slot, slot.Kind, slot.State)
			}
		}

	case controllers.KindSwitchPro:
		if report[0] == controllers.SwitchProReportSubcmdReply {
			s.handleSwitchProSubcmdReply(slot, report)
		}
		if controllers.ParseSwitchProInput(report, &slot.cal, &slot.State) {
			if s.onTrace != nil && !slot.firstReportLogged {
				slot.firstReportLogged = true
				s.onTrace(fmt.Sprintf("hidp: first_report slot=%d kind=%s id=%#02x len=%d", slot.Slot, slot.Kind, report[0], len(report)))
			}
			slot.State.TimestampNS = s.now().UnixNano()
			if s.OnGamepadState != nil {
				s.OnGamepadState(slot.Slot, slot.Kind, slot.State)
			}
		}

	case controllers.KindMouse:
		if slot.initStep == 0 {
			return
		}
		if dx, dy, buttons, ok := parseBootMouseReport(report); ok {
			if slot.initStep == 1 {
				slot.initStep = initStepDone
				slot.initWaitingAck = false
				slot.initAttempts = 0
				slot.initNextTry = time.Time{}
			}
			slot.MouseButtons = buttons
			s.emitMouseReport(slot.Slot, dx, dy, buttons)
		}

	default:
		// Classic BT HID boot keyboard/mouse fallback: only decode reports
		// after SET_PROTOCOL(BOOT) handshake succeeded. Raw 8-byte reports are
		// checked before Report ID 0x02 so Left Shift (modifier 0x02) on a raw
		// keyboard report is never misread as a boot mouse.
		if slot.initStep != initStepDone {
			return
		}
		switch {
		case len(report) == 8:
			s.emitKeyboardReport(slot.Slot, report)
		case len(report) == 9 && report[0] == 0x01:
			s.emitKeyboardReport(slot.Slot, report[1:9])
		default:
			if dx, dy, buttons, ok := parseBootMouseReport(report); ok {
				slot.MouseButtons = buttons
				s.emitMouseReport(slot.Slot, dx, dy, buttons)
			}
		}
	}
}

func (s *Session) handleSwitchProSubcmdReply(slot *PlayerSlot, report []byte) {
	controllers.ParseSwitchProSPICalibration(report, &slot.cal)
	if len(report) < 15 {
		return
	}
	ack := report[13]
	subcmd := report[14]
	if slot.initStep == initStepDone {
		if slot.ledDirty && slot.ledWaiting && ack&0x80 != 0 && subcmd == controllers.SwitchProSubcmdSetPlayerLD {
			slot.ledWaiting = false
			slot.ledAttempts = 0
			slot.ledNextTry = time.Time{}
			if !slot.ledAssigned || slot.ledPort == slot.ledSentPort {
				slot.ledDirty = false
			} else {
				s.maybeSyncPlayerLED(slot)
			}
		}
		return
	}
	if !slot.initWaitingAck || ack&0x80 == 0 {
		// Controller explicitly NACKed or no subcommand ACK is pending; remain
		// waiting so maybeInitController retries once the interval elapses.
		return
	}
	switch slot.initStep {
	case 0:
		if subcmd != controllers.SwitchProSubcmdSPIRead || len(report) < 38 {
			return
		}
		addr := binary.LittleEndian.Uint32(report[15:19])
		if addr != controllers.SwitchProFactoryStickCalAddr || report[19] < controllers.SwitchProFactoryStickCalLen {
			return
		}
		slot.initStep = 1
	case 1:
		if subcmd != controllers.SwitchProSubcmdSetMode {
			return
		}
		slot.initStep = 2
	case 2:
		if subcmd != controllers.SwitchProSubcmdSetPlayerLD {
			return
		}
		if slot.ledManaged && slot.ledAssigned && slot.ledPort != slot.ledSentPort {
			slot.ledDirty = true
			slot.initWaitingAck = false
			slot.initAttempts = 0
			slot.initNextTry = time.Time{}
			s.maybeInitController(slot)
			return
		}
		slot.ledDirty = false
		slot.initStep = initStepDone
	default:
		return
	}
	slot.initWaitingAck = false
	slot.initAttempts = 0
	slot.initNextTry = time.Time{}
	if slot.initStep != initStepDone {
		s.maybeInitController(slot)
	}
}
