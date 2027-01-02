// SPDX-License-Identifier: GPL-3.0-or-later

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

// Manager integrates HCI events, fail-closed SSP pairing, BondStore, and
// zero-allocation L2CAP HID Control/Interrupt routing for up to 4 concurrent
// Classic Bluetooth controllers.
type Manager struct {
	tr    *hci.Transport
	bonds *BondStore
	now   func() time.Time

	conns     [maxConnections]aclConn
	txScratch [maxL2CAPPayload + 4]byte

	pairingActive        bool
	pairingUntil         time.Time
	pairingGeneration    uint64
	connecting           bool
	connectAddr          BDAddr
	connectGeneration    uint64
	connectKind          controllers.Kind
	connectName          string
	connectIsKeyboard    bool
	activePasskey        uint32
	activePasskeyAddr    BDAddr
	activePasskeySet     bool
	inquiryActive        bool
	inquiryRetryPending  bool
	inquiryRetryAt       time.Time
	cancelInquiryPending bool
	cancelConnPending    bool
	cancelConnAddr       BDAddr
	cancelRetryAt        time.Time
	cancelRetries        uint8
	rejectedLogAddrs     [8]BDAddr
	rejectedLogCount     uint8
	pairingAccepted      [maxConnections]BDAddr
	pairingAcceptedGen   [maxConnections]uint64
	pairingAcceptedKind  [maxConnections]controllers.Kind
	pairingAcceptedIsKbd [maxConnections]bool
	pairingAcceptedUsed  [maxConnections]bool

	leScanActive      bool
	leConnecting      bool
	leConnectAddr     BDAddr
	leConnectAddrType uint8
	leConnectName     string
	leConnectKind     controllers.Kind
	leConnectGen      uint64
	leAdvCache        [16]leAdvCacheEntry
	leAdvCacheNext    int
	gameplayActive    bool

	OnChannelOpen         func(handle uint16, addr BDAddr, name string, kind controllers.Kind, psm uint16)
	OnChannelClose        func(handle uint16, addr BDAddr, psm uint16)
	OnDisconnect          func(handle uint16, addr BDAddr)
	OnNameResolved        func(handle uint16, addr BDAddr, name string, kind controllers.Kind)
	OnHIDControl          func(handle uint16, payload []byte)
	OnHIDInterrupt        func(handle uint16, payload []byte)
	OnHOGPReady           func(handle uint16, addr BDAddr, name string, kind controllers.Kind)
	OnHOGPReport          func(handle uint16, reportID uint8, reportKind HOGPReportKind, report []byte)
	OnPasskeyNotification func(addr BDAddr, passkey uint32)
	// Optional bounded control-plane trace sink (never called on ACL input path).
	OnTrace func(string)
}

// NewManager creates an L2CAP + SSP manager on top of an initialized hci.Transport.
func NewManager(tr *hci.Transport, bonds *BondStore, now func() time.Time) (*Manager, error) {
	if tr == nil {
		return nil, errors.New("bt/l2cap: nil HCI transport")
	}
	if bonds == nil {
		bonds = NewBondStore()
	}
	if now == nil {
		now = time.Now
	}
	m := &Manager{tr: tr, bonds: bonds, now: now}
	if tr.LESupported() && bonds.HasLEBonds() {
		m.syncLEScan()
	}
	m.syncTransportPolling()
	return m, nil
}

// SetGameplayActive updates gameplay radio policy so LE scanning stops during
// active gameplay and resumes passively for bonded LE devices in menu/idle.
func (m *Manager) SetGameplayActive(active bool) {
	if m == nil {
		return
	}
	m.gameplayActive = active
	m.syncLEScan()
	m.syncTransportPolling()
}

func (m *Manager) syncTransportPolling() {
	if m == nil || m.tr == nil {
		return
	}
	hasConn := false
	evBusy := m.pairingActive || m.connecting || m.inquiryActive || m.cancelInquiryPending || m.cancelConnPending || m.leScanActive || m.leConnecting
	for i := range m.conns {
		c := &m.conns[i]
		if !c.active {
			continue
		}
		hasConn = true
		if !c.secured() || c.namePending || c.disconnectPending || c.pendingOpenPSM != 0 || c.pendingOpenSDP || c.sdpSendPending {
			evBusy = true
		}
	}
	m.tr.SetACLIdle(!hasConn)
	m.tr.SetEventIdle(!evBusy)
}

