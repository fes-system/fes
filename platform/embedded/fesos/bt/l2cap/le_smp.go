// SPDX-License-Identifier: GPL-3.0-or-later
package l2cap

import (
	"bytes"
	"crypto/aes"
	"crypto/rand"
	"encoding/binary"

	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

// Bluetooth Core Spec Vol 3 Part H SMP command codes.
const (
	smpPairingRequest   byte = 0x01
	smpPairingResponse  byte = 0x02
	smpPairingConfirm   byte = 0x03
	smpPairingRandom    byte = 0x04
	smpPairingFailed    byte = 0x05
	smpEncryptionInfo   byte = 0x06
	smpMasterIdent      byte = 0x07
	smpSecurityRequest  byte = 0x0b

	smpIOCapNoInputNoOutput byte = 0x03
	smpAuthReqBonding       byte = 0x01
	smpKeyDistEncKey        byte = 0x01
)

type smpStage uint8

const (
	smpStageIdle smpStage = iota
	smpStageWaitPairRsp
	smpStageWaitConfirm
	smpStageWaitRandom
	smpStageWaitSTK
	smpStageWaitKeyDist
	smpStageDone
)

type smpState struct {
	stage      smpStage
	preq       [7]byte
	pres       [7]byte
	mRand      [16]byte
	sConfirm   [16]byte
	pendingLTK [16]byte
	gotLTK     bool
	gotIdent   bool
}

func reverseBytes16(in [16]byte) (out [16]byte) {
	for i := 0; i < 16; i++ {
		out[i] = in[15-i]
	}
	return out
}

func xor16(a, b [16]byte) (out [16]byte) {
	for i := 0; i < 16; i++ {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// smpE implements SMP security function e(key, plain) per Bluetooth Core Spec
// Vol 3 Part H §2.2.1 (AES-128 ECB with LE<->BE byte reversal).
func smpE(key, plain [16]byte) [16]byte {
	kBE := reverseBytes16(key)
	pBE := reverseBytes16(plain)
	block, err := aes.NewCipher(kBE[:])
	if err != nil {
		return [16]byte{}
	}
	var cBE [16]byte
	block.Encrypt(cBE[:], pBE[:])
	return reverseBytes16(cBE)
}

// smpC1 implements SMP confirm value function c1 per Vol 3 Part H §2.2.3.
// All inputs are in little-endian SMP wire order.
func smpC1(k, r [16]byte, preq, pres [7]byte, iat byte, ia [6]byte, rat byte, ra [6]byte) [16]byte {
	var p1 [16]byte
	p1[0] = iat
	p1[1] = rat
	copy(p1[2:9], preq[:])
	copy(p1[9:16], pres[:])
	var p2 [16]byte
	copy(p2[0:6], ra[:])
	copy(p2[6:12], ia[:])
	return smpE(k, xor16(smpE(k, xor16(r, p1)), p2))
}

// smpS1 implements SMP key generation function s1 per Vol 3 Part H §2.2.4.
// r1 is the responder random and r2 is the initiator random (both LE).
func smpS1(k, r1, r2 [16]byte) [16]byte {
	var rPrime [16]byte
	copy(rPrime[0:8], r2[0:8])
	copy(rPrime[8:16], r1[0:8])
	return smpE(k, rPrime)
}

var smpRandRead = rand.Read

func (m *Manager) startSMPPairing(conn *aclConn) {
	if conn == nil || !conn.isLE {
		return
	}
	req := [7]byte{
		smpPairingRequest,
		smpIOCapNoInputNoOutput, // Just Works
		0x00,                    // OOB not present
		smpAuthReqBonding,       // Bonding, no MITM
		16,                      // max encryption key size
		0x00,                    // initiator key dist (none needed)
		smpKeyDistEncKey,        // responder key dist (LTK + EDIV/Rand)
	}
	conn.smp = smpState{
		stage: smpStageWaitPairRsp,
		preq:  req,
	}
	_, _ = smpRandRead(conn.smp.mRand[:])
	if err := m.sendL2CAPPDU(conn.handle, CIDSMP, req[:]); err != nil {
		m.tracef("l2cap: smp_pair_req err=%v", err)
		m.failConnSecurity(conn)
	}
}

func (m *Manager) handleSMPPDU(conn *aclConn, payload []byte) {
	if conn == nil || !conn.isLE || len(payload) < 1 {
		return
	}
	code := payload[0]
	switch code {
	case smpPairingResponse:
		if conn.smp.stage != smpStageWaitPairRsp || len(payload) < 7 {
			return
		}
		copy(conn.smp.pres[:], payload[:7])
		var tk [16]byte // Just Works TK = 0
		iat := byte(0x00)
		confirm := smpC1(tk, conn.smp.mRand, conn.smp.preq, conn.smp.pres, iat, m.tr.BDAddr(), conn.leAddrType, conn.addr)
		var pdu [17]byte
		pdu[0] = smpPairingConfirm
		copy(pdu[1:17], confirm[:])
		conn.smp.stage = smpStageWaitConfirm
		if err := m.sendL2CAPPDU(conn.handle, CIDSMP, pdu[:]); err != nil {
			m.tracef("l2cap: smp_confirm_tx err=%v", err)
			m.failConnSecurity(conn)
		}

	case smpPairingConfirm:
		if conn.smp.stage != smpStageWaitConfirm || len(payload) < 17 {
			return
		}
		copy(conn.smp.sConfirm[:], payload[1:17])
		var pdu [17]byte
		pdu[0] = smpPairingRandom
		copy(pdu[1:17], conn.smp.mRand[:])
		conn.smp.stage = smpStageWaitRandom
		if err := m.sendL2CAPPDU(conn.handle, CIDSMP, pdu[:]); err != nil {
			m.tracef("l2cap: smp_random_tx err=%v", err)
			m.failConnSecurity(conn)
		}

	case smpPairingRandom:
		if conn.smp.stage != smpStageWaitRandom || len(payload) < 17 {
			return
		}
		var sRand [16]byte
		copy(sRand[:], payload[1:17])
		var tk [16]byte // Just Works TK = 0
		iat := byte(0x00)
		expect := smpC1(tk, sRand, conn.smp.preq, conn.smp.pres, iat, m.tr.BDAddr(), conn.leAddrType, conn.addr)
		if !bytes.Equal(expect[:], conn.smp.sConfirm[:]) {
			m.tracef("l2cap: smp_confirm_mismatch addr=%s", conn.addr)
			_ = m.sendL2CAPPDU(conn.handle, CIDSMP, []byte{smpPairingFailed, 0x04})
			m.failConnSecurity(conn)
			return
		}
		stk := smpS1(tk, sRand, conn.smp.mRand)
		conn.smp.stage = smpStageWaitSTK
		conn.encRequested = true
		if err := m.tr.LEStartEncryption(conn.handle, [8]byte{}, 0, stk); err != nil {
			m.tracef("l2cap: smp_start_enc err=%v", err)
			m.failConnSecurity(conn)
		}

	case smpEncryptionInfo:
		if conn.smp.stage != smpStageWaitKeyDist || len(payload) < 17 {
			return
		}
		copy(conn.smp.pendingLTK[:], payload[1:17])
		conn.smp.gotLTK = true

	case smpMasterIdent:
		if conn.smp.stage != smpStageWaitKeyDist || len(payload) < 11 {
			return
		}
		if !conn.smp.gotLTK {
			return
		}
		ediv := binary.LittleEndian.Uint16(payload[1:3])
		var randVal [8]byte
		copy(randVal[:], payload[3:11])
		conn.smp.gotIdent = true
		conn.smp.stage = smpStageDone
		conn.pairingConn = false
		rec := BondRecord{
			Addr:      conn.addr,
			Name:      conn.name,
			Kind:      conn.kind,
			Transport: "le",
			AddrType:  conn.leAddrType,
			LTK:       conn.smp.pendingLTK,
			EDIV:      ediv,
			Rand:      randVal,
		}
		if existing, ok := m.bonds.Lookup(conn.addr); ok {
			if rec.Name == "" {
				rec.Name = existing.Name
			}
			if rec.Kind == controllers.KindUnknown {
				rec.Kind = existing.Kind
			}
		}
		_ = m.bonds.Upsert(rec)
		m.tracef("l2cap: smp_bond_saved addr=%s type=%d", conn.addr, conn.leAddrType)
		m.startGATTDiscovery(conn)

	case smpSecurityRequest:
		if rec, ok := m.bonds.Lookup(conn.addr); ok && rec.Transport == "le" && rec.LTK != ([16]byte{}) {
			if err := m.tr.LEStartEncryption(conn.handle, rec.Rand, rec.EDIV, rec.LTK); err != nil {
				m.failConnSecurity(conn)
			} else {
				conn.encRequested = true
			}
			return
		}
		if m.pairingActive {
			m.startSMPPairing(conn)
			return
		}
		_ = m.sendL2CAPPDU(conn.handle, CIDSMP, []byte{smpPairingFailed, 0x05})
		m.failConnSecurity(conn)

	case smpPairingFailed:
		var reason byte
		if len(payload) >= 2 {
			reason = payload[1]
		}
		m.tracef("l2cap: smp_failed addr=%s reason=%#02x", conn.addr, reason)
		m.failConnSecurity(conn)
	}
}
