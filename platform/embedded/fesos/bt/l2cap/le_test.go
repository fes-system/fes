// SPDX-License-Identifier: GPL-3.0-or-later
package l2cap

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

func TestBondStoreLERoundTripWithClassic(t *testing.T) {
	store := NewBondStore()
	classicAddr := BDAddr{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	leAddr := BDAddr{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	ltk := [16]byte{0xa0, 0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf}
	randVal := [8]byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}

	if store.HasLEBonds() {
		t.Fatal("expected HasLEBonds() == false on empty store")
	}
	if err := store.Upsert(BondRecord{Addr: classicAddr, LinkKey: [16]byte{1}, Name: "DualSense", Kind: controllers.KindDualSense}); err != nil {
		t.Fatal(err)
	}
	if store.HasLEBonds() {
		t.Fatal("expected HasLEBonds() == false with Classic bond only")
	}
	if err := store.Upsert(BondRecord{
		Addr:      leAddr,
		Name:      "Xbox Wireless Controller",
		Kind:      controllers.KindGenericHID,
		Transport: "le",
		AddrType:  1,
		LTK:       ltk,
		EDIV:      0x4321,
		Rand:      randVal,
	}); err != nil {
		t.Fatal(err)
	}
	if !store.HasLEBonds() {
		t.Fatal("expected HasLEBonds() == true after LE bond upsert")
	}
	raw, err := store.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	reloaded := NewBondStore()
	if err := reloaded.UnmarshalJSON(raw); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	rec, ok := reloaded.Lookup(leAddr)
	if !ok || rec.Transport != "le" || rec.AddrType != 1 || rec.LTK != ltk || rec.EDIV != 0x4321 || rec.Rand != randVal {
		t.Fatalf("reloaded LE bond mismatch: ok=%t rec=%+v", ok, rec)
	}
	crec, ok := reloaded.Lookup(classicAddr)
	if !ok || crec.Transport != "" || crec.LinkKey[0] != 1 {
		t.Fatalf("reloaded Classic bond mismatch: ok=%t rec=%+v", ok, crec)
	}
}

func TestSMPCryptoCoreSpecVectors(t *testing.T) {
	// Bluetooth Core Spec Vol 3 Part H Appendix D.1 (c1) & D.2 (s1), converted to LE.
	var k [16]byte
	r := [16]byte{0xE0, 0x2E, 0x70, 0xC6, 0x4E, 0x27, 0x88, 0x63, 0x0E, 0x6F, 0xAD, 0x56, 0x21, 0xD5, 0x83, 0x57}
	ia := [6]byte{0xA6, 0xA5, 0xA4, 0xA3, 0xA2, 0xA1}
	ra := [6]byte{0xB6, 0xB5, 0xB4, 0xB3, 0xB2, 0xB1}
	preq := [7]byte{0x01, 0x01, 0x00, 0x00, 0x10, 0x07, 0x07}
	pres := [7]byte{0x02, 0x03, 0x00, 0x00, 0x08, 0x00, 0x05}
	wantC1 := [16]byte{0x86, 0x3B, 0xF1, 0xBE, 0xC5, 0x4D, 0xA7, 0xD2, 0xEA, 0x88, 0x89, 0x87, 0xEF, 0x3F, 0x1E, 0x1E}
	if got := smpC1(k, r, preq, pres, 0x01, ia, 0x00, ra); got != wantC1 {
		t.Fatalf("smpC1 mismatch:\n got=%x\nwant=%x", got, wantC1)
	}

	r1 := [16]byte{0x88, 0x77, 0x66, 0x55, 0x44, 0x33, 0x22, 0x11, 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x00}
	r2 := [16]byte{0x00, 0xFF, 0xEE, 0xDD, 0xCC, 0xBB, 0xAA, 0x99, 0x08, 0x07, 0x06, 0x05, 0x04, 0x03, 0x02, 0x01}
	wantS1 := [16]byte{0x62, 0xA0, 0x6D, 0x79, 0xAE, 0x16, 0x42, 0x5B, 0x9B, 0xF4, 0xB0, 0xE8, 0xF0, 0xE1, 0x1F, 0x9A}
	if got := smpS1(k, r1, r2); got != wantS1 {
		t.Fatalf("smpS1 mismatch:\n got=%x\nwant=%x", got, wantS1)
	}
}

func TestParseLEAdvData(t *testing.T) {
	adv := []byte{
		0x03, 0x03, 0x12, 0x18, // Complete 16-bit Service UUID: 0x1812 (HID)
		0x03, 0x19, 0xc4, 0x03, // Appearance: 0x03C4 (Gamepad)
		0x09, 0x09, 'X', 'b', 'o', 'x', ' ', 'P', 'a', 'd', // Complete Local Name
	}
	name, hasHID, app := parseLEAdvData(adv)
	if !hasHID || app != appearanceHIDGamepad || name != "Xbox Pad" {
		t.Fatalf("parseLEAdvData = (%q, %t, %#04x)", name, hasHID, app)
	}
	if kindForLEAppearance(appearanceHIDMouse, "BT Mouse") != controllers.KindMouse {
		t.Fatal("expected KindMouse for mouse appearance")
	}
	if kindForLEAppearance(appearanceHIDKeyboard, "BT Kbd") != controllers.KindUnknown {
		t.Fatal("expected KindUnknown (keyboard) for keyboard appearance")
	}
	if kindForLEAppearance(appearanceHIDGamepad, "Gamepad") != controllers.KindGenericHID {
		t.Fatal("expected KindGenericHID for gamepad appearance")
	}
}

func newLETestManager(t *testing.T, bonds *BondStore) (*Manager, *l2capMockBus) {
	t.Helper()
	bus := newL2CAPMockBus()
	tr, err := hci.Open(bus, bus.dev)
	if err != nil {
		t.Fatalf("hci.Open: %v", err)
	}
	if err := tr.Initialize(nil); err != nil {
		t.Fatalf("tr.Initialize: %v", err)
	}
	now := time.Unix(1700000000, 0)
	mgr, err := NewManager(tr, bonds, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	bus.cmds = nil
	bus.lastParams = map[uint16][]byte{}
	bus.aclOutPipe.outLog = nil
	return mgr, bus
}

func buildLEAdvReport(evType, addrType byte, addr BDAddr, adv []byte) []byte {
	// EventLEMeta: subevent(1) + num(1) + evType(1) + addrType(1) + addr(6) + dataLen(1) + data + rssi(1)
	params := make([]byte, 0, 12+len(adv))
	params = append(params, hci.LESubeventAdvertisingReport, 1, evType, addrType)
	params = append(params, addr[:]...)
	params = append(params, byte(len(adv)))
	params = append(params, adv...)
	params = append(params, 0xce) // RSSI
	return params
}

func findLastACLToCID(bus *l2capMockBus, wantCID uint16) []byte {
	for i := len(bus.aclOutPipe.outLog) - 1; i >= 0; i-- {
		raw := bus.aclOutPipe.outLog[i]
		if len(raw) >= 8 && binary.LittleEndian.Uint16(raw[6:8]) == wantCID {
			return raw[8:]
		}
	}
	return nil
}

func hasCmd(bus *l2capMockBus, op uint16) bool {
	for _, c := range bus.cmds {
		if c == op {
			return true
		}
	}
	return false
}

func flushACL(t *testing.T, mgr *Manager, bus *l2capMockBus, handle uint16) {
	t.Helper()
	ev := []byte{
		hci.EventNumCompletedPackets, 5, 1,
		byte(handle), byte(handle >> 8),
		4, 0,
	}
	bus.evPipe.inQueue = append(bus.evPipe.inQueue, ev)
	if err := mgr.Service(); err != nil {
		t.Fatalf("mgr.Service: %v", err)
	}
}

func TestLEAdvFilteringAndSMPJustWorksAndGATT(t *testing.T) {
	bonds := NewBondStore()
	mgr, bus := newLETestManager(t, bonds)

	// Verify LE is supported on mock bus.
	if !mgr.tr.LESupported() {
		t.Fatal("expected mock bus to support LE")
	}

	peer := BDAddr{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0x01}
	hidAdv := []byte{
		0x03, 0x03, 0x12, 0x18,
		0x03, 0x19, 0xc4, 0x03,
		0x06, 0x09, 'M', 'y', 'P', 'a', 'd',
	}

	// 1. Outside pairing mode: unknown HID device is ignored (fail-closed).
	mgr.handleLEMetaEvent(buildLEAdvReport(0x00, 0x01, peer, hidAdv))
	if hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("unexpected LECreateConnection outside pairing mode for unbonded peer")
	}

	// 2. Open pairing mode -> connectable HID adv triggers LECreateConnection.
	if err := mgr.SetPairingMode(true, 30*time.Second); err != nil {
		t.Fatalf("SetPairingMode(true): %v", err)
	}
	bus.cmds = nil
	mgr.handleLEMetaEvent(buildLEAdvReport(0x00, 0x01, peer, hidAdv))
	if !hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("expected LECreateConnection during pairing mode")
	}

	// Fix deterministic random for SMP pairing.
	origRand := smpRandRead
	defer func() { smpRandRead = origRand }()
	mRand := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	sRand := [16]byte{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	smpRandRead = func(b []byte) (int, error) { return copy(b, mRand[:]), nil }

	// 3. Complete LE connection -> initiates SMP Pairing Request using non-flushable ACL PB flag.
	const handle uint16 = 0x0041
	bus.aclOutPipe.outLog = nil
	mgr.handleLEConnectionComplete(0, handle, 0x01, peer)
	if len(bus.aclOutPipe.outLog) == 0 {
		t.Fatal("expected ACL packet emitted for SMP Pairing Request")
	}
	rawHdr := binary.LittleEndian.Uint16(bus.aclOutPipe.outLog[0][0:2])
	if pb := uint8((rawHdr >> 12) & 0x03); pb != hci.ACLBoundaryFirstNonFlush {
		t.Fatalf("LE ACL packet PB flag = %d, want %d (FirstNonFlush)", pb, hci.ACLBoundaryFirstNonFlush)
	}
	pairReq := findLastACLToCID(bus, CIDSMP)
	if len(pairReq) != 7 || pairReq[0] != smpPairingRequest {
		t.Fatalf("expected SMP Pairing Request, got %x", pairReq)
	}
	conn := mgr.findConnByHandle(handle)
	if conn == nil {
		t.Fatal("expected active LE connection")
	}

	// 4. Responder replies Pairing Response -> initiator sends Pairing Confirm.
	pairRsp := [7]byte{smpPairingResponse, smpIOCapNoInputNoOutput, 0x00, smpAuthReqBonding, 16, 0x00, smpKeyDistEncKey}
	mgr.handleSMPPDU(conn, pairRsp[:])
	confirmTx := findLastACLToCID(bus, CIDSMP)
	if len(confirmTx) != 17 || confirmTx[0] != smpPairingConfirm {
		t.Fatalf("expected SMP Pairing Confirm, got %x", confirmTx)
	}

	// 5. Responder sends its Pairing Confirm -> initiator sends Mrand.
	var tk [16]byte
	sConfirm := smpC1(tk, sRand, conn.smp.preq, pairRsp, 0x00, mgr.tr.BDAddr(), 0x01, peer)
	var sConfirmPDU [17]byte
	sConfirmPDU[0] = smpPairingConfirm
	copy(sConfirmPDU[1:17], sConfirm[:])
	mgr.handleSMPPDU(conn, sConfirmPDU[:])
	randTx := findLastACLToCID(bus, CIDSMP)
	if len(randTx) != 17 || randTx[0] != smpPairingRandom || !bytes.Equal(randTx[1:17], mRand[:]) {
		t.Fatalf("expected SMP Pairing Random matching mRand, got %x", randTx)
	}

	// 6. Responder sends Srand -> initiator verifies, computes STK, calls LEStartEncryption.
	var sRandPDU [17]byte
	sRandPDU[0] = smpPairingRandom
	copy(sRandPDU[1:17], sRand[:])
	bus.cmds = nil
	mgr.handleSMPPDU(conn, sRandPDU[:])
	if !hasCmd(bus, hci.OpcodeLEStartEncryption) {
		t.Fatal("expected LEStartEncryption after SMP confirm verified")
	}
	wantSTK := smpS1(tk, sRand, mRand)
	if encParams := bus.lastParams[hci.OpcodeLEStartEncryption]; !bytes.Equal(encParams[12:28], wantSTK[:]) {
		t.Fatalf("LEStartEncryption STK mismatch: got=%x want=%x", encParams[12:28], wantSTK[:])
	}

	// 7. Encryption enabled -> waits for key distribution, then saves LE bond and starts GATT discovery.
	mgr.onLEEncryptionChange(conn, 0, 1)
	ltk := [16]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c}
	var encInfo [17]byte
	encInfo[0] = smpEncryptionInfo
	copy(encInfo[1:17], ltk[:])
	mgr.handleSMPPDU(conn, encInfo[:])

	var ident [11]byte
	ident[0] = smpMasterIdent
	binary.LittleEndian.PutUint16(ident[1:3], 0x55aa)
	copy(ident[3:11], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	mgr.handleSMPPDU(conn, ident[:])

	rec, ok := bonds.Lookup(peer)
	if !ok || rec.Transport != "le" || rec.LTK != ltk || rec.EDIV != 0x55aa || rec.Kind != controllers.KindGenericHID {
		t.Fatalf("unexpected saved LE bond: ok=%t rec=%+v", ok, rec)
	}

	// 8. Drive GATT HOGP discovery through MTU -> Service -> Chars -> Descs -> ReportRef -> CCCD write -> Ready.
	var readyCalled bool
	var gotReportID uint8
	var gotReportKind HOGPReportKind
	var gotReport []byte
	mgr.OnHOGPReady = func(h uint16, a BDAddr, n string, k controllers.Kind) {
		readyCalled = h == handle && a == peer && n == "MyPad" && k == controllers.KindGenericHID
	}
	mgr.OnHOGPReport = func(h uint16, rid uint8, rk HOGPReportKind, data []byte) {
		if h == handle {
			gotReportID, gotReportKind, gotReport = rid, rk, append([]byte(nil), data...)
		}
	}

	// MTU response
	flushACL(t, mgr, bus, handle)
	mgr.handleATTPDU(conn, []byte{attExchangeMTURsp, 0xf7, 0x00})
	// Primary service 0x1812 at handles 0x0010..0x0018
	mgr.handleATTPDU(conn, []byte{attReadByGroupTypeRsp, 6, 0x10, 0x00, 0x18, 0x00, 0x12, 0x18})
	// Characteristic 0x2A4D (HID Report) decl 0x0011, val 0x0012, followed by Attribute Not Found.
	mgr.handleATTPDU(conn, []byte{attReadByTypeRsp, 7, 0x11, 0x00, 0x12, 0x12, 0x00, 0x4d, 0x2a})
	mgr.handleATTPDU(conn, []byte{attErrorRsp, attReadByTypeReq, 0x12, 0x00, 0x0a})
	flushACL(t, mgr, bus, handle)
	// Descriptors: CCCD 0x2902 at 0x0013, Report Reference 0x2908 at 0x0014, followed by Attribute Not Found.
	mgr.handleATTPDU(conn, []byte{attFindInfoRsp, 0x01, 0x13, 0x00, 0x02, 0x29, 0x14, 0x00, 0x08, 0x29})
	mgr.handleATTPDU(conn, []byte{attErrorRsp, attFindInfoReq, 0x15, 0x00, 0x0a})
	// Read Report Reference response: reportID=1, reportType=1 (Input)
	mgr.handleATTPDU(conn, []byte{attReadRsp, 0x01, 0x01})
	flushACL(t, mgr, bus, handle)
	flushACL(t, mgr, bus, handle)
	// Verify CCCD write request enables notifications (0x0001) on 0x0013.
	cccdTx := findLastACLToCID(bus, CIDATT)
	if !bytes.Equal(cccdTx, []byte{attWriteReq, 0x13, 0x00, 0x01, 0x00}) {
		t.Fatalf("expected CCCD write [12 13 00 01 00], got %x", cccdTx)
	}
	// Write response completes discovery.
	mgr.handleATTPDU(conn, []byte{attWriteRsp})
	if !readyCalled {
		t.Fatal("expected OnHOGPReady to be called")
	}

	// 9. Handle Value Notification (0x1B) dispatches report immediately.
	notifyPayload := []byte{0x01, 0x02, 0x80, 0x80, 0x80, 0x80}
	attNotify := append([]byte{attHandleValueNotify, 0x12, 0x00}, notifyPayload...)
	mgr.handleATTPDU(conn, attNotify)
	if gotReportID != 1 || gotReportKind != HOGPReportGamepad || !bytes.Equal(gotReport, notifyPayload) {
		t.Fatalf("unexpected HOGP notification: id=%d kind=%d data=%x", gotReportID, gotReportKind, gotReport)
	}

	// 10. Bonded LE device reconnects outside pairing mode (fail-closed allows ONLY bonded).
	if err := mgr.SetPairingMode(false, 0); err != nil {
		t.Fatal(err)
	}
	*conn = aclConn{}
	bus.cmds = nil
	mgr.handleLEMetaEvent(buildLEAdvReport(0x00, 0x01, peer, nil))
	if !hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("expected bonded LE device to reconnect outside pairing mode")
	}

	// Confirm gameplay mode stops LE scan.
	mgr.SetGameplayActive(true)
	if mgr.leScanActive {
		t.Fatal("expected LE scan stopped during gameplay")
	}
}