func (m *Manager) tracef(format string, args ...any) {
	if m == nil || m.OnTrace == nil {
		return
	}
	m.OnTrace(fmt.Sprintf(format, args...))
}

// Bonds returns the underlying BondStore for persistence checks.
func (m *Manager) Bonds() *BondStore { return m.bonds }

// PairingActive reports whether SSP pairing window is currently open.
func (m *Manager) PairingActive() bool { return m.pairingActive }

// PairingRemaining returns the remaining duration of an active SSP pairing
// window, or 0 if inactive or expired.
func (m *Manager) PairingRemaining() time.Duration {
	if m == nil || !m.pairingActive {
		return 0
	}
	rem := m.pairingUntil.Sub(m.now())
	if rem <= 0 {
		return 0
	}
	return rem
}

// ActivePasskey returns the current 6-digit SSP passkey to display for a
// pairing keyboard, if one has been notified.
func (m *Manager) ActivePasskey() (BDAddr, uint32, bool) {
	if m == nil || !m.pairingActive || !m.activePasskeySet {
		return BDAddr{}, 0, false
	}
	return m.activePasskeyAddr, m.activePasskey, true
}

func (m *Manager) clearPasskey(addr BDAddr, all bool) {
	if !m.activePasskeySet {
		return
	}
	if all || m.activePasskeyAddr == addr {
		m.activePasskeySet = false
		m.activePasskey = 0
		m.activePasskeyAddr = BDAddr{}
	}
}

