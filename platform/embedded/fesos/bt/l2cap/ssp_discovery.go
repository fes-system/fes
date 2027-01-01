// SPDX-License-Identifier: GPL-3.0-or-later

package l2cap

import (
	"bytes"
	"encoding/binary"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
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
	// uncategorized minor subtype 0x00).
	return major == 0x05 && minor&0x30 == 0x20 && minor&0x0f == 0x00
}

func isKeyboardPeripheralCoD(cod uint32) bool {
	major := (cod >> 8) & 0x1f
	minor := (cod >> 2) & 0x3f
	// Accept Peripheral keyboards (bit 6 = keyboard) and keyboard+pointing combos
	// (bits 6:7 = keyboard|pointing) with uncategorized minor subtype 0x00.
	return major == 0x05 && (minor&0x30 == 0x10 || minor&0x30 == 0x30) && minor&0x0f == 0x00
}

func isSupportedPeripheralCoD(cod uint32) bool {
	return isControllerPeripheralCoD(cod) || isMousePeripheralCoD(cod) || isKeyboardPeripheralCoD(cod)
}

func isKeyboardPeripheralCoD(cod uint32) bool {
	major := (cod >> 8) & 0x1f
	minor := (cod >> 2) & 0x3f
	// True for Peripheral keyboards (bit 6) and keyboard+pointing combos (bits 6:7)
	// with uncategorized minor subtype 0x00.
	return major == 0x05 && (minor&0x30 == 0x10 || minor&0x30 == 0x30) && minor&0x0f == 0x00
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
		m.tracef("l2cap: resume_inquiry err=%v", err)
		return
	}
	m.inquiryActive = true
	m.cancelInquiryPending = false
	m.inquiryRetryPending = false
	m.inquiryRetryAt = time.Time{}
}

func parseEIRLocalName(eir []byte) string {
	var shortName string
	for len(eir) > 0 {
		fieldLen := int(eir[0])
		if fieldLen == 0 || 1+fieldLen > len(eir) {
			break
		}
		adType := eir[1]
		data := eir[2 : 1+fieldLen]
		eir = eir[1+fieldLen:]
		switch adType {
		case 0x09: // Complete Local Name
			if nul := bytes.IndexByte(data, 0); nul >= 0 {
				data = data[:nul]
			}
			return string(data)
		case 0x08: // Shortened Local Name
			if shortName == "" {
				if nul := bytes.IndexByte(data, 0); nul >= 0 {
					data = data[:nul]
				}
				shortName = string(data)
			}
		}
	}
	return shortName
}

func (m *Manager) traceSkippedInquiryCandidate(addr BDAddr, cod uint32, name string) {
	if m == nil || m.OnTrace == nil {
		return
	}
	for i := uint8(0); i < m.rejectedLogCount; i++ {
		if m.rejectedLogAddrs[i] == addr {
			return
		}
	}
	if int(m.rejectedLogCount) < len(m.rejectedLogAddrs) {
		m.rejectedLogAddrs[m.rejectedLogCount] = addr
		m.rejectedLogCount++
		m.tracef("l2cap: inquiry_skip addr=%s cod=%#06x name=%q", addr, cod, name)
	}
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
		m.maybeInitiatePair(addr, cod, rec[6], clk, "")
	}
}

func (m *Manager) maybeInitiatePair(addr BDAddr, cod uint32, pageScanRep byte, clockOff uint16, name string) {
	if !m.pairingActive || m.connecting {
		return
	}
	if !isSupportedPeripheralCoD(cod) {
		m.traceSkippedInquiryCandidate(addr, cod, name)
		return
	}
	if m.findConnByAddr(addr) != nil {
		return
	}
	kind := kindForPeripheralCoD(cod)
	if kind == controllers.KindUnknown && name != "" {
		kind = controllers.IdentifyByName(name)
	}
	m.connecting = true
	m.connectAddr = addr
	m.connectGeneration = m.pairingGeneration
	m.connectKind = kind
	m.connectName = name
	m.connectIsKeyboard = isKeyboardPeripheralCoD(cod)
	m.inquiryRetryPending = false
	m.inquiryRetryAt = time.Time{}
	m.syncTransportPolling()
	m.tracef("l2cap: pair_initiate addr=%s cod=%#06x name=%q kind=%s psrm=%d",
		addr, cod, name, kind, pageScanRep)
	if err := m.tr.CancelInquiry(); err == nil {
		m.inquiryActive = false
		m.cancelInquiryPending = false
	} else if m.inquiryActive {
		m.tracef("l2cap: pair_cancel_inquiry addr=%s err=%v", addr, err)
	}
	if err := m.tr.CreateConnection(addr, pageScanRep, clockOff); err != nil {
		m.tracef("l2cap: create_conn addr=%s err=%v", addr, err)
		m.connecting = false
		m.connectAddr = BDAddr{}
		m.connectGeneration = 0
		m.connectKind = controllers.KindUnknown
		m.connectName = ""
		m.connectIsKeyboard = false
		m.resumeInquiryIfPairing()
	}
}