func TestSMPConfirmMismatchDisconnects(t *testing.T) {
	bonds := NewBondStore()
	mgr, bus := newLETestManager(t, bonds)
	peer := BDAddr{0xde, 0xad, 0x00, 0x00, 0x00, 0x01}
	_ = mgr.SetPairingMode(true, 30*time.Second)
	mgr.handleLEMetaEvent(buildLEAdvReport(0x00, 0x01, peer, []byte{0x03, 0x03, 0x12, 0x18}))
	const handle uint16 = 0x0042
	mgr.handleLEConnectionComplete(0, handle, 0x01, peer)
	conn := mgr.findConnByHandle(handle)
	mgr.handleSMPPDU(conn, []byte{smpPairingResponse, smpIOCapNoInputNoOutput, 0, smpAuthReqBonding, 16, 0, smpKeyDistEncKey})
	// Bogus confirm value.
	var badConfirm [17]byte
	badConfirm[0] = smpPairingConfirm
	badConfirm[1] = 0xff
	mgr.handleSMPPDU(conn, badConfirm[:])
	bus.cmds = nil
	var sRand [17]byte
	sRand[0] = smpPairingRandom
	mgr.handleSMPPDU(conn, sRand[:])
	if !hasCmd(bus, hci.OpcodeDisconnect) {
		t.Fatal("expected Disconnect on SMP confirm mismatch")
	}
	if _, ok := bonds.Lookup(peer); ok {
		t.Fatal("must not save bond on SMP confirm mismatch")
	}
}