// SetPairingMode opens or closes a bounded SSP pairing window. Outside pairing
// mode, unknown devices and SSP User Confirmation requests are rejected fail-closed.
func (m *Manager) SetPairingMode(enabled bool, duration time.Duration) error {
	defer m.syncTransportPolling()
	pendingConnecting, pendingAddr := m.connecting, m.connectAddr
	hasCancelTarget := pendingConnecting || m.cancelConnPending
	cancelTarget := pendingAddr
	if !pendingConnecting {
		cancelTarget = m.cancelConnAddr
	}
	if enabled {
		if duration <= 0 {
			duration = 30 * time.Second
		}
		if m.pairingActive {
			m.pairingUntil = m.now().Add(duration)
			m.cancelInquiryPending = false
			if !m.inquiryActive && !m.connecting {
				if err := m.tr.StartInquiry(8, 0); err != nil {
					m.inquiryRetryPending = true
					m.inquiryRetryAt = m.now().Add(nameRetryBackoff)
					return err
				}
				m.inquiryActive = true
			}
			m.inquiryRetryPending = false
			m.inquiryRetryAt = time.Time{}
			return nil
		}
		if hasCancelTarget {
			if err := m.tr.CreateConnectionCancel(cancelTarget); err != nil {
				m.connecting = false
				m.connectAddr = BDAddr{}
				m.connectGeneration = 0
				m.connectKind = controllers.KindUnknown
				m.connectName = ""
				m.inquiryRetryPending = false
				m.inquiryRetryAt = time.Time{}
				m.cancelConnPending = true
				m.cancelConnAddr = cancelTarget
				m.cancelRetries = 0
				m.cancelRetryAt = m.now().Add(nameRetryBackoff)
				m.tracef("l2cap: pairing_enable cancel_conn addr=%s err=%v", cancelTarget, err)
				return err
			}
			m.cancelConnPending = false
			m.cancelConnAddr = BDAddr{}
			m.cancelRetries = 0
		}
		m.connecting = false
		m.connectAddr = BDAddr{}
		m.connectGeneration = 0
		m.connectKind = controllers.KindUnknown
		m.connectName = ""
		if err := m.tr.WriteScanEnable(hci.ScanInquiryAndPage); err != nil {
			m.tracef("l2cap: pairing_enable write_scan err=%v", err)
			return err
		}
		// 8 * 1.28s = 10.24s inquiry burst (restarted if still pairing)
		if !m.inquiryActive {
			if err := m.tr.StartInquiry(8, 0); err != nil {
				m.tracef("l2cap: pairing_enable start_inquiry err=%v", err)
				_ = m.tr.WriteScanEnable(hci.ScanPageOnly)
				return err
			}
			m.inquiryActive = true
		}
		m.pairingGeneration++
		if m.pairingGeneration == 0 {
			m.pairingGeneration++
		}
		m.rejectedLogCount = 0
		for i := range m.pairingAcceptedUsed {
			m.pairingAcceptedUsed[i] = false
			m.pairingAccepted[i] = BDAddr{}
			m.pairingAcceptedGen[i] = 0
			m.pairingAcceptedKind[i] = controllers.KindUnknown
			m.pairingAcceptedIsKbd[i] = false
		}
		m.clearPasskey(BDAddr{}, true)
		m.pairingActive = true
		m.pairingUntil = m.now().Add(duration)
		m.inquiryRetryPending = false
		m.inquiryRetryAt = time.Time{}
		m.cancelInquiryPending = false
		m.leAdvCache = [16]leAdvCacheEntry{}
		m.leAdvCacheNext = 0
		m.syncLEScan()
		m.tracef("l2cap: pairing_start gen=%d duration=%v", m.pairingGeneration, duration)
		return nil
	}
	wasPairing := m.pairingActive
	m.pairingActive = false
	m.pairingUntil = time.Time{}
	if m.leConnecting {
		m.leConnecting = false
		m.leConnectAddr = BDAddr{}
		m.leConnectAddrType = 0
		m.leConnectName = ""
		m.leConnectKind = controllers.KindUnknown
		m.leConnectGen = 0
		if m.tr.LESupported() {
			_ = m.tr.LECreateConnectionCancel()
		}
	}
	m.leAdvCache = [16]leAdvCacheEntry{}
	m.leAdvCacheNext = 0
	m.syncLEScan()
	m.connecting = false
	m.connectAddr = BDAddr{}
	m.connectGeneration = 0
	m.connectKind = controllers.KindUnknown
	m.connectName = ""
	m.connectIsKeyboard = false
	m.clearPasskey(BDAddr{}, true)
	m.inquiryRetryPending = false
	m.inquiryRetryAt = time.Time{}
	m.cancelRetries = 0

	var firstErr error
	if hasCancelTarget {
		if err := m.tr.CreateConnectionCancel(cancelTarget); err != nil {
			m.cancelConnPending = true
			m.cancelConnAddr = cancelTarget
			m.cancelRetryAt = m.now().Add(nameRetryBackoff)
			m.tracef("l2cap: pairing_stop cancel_conn addr=%s err=%v", cancelTarget, err)
			firstErr = err
		} else {
			m.cancelConnPending = false
			m.cancelConnAddr = BDAddr{}
		}
	}
	if m.inquiryActive || m.cancelInquiryPending {
		if err := m.tr.CancelInquiry(); err != nil {
			m.cancelInquiryPending = true
			m.cancelRetryAt = m.now().Add(nameRetryBackoff)
			m.tracef("l2cap: pairing_stop cancel_inquiry err=%v", err)
			if firstErr == nil {
				firstErr = err
			}
		} else {
			m.inquiryActive = false
			m.cancelInquiryPending = false
		}
	}
	if err := m.tr.WriteScanEnable(hci.ScanPageOnly); err != nil {
		m.tracef("l2cap: pairing_stop write_scan err=%v", err)
		if firstErr == nil {
			firstErr = err
		}
	}
	if wasPairing {
		m.tracef("l2cap: pairing_stop gen=%d err=%v", m.pairingGeneration, firstErr)
	}
	for i := range m.conns {
		conn := &m.conns[i]
		if conn.active && conn.pairingConn {
			if _, bonded := m.bonds.Lookup(conn.addr); !bonded {
				m.failConnSecurity(conn)
			}
		}
	}
	return firstErr
}

func (m *Manager) recordPairingAccepted(addr BDAddr, kind controllers.Kind, isKeyboard bool) {
	for i := range m.pairingAcceptedUsed {
		if m.pairingAcceptedUsed[i] && m.pairingAccepted[i] == addr {
			m.pairingAcceptedGen[i] = m.pairingGeneration
			m.pairingAcceptedKind[i] = kind
			m.pairingAcceptedIsKbd[i] = isKeyboard
			return
		}
	}
	for i := range m.pairingAcceptedUsed {
		if !m.pairingAcceptedUsed[i] {
			m.pairingAcceptedUsed[i] = true
			m.pairingAccepted[i] = addr
			m.pairingAcceptedGen[i] = m.pairingGeneration
			m.pairingAcceptedKind[i] = kind
			m.pairingAcceptedIsKbd[i] = isKeyboard
			return
		}
	}
}

