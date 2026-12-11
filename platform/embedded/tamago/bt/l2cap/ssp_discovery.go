// SPDX-License-Identifier: GPL-3.0-or-later

package l2cap

import (
	"encoding/binary"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/input/controllers"
)

func (m *Manager) findConnByHandle(handle uint16) *aclConn {
	h := handle & 0x0fff
	for i := range m.conns {
		if m.conns[i].active && m.conns[i].handle == h {
			return &m.conns[i]
		}
	}
	return nil
}

func (m *Manager) findConnByAddr(addr BDAddr) *aclConn {
	for i := range m.conns {
		if m.conns[i].active && m.conns[i].addr == addr {
			return &m.conns[i]
		}
	}
	return nil
}

func (m *Manager) allocConn(handle uint16, addr BDAddr) *aclConn {
	if c := m.findConnByHandle(handle); c != nil {
		return c
	}
	for i := range m.conns {
		if !m.conns[i].active {
			m.conns[i] = aclConn{
				active:  true,
				handle:  handle & 0x0fff,
				addr:    addr,
				nextCID: firstDynamicCID,
			}
			return &m.conns[i]
		}
	}
	return nil
}

func isControllerPeripheralCoD(cod uint32) bool {
	major := (cod >> 8) & 0x1f
	minor := (cod >> 2) & 0x3f
	// Bits 6:7 of the Peripheral minor field indicate keyboard/pointing support;
	// only controller subtypes without those capabilities are eligible here.
	if major != 0x05 || minor&0x30 != 0 {
		return false
	}
	switch minor & 0x0f {
	case 0x01, 0x02: // Joystick or Gamepad
		return true
	default:
		return false
	}
}

func isMousePeripheralCoD(cod uint32) bool {
	major := (cod >> 8) & 0x1f
	minor := (cod >> 2) & 0x3f
	// Accept dedicated Peripheral/Pointing mice (bit 7 = pointing, bit 6 = keyboard clear,
	// uncategorized minor subtype 0x00), leaving keyboards and combo peripherals rejected.
	return major == 0x05 && minor&0x30 == 0x20 && minor&0x0f == 0x00
}

func isSupportedPeripheralCoD(cod uint32) bool {
	return isControllerPeripheralCoD(cod) || isMousePeripheralCoD(cod)
}

func kindForPeripheralCoD(cod uint32) controllers.Kind {
	if isMousePeripheralCoD(cod) {
		return controllers.KindMouse
	}
	return controllers.KindUnknown
}

func (m *Manager) resumeInquiryIfPairing() {
	if !m.pairingActive || m.connecting || !m.now().Before(m.pairingUntil) {
		m.inquiryRetryPending = false
		m.inquiryRetryAt = time.Time{}
		return
	}
	if err := m.tr.StartInquiry(8, 0); err != nil {
		m.inquiryRetryPending = true
		m.inquiryRetryAt = m.now().Add(nameRetryBackoff)
		return
	}
	m.inquiryActive = true
	m.cancelInquiryPending = false
	m.inquiryRetryPending = false
	m.inquiryRetryAt = time.Time{}
}

func (m *Manager) handleInquiryRecords(params []byte, codOff, clkOff int) {
	if len(params) < 1 {
		return
	}
	n := int(params[0])
	if n <= 0 || len(params) < 1+n*14 {
		return
	}
	for i := 0; i < n; i++ {
		rec := params[1+i*14 : 1+(i+1)*14]
		var addr BDAddr
		copy(addr[:], rec[0:6])
		cod := uint32(rec[codOff]) | uint32(rec[codOff+1])<<8 | uint32(rec[codOff+2])<<16
		clk := binary.LittleEndian.Uint16(rec[clkOff : clkOff+2])
		m.maybeInitiatePair(addr, cod, rec[6], clk)
	}
}

func (m *Manager) maybeInitiatePair(addr BDAddr, cod uint32, pageScanRep byte, clockOff uint16) {
	if !m.pairingActive || m.connecting || !isSupportedPeripheralCoD(cod) {
		return
	}
	if m.findConnByAddr(addr) != nil {
		return
	}
	m.connecting = true
	m.connectAddr = addr
	m.connectGeneration = m.pairingGeneration
	m.connectKind = kindForPeripheralCoD(cod)
	m.inquiryRetryPending = false
	m.inquiryRetryAt = time.Time{}
	if m.tr.CancelInquiry() == nil {
		m.inquiryActive = false
		m.cancelInquiryPending = false
	}
	if err := m.tr.CreateConnection(addr, pageScanRep, clockOff); err != nil {
		m.connecting = false
		m.connectAddr = BDAddr{}
		m.connectGeneration = 0
		m.connectKind = controllers.KindUnknown
		m.resumeInquiryIfPairing()
	}
}
