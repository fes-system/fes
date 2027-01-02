// SPDX-License-Identifier: GPL-3.0-or-later
package l2cap

import (
	"encoding/binary"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

const (
	// BLE GATT Service & Appearance identifiers for HID over GATT (HOGP).
	uuidHIDService uint16 = 0x1812

	appearanceHIDGeneric  uint16 = 0x03c0
	appearanceHIDKeyboard uint16 = 0x03c1
	appearanceHIDMouse    uint16 = 0x03c2
	appearanceHIDJoystick uint16 = 0x03c3
	appearanceHIDGamepad  uint16 = 0x03c4

	// LE L2CAP Signaling opcodes.
	leSigConnParamUpdateReq byte = 0x12
	leSigConnParamUpdateRsp byte = 0x13

	leAdvTypeInd       byte = 0x00
	leAdvTypeDirectInd byte = 0x01
	leAdvTypeScanRsp   byte = 0x04
)

type leAdvCacheEntry struct {
	used        bool
	addr        BDAddr
	addrType    uint8
	connectable bool
	name        string
	hasHID      bool
	appearance  uint16
}

func (m *Manager) mergeLEAdvCache(addr BDAddr, addrType byte, connectable bool, name string, hasHID bool, appearance uint16) leAdvCacheEntry {
	for i := range m.leAdvCache {
		e := &m.leAdvCache[i]
		if e.used && e.addr == addr && e.addrType == addrType {
			if connectable {
				e.connectable = true
			}
			if name != "" {
				e.name = name
			}
			if hasHID {
				e.hasHID = true
			}
			if appearance != 0 {
				e.appearance = appearance
			}
			return *e
		}
	}
	idx := m.leAdvCacheNext % len(m.leAdvCache)
	m.leAdvCacheNext++
	m.leAdvCache[idx] = leAdvCacheEntry{
		used:        true,
		addr:        addr,
		addrType:    addrType,
		connectable: connectable,
		name:        name,
		hasHID:      hasHID,
		appearance:  appearance,
	}
	return m.leAdvCache[idx]
}

func parseLEAdvData(data []byte) (name string, hasHIDService bool, appearance uint16) {
	for i := 0; i < len(data); {
		fieldLen := int(data[i])
		if fieldLen == 0 {
			break
		}
		if i+1+fieldLen > len(data) {
			break
		}
		adType := data[i+1]
		adVal := data[i+2 : i+1+fieldLen]
		switch adType {
		case 0x02, 0x03: // Incomplete/Complete List of 16-bit Service Class UUIDs
			for j := 0; j+1 < len(adVal); j += 2 {
				if binary.LittleEndian.Uint16(adVal[j:j+2]) == uuidHIDService {
					hasHIDService = true
				}
			}
		case 0x08, 0x09: // Shortened/Complete Local Name
			if adType == 0x09 || name == "" {
				name = string(adVal)
			}
		case 0x19: // Appearance
			if len(adVal) >= 2 {
				appearance = binary.LittleEndian.Uint16(adVal[0:2])
			}
		}
		i += 1 + fieldLen
	}
	return name, hasHIDService, appearance
}

func isHIDAppearance(appearance uint16) bool {
	return appearance >= appearanceHIDGeneric && appearance <= appearanceHIDGamepad
}

func kindForLEAppearance(appearance uint16, name string) controllers.Kind {
	switch appearance {
	case appearanceHIDMouse:
		return controllers.KindMouse
	case appearanceHIDKeyboard:
		return controllers.KindUnknown
	case appearanceHIDJoystick, appearanceHIDGamepad:
		if k := controllers.IdentifyByName(name); k != controllers.KindUnknown {
			return k
		}
		return controllers.KindGenericHID
	default:
		if k := controllers.IdentifyByName(name); k != controllers.KindUnknown {
			return k
		}
		return controllers.KindUnknown
	}
}

func (m *Manager) syncLEScan() {
	if m == nil || m.tr == nil || !m.tr.LESupported() {
		return
	}
	if m.leConnecting {
		return
	}
	wantScan := false
	scanType := byte(0x00) // passive for bonded reconnects
	switch {
	case m.pairingActive:
		wantScan = true
		scanType = 0x01 // active during pairing to fetch scan responses/names
	case !m.gameplayActive && m.bonds.HasLEBonds():
		wantScan = true
		scanType = 0x00
	}
	if !wantScan {
		if m.leScanActive {
			_ = m.tr.LESetScanEnable(false, false)
			m.leScanActive = false
		}
		return
	}
	if m.leScanActive {
		_ = m.tr.LESetScanEnable(false, false)
		m.leScanActive = false
	}
	if err := m.tr.LESetScanParameters(scanType, 0x0060, 0x0030, 0x00, 0x00); err != nil {
		m.tracef("l2cap: le_scan_params err=%v", err)
		return
	}
	if err := m.tr.LESetScanEnable(true, true); err != nil {
		m.tracef("l2cap: le_scan_enable err=%v", err)
		return
	}
	m.leScanActive = true
}

func (m *Manager) handleLEMetaEvent(params []byte) {
	if len(params) < 1 {
		return
	}
	sub := params[0]
	body := params[1:]
	switch sub {
	case hci.LESubeventAdvertisingReport:
		m.handleLEAdvertisingReport(body)
	case hci.LESubeventConnectionComplete:
		// [0]=status [1..2]=handle [3]=role [4]=peer_addr_type [5..10]=peer_addr
		if len(body) < 11 {
			return
		}
		var addr BDAddr
		copy(addr[:], body[5:11])
		handle := binary.LittleEndian.Uint16(body[1:3]) & 0x0fff
		m.handleLEConnectionComplete(body[0], handle, body[4], addr)
	case hci.LESubeventEnhancedConnectionComplete:
		// [0]=status [1..2]=handle [3]=role [4]=peer_addr_type [5..10]=peer_addr [11..22]=RPAs
		if len(body) < 11 {
			return
		}
		var addr BDAddr
		copy(addr[:], body[5:11])
		handle := binary.LittleEndian.Uint16(body[1:3]) & 0x0fff
		m.handleLEConnectionComplete(body[0], handle, body[4], addr)
	}
}

func (m *Manager) handleLEAdvertisingReport(body []byte) {
	if len(body) < 1 {
		return
	}
	numReports := int(body[0])
	if numReports <= 0 {
		return
	}
	if m.leConnecting || m.connecting {
		return
	}
	// Bluetooth Core Spec Vol 4 Part E §5.2 & §7.7.65.2: advertising reports
	// are interleaved records: eventType(1), addrType(1), addr(6), dataLen(1),
	// data(dataLen), rssi(1).
	off := 1
	for i := 0; i < numReports; i++ {
		if off+9 > len(body) {
			return
		}
		evType := body[off]
		addrType := body[off+1]
		var addr BDAddr
		copy(addr[:], body[off+2:off+8])
		dataLen := int(body[off+8])
		off += 9
		if off+dataLen+1 > len(body) {
			return
		}
		adv := body[off : off+dataLen]
		off += dataLen + 1 // skip advertising payload + RSSI byte

		if evType != leAdvTypeInd && evType != leAdvTypeDirectInd && evType != leAdvTypeScanRsp {
			continue
		}
		if m.findConnByAddr(addr) != nil {
			continue
		}
		name, hasHID, appearance := parseLEAdvData(adv)
		connectable := evType == leAdvTypeInd || evType == leAdvTypeDirectInd
		merged := m.mergeLEAdvCache(addr, addrType, connectable, name, hasHID, appearance)
		if !merged.connectable {
			continue
		}

		rec, bonded := m.bonds.Lookup(addr)
		bondedLE := bonded && rec.Transport == "le" && rec.LTK != ([16]byte{})
		if !m.pairingActive {
			// Fail-closed outside pairing mode: admit only bonded LE devices.
			if !bondedLE || m.gameplayActive {
				continue
			}
		} else {
			// During pairing mode: admit connectable HID devices (or reconnecting bonded LE).
			if !bondedLE && !merged.hasHID && !isHIDAppearance(merged.appearance) {
				continue
			}
		}
		if m.leScanActive {
			_ = m.tr.LESetScanEnable(false, false)
			m.leScanActive = false
		}
		if err := m.tr.LECreateConnection(addrType, addr); err != nil {
			m.tracef("l2cap: le_create_conn addr=%s err=%v", addr, err)
			m.syncLEScan()
			return
		}
		m.leConnecting = true
		m.leConnectAddr = addr
		m.leConnectAddrType = addrType
		m.leConnectName = merged.name
		m.leConnectKind = kindForLEAppearance(merged.appearance, merged.name)
		m.leConnectGen = m.pairingGeneration
		m.tracef("l2cap: le_connect start addr=%s type=%d bonded=%t name=%q kind=%s",
			addr, addrType, bondedLE, merged.name, m.leConnectKind)
		return
	}
}

func (m *Manager) handleLEConnectionComplete(status byte, handle uint16, addrType byte, addr BDAddr) {
	if status != 0 {
		// On failed LE Connection Complete, peer address and other fields are
		// invalid per Core Spec Vol 4 Part E §4.5.1, so always clear initiation.
		m.leConnecting = false
		m.leConnectAddr = BDAddr{}
		m.leConnectAddrType = 0
		m.leConnectName = ""
		m.leConnectKind = controllers.KindUnknown
		m.leConnectGen = 0
		m.tracef("l2cap: le_conn_complete fail status=%#02x addr=%s", status, addr)
		m.syncLEScan()
		m.syncTransportPolling()
		return
	}
	wasConnecting := m.leConnecting && m.leConnectAddr == addr
	connName := m.leConnectName
	connKind := m.leConnectKind
	connGen := m.leConnectGen
	if wasConnecting {
		m.leConnecting = false
		m.leConnectAddr = BDAddr{}
		m.leConnectAddrType = 0
		m.leConnectName = ""
		m.leConnectKind = controllers.KindUnknown
		m.leConnectGen = 0
	}
	rec, bonded := m.bonds.Lookup(addr)
	bondedLE := bonded && rec.Transport == "le" && rec.LTK != ([16]byte{})
	if !bondedLE && (!m.pairingActive || !wasConnecting || connGen != m.pairingGeneration) {
		m.tracef("l2cap: le_conn_complete unauthorized handle=%#04x addr=%s", handle, addr)
		_ = m.tr.Disconnect(handle, 0x13)
		m.syncLEScan()
		m.syncTransportPolling()
		return
	}
	conn := m.allocConn(handle, addr)
	if conn == nil {
		_ = m.tr.Disconnect(handle, 0x13)
		m.syncLEScan()
		m.syncTransportPolling()
		return
	}
	conn.isLE = true
	conn.leAddrType = addrType
	conn.hostInitiated = true
	conn.pairingConn = !bondedLE
	conn.pairingGeneration = connGen
	if bondedLE {
		conn.name = rec.Name
		conn.kind = rec.Kind
		if conn.name == "" && connName != "" {
			conn.name = connName
		}
		if conn.kind == controllers.KindUnknown && connKind != controllers.KindUnknown {
			conn.kind = connKind
		}
		if err := m.tr.LEStartEncryption(handle, rec.Rand, rec.EDIV, rec.LTK); err != nil {
			m.tracef("l2cap: le_start_enc err=%v", err)
			m.failConnSecurity(conn)
		} else {
			conn.encRequested = true
		}
	} else {
		conn.name = connName
		conn.kind = connKind
		m.startSMPPairing(conn)
	}
	m.syncLEScan()
	m.syncTransportPolling()
}

func (m *Manager) onLEEncryptionChange(conn *aclConn, status, encEnabled byte) {
	if status != 0 || encEnabled == 0 {
		m.failConnSecurity(conn)
		m.syncLEScan()
		return
	}
	conn.authenticated = true
	conn.encrypted = true
	conn.encRequested = false
	conn.authRequested = false
	conn.secRetries = 0
	conn.secRetryPending = false
	conn.secRetryAt = time.Time{}
	// If we just encrypted with STK during SMP pairing, wait for key distribution
	// (Encryption Info 0x06 + Central Identification 0x07). If bonded reconnect,
	// go straight to GATT HOGP discovery.
	if conn.smp.stage == smpStageWaitSTK {
		conn.smp.stage = smpStageWaitKeyDist
		return
	}
	m.startGATTDiscovery(conn)
}

func (m *Manager) handleLESignaling(conn *aclConn, payload []byte) {
	if len(payload) < 4 {
		return
	}
	code := payload[0]
	id := payload[1]
	length := int(binary.LittleEndian.Uint16(payload[2:4]))
	if 4+length > len(payload) {
		return
	}
	if code == leSigConnParamUpdateReq {
		var rsp [6]byte
		rsp[0] = leSigConnParamUpdateRsp
		rsp[1] = id
		binary.LittleEndian.PutUint16(rsp[2:4], 2)
		binary.LittleEndian.PutUint16(rsp[4:6], 0x0000) // accepted
		_ = m.sendL2CAPPDU(conn.handle, CIDLESignaling, rsp[:])
	}
}