func (m *Manager) consumePairingAccepted(addr BDAddr) (uint64, controllers.Kind, bool, bool) {
	for i := range m.pairingAcceptedUsed {
		if m.pairingAcceptedUsed[i] && m.pairingAccepted[i] == addr {
			generation := m.pairingAcceptedGen[i]
			kind := m.pairingAcceptedKind[i]
			isKbd := m.pairingAcceptedIsKbd[i]
			m.pairingAcceptedUsed[i] = false
			m.pairingAccepted[i] = BDAddr{}
			m.pairingAcceptedGen[i] = 0
			m.pairingAcceptedKind[i] = controllers.KindUnknown
			m.pairingAcceptedIsKbd[i] = false
			return generation, kind, isKbd, true
		}
	}
	return 0, controllers.KindUnknown, false, false
}

const (
	maxNameRetries   uint8 = 5
	maxSecRetries    uint8 = 3
	maxCancelRetries uint8 = 5
	nameRetryBackoff       = 250 * time.Millisecond
)

func (m *Manager) requestAuthentication(conn *aclConn) {
	if conn == nil || !conn.active || conn.secFailed || conn.authenticated {
		return
	}
	conn.authRequested = true
	conn.secRetryPending = false
	conn.secRetryAt = time.Time{}
	if err := m.tr.AuthenticationRequested(conn.handle); err != nil {
		m.tracef("l2cap: auth_req_err handle=%#04x err=%v", conn.handle, err)
		conn.authRequested = false
		if conn.secRetries < maxSecRetries {
			conn.secRetries++
			conn.secRetryPending = true
			conn.secRetryAt = m.now().Add(nameRetryBackoff)
		} else {
			m.failConnSecurity(conn)
		}
	}
}

func (m *Manager) requestEncryption(conn *aclConn) {
	if conn == nil || !conn.active || conn.secFailed || !conn.authenticated || conn.encrypted {
		return
	}
	conn.encRequested = true
	conn.secRetryPending = false
	conn.secRetryAt = time.Time{}
	if err := m.tr.SetConnectionEncryption(conn.handle, true); err != nil {
		m.tracef("l2cap: enc_req_err handle=%#04x err=%v", conn.handle, err)
		conn.encRequested = false
		if conn.secRetries < maxSecRetries {
			conn.secRetries++
			conn.secRetryPending = true
			conn.secRetryAt = m.now().Add(nameRetryBackoff)
		} else {
			m.failConnSecurity(conn)
		}
	}
}

func (m *Manager) onConnSecured(conn *aclConn) {
	if conn == nil || !conn.active || !conn.secured() {
		return
	}
	if conn.pairingConn && !m.pairingActive {
		if _, bonded := m.bonds.Lookup(conn.addr); !bonded {
			m.failConnSecurity(conn)
			conn.pairingConn = false
			return
		}
	}
	for i := range conn.chans {
		ch := &conn.chans[i]
		if ch.inUse && ch.awaitingAuth {
			ch.awaitingAuth = false
			ch.pendingAuthRsp = false
			ch.pendingConnRsp = true
			ch.pendingCfg = true
			m.pumpChannelSignaling(conn, ch)
		}
	}
	if conn.hostInitiated && conn.findByPSM(PSMHIDControl) == nil {
		if err := m.OpenChannel(conn.handle, PSMHIDControl); err != nil {
			conn.pendingOpenPSM = PSMHIDControl
		}
	}
}

