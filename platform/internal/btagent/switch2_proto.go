package btagent

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	switch2CompanyID     uint16 = 0x0553
	nintendoVendorID     uint16 = 0x057e
	switch2ProProductID  uint16 = 0x2069
	switch2ProName              = "Nintendo Switch 2 Pro Controller"
	switch2ATTCID        uint16 = 4
	switch2AddrTypeLEPub uint8  = 1
	switch2AddrTypeLERnd uint8  = 2

	switch2InputReportUUID = "ab7de9be-89fe-49ad-828f-118f09df7fd2"
	switch2CmdWriteUUID    = "649d4ac9-8eb7-4e6c-af44-1ea54fe5f005"
	switch2CmdRespUUID     = "c765a961-d9d8-4d36-a20a-5315b111836a"

	switch2DefaultInputHandle    uint16 = 0x000a
	switch2DefaultInputCCCD      uint16 = 0x000b
	switch2DefaultCmdWriteHandle uint16 = 0x0014
	switch2DefaultCmdRespHandle  uint16 = 0x001a
	switch2DefaultCmdRespCCCD    uint16 = 0x001b

	switch2CmdMemory        byte = 0x02
	switch2SubMemoryRead    byte = 0x04
	switch2CmdLEDs          byte = 0x09
	switch2SubLEDsSetPlayer byte = 0x07
	switch2CmdFeature       byte = 0x0c
	switch2SubFeatureInit   byte = 0x02
	switch2SubFeatureEnable byte = 0x04
	switch2CmdPair          byte = 0x15
	switch2SubPairSetMAC    byte = 0x01
	switch2SubPairLTK2      byte = 0x02
	switch2SubPairFinish    byte = 0x03
	switch2SubPairLTK1      byte = 0x04

	switch2AddrControllerInfo    uint32 = 0x00013000
	switch2AddrCalibFactoryLeft  uint32 = 0x000130a8
	switch2AddrCalibFactoryRight uint32 = 0x000130e8
	switch2AddrCalibUserLeft     uint32 = 0x001fc042
	switch2AddrCalibUserRight    uint32 = 0x001fc062

	// Switch 2 BLE Input Report 0x05 button bitmasks (bytes 4..7, LE uint32).
	sw2BtnY       uint32 = 0x00000001
	sw2BtnX       uint32 = 0x00000002
	sw2BtnB       uint32 = 0x00000004
	sw2BtnA       uint32 = 0x00000008
	sw2BtnR       uint32 = 0x00000040
	sw2BtnZR      uint32 = 0x00000080
	sw2BtnMinus   uint32 = 0x00000100
	sw2BtnPlus    uint32 = 0x00000200
	sw2BtnRStick  uint32 = 0x00000400
	sw2BtnLStick  uint32 = 0x00000800
	sw2BtnHome    uint32 = 0x00001000
	sw2BtnCapture uint32 = 0x00002000
	sw2BtnDown    uint32 = 0x00010000
	sw2BtnUp      uint32 = 0x00020000
	sw2BtnRight   uint32 = 0x00040000
	sw2BtnLeft    uint32 = 0x00080000
	sw2BtnL       uint32 = 0x00400000
	sw2BtnZL      uint32 = 0x00800000
)

var (
	switch2PairLTK1 = []byte{0x00, 0xea, 0xbd, 0x47, 0x13, 0x89, 0x35, 0x42, 0xc6, 0x79, 0xee, 0x07, 0xf2, 0x53, 0x2c, 0x6c, 0x31}
	switch2PairLTK2 = []byte{0x00, 0x40, 0xb0, 0x8a, 0x5f, 0xcd, 0x1f, 0x9b, 0x41, 0x12, 0x5c, 0xac, 0xc6, 0x3f, 0x38, 0xa0, 0x73}
)

type switch2Adv struct {
	VendorID     uint16
	ProductID    uint16
	PairingMode  bool
	Wake         bool
	ReconnectMAC string
}

// parseSwitch2Adv inspects BlueZ ManufacturerData (company key 0x0553 with
// the 2-byte company prefix already stripped) for a supported Switch 2 pad.
func parseSwitch2Adv(manu map[uint16][]byte) (switch2Adv, bool) {
	payload := manu[switch2CompanyID]
	if len(payload) < 7 {
		return switch2Adv{}, false
	}
	vendor := binary.LittleEndian.Uint16(payload[3:5])
	product := binary.LittleEndian.Uint16(payload[5:7])
	if vendor != nintendoVendorID || product != switch2ProProductID {
		return switch2Adv{}, false
	}
	adv := switch2Adv{
		VendorID:    vendor,
		ProductID:   product,
		PairingMode: true,
	}
	if len(payload) > 9 && payload[9] == 0x81 {
		adv.Wake = true
	}
	if len(payload) >= 16 {
		allZero := true
		for _, b := range payload[10:16] {
			if b != 0 {
				allZero = false
				break
			}
		}
		if !allZero {
			adv.PairingMode = false
			adv.ReconnectMAC = fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
				payload[15], payload[14], payload[13], payload[12], payload[11], payload[10])
		}
	}
	return adv, true
}

func macToLEBytes(mac string) ([6]byte, error) {
	var out [6]byte
	parts := strings.Split(strings.TrimSpace(mac), ":")
	if len(parts) != 6 {
		return out, fmt.Errorf("invalid bluetooth MAC %q", mac)
	}
	for i := range parts {
		b, err := parseHexByte(parts[5-i])
		if err != nil {
			return out, fmt.Errorf("invalid bluetooth MAC %q: %w", mac, err)
		}
		out[i] = b
	}
	return out, nil
}