func TestLEAdvInterleavedScanRspAndFailedConnectClear(t *testing.T) {
	bonds := NewBondStore()
	mgr, bus := newLETestManager(t, bonds)
	if err := mgr.SetPairingMode(true, 30*time.Second); err != nil {
		t.Fatalf("SetPairingMode(true): %v", err)
	}

	// Build an interleaved 2-report LE Advertising Report:
	// 1. Non-HID ADV_IND from otherPeer
	// 2. ADV_IND (no HID UUID yet) from targetPeer
	otherPeer := BDAddr{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	targetPeer := BDAddr{0x10, 0x20, 0x30, 0x40, 0x50, 0x60}
	otherAdv := []byte{0x02, 0x01, 0x06}
	targetAdv := []byte{0x02, 0x01, 0x05}
	var multi []byte
	multi = append(multi, hci.LESubeventAdvertisingReport, 2)
	// Report 0: eventType, addrType, addr(6), dataLen, data, rssi
	multi = append(multi, leAdvTypeInd, 0x00)
	multi = append(multi, otherPeer[:]...)
	multi = append(multi, byte(len(otherAdv)))
	multi = append(multi, otherAdv...)
	multi = append(multi, 0xc0)
	// Report 1: eventType, addrType, addr(6), dataLen, data, rssi
	multi = append(multi, leAdvTypeInd, 0x01)
	multi = append(multi, targetPeer[:]...)
	multi = append(multi, byte(len(targetAdv)))
	multi = append(multi, targetAdv...)
	multi = append(multi, 0xc8)

	bus.cmds = nil
	mgr.handleLEMetaEvent(multi)
	if hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("must not connect before HID UUID/appearance arrives")
	}

	// SCAN_RSP for non-seen non-connectable device must NOT connect.
	lonePeer := BDAddr{0x77, 0x77, 0x77, 0x77, 0x77, 0x77}
	hidRsp := []byte{0x03, 0x03, 0x12, 0x18, 0x06, 0x09, 'K', 'b', 'd', 'L', 'E'}
	mgr.handleLEMetaEvent(buildLEAdvReport(leAdvTypeScanRsp, 0x01, lonePeer, hidRsp))
	if hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("must not connect to SCAN_RSP without prior connectable ADV_IND")
	}

	// SCAN_RSP for targetPeer merges with its cached connectable ADV_IND and connects.
	mgr.handleLEMetaEvent(buildLEAdvReport(leAdvTypeScanRsp, 0x01, targetPeer, hidRsp))
	if !hasCmd(bus, hci.OpcodeLECreateConnection) {
		t.Fatal("expected LECreateConnection after merging SCAN_RSP with connectable ADV_IND")
	}
	if !mgr.leConnecting || mgr.leConnectAddr != targetPeer || mgr.leConnectName != "KbdLE" {
		t.Fatalf("unexpected leConnect state: connecting=%t addr=%s name=%q", mgr.leConnecting, mgr.leConnectAddr, mgr.leConnectName)
	}

	// Failed LE Connection Complete with a zero/mismatched address must still clear
	// leConnecting and resume scanning per Core Spec Vol 4 Part E §4.5.1.
	bus.cmds = nil
	mgr.handleLEConnectionComplete(0x3e, 0x0000, 0x00, BDAddr{})
	if mgr.leConnecting {
		t.Fatal("expected leConnecting cleared on failed completion with zero peer address")
	}
	if !mgr.leScanActive {
		t.Fatal("expected LE scan resumed after failed connection completion")
	}
}
