// SPDX-License-Identifier: GPL-3.0-or-later

package hidp

import (
	"errors"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/bt/l2cap"
	"github.com/fes-system/fes/platform/embedded/tamago/input/controllers"
)

func (s *Session) maybeInitController(slot *PlayerSlot) {
	if slot == nil {
		return
	}
	// Reconcile bond slot even if LinkKeyNotification completed after onChannelOpen.
	s.syncBondSlot(slot.Addr, slot.Slot)
	if !slot.ready() || slot.initStep == initStepDone {
		return
	}
	switch slot.Kind {
	case controllers.KindDualSense, controllers.KindDualShock4:
		if slot.initStep == 0 {
			// 1. Send HIDP GET_REPORT Feature 0x05 over PSM 0x0011 to unlock full
			// 78-byte high-rate Bluetooth input reports (0x31 / 0x11).
			getRep := [2]byte{hidpGetReportFeature, controllers.DualSenseUnlockFeatureReportID(slot.Kind)}
			if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDControl, getRep[:]); err != nil {
				return
			}
			slot.initStep = 1
		}
		// 2. Send initial Player 1..4 lightbar/LED output report on PSM 0x0013
		// (0x31 for DualSense, 0x11 CRC-protected for DualShock 4) when assigned.
		if slot.initStep == 1 {
			if _, ok := slot.effectiveLEDPort(); ok {
				var err error
				if slot.Kind == controllers.KindDualShock4 {
					err = s.sendDualShock4Output(slot, slot.rumbleRight, slot.rumbleLeft)
				} else {
					err = s.sendDualSenseOutput(slot, slot.rumbleRight, slot.rumbleLeft)
				}
				if err != nil {
					return
				}
			} else {
				slot.ledDirty = false
			}
			slot.initStep = initStepDone
		}

	case controllers.KindSwitchPro:
		if slot.initWaitingAck {
			if s.now().Before(slot.initNextTry) {
				return
			}
			if slot.initAttempts >= switchProMaxStepAttempts {
				switch slot.initStep {
				case 0:
					slot.initStep = 1
				case 1:
					slot.initStep = 2
				default:
					slot.ledDirty = false
					slot.initStep = initStepDone
				}
				slot.initWaitingAck = false
				slot.initAttempts = 0
				slot.initNextTry = time.Time{}
				if slot.initStep == initStepDone {
					return
				}
			} else {
				slot.initWaitingAck = false
			}
		}

		s.txBuf[0] = hidpDataOutput
		var n int
		switch slot.initStep {
		case 0:
			n = controllers.BuildSwitchProReadCalibration(s.txBuf[1:], slot.outputSeq)
		case 1:
			n = controllers.BuildSwitchProSetFullMode(s.txBuf[1:], slot.outputSeq)
		case 2:
			port, ok := slot.effectiveLEDPort()
			if !ok {
				slot.ledDirty = false
				slot.initStep = initStepDone
				slot.initWaitingAck = false
				slot.initAttempts = 0
				slot.initNextTry = time.Time{}
				return
			}
			n = controllers.BuildSwitchProSetPlayerLEDs(s.txBuf[1:], slot.outputSeq, port)
			slot.ledSentPort = port
		default:
			return
		}
		if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDInterrupt, s.txBuf[:1+n]); err != nil {
			return
		}
		slot.outputSeq = (slot.outputSeq + 1) & 0x0f
		slot.initWaitingAck = true
		slot.initAttempts++
		slot.initNextTry = s.now().Add(switchProSubcmdRetryInterval)

	case controllers.KindMouse:
		if slot.initWaitingAck {
			if s.now().Before(slot.initNextTry) {
				return
			}
			if slot.initAttempts >= switchProMaxStepAttempts {
				if slot.initStep == 0 {
					return
				}
				// Stop retrying GET_REPORT(Input) after bounded attempts; leave
				// MouseButtons unreported until an actual interrupt report arrives.
				slot.initStep = initStepDone
				slot.initWaitingAck = false
				slot.initAttempts = 0
				slot.initNextTry = time.Time{}
				return
			}
			slot.initWaitingAck = false
		}
		if slot.initStep == 0 {
			pkt := [1]byte{hidpSetProtocolBoot}
			if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDControl, pkt[:]); err != nil {
				return
			}
		} else {
			pkt := [2]byte{hidpGetReportInput, 0x02}
			if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDControl, pkt[:]); err != nil {
				return
			}
		}
		slot.initWaitingAck = true
		slot.initAttempts++
		slot.initNextTry = s.now().Add(switchProSubcmdRetryInterval)

	case controllers.KindUnknown:
		// Boot keyboard fallback: select Boot Protocol (0x70) on Control channel
		// and wait for HANDSHAKE_SUCCESSFUL (0x00) before decoding boot reports.
		if slot.initWaitingAck {
			if s.now().Before(slot.initNextTry) {
				return
			}
			slot.initWaitingAck = false
		}
		if slot.initAttempts >= switchProMaxStepAttempts {
			return
		}
		pkt := [1]byte{hidpSetProtocolBoot}
		if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDControl, pkt[:]); err != nil {
			return
		}
		slot.initWaitingAck = true
		slot.initAttempts++
		slot.initNextTry = s.now().Add(switchProSubcmdRetryInterval)
	}
}