func (m *Manager) disconnectConn(conn *aclConn, reason byte) error {
	if conn == nil || !conn.active {
		return nil
	}
	for i := range conn.chans {
		ch := &conn.chans[i]
		if !ch.inUse {
			continue
		}
		if ch.awaitingAuth {
			var rsp [8]byte
			binary.LittleEndian.PutUint16(rsp[2:4], ch.remoteCID)
			binary.LittleEndian.PutUint16(rsp[4:6], 0x0003) // Connection refused - security block
			m.sendOrQueueSig(conn, sigConnRsp, ch.pendingConnRspID, rsp[:])
			*ch = l2capChannel{}
			continue
		}
		if ch.open && (ch.psm == PSMHIDControl || ch.psm == PSMHIDInterrupt) {
			psm := ch.psm
			*ch = l2capChannel{}
			if m.OnChannelClose != nil {
				m.OnChannelClose(conn.handle, conn.addr, psm)
			}
		}
	}
	conn.secFailed = true
	conn.authenticated = false
	conn.encrypted = false
	conn.authRequested = false
	conn.encRequested = false
	conn.secRetryPending = false
	conn.secRetryAt = time.Time{}
	conn.pendingOpenPSM = 0
	conn.pendingOpenSDP = false
	conn.sdpSendPending = false
	err := m.tr.Disconnect(conn.handle, reason)
	if err != nil {
		conn.disconnectPending = true
		conn.disconnectReason = reason
		conn.disconnectRetryAt = m.now().Add(nameRetryBackoff)
		return err
	}
	conn.disconnectPending = false
	conn.disconnectRetryAt = time.Time{}
	return nil
}

func (m *Manager) failConnSecurity(conn *aclConn) {
	_ = m.disconnectConn(conn, 0x05)
}