func parseHexByte(s string) (byte, error) {
	if len(s) != 2 {
		return 0, fmt.Errorf("invalid hex byte %q", s)
	}
	hi, ok1 := hexNibble(s[0])
	lo, ok2 := hexNibble(s[1])
	if !ok1 || !ok2 {
		return 0, fmt.Errorf("invalid hex byte %q", s)
	}
	return (hi << 4) | lo, nil
}

func hexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func buildSwitch2Command(cmdID, subcmdID byte, data []byte) []byte {
	buf := make([]byte, 8+len(data))
	buf[0] = cmdID
	buf[1] = 0x91
	buf[2] = 0x01
	buf[3] = subcmdID
	buf[5] = byte(len(data))
	copy(buf[8:], data)
	return buf
}

func parseSwitch2CommandResp(resp []byte, wantCmd byte) ([]byte, error) {
	if len(resp) < 8 || resp[0] != wantCmd || resp[1] != 0x01 {
		return nil, fmt.Errorf("unexpected switch2 response for cmd 0x%02x (len=%d)", wantCmd, len(resp))
	}
	return resp[8:], nil
}

func switch2PlayerLEDPattern(player int) byte {
	patterns := [4]byte{0x01, 0x03, 0x07, 0x0f}
	if player < 1 {
		player = 1
	} else if player > len(patterns) {
		player = len(patterns)
	}
	return patterns[player-1]
}

type switch2InputReport struct {
	Timestamp uint32
	Buttons   uint32
	LeftX     uint16
	LeftY     uint16
	RightX    uint16
	RightY    uint16
}

func parseSwitch2InputReport(data []byte) (switch2InputReport, bool) {
	if len(data) < 16 {
		return switch2InputReport{}, false
	}
	lx, ly := decodeSwitch2Stick12(data[10:13])
	rx, ry := decodeSwitch2Stick12(data[13:16])
	return switch2InputReport{
		Timestamp: binary.LittleEndian.Uint32(data[0:4]),
		Buttons:   binary.LittleEndian.Uint32(data[4:8]),
		LeftX:     lx,
		LeftY:     ly,
		RightX:    rx,
		RightY:    ry,
	}, true
}

func decodeSwitch2Stick12(b []byte) (uint16, uint16) {
	v := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	return uint16(v & 0x0fff), uint16((v >> 12) & 0x0fff)
}

type switch2StickCalib struct {
	CenterX, CenterY     uint16
	MaxDeltaX, MaxDeltaY uint16
	MinDeltaX, MinDeltaY uint16
}

func defaultSwitch2StickCalib() switch2StickCalib {
	return switch2StickCalib{
		CenterX: 2048, CenterY: 2048,
		MaxDeltaX: 1600, MaxDeltaY: 1600,
		MinDeltaX: 1600, MinDeltaY: 1600,
	}
}

func parseSwitch2StickCalib(data []byte) (switch2StickCalib, bool) {
	if len(data) < 9 {
		return switch2StickCalib{}, false
	}
	if data[0] == 0xff && data[1] == 0xff && data[2] == 0xff {
		return switch2StickCalib{}, false
	}
	cx, cy := decodeSwitch2Stick12(data[0:3])
	maxx, maxy := decodeSwitch2Stick12(data[3:6])
	minx, miny := decodeSwitch2Stick12(data[6:9])
	if maxx == 0 || maxy == 0 || minx == 0 || miny == 0 {
		return switch2StickCalib{}, false
	}
	return switch2StickCalib{
		CenterX: cx, CenterY: cy,
		MaxDeltaX: maxx, MaxDeltaY: maxy,
		MinDeltaX: minx, MinDeltaY: miny,
	}, true
}

// apply scales raw 12-bit stick coordinates to Linux evdev [-32767, 32767],
// inverting Y so pushing the stick up produces negative evdev coordinates.
func (c switch2StickCalib) apply(rawX, rawY uint16) (int32, int32) {
	x := scaleSwitch2Axis(rawX, c.CenterX, c.MaxDeltaX, c.MinDeltaX)
	y := -scaleSwitch2Axis(rawY, c.CenterY, c.MaxDeltaY, c.MinDeltaY)
	return x, y
}

func scaleSwitch2Axis(raw, center, maxDelta, minDelta uint16) int32 {
	const deadzone = 64
	diff := int32(raw) - int32(center)
	if diff > -deadzone && diff < deadzone {
		return 0
	}
	if diff > 0 {
		if maxDelta == 0 {
			return 0
		}
		v := (diff * 32767) / int32(maxDelta)
		if v > 32767 {
			return 32767
		}
		return v
	}
	if minDelta == 0 {
		return 0
	}
	v := (diff * 32767) / int32(minDelta)
	if v < -32767 {
		return -32767
	}
	return v
}

func parseMemoryReadPayload(respBody []byte, wantLen byte, wantAddr uint32) ([]byte, error) {
	if len(respBody) < 8 || respBody[0] != wantLen || binary.LittleEndian.Uint32(respBody[4:8]) != wantAddr {
		return nil, errors.New("unexpected switch2 memory read header")
	}
	data := respBody[8:]
	if len(data) < int(wantLen) {
		return nil, fmt.Errorf("short switch2 memory read: got %d want %d", len(data), wantLen)
	}
	return data[:wantLen], nil
}