func (s *Session) sendDualSenseOutput(slot *PlayerSlot, right, left uint8) error {
	s.txBuf[0] = hidpDataOutput
	var n int
	clearLEDDirty := false
	if port, ok := slot.effectiveLEDPort(); ok {
		n = controllers.BuildDualSenseBTOutput(s.txBuf[1:], slot.outputSeq, port, right, left)
		clearLEDDirty = true
	} else {
		n = controllers.BuildDualSenseBTRumble(s.txBuf[1:], slot.outputSeq, right, left)
	}
	if n == 0 {
		return errors.New("bt/hidp: DualSense output build failed")
	}
	if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDInterrupt, s.txBuf[:1+n]); err != nil {
		return err
	}
	slot.rumbleRight = right
	slot.rumbleLeft = left
	if clearLEDDirty {
		slot.ledDirty = false
	}
	slot.outputSeq = (slot.outputSeq + 1) & 0x0f
	return nil
}

func (s *Session) sendDualShock4Output(slot *PlayerSlot, right, left uint8) error {
	s.txBuf[0] = hidpDataOutput
	var n int
	clearLEDDirty := false
	if port, ok := slot.effectiveLEDPort(); ok {
		n = controllers.BuildDualShock4BTOutput(s.txBuf[1:], port, right, left)
		clearLEDDirty = true
	} else {
		n = controllers.BuildDualShock4BTRumble(s.txBuf[1:], right, left)
	}
	if n == 0 {
		return errors.New("bt/hidp: DualShock 4 output build failed")
	}
	if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDInterrupt, s.txBuf[:1+n]); err != nil {
		return err
	}
	slot.rumbleRight = right
	slot.rumbleLeft = left
	if clearLEDDirty {
		slot.ledDirty = false
	}
	return nil
}

func (s *Session) maybeSyncPlayerLED(slot *PlayerSlot) {
	if !slot.ready() || !slot.ledDirty {
		return
	}
	port, ok := slot.effectiveLEDPort()
	if !ok {
		slot.ledDirty = false
		slot.ledWaiting = false
		slot.ledAttempts = 0
		slot.ledNextTry = time.Time{}
		return
	}
	switch slot.Kind {
	case controllers.KindDualSense:
		_ = s.sendDualSenseOutput(slot, slot.rumbleRight, slot.rumbleLeft)
	case controllers.KindDualShock4:
		_ = s.sendDualShock4Output(slot, slot.rumbleRight, slot.rumbleLeft)
	case controllers.KindSwitchPro:
		if slot.ledWaiting {
			if s.now().Before(slot.ledNextTry) {
				return
			}
			if slot.ledAttempts >= switchProMaxStepAttempts {
				slot.ledDirty = false
				slot.ledWaiting = false
				slot.ledAttempts = 0
				slot.ledNextTry = time.Time{}
				return
			}
			slot.ledWaiting = false
		}
		s.txBuf[0] = hidpDataOutput
		n := controllers.BuildSwitchProSetPlayerLEDs(s.txBuf[1:], slot.outputSeq, port)
		if err := s.mgr.SendChannel(slot.Handle, l2cap.PSMHIDInterrupt, s.txBuf[:1+n]); err != nil {
			return
		}
		slot.outputSeq = (slot.outputSeq + 1) & 0x0f
		slot.ledSentPort = port
		slot.ledWaiting = true
		slot.ledAttempts++
		slot.ledNextTry = s.now().Add(switchProSubcmdRetryInterval)
	default:
		slot.ledDirty = false
	}
}

// SetPlayerPort configures or updates the unified P1..P4 player-port LED
// assignment for an active HIDP slot (0..3). Calling SetPlayerPort marks the
// slot's LED state as Hub-managed so overflow (unassigned) controllers never
// light a stale P1 indicator until promoted.
func (s *Session) SetPlayerPort(slotIdx uint8, playerPort uint8, assigned bool) error {
	if slotIdx >= MaxPlayerSlots || !s.slots[slotIdx].ready() {
		return fmt.Errorf("bt/hidp: slot %d not connected", slotIdx)
	}
	slot := &s.slots[slotIdx]
	port := playerPort & 3
	if !assigned {
		port = 0
	}
	changed := !slot.ledManaged || slot.ledAssigned != assigned || (assigned && slot.ledPort != port)
	slot.ledManaged = true
	slot.ledAssigned = assigned
	slot.ledPort = port
	if !changed {
		return nil
	}
	slot.ledWaiting = false
	slot.ledAttempts = 0
	slot.ledNextTry = time.Time{}
	if !assigned {
		slot.ledDirty = false
		return nil
	}
	switch slot.Kind {
	case controllers.KindDualSense, controllers.KindDualShock4, controllers.KindSwitchPro:
		slot.ledDirty = true
		if slot.initStep == initStepDone {
			s.maybeSyncPlayerLED(slot)
		}
	default:
		slot.ledDirty = false
	}
	return nil
}

// SetRumble sends a rumble/LED update to an active DualSense or DualShock 4 slot (0..3).
func (s *Session) SetRumble(slotIdx uint8, right, left uint8) error {
	if slotIdx >= MaxPlayerSlots || !s.slots[slotIdx].ready() {
		return fmt.Errorf("bt/hidp: slot %d not connected", slotIdx)
	}
	slot := &s.slots[slotIdx]
	switch slot.Kind {
	case controllers.KindDualSense:
		return s.sendDualSenseOutput(slot, right, left)
	case controllers.KindDualShock4:
		return s.sendDualShock4Output(slot, right, left)
	default:
		return nil
	}
}
