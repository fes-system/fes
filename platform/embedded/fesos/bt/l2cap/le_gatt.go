// SPDX-License-Identifier: GPL-3.0-or-later
package l2cap

import (
	"encoding/binary"

	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

// ATT opcodes (Bluetooth Core Spec Vol 3 Part F).
const (
	attErrorRsp            byte = 0x01
	attExchangeMTUReq      byte = 0x02
	attExchangeMTURsp      byte = 0x03
	attFindInfoReq         byte = 0x04
	attFindInfoRsp         byte = 0x05
	attReadByTypeReq       byte = 0x08
	attReadByTypeRsp       byte = 0x09
	attReadReq             byte = 0x0a
	attReadRsp             byte = 0x0b
	attReadByGroupTypeReq  byte = 0x10
	attReadByGroupTypeRsp  byte = 0x11
	attWriteReq            byte = 0x12
	attWriteRsp            byte = 0x13
	attHandleValueNotify   byte = 0x1b

	uuidPrimaryService     uint16 = 0x2800
	uuidCharacteristic     uint16 = 0x2803
	uuidBootKeyboardInput  uint16 = 0x2a22
	uuidBootMouseInput     uint16 = 0x2a33
	uuidHIDReport          uint16 = 0x2a4d
	uuidHIDProtocolMode    uint16 = 0x2a4e
	uuidCCCD               uint16 = 0x2902
	uuidReportReference    uint16 = 0x2908

	attClientMTU uint16 = 247
	maxGATTReports      = 8
)

// HOGPReportKind classifies a discovered GATT HID Input Report characteristic.
type HOGPReportKind uint8

const (
	HOGPReportUnknown HOGPReportKind = iota
	HOGPReportKeyboard
	HOGPReportMouse
	HOGPReportGamepad
)

type gattReportEntry struct {
	used       bool
	charUUID   uint16
	valHandle  uint16
	cccdHandle uint16
	refHandle  uint16
	reportID   uint8
	reportType uint8 // 1=Input, 2=Output, 3=Feature
	isBoot     bool
}

type gattStage uint8

const (
	gattStageIdle gattStage = iota
	gattStageMTU
	gattStageFindHIDService
	gattStageFindChars
	gattStageFindDescs
	gattStageReadRef
	gattStageWriteCCCD
	gattStageReady
)

type gattState struct {
	stage      gattStage
	svcStart   uint16
	svcEnd     uint16
	nextHandle uint16
	cursor     uint8
	reports    [maxGATTReports]gattReportEntry
	numReports uint8
	protoHandle uint16
}

func (m *Manager) startGATTDiscovery(conn *aclConn) {
	if conn == nil || !conn.isLE || conn.gatt.stage != gattStageIdle {
		return
	}
	conn.gatt = gattState{stage: gattStageMTU}
	var req [3]byte
	req[0] = attExchangeMTUReq
	binary.LittleEndian.PutUint16(req[1:3], attClientMTU)
	_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
}

func (m *Manager) gattSendFindHIDService(conn *aclConn, start uint16) {
	conn.gatt.stage = gattStageFindHIDService
	var req [7]byte
	req[0] = attReadByGroupTypeReq
	binary.LittleEndian.PutUint16(req[1:3], start)
	binary.LittleEndian.PutUint16(req[3:5], 0xffff)
	binary.LittleEndian.PutUint16(req[5:7], uuidPrimaryService)
	_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
}

func (m *Manager) gattSendFindChars(conn *aclConn, start uint16) {
	conn.gatt.stage = gattStageFindChars
	var req [7]byte
	req[0] = attReadByTypeReq
	binary.LittleEndian.PutUint16(req[1:3], start)
	binary.LittleEndian.PutUint16(req[3:5], conn.gatt.svcEnd)
	binary.LittleEndian.PutUint16(req[5:7], uuidCharacteristic)
	_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
}

func (m *Manager) gattSendFindDescs(conn *aclConn, start uint16) {
	conn.gatt.stage = gattStageFindDescs
	var req [5]byte
	req[0] = attFindInfoReq
	binary.LittleEndian.PutUint16(req[1:3], start)
	binary.LittleEndian.PutUint16(req[3:5], conn.gatt.svcEnd)
	_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
}

func (m *Manager) gattAdvanceReadRef(conn *aclConn) {
	for int(conn.gatt.cursor) < int(conn.gatt.numReports) {
		r := &conn.gatt.reports[conn.gatt.cursor]
		if r.used && !r.isBoot && r.refHandle != 0 {
			conn.gatt.stage = gattStageReadRef
			var req [3]byte
			req[0] = attReadReq
			binary.LittleEndian.PutUint16(req[1:3], r.refHandle)
			_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
			return
		}
		conn.gatt.cursor++
	}
	conn.gatt.cursor = 0
	m.gattAdvanceWriteCCCD(conn)
}

func (m *Manager) gattAdvanceWriteCCCD(conn *aclConn) {
	for int(conn.gatt.cursor) < int(conn.gatt.numReports) {
		r := &conn.gatt.reports[conn.gatt.cursor]
		// Enable notifications for Boot Input reports and Input Report characteristics (type 1 or unknown ref).
		if r.used && r.cccdHandle != 0 && (r.isBoot || r.reportType == 0 || r.reportType == 1) {
			conn.gatt.stage = gattStageWriteCCCD
			var req [5]byte
			req[0] = attWriteReq
			binary.LittleEndian.PutUint16(req[1:3], r.cccdHandle)
			binary.LittleEndian.PutUint16(req[3:5], 0x0001) // Notifications enabled
			_ = m.sendL2CAPPDU(conn.handle, CIDATT, req[:])
			return
		}
		conn.gatt.cursor++
	}
	conn.gatt.stage = gattStageReady
	if m.OnHOGPReady != nil {
		m.OnHOGPReady(conn.handle, conn.addr, conn.name, conn.kind)
	}
}

func (m *Manager) reportKindForEntry(conn *aclConn, r *gattReportEntry) HOGPReportKind {
	switch r.charUUID {
	case uuidBootKeyboardInput:
		return HOGPReportKeyboard
	case uuidBootMouseInput:
		return HOGPReportMouse
	}
	switch conn.kind {
	case controllers.KindUnknown:
		return HOGPReportUnknown
	case controllers.KindMouse:
		return HOGPReportMouse
	default:
		if conn.kind.IsGamepad() {
			return HOGPReportGamepad
		}
		return HOGPReportUnknown
	}
}

func (m *Manager) handleATTPDU(conn *aclConn, payload []byte) {
	if conn == nil || !conn.isLE || len(payload) < 1 {
		return
	}
	op := payload[0]
	if op == attHandleValueNotify {
		if len(payload) < 3 || m.OnHOGPReport == nil {
			return
		}
		valHandle := binary.LittleEndian.Uint16(payload[1:3])
		data := payload[3:]
		for i := uint8(0); i < conn.gatt.numReports; i++ {
			r := &conn.gatt.reports[i]
			if r.used && r.valHandle == valHandle {
				m.OnHOGPReport(conn.handle, r.reportID, m.reportKindForEntry(conn, r), data)
				return
			}
		}
		return
	}

	switch conn.gatt.stage {
	case gattStageMTU:
		if op == attExchangeMTURsp || op == attErrorRsp {
			m.gattSendFindHIDService(conn, 0x0001)
		}

	case gattStageFindHIDService:
		if op == attErrorRsp {
			if conn.gatt.svcStart != 0 {
				m.gattSendFindChars(conn, conn.gatt.svcStart)
			}
			return
		}
		if op != attReadByGroupTypeRsp || len(payload) < 2 {
			return
		}
		entryLen := int(payload[1])
		if entryLen < 6 {
			return
		}
		lastEnd := uint16(0)
		for off := 2; off+entryLen <= len(payload); off += entryLen {
			start := binary.LittleEndian.Uint16(payload[off : off+2])
			end := binary.LittleEndian.Uint16(payload[off+2 : off+4])
			lastEnd = end
			if entryLen == 6 && binary.LittleEndian.Uint16(payload[off+4:off+6]) == uuidHIDService {
				conn.gatt.svcStart = start
				conn.gatt.svcEnd = end
				m.gattSendFindChars(conn, start)
				return
			}
		}
		if lastEnd != 0 && lastEnd < 0xffff {
			m.gattSendFindHIDService(conn, lastEnd+1)
		}

	case gattStageFindChars:
		if op == attErrorRsp {
			if conn.gatt.numReports > 0 {
				m.gattSendFindDescs(conn, conn.gatt.svcStart)
			}
			return
		}
		if op != attReadByTypeRsp || len(payload) < 2 {
			return
		}
		entryLen := int(payload[1])
		if entryLen < 7 {
			return
		}
		lastHandle := uint16(0)
		for off := 2; off+entryLen <= len(payload); off += entryLen {
			declHandle := binary.LittleEndian.Uint16(payload[off : off+2])
			valHandle := binary.LittleEndian.Uint16(payload[off+3 : off+5])
			lastHandle = declHandle
			if entryLen == 7 {
				uuid16 := binary.LittleEndian.Uint16(payload[off+5 : off+7])
				switch uuid16 {
				case uuidBootKeyboardInput, uuidBootMouseInput:
					if int(conn.gatt.numReports) < maxGATTReports {
						conn.gatt.reports[conn.gatt.numReports] = gattReportEntry{
							used:      true,
							charUUID:  uuid16,
							valHandle: valHandle,
							isBoot:    true,
						}
						conn.gatt.numReports++
					}
				case uuidHIDReport:
					if int(conn.gatt.numReports) < maxGATTReports {
						conn.gatt.reports[conn.gatt.numReports] = gattReportEntry{
							used:      true,
							charUUID:  uuid16,
							valHandle: valHandle,
						}
						conn.gatt.numReports++
					}
				case uuidHIDProtocolMode:
					conn.gatt.protoHandle = valHandle
				}
			}
		}
		if lastHandle != 0 && lastHandle < conn.gatt.svcEnd {
			m.gattSendFindChars(conn, lastHandle+1)
		} else if conn.gatt.numReports > 0 {
			m.gattSendFindDescs(conn, conn.gatt.svcStart)
		}

	case gattStageFindDescs:
		if op == attErrorRsp {
			conn.gatt.cursor = 0
			m.gattAdvanceReadRef(conn)
			return
		}
		if op != attFindInfoRsp || len(payload) < 2 {
			return
		}
		format := payload[1]
		step := 4
		if format == 0x02 {
			step = 18
		}
		lastHandle := uint16(0)
		for off := 2; off+step <= len(payload); off += step {
			h := binary.LittleEndian.Uint16(payload[off : off+2])
			lastHandle = h
			if format != 0x01 {
				continue
			}
			uuid16 := binary.LittleEndian.Uint16(payload[off+2 : off+4])
			if uuid16 != uuidCCCD && uuid16 != uuidReportReference {
				continue
			}
			// Associate descriptor with the nearest preceding report characteristic.
			best := -1
			for i := 0; i < int(conn.gatt.numReports); i++ {
				if conn.gatt.reports[i].valHandle < h {
					if best < 0 || conn.gatt.reports[i].valHandle > conn.gatt.reports[best].valHandle {
						best = i
					}
				}
			}
			if best >= 0 {
				if uuid16 == uuidCCCD {
					conn.gatt.reports[best].cccdHandle = h
				} else {
					conn.gatt.reports[best].refHandle = h
				}
			}
		}
		if lastHandle != 0 && lastHandle < conn.gatt.svcEnd {
			m.gattSendFindDescs(conn, lastHandle+1)
		} else {
			conn.gatt.cursor = 0
			m.gattAdvanceReadRef(conn)
		}

	case gattStageReadRef:
		if op == attReadRsp && len(payload) >= 3 && int(conn.gatt.cursor) < int(conn.gatt.numReports) {
			r := &conn.gatt.reports[conn.gatt.cursor]
			r.reportID = payload[1]
			r.reportType = payload[2]
		}
		if op == attReadRsp || op == attErrorRsp {
			conn.gatt.cursor++
			m.gattAdvanceReadRef(conn)
		}

	case gattStageWriteCCCD:
		if op == attWriteRsp || op == attErrorRsp {
			conn.gatt.cursor++
			m.gattAdvanceWriteCCCD(conn)
		}
	}
}
