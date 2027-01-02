// SPDX-License-Identifier: GPL-3.0-or-later
package l2cap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

const (
	CIDSignaling    uint16 = 0x0001
	CIDATT          uint16 = 0x0004
	CIDLESignaling  uint16 = 0x0005
	CIDSMP          uint16 = 0x0006
	PSMHIDControl   uint16 = 0x0011
	PSMHIDInterrupt uint16 = 0x0013

	sigCmdReject  byte = 0x01
	sigConnReq    byte = 0x02
	sigConnRsp    byte = 0x03
	sigConfigReq  byte = 0x04
	sigConfigRsp  byte = 0x05
	sigDisconnReq byte = 0x06
	sigDisconnRsp byte = 0x07
	sigEchoReq    byte = 0x08
	sigEchoRsp    byte = 0x09
	sigInfoReq    byte = 0x0a
	sigInfoRsp    byte = 0x0b

	defaultMTU      uint16 = 672
	minL2CAPMTU     uint16 = 48
	maxL2CAPPayload        = 680
	maxConnections         = 4
	maxChansPerConn        = 4
	firstDynamicCID uint16 = 0x0040
)

type l2capChannel struct {
	inUse            bool
	psm              uint16
	localCID         uint16
	remoteCID        uint16
	localMTU         uint16
	peerMTU          uint16
	cfgRetried       bool
	awaitingAuth     bool
	pendingAuthRsp   bool
	pendingConnRsp   bool
	pendingConnRspID byte
	pendingCfg       bool
	pendingCfgRsp    bool
	pendingCfgRspID  byte
	localCfgOK       bool
	remoteCfgOK      bool
	open             bool
}

type pendingSigFrame struct {
	code byte
	id   byte
	n    uint8
	body [12]byte
}

type aclConn struct {
	active            bool
	handle            uint16
	addr              BDAddr
	name              string
	kind              controllers.Kind
	vendorID          uint16
	productID         uint16
	version           uint16
	hostInitiated     bool
	isKeyboardConn    bool
	pairingConn       bool
	pairingGeneration uint64
	secFailed         bool
	authenticated     bool
	encrypted         bool
	authRequested     bool
	encRequested      bool
	secRetryPending   bool
	secRetries        uint8
	secRetryAt        time.Time
	disconnectPending bool
	disconnectReason  byte
	disconnectRetryAt time.Time
	pendingOpenPSM    uint16
	sdpQueried        bool
	pendingOpenSDP    bool
	sdpSendPending    bool
	sdpTxID           uint16
	sdpCont           [16]byte
	sdpContLen        uint8
	sdpContCount      uint8
	sdpBuf            [256]byte
	sdpBufLen         int
	sigQ              [8]pendingSigFrame
	sigQHead          int
	sigQCount         int
	namePending       bool
	nameRetries       uint8
	nameRetryAt       time.Time
	isLE              bool
	leAddrType        uint8
	smp               smpState
	gatt              gattState

	chans   [maxChansPerConn]l2capChannel
	nextCID uint16
	nextSig byte

	// Inline ACL->L2CAP reassembly buffer (0 heap allocations on HID hot path).
	reasmBuf  [maxL2CAPPayload]byte
	reasmLen  int
	reasmWant int
	reasmCID  uint16
	reasmLive bool
}

func (c *aclConn) secured() bool {
	return !c.secFailed && c.authenticated && c.encrypted
}

func (c *aclConn) securityInProgress() bool {
	return !c.secFailed && !c.secured() && (c.authRequested || c.encRequested || c.secRetryPending)
}

func (c *aclConn) allocSigID() byte {
	c.nextSig++
	if c.nextSig == 0 {
		c.nextSig = 1
	}
	return c.nextSig
}

