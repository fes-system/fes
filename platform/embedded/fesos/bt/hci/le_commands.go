// SPDX-License-Identifier: GPL-3.0-or-later
package hci

import "encoding/binary"

// Bluetooth Low Energy (LE) HCI Opcodes used for scan, connect, and encryption.
const (
	// Controller & Baseband (OGF 0x03)
	OpcodeWriteLEHostSupport uint16 = 0x0c6d

	// LE Controller Commands (OGF 0x08)
	OpcodeLESetEventMask           uint16 = 0x2001
	OpcodeLEReadBufferSize         uint16 = 0x2002
	OpcodeLESetScanParameters      uint16 = 0x200b
	OpcodeLESetScanEnable          uint16 = 0x200c
	OpcodeLECreateConnection       uint16 = 0x200d
	OpcodeLECreateConnectionCancel uint16 = 0x200e
	OpcodeLEStartEncryption        uint16 = 0x2019
)

// LE HCI Meta Event and subevent codes.
const (
	EventLEMeta byte = 0x3e

	LESubeventConnectionComplete         byte = 0x01
	LESubeventAdvertisingReport          byte = 0x02
	LESubeventEnhancedConnectionComplete byte = 0x0a
)

// LESupported reports whether the controller accepted LE host support and LE
// event mask initialization.
func (t *Transport) LESupported() bool {
	return t != nil && t.leSupported
}

// WriteLEHostSupport enables or disables LE Supported (Host) in the controller.
func (t *Transport) WriteLEHostSupport(enable bool) error {
	var params [2]byte
	if enable {
		params[0] = 0x01
	}
	return t.sendStatusCommand(OpcodeWriteLEHostSupport, params[:])
}

// LESetEventMask configures which LE Meta Event subevents the controller emits.
func (t *Transport) LESetEventMask(mask [8]byte) error {
	return t.sendStatusCommand(OpcodeLESetEventMask, mask[:])
}

// LESetScanParameters configures LE passive (0x00) or active (0x01) scanning.
func (t *Transport) LESetScanParameters(scanType byte, interval, window uint16, ownAddrType, filterPolicy byte) error {
	var params [7]byte
	params[0] = scanType
	binary.LittleEndian.PutUint16(params[1:3], interval)
	binary.LittleEndian.PutUint16(params[3:5], window)
	params[5] = ownAddrType
	params[6] = filterPolicy
	return t.sendStatusCommand(OpcodeLESetScanParameters, params[:])
}

// LESetScanEnable enables or disables LE scanning and optional duplicate filtering.
func (t *Transport) LESetScanEnable(enable, filterDup bool) error {
	var params [2]byte
	if enable {
		params[0] = 0x01
	}
	if filterDup {
		params[1] = 0x01
	}
	return t.sendStatusCommand(OpcodeLESetScanEnable, params[:])
}

// LECreateConnection initiates an outgoing LE ACL connection with low-latency
// HID connection parameters (7.5–15 ms interval, 0 latency, 4 s supervision).
func (t *Transport) LECreateConnection(peerAddrType byte, peerAddr [6]byte) error {
	var params [25]byte
	binary.LittleEndian.PutUint16(params[0:2], 0x0060) // scan interval (60 ms)
	binary.LittleEndian.PutUint16(params[2:4], 0x0030) // scan window (30 ms)
	params[4] = 0x00                                   // initiator filter policy: use peer addr
	params[5] = peerAddrType
	copy(params[6:12], peerAddr[:])
	params[12] = 0x00                                   // own addr type: public
	binary.LittleEndian.PutUint16(params[13:15], 0x0006) // conn interval min (7.5 ms)
	binary.LittleEndian.PutUint16(params[15:17], 0x000c) // conn interval max (15 ms)
	binary.LittleEndian.PutUint16(params[17:19], 0x0000) // peripheral latency
	binary.LittleEndian.PutUint16(params[19:21], 0x0190) // supervision timeout (4.0 s)
	binary.LittleEndian.PutUint16(params[21:23], 0x0000) // min CE length
	binary.LittleEndian.PutUint16(params[23:25], 0x0000) // max CE length
	return t.sendStatusCommand(OpcodeLECreateConnection, params[:])
}

// LECreateConnectionCancel aborts an in-flight LECreateConnection request.
func (t *Transport) LECreateConnectionCancel() error {
	return t.sendStatusCommand(OpcodeLECreateConnectionCancel, nil)
}

// LEStartEncryption starts link encryption on an LE ACL handle using either an
// STK (rand=0, ediv=0) or a stored long-term key (LTK).
func (t *Transport) LEStartEncryption(handle uint16, randVal [8]byte, ediv uint16, ltk [16]byte) error {
	var params [28]byte
	binary.LittleEndian.PutUint16(params[0:2], handle&0x0fff)
	copy(params[2:10], randVal[:])
	binary.LittleEndian.PutUint16(params[10:12], ediv)
	copy(params[12:28], ltk[:])
	return t.sendStatusCommand(OpcodeLEStartEncryption, params[:])
}