// DisconnectAddr cancels a pending outgoing connection or disconnects any active
// ACL link to addr with Remote User Terminated Connection (0x13), closing its
// HID channels immediately so downstream input neutralizes at once.
func (m *Manager) DisconnectAddr(addr BDAddr) (bool, error) {
	if m == nil {
		return false, nil
	}
	var matched bool
	var firstErr error
	if m.connecting && m.connectAddr == addr {
		matched = true
		m.connecting = false
		m.connectAddr = BDAddr{}
		m.connectGeneration = 0
		m.connectKind = controllers.KindUnknown
		m.connectName = ""
		if err := m.tr.CreateConnectionCancel(addr); err != nil {
			m.cancelConnPending = true
			m.cancelConnAddr = addr
			m.cancelRetries = 0
			m.cancelRetryAt = m.now().Add(nameRetryBackoff)
			firstErr = err
		} else if m.cancelConnPending && m.cancelConnAddr == addr {
			m.cancelConnPending = false
			m.cancelConnAddr = BDAddr{}
			m.cancelRetries = 0
		}
	}
	if m.leConnecting && m.leConnectAddr == addr {
		matched = true
		m.leConnecting = false
		m.leConnectAddr = BDAddr{}
		m.leConnectAddrType = 0
		m.leConnectName = ""
		m.leConnectKind = controllers.KindUnknown
		m.leConnectGen = 0
		if m.tr.LESupported() {
			if err := m.tr.LECreateConnectionCancel(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if conn := m.findConnByAddr(addr); conn != nil {
		matched = true
		if err := m.disconnectConn(conn, 0x13); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return matched, firstErr
}

func (m *Manager) requestRemoteName(conn *aclConn) {
	if conn == nil {
		return
	}
	conn.namePending = true
	conn.nameRetryAt = time.Time{}
	if err := m.tr.RemoteNameRequest(conn.addr); err != nil {
		if conn.nameRetries < maxNameRetries {
			conn.nameRetries++
			conn.nameRetryAt = m.now().Add(nameRetryBackoff)
		} else {
			conn.namePending = false
			if conn.kind == controllers.KindUnknown {
				m.startSDPQuery(conn)
			}
		}
	}
}

func (m *Manager) pumpCancellations() {
	retrying := false
	if m.cancelConnPending {
		if err := m.tr.CreateConnectionCancel(m.cancelConnAddr); err == nil {
			m.cancelConnPending = false
			m.cancelConnAddr = BDAddr{}
		} else {
			retrying = true
		}
	}
	if m.cancelInquiryPending {
		if err := m.tr.CancelInquiry(); err == nil {
			m.inquiryActive = false
			m.cancelInquiryPending = false
		} else {
			retrying = true
		}
	}
	if !retrying {
		m.cancelRetries = 0
		m.cancelRetryAt = time.Time{}
		return
	}
	m.cancelRetries++
	if m.cancelRetries >= maxCancelRetries {
		m.tracef("l2cap: cancel_retry abandoned retries=%d conn=%t inq=%t",
			m.cancelRetries, m.cancelConnPending, m.cancelInquiryPending)
		m.cancelConnPending = false
		m.cancelConnAddr = BDAddr{}
		m.cancelInquiryPending = false
		m.inquiryActive = false
		m.cancelRetries = 0
		m.cancelRetryAt = time.Time{}
		return
	}
	m.cancelRetryAt = m.now().Add(nameRetryBackoff)
}

// ServiceDataOnly pumps incoming ACL HID traffic and queued L2CAP channel
// signaling for active connections without polling HCI events, expiring
// pairing windows, or issuing blocking HCI control commands.
func (m *Manager) ServiceDataOnly() error {
	if err := m.tr.ServiceACLOnly(m.handleACL); err != nil {
		return err
	}
	for i := range m.conns {
		conn := &m.conns[i]
		if !conn.active {
			continue
		}
		if conn.pendingOpenPSM != 0 && conn.secured() {
			if err := m.OpenChannel(conn.handle, conn.pendingOpenPSM); err == nil {
				conn.pendingOpenPSM = 0
			}
		}
		if conn.pendingOpenSDP {
			if err := m.OpenChannel(conn.handle, PSMSDP); err == nil {
				conn.pendingOpenSDP = false
			}
		}
		if conn.sdpSendPending {
			m.pumpSDP(conn)
		}
		m.pumpConnSignaling(conn)
		for j := range conn.chans {
			ch := &conn.chans[j]
			if ch.inUse && (ch.pendingAuthRsp || ch.pendingConnRsp || ch.pendingCfg || ch.pendingCfgRsp) {
				m.pumpChannelSignaling(conn, ch)
			}
		}
	}
	m.syncTransportPolling()
	return nil
}

// Service pumps HCI events & ACL packets, enforces pairing mode expiry, and
// advances L2CAP channels with zero steady-state allocations.
func (m *Manager) Service() error {
	if m.pairingActive && !m.now().Before(m.pairingUntil) {
		m.tracef("l2cap: pairing_expired gen=%d", m.pairingGeneration)
		_ = m.SetPairingMode(false, 0)
	}
	if err := m.tr.Service(m.handleEvent, m.handleACL); err != nil {
		return err
	}
	if (m.cancelConnPending || m.cancelInquiryPending) && (m.cancelRetryAt.IsZero() || !m.now().Before(m.cancelRetryAt)) {
		m.pumpCancellations()
	}
	if m.inquiryRetryPending && (m.inquiryRetryAt.IsZero() || !m.now().Before(m.inquiryRetryAt)) {
		m.resumeInquiryIfPairing()
	}
	for i := range m.conns {
		conn := &m.conns[i]
		if !conn.active {
			continue
		}
		if conn.disconnectPending && (conn.disconnectRetryAt.IsZero() || !m.now().Before(conn.disconnectRetryAt)) {
			if err := m.tr.Disconnect(conn.handle, conn.disconnectReason); err == nil {
				conn.disconnectPending = false
				conn.disconnectRetryAt = time.Time{}
			} else {
				conn.disconnectRetryAt = m.now().Add(nameRetryBackoff)
			}
		}
		if conn.secRetryPending && !conn.secRetryAt.IsZero() && !m.now().Before(conn.secRetryAt) {
			if !conn.authenticated {
				m.requestAuthentication(conn)
			} else if !conn.encrypted {
				m.requestEncryption(conn)
			} else {
				conn.secRetryPending = false
				conn.secRetryAt = time.Time{}
			}
		}
		if conn.namePending && !conn.nameRetryAt.IsZero() && !m.now().Before(conn.nameRetryAt) {
			m.requestRemoteName(conn)
		}
		if conn.pendingOpenPSM != 0 && conn.secured() {
			if err := m.OpenChannel(conn.handle, conn.pendingOpenPSM); err == nil {
				conn.pendingOpenPSM = 0
			}
		}
		if conn.pendingOpenSDP {
			if err := m.OpenChannel(conn.handle, PSMSDP); err == nil {
				conn.pendingOpenSDP = false
			}
		}
		if conn.sdpSendPending {
			m.pumpSDP(conn)
		}
		m.pumpConnSignaling(conn)
		for j := range conn.chans {
			ch := &conn.chans[j]
			if ch.inUse && (ch.pendingAuthRsp || ch.pendingConnRsp || ch.pendingCfg || ch.pendingCfgRsp) {
				m.pumpChannelSignaling(conn, ch)
			}
		}
	}
	m.syncTransportPolling()
	return nil
}