func (c *aclConn) allocChannel(psm uint16) *l2capChannel {
	for i := range c.chans {
		if !c.chans[i].inUse {
			cid := c.nextCID
			if cid < firstDynamicCID {
				cid = firstDynamicCID
			}
			c.nextCID = cid + 1
			c.chans[i] = l2capChannel{
				inUse:    true,
				psm:      psm,
				localCID: cid,
				localMTU: defaultMTU,
				peerMTU:  defaultMTU,
			}
			return &c.chans[i]
		}
	}
	return nil
}

func (c *aclConn) findByLocalCID(cid uint16) *l2capChannel {
	for i := range c.chans {
		if c.chans[i].inUse && c.chans[i].localCID == cid {
			return &c.chans[i]
		}
	}
	return nil
}

func (c *aclConn) findByPSM(psm uint16) *l2capChannel {
	for i := range c.chans {
		if c.chans[i].inUse && c.chans[i].psm == psm {
			return &c.chans[i]
		}
	}
	return nil
}

// handleACL reassembles incoming HCI ACL fragments into complete L2CAP PDUs
// using the connection's inline reasmBuf (zero heap allocations).
func (m *Manager) handleACL(handle uint16, pb uint8, payload []byte) {
	conn := m.findConnByHandle(handle)
	if conn == nil || len(payload) == 0 {
		return
	}
	switch pb {
	case hci.ACLBoundaryFirstNonFlush, hci.ACLBoundaryFirstAutoFlush:
		if len(payload) < 4 {
			conn.reasmLive = false
			return
		}
		want := int(binary.LittleEndian.Uint16(payload[0:2]))
		cid := binary.LittleEndian.Uint16(payload[2:4])
		body := payload[4:]
		if want > maxL2CAPPayload {
			conn.reasmLive = false
			return
		}
		if len(body) >= want {
			// Fast path: single-packet L2CAP PDU (nearly all DualSense/Switch Pro reports!).
			conn.reasmLive = false
			m.dispatchPDU(conn, cid, body[:want])
			return
		}
		copy(conn.reasmBuf[:], body)
		conn.reasmLen = len(body)
		conn.reasmWant = want
		conn.reasmCID = cid
		conn.reasmLive = true

	case hci.ACLBoundaryContinuing:
		if !conn.reasmLive {
			return
		}
		rem := conn.reasmWant - conn.reasmLen
		take := min(len(payload), rem)
		copy(conn.reasmBuf[conn.reasmLen:], payload[:take])
		conn.reasmLen += take
		if conn.reasmLen >= conn.reasmWant {
			conn.reasmLive = false
			m.dispatchPDU(conn, conn.reasmCID, conn.reasmBuf[:conn.reasmWant])
		}
	}
}

func (m *Manager) dispatchPDU(conn *aclConn, cid uint16, payload []byte) {
	if conn.isLE {
		switch cid {
		case CIDATT:
			m.handleATTPDU(conn, payload)
		case CIDSMP:
			m.handleSMPPDU(conn, payload)
		case CIDLESignaling:
			m.handleLESignaling(conn, payload)
		}
		return
	}
	if cid == CIDSignaling {
		m.handleSignaling(conn, payload)
		return
	}
	ch := conn.findByLocalCID(cid)
	if ch == nil || !ch.open {
		return
	}
	switch ch.psm {
	case PSMSDP:
		m.handleSDPPDU(conn, ch, payload)
	case PSMHIDControl:
		if !conn.secured() {
			return
		}
		if m.OnHIDControl != nil {
			m.OnHIDControl(conn.handle, payload)
		}
	case PSMHIDInterrupt:
		if !conn.secured() {
			return
		}
		if m.OnHIDInterrupt != nil {
			m.OnHIDInterrupt(conn.handle, payload)
		}
	}
}

