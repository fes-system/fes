// SPDX-License-Identifier: GPL-3.0-or-later

package l2cap

import (
	"bytes"
	"encoding/binary"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

func (m *Manager) handleEvent(ev []byte) {
	if len(ev) < 2 {
		return
	}
	code := ev[0]
	params := ev[2:]
	switch code {
	case hci.EventConnectionRequest:
		// [0..5]=BD_ADDR [6..8]=CoD [9]=LinkType (0x01=ACL)
		if len(params) < 10 || params[9] != 0x01 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		cod := uint32(params[6]) | uint32(params[7])<<8 | uint32(params[8])<<16
		_, bonded := m.bonds.Lookup(addr)
		supportedCandidate := m.pairingActive && isSupportedPeripheralCoD(cod)
		if bonded || supportedCandidate {
			// Role 0x00: request Master/Central role for deterministic polling slots!
			if supportedCandidate {
				m.recordPairingAccepted(addr, kindForPeripheralCoD(cod), isKeyboardPeripheralCoD(cod))
			}
			m.tracef("l2cap: conn_req accept addr=%s cod=%#06x bonded=%t", addr, cod, bonded)
			if err := m.tr.AcceptConnectionRequest(addr, 0x00); err != nil {
				m.tracef("l2cap: accept_conn addr=%s err=%v", addr, err)
			}
		} else {
			// Fail-closed: reject unknown or unsupported devices during pairing.
			m.tracef("l2cap: conn_req reject addr=%s cod=%#06x pairing=%t", addr, cod, m.pairingActive)
			if err := m.tr.RejectConnectionRequest(addr, 0x0f); err != nil {
				m.tracef("l2cap: reject_conn addr=%s err=%v", addr, err)
			}
		}

	case hci.EventConnectionComplete:
		// [0]=status [1..2]=handle [3..8]=BD_ADDR [9]=link_type [10]=enc
		if len(params) < 11 || params[9] != 0x01 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[3:9])
		outgoing := m.connecting && m.connectAddr == addr
		outgoingGeneration := m.connectGeneration
		outgoingKind := m.connectKind
		outgoingName := m.connectName
		outgoingIsKbd := m.connectIsKeyboard
		if outgoing {
			m.connecting = false
			m.connectAddr = BDAddr{}
			m.connectGeneration = 0
			m.connectKind = controllers.KindUnknown
			m.connectName = ""
			m.connectIsKeyboard = false
		}
		canceled := m.cancelConnPending && m.cancelConnAddr == addr
		if canceled {
			m.cancelConnPending = false
			m.cancelConnAddr = BDAddr{}
		}
		acceptedGeneration, acceptedKind, acceptedIsKbd, accepted := m.consumePairingAccepted(addr)
		fromPairing := accepted || outgoing || canceled
		pairingGeneration := uint64(0)
		pairingKind := controllers.KindUnknown
		if m.pairingActive && outgoing && outgoingGeneration == m.pairingGeneration {
			pairingGeneration = m.pairingGeneration
			pairingKind = outgoingKind
		}
		if m.pairingActive && accepted && acceptedGeneration == m.pairingGeneration {
			pairingGeneration = m.pairingGeneration
			if acceptedKind != controllers.KindUnknown {
				pairingKind = acceptedKind
			}
		}
		if params[0] != 0 {
			m.tracef("l2cap: conn_complete fail status=%#02x addr=%s out=%t", params[0], addr, outgoing)
			m.resumeInquiryIfPairing()
			m.syncTransportPolling()
			return
		}
		handle := binary.LittleEndian.Uint16(params[1:3]) & 0x0fff
		rec, bonded := m.bonds.Lookup(addr)
		m.tracef("l2cap: conn_complete ok handle=%#04x addr=%s out=%t bonded=%t pgen=%d",
			handle, addr, outgoing, bonded, pairingGeneration)
		if !bonded && ((!m.pairingActive && fromPairing) || (m.pairingActive && pairingGeneration == 0)) {
			m.tracef("l2cap: conn_complete unauthorized_disconnect handle=%#04x addr=%s", handle, addr)
			_ = m.tr.Disconnect(handle, 0x13)
			return
		}
		conn := m.allocConn(handle, addr)
		if conn == nil {
			m.tracef("l2cap: conn_complete no_slots handle=%#04x addr=%s", handle, addr)
			_ = m.tr.Disconnect(handle, 0x13)
			return
		}
		conn.pairingConn = !bonded && pairingGeneration != 0
		conn.pairingGeneration = pairingGeneration
		conn.isKeyboardConn = (outgoing && outgoingIsKbd) || (accepted && acceptedIsKbd)
		if bonded {
			conn.name = rec.Name
			conn.kind = rec.Kind
			conn.vendorID = rec.VendorID
			conn.productID = rec.ProductID
			conn.version = rec.Version
			if conn.kind == controllers.KindUnknown && (rec.VendorID != 0 || rec.ProductID != 0) {
				conn.kind = controllers.IdentifyByVIDPID(rec.VendorID, rec.ProductID)
			}
		}
		gotEIRName := conn.name == "" && outgoing && outgoingName != ""
		if gotEIRName {
			conn.name = outgoingName
		}
		if conn.kind == controllers.KindUnknown && pairingKind != controllers.KindUnknown {
			conn.kind = pairingKind
		}
		if conn.kind == controllers.KindUnknown && gotEIRName {
			conn.kind = controllers.IdentifyByName(conn.name)
		}
		if outgoing {
			conn.hostInitiated = true
		}
		if gotEIRName {
			if conn.kind == controllers.KindUnknown {
				m.startSDPQuery(conn)
			}
		} else if conn.kind == controllers.KindUnknown || conn.name == "" {
			m.requestRemoteName(conn)
		}
		// Require explicit link authentication + encryption before opening or
		// accepting HID Control/Interrupt L2CAP channels.
		m.requestAuthentication(conn)
		m.syncTransportPolling()

	case hci.EventDisconnectionComplete:
		// [0]=status [1..2]=handle [3]=reason
		if len(params) < 4 || params[0] != 0 {
			return
		}
		handle := binary.LittleEndian.Uint16(params[1:3]) & 0x0fff
		m.tracef("l2cap: disconn handle=%#04x reason=%#02x", handle, params[3])
		m.tr.CancelACL(handle)
		if conn := m.findConnByHandle(handle); conn != nil {
			addr := conn.addr
			wasLE := conn.isLE
			m.clearPasskey(addr, false)
			*conn = aclConn{}
			if m.OnDisconnect != nil {
				m.OnDisconnect(handle, addr)
			}
			if wasLE {
				m.syncLEScan()
			}
		}
		m.resumeInquiryIfPairing()
		m.syncTransportPolling()

	case hci.EventRemoteNameRequestComplete:
		// [0]=status [1..6]=BD_ADDR [7..254]=UTF-8 name (null-terminated)
		if len(params) < 7 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[1:7])
		if params[0] != 0 {
			m.tracef("l2cap: remote_name fail status=%#02x addr=%s", params[0], addr)
			if conn := m.findConnByAddr(addr); conn != nil && conn.namePending {
				if conn.nameRetries < maxNameRetries {
					conn.nameRetries++
					conn.nameRetryAt = m.now().Add(nameRetryBackoff)
				} else {
					conn.namePending = false
					conn.nameRetryAt = time.Time{}
					if conn.kind == controllers.KindUnknown {
						m.startSDPQuery(conn)
					}
				}
			}
			return
		}
		if len(params) < 8 {
			return
		}
		rawName := params[7:]
		if nul := bytes.IndexByte(rawName, 0); nul >= 0 {
			rawName = rawName[:nul]
		}
		name := string(rawName)
		kind := controllers.IdentifyByName(name)
		m.tracef("l2cap: remote_name ok addr=%s name=%q kind=%s", addr, name, kind)
		if rec, ok := m.bonds.Lookup(addr); ok {
			rec.Name = name
			if rec.Kind == controllers.KindUnknown && kind != controllers.KindUnknown {
				rec.Kind = kind
			}
			_ = m.bonds.Upsert(rec)
		}
		if conn := m.findConnByAddr(addr); conn != nil {
			conn.namePending = false
			conn.nameRetries = 0
			conn.nameRetryAt = time.Time{}
			conn.name = name
			if conn.kind == controllers.KindUnknown && kind != controllers.KindUnknown {
				conn.kind = kind
			}
			if m.OnNameResolved != nil {
				m.OnNameResolved(conn.handle, addr, name, conn.kind)
			}
			if conn.kind == controllers.KindUnknown {
				m.startSDPQuery(conn)
			}
		}
		m.syncTransportPolling()

	case hci.EventIOCapabilityRequest:
		if len(params) < 6 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		ioCap := hci.IOCapabilityNoInputNoOutput
		if m.pairingActive && m.OnPasskeyNotification != nil {
			if conn := m.findConnByAddr(addr); conn != nil && conn.isKeyboardConn {
				ioCap = hci.IOCapabilityDisplayOnly
			}
		}
		m.tracef("l2cap: io_cap_req addr=%s cap=%#02x", addr, ioCap)
		if err := m.tr.IOCapabilityRequestReplyWithCap(addr, ioCap); err != nil {
			m.tracef("l2cap: io_cap_reply addr=%s err=%v", addr, err)
		}

	case hci.EventUserPasskeyNotification:
		// [0..5]=BD_ADDR [6..9]=passkey (little-endian uint32, 000000..999999)
		if len(params) < 10 || !m.pairingActive || !m.now().Before(m.pairingUntil) {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		passkey := binary.LittleEndian.Uint32(params[6:10])
		if passkey > 999999 {
			return
		}
		m.activePasskeyAddr = addr
		m.activePasskey = passkey
		m.activePasskeySet = true
		m.tracef("l2cap: passkey_notify addr=%s passkey=%06d", addr, passkey)
		if m.OnPasskeyNotification != nil {
			m.OnPasskeyNotification(addr, passkey)
		}

	case hci.EventUserConfirmationRequest:
		if len(params) < 6 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		// Fail-closed: only accept Just Works SSP while the explicit pairing window is open.
		accept := m.pairingActive && m.now().Before(m.pairingUntil)
		m.tracef("l2cap: user_confirm_req addr=%s accept=%t", addr, accept)
		if err := m.tr.UserConfirmationRequestReply(addr, accept); err != nil {
			m.tracef("l2cap: user_confirm_reply addr=%s err=%v", addr, err)
		}

	case hci.EventLinkKeyRequest:
		if len(params) < 6 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		// During an explicit unexpired pairing window, negatively reply even for
		// previously bonded peers so controllers that erased their key enter SSP
		// and replace the stale bond.
		if !(m.pairingActive && m.now().Before(m.pairingUntil)) {
			if rec, ok := m.bonds.Lookup(addr); ok {
				m.tracef("l2cap: link_key_req reply addr=%s", addr)
				if err := m.tr.LinkKeyRequestReply(addr, rec.LinkKey); err != nil {
					m.tracef("l2cap: link_key_reply addr=%s err=%v", addr, err)
				}
				return
			}
		}
		m.tracef("l2cap: link_key_req neg_reply addr=%s pairing=%t", addr, m.pairingActive)
		if err := m.tr.LinkKeyRequestNegativeReply(addr); err != nil {
			m.tracef("l2cap: link_key_neg_reply addr=%s err=%v", addr, err)
		}

	case hci.EventLinkKeyNotification:
		// [0..5]=BD_ADDR [6..21]=LinkKey [22]=KeyType
		if len(params) < 23 || !m.pairingActive || !m.now().Before(m.pairingUntil) {
			return
		}
		var addr BDAddr
		copy(addr[:], params[0:6])
		conn := m.findConnByAddr(addr)
		if conn == nil || conn.secFailed || conn.pairingGeneration != m.pairingGeneration {
			m.tracef("l2cap: link_key_notify ignored addr=%s conn=%t", addr, conn != nil)
			return
		}
		var key [16]byte
		copy(key[:], params[6:22])
		rec := BondRecord{Addr: addr, LinkKey: key}
		if existing, ok := m.bonds.Lookup(addr); ok {
			rec.Name = existing.Name
			rec.Kind = existing.Kind
			rec.VendorID = existing.VendorID
			rec.ProductID = existing.ProductID
			rec.Version = existing.Version
			rec.Slot = existing.Slot
		}
		conn.pairingConn = false
		if conn.name != "" {
			rec.Name = conn.name
		}
		if conn.kind != controllers.KindUnknown {
			rec.Kind = conn.kind
		}
		if conn.vendorID != 0 || conn.productID != 0 {
			rec.VendorID = conn.vendorID
			rec.ProductID = conn.productID
			rec.Version = conn.version
		}
		_ = m.bonds.Upsert(rec)
		m.tracef("l2cap: link_key_notify saved addr=%s key_type=%#02x", addr, params[22])

	case hci.EventRoleChange:
		// [0]=status [1..6]=BD_ADDR [7]=new_role
		if len(params) < 8 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[1:7])
		m.tracef("l2cap: role_change status=%#02x addr=%s role=%d", params[0], addr, params[7])

	case hci.EventInquiryResult:
		// Interleaved 14-byte records per response (Num_Responses = n):
		// [0..5]=addr, [6]=psrm, [7..8]=reserved, [9..11]=cod, [12..13]=clk
		m.handleInquiryRecords(params, 9, 12)

	case hci.EventInquiryResultWithRSSI:
		// Interleaved 14-byte records per response (Num_Responses = n):
		// [0..5]=addr, [6]=psrm, [7]=reserved, [8..10]=cod, [11..12]=clk, [13]=rssi
		m.handleInquiryRecords(params, 8, 11)

	case hci.EventExtendedInquiryResult:
		// [0]=num(1) [1..6]=addr [7]=psrm [8]=res [9..11]=cod [12..13]=clk [14]=rssi [15..]=EIR
		if len(params) < 15 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[1:7])
		cod := uint32(params[9]) | uint32(params[10])<<8 | uint32(params[11])<<16
		clk := binary.LittleEndian.Uint16(params[12:14])
		name := parseEIRLocalName(params[15:])
		m.maybeInitiatePair(addr, cod, params[7], clk, name)

	case hci.EventInquiryComplete:
		m.tracef("l2cap: inquiry_complete pairing=%t connecting=%t", m.pairingActive, m.connecting)
		m.inquiryActive = false
		m.cancelInquiryPending = false
		m.resumeInquiryIfPairing()
		m.syncTransportPolling()

	case hci.EventSimplePairingComplete:
		// [0]=status [1..6]=BD_ADDR
		if len(params) < 7 {
			return
		}
		var addr BDAddr
		copy(addr[:], params[1:7])
		m.clearPasskey(addr, false)
		m.tracef("l2cap: ssp_complete status=%#02x addr=%s", params[0], addr)
		if params[0] == 0 {
			return
		}
		if m.connecting && m.connectAddr == addr {
			m.connecting = false
			m.connectAddr = BDAddr{}
			m.connectGeneration = 0
			m.connectKind = controllers.KindUnknown
			m.connectName = ""
		}
		m.resumeInquiryIfPairing()
		m.syncTransportPolling()

	case hci.EventAuthenticationComplete:
		defer m.syncTransportPolling()
		// [0]=status [1..2]=handle
		if len(params) < 3 {
			return
		}
		handle := binary.LittleEndian.Uint16(params[1:3]) & 0x0fff
		conn := m.findConnByHandle(handle)
		m.tracef("l2cap: auth_complete status=%#02x handle=%#04x", params[0], handle)
		if params[0] != 0 {
			if conn != nil && conn.secured() && (params[0] == 0x0c || params[0] == 0x2a) {
				return
			}
			if conn != nil && !conn.secFailed && !conn.encrypted && (params[0] == 0x0c || params[0] == 0x2a) && conn.secRetries < maxSecRetries {
				conn.authRequested = false
				conn.secRetries++
				conn.secRetryPending = true
				conn.secRetryAt = m.now().Add(nameRetryBackoff)
				m.tracef("l2cap: auth_retry handle=%#04x status=%#02x retry=%d", handle, params[0], conn.secRetries)
				return
			}
			if conn != nil {
				if m.connecting && m.connectAddr == conn.addr {
					m.connecting = false
					m.connectAddr = BDAddr{}
					m.connectGeneration = 0
					m.connectKind = controllers.KindUnknown
					m.connectName = ""
				}
				m.failConnSecurity(conn)
			}
			m.resumeInquiryIfPairing()
			return
		}
		if conn == nil || conn.secFailed {
			return
		}
		conn.authRequested = false
		conn.secRetries = 0
		conn.secRetryPending = false
		conn.secRetryAt = time.Time{}
		conn.authenticated = true
		if conn.encrypted {
			m.onConnSecured(conn)
			return
		}
		m.requestEncryption(conn)

	case hci.EventLEMeta:
		m.handleLEMetaEvent(params)
		m.syncTransportPolling()

	case hci.EventEncryptionChange:
		defer m.syncTransportPolling()
		// [0]=status [1..2]=handle [3]=encryption_enabled
		if len(params) < 4 {
			return
		}
		handle := binary.LittleEndian.Uint16(params[1:3]) & 0x0fff
		conn := m.findConnByHandle(handle)
		m.tracef("l2cap: enc_change status=%#02x handle=%#04x enc=%d", params[0], handle, params[3])
		if conn == nil || conn.secFailed {
			return
		}
		if conn.isLE {
			m.onLEEncryptionChange(conn, params[0], params[3])
			return
		}
		if params[0] != 0 || params[3] == 0 {
			m.failConnSecurity(conn)
			m.resumeInquiryIfPairing()
			return
		}
		conn.authenticated = true
		conn.authRequested = false
		conn.encRequested = false
		conn.secRetries = 0
		conn.secRetryPending = false
		conn.secRetryAt = time.Time{}
		conn.encrypted = true
		m.onConnSecured(conn)
	}
}