func (m *Manager) sendL2CAPPDU(handle, remoteCID uint16, payload []byte) error {
	if 4+len(payload) > len(m.txScratch) {
		return fmt.Errorf("bt/l2cap: PDU too large (%d)", len(payload))
	}
	binary.LittleEndian.PutUint16(m.txScratch[0:2], uint16(len(payload)))
	binary.LittleEndian.PutUint16(m.txScratch[2:4], remoteCID)
	copy(m.txScratch[4:], payload)
	pb := hci.ACLBoundaryFirstAutoFlush
	if conn := m.findConnByHandle(handle); conn != nil && conn.isLE {
		pb = hci.ACLBoundaryFirstNonFlush
	}
	return m.tr.SendACL(handle, pb, m.txScratch[:4+len(payload)])
}

func (m *Manager) sendSig(handle uint16, code, id byte, body []byte) error {
	var sig [4 + 32]byte
	if len(body) > 32 {
		return errors.New("bt/l2cap: signaling body too large")
	}
	sig[0] = code
	sig[1] = id
	binary.LittleEndian.PutUint16(sig[2:4], uint16(len(body)))
	copy(sig[4:], body)
	return m.sendL2CAPPDU(handle, CIDSignaling, sig[:4+len(body)])
}

func (m *Manager) sendOrQueueSig(conn *aclConn, code, id byte, body []byte) {
	if conn == nil {
		return
	}
	if conn.sigQCount == 0 {
		if err := m.sendSig(conn.handle, code, id, body); err == nil {
			return
		}
	}
	if conn.sigQCount >= len(conn.sigQ) || len(body) > len(conn.sigQ[0].body) {
		return
	}
	idx := (conn.sigQHead + conn.sigQCount) % len(conn.sigQ)
	f := &conn.sigQ[idx]
	f.code = code
	f.id = id
	f.n = uint8(len(body))
	copy(f.body[:], body)
	conn.sigQCount++
}

func (m *Manager) pumpConnSignaling(conn *aclConn) {
	if conn == nil {
		return
	}
	for conn.sigQCount > 0 {
		f := &conn.sigQ[conn.sigQHead]
		if err := m.sendSig(conn.handle, f.code, f.id, f.body[:f.n]); err != nil {
			return
		}
		*f = pendingSigFrame{}
		conn.sigQHead = (conn.sigQHead + 1) % len(conn.sigQ)
		conn.sigQCount--
	}
}

// OpenChannel initiates an outgoing L2CAP channel (PSMHIDControl or PSMHIDInterrupt)
// to a connected controller.
func (m *Manager) OpenChannel(handle, psm uint16) error {
	conn := m.findConnByHandle(handle)
	if conn == nil {
		return fmt.Errorf("bt/l2cap: unknown handle %#04x", handle)
	}
	if (psm == PSMHIDControl || psm == PSMHIDInterrupt) && !conn.secured() {
		return errors.New("bt/l2cap: HID channel requires authenticated and encrypted link")
	}
	if ch := conn.findByPSM(psm); ch != nil {
		return nil // Already opening or open
	}
	ch := conn.allocChannel(psm)
	if ch == nil {
		return errors.New("bt/l2cap: no free L2CAP channels")
	}
	var body [4]byte
	binary.LittleEndian.PutUint16(body[0:2], psm)
	binary.LittleEndian.PutUint16(body[2:4], ch.localCID)
	if err := m.sendSig(handle, sigConnReq, conn.allocSigID(), body[:]); err != nil {
		*ch = l2capChannel{}
		return err
	}
	return nil
}

// SendChannel transmits an L2CAP payload on the open channel for psm
// (PSMHIDControl or PSMHIDInterrupt) with zero heap allocations.
func (m *Manager) SendChannel(handle, psm uint16, payload []byte) error {
	conn := m.findConnByHandle(handle)
	if conn == nil {
		return fmt.Errorf("bt/l2cap: unknown handle %#04x", handle)
	}
	ch := conn.findByPSM(psm)
	if ch == nil || !ch.open {
		return fmt.Errorf("bt/l2cap: PSM %#04x not open on handle %#04x", psm, handle)
	}
	if ch.peerMTU > 0 && len(payload) > int(ch.peerMTU) {
		return fmt.Errorf("bt/l2cap: payload %d exceeds peer MTU %d on PSM %#04x", len(payload), ch.peerMTU, psm)
	}
	return m.sendL2CAPPDU(handle, ch.remoteCID, payload)
}

func (m *Manager) pumpChannelSignaling(conn *aclConn, ch *l2capChannel) {
	if ch.pendingAuthRsp {
		var rsp [8]byte
		binary.LittleEndian.PutUint16(rsp[0:2], ch.localCID)
		binary.LittleEndian.PutUint16(rsp[2:4], ch.remoteCID)
		binary.LittleEndian.PutUint16(rsp[4:6], 0x0001) // Connection pending
		binary.LittleEndian.PutUint16(rsp[6:8], 0x0001) // Authentication pending
		if err := m.sendSig(conn.handle, sigConnRsp, ch.pendingConnRspID, rsp[:]); err != nil {
			return
		}
		ch.pendingAuthRsp = false
	}
	if ch.pendingConnRsp {
		var rsp [8]byte
		binary.LittleEndian.PutUint16(rsp[0:2], ch.localCID)
		binary.LittleEndian.PutUint16(rsp[2:4], ch.remoteCID)
		binary.LittleEndian.PutUint16(rsp[4:6], 0x0000) // Connection successful
		if err := m.sendSig(conn.handle, sigConnRsp, ch.pendingConnRspID, rsp[:]); err != nil {
			return
		}
		ch.pendingConnRsp = false
	}
	if ch.pendingCfg {
		// Request MTU = ch.localMTU (defaults to 672, adjusted if peer rejects MTU).
		mtu := ch.localMTU
		if mtu == 0 {
			mtu = defaultMTU
		}
		var body [8]byte
		binary.LittleEndian.PutUint16(body[0:2], ch.remoteCID)
		binary.LittleEndian.PutUint16(body[2:4], 0x0000) // flags
		body[4] = 0x01                                   // MTU option
		body[5] = 0x02
		binary.LittleEndian.PutUint16(body[6:8], mtu)
		if err := m.sendSig(conn.handle, sigConfigReq, conn.allocSigID(), body[:]); err != nil {
			return
		}
		ch.pendingCfg = false
	}
	if ch.pendingCfgRsp {
		var rsp [6]byte
		binary.LittleEndian.PutUint16(rsp[0:2], ch.remoteCID)
		binary.LittleEndian.PutUint16(rsp[2:4], 0x0000) // flags
		binary.LittleEndian.PutUint16(rsp[4:6], 0x0000) // Success
		if err := m.sendSig(conn.handle, sigConfigRsp, ch.pendingCfgRspID, rsp[:]); err != nil {
			return
		}
		ch.pendingCfgRsp = false
		ch.remoteCfgOK = true
		m.checkChannelOpen(conn, ch)
	}
}

func (m *Manager) checkChannelOpen(conn *aclConn, ch *l2capChannel) {
	if ch.open || !ch.localCfgOK || !ch.remoteCfgOK {
		return
	}
	ch.open = true
	if ch.psm == PSMSDP {
		conn.sdpSendPending = true
		m.pumpSDP(conn)
		return
	}
	m.tracef("l2cap: chan_open handle=%#04x psm=%#04x lcid=%#04x rcid=%#04x mtu=%d",
		conn.handle, ch.psm, ch.localCID, ch.remoteCID, ch.peerMTU)
	if m.OnChannelOpen != nil {
		m.OnChannelOpen(conn.handle, conn.addr, conn.name, conn.kind, ch.psm)
	}
	// If host initiated PSMHIDControl during pairing, immediately open PSMHIDInterrupt.
	if conn.hostInitiated && ch.psm == PSMHIDControl && conn.findByPSM(PSMHIDInterrupt) == nil {
		if err := m.OpenChannel(conn.handle, PSMHIDInterrupt); err != nil {
			conn.pendingOpenPSM = PSMHIDInterrupt
		}
	}
}

func (m *Manager) handleSignaling(conn *aclConn, payload []byte) {
	for len(payload) >= 4 {
		code := payload[0]
		id := payload[1]
		length := int(binary.LittleEndian.Uint16(payload[2:4]))
		if 4+length > len(payload) {
			return
		}
		body := payload[4 : 4+length]
		payload = payload[4+length:]

		switch code {
		case sigConnReq:
			if len(body) < 4 {
				continue
			}
			psm := binary.LittleEndian.Uint16(body[0:2])
			srcCID := binary.LittleEndian.Uint16(body[2:4])
			var rsp [8]byte
			binary.LittleEndian.PutUint16(rsp[2:4], srcCID)
			if psm != PSMHIDControl && psm != PSMHIDInterrupt {
				// Reject unsupported PSM (e.g. SDP/audio) cleanly with 0x0002.
				m.tracef("l2cap: conn_req reject_psm handle=%#04x psm=%#04x", conn.handle, psm)
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0002)
				m.sendOrQueueSig(conn, sigConnRsp, id, rsp[:])
				continue
			}
			m.tracef("l2cap: sig_conn_req handle=%#04x psm=%#04x scid=%#04x secured=%t sec_in_prog=%t", conn.handle, psm, srcCID, conn.secured(), conn.securityInProgress())
			if conn.findByPSM(psm) != nil {
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0004) // No resources / duplicate PSM
				m.sendOrQueueSig(conn, sigConnRsp, id, rsp[:])
				continue
			}
			if (psm == PSMHIDControl || psm == PSMHIDInterrupt) && !conn.secured() {
				if !conn.securityInProgress() {
					binary.LittleEndian.PutUint16(rsp[4:6], 0x0003) // Connection refused - security block
					m.sendOrQueueSig(conn, sigConnRsp, id, rsp[:])
					continue
				}
				ch := conn.allocChannel(psm)
				if ch == nil {
					binary.LittleEndian.PutUint16(rsp[4:6], 0x0004) // No resources
					m.sendOrQueueSig(conn, sigConnRsp, id, rsp[:])
					continue
				}
				ch.remoteCID = srcCID
				ch.awaitingAuth = true
				ch.pendingAuthRsp = true
				ch.pendingConnRspID = id
				m.pumpChannelSignaling(conn, ch)
				continue
			}
			ch := conn.allocChannel(psm)
			if ch == nil {
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0004) // No resources
				m.sendOrQueueSig(conn, sigConnRsp, id, rsp[:])
				continue
			}
			ch.remoteCID = srcCID
			ch.pendingConnRsp = true
			ch.pendingConnRspID = id
			ch.pendingCfg = true
			m.pumpChannelSignaling(conn, ch)

		case sigConnRsp:
			if len(body) < 8 {
				continue
			}
			dstCID := binary.LittleEndian.Uint16(body[0:2])
			srcCID := binary.LittleEndian.Uint16(body[2:4])
			result := binary.LittleEndian.Uint16(body[4:6])
			ch := conn.findByLocalCID(srcCID)
			if ch == nil {
				continue
			}
			if result == 0x0000 { // Success
				ch.remoteCID = dstCID
				ch.pendingCfg = true
				m.pumpChannelSignaling(conn, ch)
			} else if result != 0x0001 { // 0x0001 = Pending; anything else = failure
				m.tracef("l2cap: conn_rsp fail handle=%#04x psm=%#04x result=%#04x", conn.handle, ch.psm, result)
				*ch = l2capChannel{}
			}

		case sigConfigReq:
			if len(body) < 4 {
				continue
			}
			dstCID := binary.LittleEndian.Uint16(body[0:2])
			flags := binary.LittleEndian.Uint16(body[2:4])
			ch := conn.findByLocalCID(dstCID)
			if ch == nil {
				continue
			}
			if (ch.psm == PSMHIDControl || ch.psm == PSMHIDInterrupt) && (!conn.secured() || ch.awaitingAuth) {
				continue
			}
			opts := body[4:]
			hasMTU := false
			peerMTU := ch.peerMTU
			malformed := false
			badMTU := false
			for len(opts) > 0 {
				if len(opts) < 2 || 2+int(opts[1]) > len(opts) {
					malformed = true
					break
				}
				optType := opts[0] & 0x7f
				optLen := int(opts[1])
				optVal := opts[2 : 2+optLen]
				opts = opts[2+optLen:]
				if optType == 0x01 { // MTU option
					if optLen != 2 {
						malformed = true
						break
					}
					v := binary.LittleEndian.Uint16(optVal)
					if v < minL2CAPMTU {
						badMTU = true
						break
					}
					peerMTU = v
					hasMTU = true
				}
			}
			if malformed {
				var rsp [6]byte
				binary.LittleEndian.PutUint16(rsp[0:2], ch.remoteCID)
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0002) // Failure - rejected
				m.sendOrQueueSig(conn, sigConfigRsp, id, rsp[:])
				continue
			}
			if badMTU {
				var rsp [10]byte
				binary.LittleEndian.PutUint16(rsp[0:2], ch.remoteCID)
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0001) // Failure - unacceptable parameters
				rsp[6] = 0x01
				rsp[7] = 0x02
				binary.LittleEndian.PutUint16(rsp[8:10], defaultMTU)
				m.sendOrQueueSig(conn, sigConfigRsp, id, rsp[:])
				continue
			}
			if hasMTU {
				ch.peerMTU = peerMTU
			}
			if flags&0x0001 != 0 {
				var rsp [6]byte
				binary.LittleEndian.PutUint16(rsp[0:2], ch.remoteCID)
				binary.LittleEndian.PutUint16(rsp[2:4], 0x0001) // Continuation flag
				binary.LittleEndian.PutUint16(rsp[4:6], 0x0000) // Success
				m.sendOrQueueSig(conn, sigConfigRsp, id, rsp[:])
				continue
			}
			ch.pendingCfgRsp = true
			ch.pendingCfgRspID = id
			m.pumpChannelSignaling(conn, ch)

		case sigConfigRsp:
			if len(body) < 6 {
				continue
			}
			srcCID := binary.LittleEndian.Uint16(body[0:2])
			flags := binary.LittleEndian.Uint16(body[2:4])
			result := binary.LittleEndian.Uint16(body[4:6])
			ch := conn.findByLocalCID(srcCID)
			if ch == nil {
				continue
			}
			if flags&0x0001 != 0 {
				continue
			}
			if result == 0x0000 {
				if (ch.psm == PSMHIDControl || ch.psm == PSMHIDInterrupt) && (!conn.secured() || ch.awaitingAuth) {
					continue
				}
				ch.localCfgOK = true
				m.checkChannelOpen(conn, ch)
				continue
			}
			m.tracef("l2cap: config_rsp fail handle=%#04x psm=%#04x result=%#04x retried=%t", conn.handle, ch.psm, result, ch.cfgRetried)
			if result == 0x0001 && !ch.cfgRetried {
				if mtu, ok := parseConfigMTU(body[6:]); ok && mtu >= minL2CAPMTU && mtu < defaultMTU {
					ch.localMTU = mtu
				} else if ch.localMTU == 0 || ch.localMTU > minL2CAPMTU {
					ch.localMTU = minL2CAPMTU
				}
				ch.cfgRetried = true
				ch.pendingCfg = true
				m.pumpChannelSignaling(conn, ch)
			}

		case sigDisconnReq:
			if len(body) < 4 {
				continue
			}
			dstCID := binary.LittleEndian.Uint16(body[0:2])
			srcCID := binary.LittleEndian.Uint16(body[2:4])
			var closedPSM uint16
			if ch := conn.findByLocalCID(dstCID); ch != nil {
				closedPSM = ch.psm
				m.tracef("l2cap: disconn_req handle=%#04x dcid=%#04x scid=%#04x psm=%#04x", conn.handle, dstCID, srcCID, ch.psm)
				if !ch.open || (ch.psm != PSMHIDControl && ch.psm != PSMHIDInterrupt) {
					closedPSM = 0
				}
				*ch = l2capChannel{}
			} else {
				m.tracef("l2cap: disconn_req handle=%#04x dcid=%#04x scid=%#04x psm=0x0000", conn.handle, dstCID, srcCID)
			}
			var rsp [4]byte
			binary.LittleEndian.PutUint16(rsp[0:2], dstCID)
			binary.LittleEndian.PutUint16(rsp[2:4], srcCID)
			m.sendOrQueueSig(conn, sigDisconnRsp, id, rsp[:])
			if closedPSM != 0 && m.OnChannelClose != nil {
				m.OnChannelClose(conn.handle, conn.addr, closedPSM)
			}

		case sigDisconnRsp:
			if len(body) < 4 {
				continue
			}
			srcCID := binary.LittleEndian.Uint16(body[2:4])
			if ch := conn.findByLocalCID(srcCID); ch != nil {
				var closedPSM uint16
				if ch.open && (ch.psm == PSMHIDControl || ch.psm == PSMHIDInterrupt) {
					closedPSM = ch.psm
				}
				*ch = l2capChannel{}
				if closedPSM != 0 && m.OnChannelClose != nil {
					m.OnChannelClose(conn.handle, conn.addr, closedPSM)
				}
			}

		case sigEchoReq:
			m.tracef("l2cap: echo_req handle=%#04x len=%d", conn.handle, len(body))
			echo := body
			if len(echo) > 32 {
				echo = nil
			}
			m.sendOrQueueSig(conn, sigEchoRsp, id, echo)

		case sigInfoReq:
			if len(body) < 2 {
				continue
			}
			infoType := binary.LittleEndian.Uint16(body[0:2])
			switch infoType {
			case 0x0002: // Extended Features Supported Mask
				var rsp [8]byte
				binary.LittleEndian.PutUint16(rsp[0:2], infoType)
				binary.LittleEndian.PutUint16(rsp[2:4], 0x0000) // Success
				// Feature mask 0 (basic L2CAP only, lowest latency)
				m.sendOrQueueSig(conn, sigInfoRsp, id, rsp[:])
			case 0x0003: // Fixed Channels Supported
				var rsp [12]byte
				binary.LittleEndian.PutUint16(rsp[0:2], infoType)
				binary.LittleEndian.PutUint16(rsp[2:4], 0x0000) // Success
				rsp[4] = 0x02                                   // Bit 1 = L2CAP Signaling (CID 0x0001)
				m.sendOrQueueSig(conn, sigInfoRsp, id, rsp[:])
			default:
				var rsp [4]byte
				binary.LittleEndian.PutUint16(rsp[0:2], infoType)
				binary.LittleEndian.PutUint16(rsp[2:4], 0x0001) // Not supported
				m.sendOrQueueSig(conn, sigInfoRsp, id, rsp[:])
			}

		case sigCmdReject:
			// Ignore remote command rejections gracefully.
		}
	}
}

func parseConfigMTU(opts []byte) (uint16, bool) {
	for len(opts) >= 2 {
		optType := opts[0] & 0x7f
		optLen := int(opts[1])
		if 2+optLen > len(opts) {
			return 0, false
		}
		if optType == 0x01 && optLen == 2 {
			return binary.LittleEndian.Uint16(opts[2:4]), true
		}
		opts = opts[2+optLen:]
	}
	return 0, false
}
