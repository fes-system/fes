// SPDX-License-Identifier: GPL-3.0-or-later

package model3loader

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"sync"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/model3"
)

type mockModel3HW struct {
	mu           sync.Mutex
	addr         uint32
	step15OK     bool
	step20OK     bool
	step21OK     bool
	vrom64OK     bool
	skiOK        bool
	dsbOK        bool
	dsb32mOK     bool
	secKeyOK     bool
	corruptRead  bool
	bridgeStatus uint32
	status       uint32
	cfg          uint32
	secKey       uint32
	clearStatus  uint32
	regs         map[uint32]uint32
	bank         map[uint32]uint32
	eeprom       [cg.FesDe25Model3LoaderEepromWords]uint16
}

func newMockModel3HW(step15OK bool) *mockModel3HW {
	return &mockModel3HW{
		step15OK:     step15OK,
		step20OK:     true,
		step21OK:     true,
		vrom64OK:     true,
		skiOK:        true,
		dsbOK:        true,
		dsb32mOK:     true,
		secKeyOK:     true,
		bridgeStatus: cg.FesDe25Model3LoaderBridgeStatusMemoryReady | cg.FesDe25Model3LoaderBridgeStatusExecHold,
		status:       cg.FesDe25Model3LoaderStatusMemoryReady,
		regs:         map[uint32]uint32{},
		bank:         map[uint32]uint32{},
	}
}

func (m *mockModel3HW) batch(use func(IO) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return use(m)
}

func (m *mockModel3HW) Read32(off uint32) (uint32, error) {
	switch off {
	case cg.FesDe25Model3LoaderBridgeIdOffset:
		return cg.FesDe25Model3LoaderBridgeId, nil
	case cg.FesDe25Model3LoaderBridgeStatusOffset:
		return m.bridgeStatus, nil
	case cg.FesDe25Model3LoaderDataNoincOffset, cg.FesDe25Model3LoaderDataOffset:
		if m.addr&cg.FesDe25Model3LoaderRegPageBit != 0 {
			reg := m.addr & ^cg.FesDe25Model3LoaderRegPageBit
			switch reg {
			case cg.FesDe25Model3LoaderIdOffset:
				return cg.FesDe25Model3LoaderId, nil
			case cg.FesDe25Model3LoaderStatusOffset:
				return m.status, nil
			case cg.FesDe25Model3LoaderCfgOffset:
				return m.cfg, nil
			case cg.FesDe25Model3LoaderSecKeyOffset:
				return m.secKey, nil
			case cg.FesDe25Model3LoaderClearStatusOffset:
				return m.clearStatus, nil
			case cg.FesDe25Model3LoaderEepDataOffset:
				idx := m.regs[cg.FesDe25Model3LoaderEepCtrlOffset] & 0x3F
				return uint32(m.eeprom[idx]), nil
			default:
				return m.regs[reg], nil
			}
		}
		v := m.bank[m.addr]
		if m.corruptRead {
			v ^= 0xDEADBEEF
		}
		if off == cg.FesDe25Model3LoaderDataOffset {
			m.addr += 4
		}
		return v, nil
	default:
		return 0, nil
	}
}

func (m *mockModel3HW) Write32(off, val uint32) error {
	switch off {
	case cg.FesDe25Model3LoaderAddrOffset:
		m.addr = val
	case cg.FesDe25Model3LoaderDataNoincOffset, cg.FesDe25Model3LoaderDataOffset:
		if m.addr&cg.FesDe25Model3LoaderRegPageBit != 0 {
			reg := m.addr & ^cg.FesDe25Model3LoaderRegPageBit
			switch reg {
			case cg.FesDe25Model3LoaderCmdOffset:
				switch val {
				case cg.FesDe25Model3LoaderCmdStop:
					m.status &^= cg.FesDe25Model3LoaderStatusRunning
				case cg.FesDe25Model3LoaderCmdRun:
					m.status |= cg.FesDe25Model3LoaderStatusRunning
				case cg.FesDe25Model3LoaderCmdClr:
					for k := range m.bank {
						if k < cg.FesDe25Model3LoaderBackupRamOffset || k >= cg.FesDe25Model3LoaderBackupRamOffset+cg.FesDe25Model3LoaderBackupRamBytes {
							delete(m.bank, k)
						}
					}
					m.clearStatus = cg.FesDe25Model3LoaderClearStatusDone
				}
			case cg.FesDe25Model3LoaderCfgOffset:
				m.cfg = val
				if !m.step15OK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgStep15
				}
				if !m.step20OK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgStep20
				}
				if !m.step21OK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgStep21
				}
				if !m.vrom64OK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgVrom64
				}
				if !m.skiOK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgSki
				}
				if !m.dsbOK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgDsb2
				}
				if !m.dsb32mOK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgDsb232m
				}
			case cg.FesDe25Model3LoaderSecKeyOffset:
				if m.secKeyOK {
					m.secKey = val
				} else {
					m.secKey = 0
				}
			case cg.FesDe25Model3LoaderEepCtrlOffset:
				if val&0x80000000 != 0 {
					m.eeprom[val&0x3F] = uint16(m.regs[cg.FesDe25Model3LoaderEepDataOffset] & 0xFFFF)
				} else {
					m.regs[reg] = val
				}
			default:
				m.regs[reg] = val
			}
			return nil
		}
		m.bank[m.addr] = val
		if off == cg.FesDe25Model3LoaderDataOffset {
			m.addr += 4
		}
	}
	return nil
}

func TestEncodeInputAllModes(t *testing.T) {
	// VF3: preserves DSW, maps P1/P2 active-low.
	w := EncodeInput(cg.FesDe25Model3LoaderInputModeVf3, 0xAAFFFFFF, 0x80808080, 0x80808080, 0x10|0x80|0x40, 0x20|InputX, 0, 0, 1)
	if w.SysP1>>24 != 0xAA || (w.SysP1&0x11) != 0 || ((w.SysP1>>8)&0x01) != 0 || ((w.SysP1>>16)&0x06) != 0 {
		t.Fatalf("VF3 encode mismatch: %#x", w.SysP1)
	}
	// Bass active-high vs BassUpright active-low + stick/reel.
	b := EncodeInput(cg.FesDe25Model3LoaderInputModeBass, model3.BassInitSysP1, model3.BassInitAdcLo, 0x80808080, 0x10|InputR, 0, 64, -64, 1)
	if (b.SysP1>>8)&0x10 == 0 || (b.AdcLo>>24) != 0xFF || byte(b.AdcLo>>8) != 192 || byte(b.AdcLo) != 64 {
		t.Fatalf("Bass encode mismatch: %+v", b)
	}
	bu := EncodeInput(cg.FesDe25Model3LoaderInputModeBassUpright, model3.BassUprightInitSysP1, model3.BassInitAdcLo, 0x80808080, 0x10|0x20, 0, 0, 0, 1)
	if (bu.SysP1>>8)&0x03 != 0 {
		t.Fatalf("BassUpright encode mismatch: %#x", bu.SysP1)
	}
	// Soccer P1/P2.
	sc := EncodeInput(cg.FesDe25Model3LoaderInputModeSoccer, model3.VS2InitSysP1, 0x80808080, 0x80808080, InputX|0x10, 0x20|0x80, 0, 0, 1)
	if ((sc.SysP1>>8)&0x05) != 0 || ((sc.SysP1>>16)&0x02) != 0 || (sc.SysP1&0x20) != 0 {
		t.Fatalf("Soccer encode mismatch: %#x", sc.SysP1)
	}
	// VehicleShift4 gears 1..4 and Neutral (0).
	for _, tc := range []struct {
		gear uint8
		want byte
	}{{0, 0x70}, {1, 0x20}, {2, 0x10}, {3, 0x60}, {4, 0x50}} {
		vw := EncodeInput(cg.FesDe25Model3LoaderInputModeVehicleShift4, model3.VehicleShift4InitSysP1, model3.VehicleInitAdcLo, 0x80808080, 0x10, 0, 0, 0, tc.gear)
		if got := byte((vw.SysP1 >> 8) & 0x70); got != tc.want {
			t.Fatalf("gear %d got shifter bits %#x want %#x", tc.gear, got, tc.want)
		}
		if byte(vw.AdcLo>>8) != 0xFF {
			t.Fatalf("expected full throttle on A: %#x", vw.AdcLo)
		}
	}
	// VehicleShiftUpDown.
	vu := EncodeInput(cg.FesDe25Model3LoaderInputModeVehicleShiftUpDown, model3.VehicleShiftUpDownInitSysP1, model3.VehicleInitAdcLo, 0x80808080, InputR|0x20, 0, 0, 0, 1)
	if byte((vu.SysP1>>8)&0x70) != 0x20 || byte(vu.AdcLo>>16) != 0xFF {
		t.Fatalf("ShiftUpDown encode mismatch: %+v", vu)
	}
	// AnalogGun (mode 6): ch0=P1 X, ch1=P1 Y, ch2=P2 X, ch3=P2 Y.
	ag := EncodeInput(cg.FesDe25Model3LoaderInputModeAnalogGun, model3.AnalogGunInitSysP1, model3.AnalogGunInitAdcLo, 0x80808080, 0x40|0x80|InputR, 0x40|0x80|InputL|0x01|0x04, 32, -32, 1)
	if (ag.SysP1&0x33) != 0 || ((ag.SysP1>>8)&0x01) != 0 || ((ag.SysP1>>16)&0x02) != 0 ||
		byte(ag.AdcLo) != 160 || byte(ag.AdcLo>>8) != 96 || byte(ag.AdcLo>>16) != 0x00 || byte(ag.AdcLo>>24) != 0x00 {
		t.Fatalf("AnalogGun encode mismatch: %+v", ag)
	}
	// AnalogGunStd (mode 7): ch0=P1 X, ch1=P2 X, ch2=P1 Y (up=0xFF), ch3=P2 Y (up=0xFF).
	ags := EncodeInput(cg.FesDe25Model3LoaderInputModeAnalogGunStd, model3.AnalogGunInitSysP1, model3.AnalogGunInitAdcLo, 0x80808080, 0x10|0x01, 0x20|0x02|0x08, 0, 0, 1)
	if ((ags.SysP1>>8)&0x01) != 0 || ((ags.SysP1>>16)&0x02) != 0 ||
		byte(ags.AdcLo) != 0x80 || byte(ags.AdcLo>>8) != 0xFF || byte(ags.AdcLo>>16) != 0xFF || byte(ags.AdcLo>>24) != 0x00 {
		t.Fatalf("AnalogGunStd encode mismatch: %+v", ags)
	}
	agsStick := EncodeInput(cg.FesDe25Model3LoaderInputModeAnalogGunStd, model3.AnalogGunInitSysP1, model3.AnalogGunInitAdcLo, 0x80808080, 0, 0, -64, -64, 1)
	if byte(agsStick.AdcLo) != 64 || byte(agsStick.AdcLo>>16) != 191 {
		t.Fatalf("AnalogGunStd stick encode mismatch: %+v", agsStick)
	}
	// Harley (mode 8): Music(Y), View(X), ShiftUp(R/Up), ShiftDown(L/Down), rear brake chord.
	hl := EncodeInput(cg.FesDe25Model3LoaderInputModeHarley, model3.StdStep2InitSysP1, model3.VehicleInitAdcLo, 0x80808080, InputY|InputX|InputR|0x20|InputL, 0, 0, -64, 1)
	if ((hl.SysP1>>8)&0x23) != 0 || ((hl.SysP1>>8)&0x10) == 0 || byte(hl.AdcLo>>8) != 128 || byte(hl.AdcLo>>16) != 0xFF || byte(hl.AdcLo>>24) != 0xFF {
		t.Fatalf("Harley encode mismatch: %+v", hl)
	}
	hlDown := EncodeInput(cg.FesDe25Model3LoaderInputModeHarley, model3.StdStep2InitSysP1, model3.VehicleInitAdcLo, 0x80808080, 0x02|0x10, 0x20, 0, 0, 1)
	if ((hlDown.SysP1>>8)&0x10) != 0 || ((hlDown.SysP1>>8)&0x20) == 0 || byte(hlDown.AdcLo>>8) != 0xFF || byte(hlDown.AdcLo>>24) != 0xFF {
		t.Fatalf("Harley shift-down/p2-brake mismatch: %+v", hlDown)
	}
	// TwinStick (mode 9): deadzone ±48, P2 A Jump macro, P2 B Twin Turbo macro.
	tsDz := EncodeInput(cg.FesDe25Model3LoaderInputModeTwinStick, 0xFFFFFFFF, 0x80808080, 0x80808080, 0, 0, 48, -48, 1)
	if tsDz.SysP1 != 0xFFFFFFFF {
		t.Fatalf("TwinStick deadzone triggered at ±48: %#x", tsDz.SysP1)
	}
	ts := EncodeInput(cg.FesDe25Model3LoaderInputModeTwinStick, 0xFFFFFFFF, 0x80808080, 0x80808080, InputL|InputR, 0x10|0x20, -49, 49, 1)
	if ((ts.SysP1>>8)&0x93) != 0 || ((ts.SysP1>>16)&0x43) != 0 {
		t.Fatalf("TwinStick macro/stick mismatch: %#x", ts.SysP1)
	}
	// Ski (mode 10): inverted X axis, upper 16 bits preserved.
	sk := EncodeInput(cg.FesDe25Model3LoaderInputModeSki, model3.StdStep2InitSysP1, 0x12348080, 0x80808080, InputL|InputX|InputY|InputR, 0, 64, -64, 1)
	if (sk.SysP1&0xE0) != 0 || ((sk.SysP1>>8)&0x01) != 0 || byte(sk.AdcLo) != 64 || byte(sk.AdcLo>>8) != 63 || (sk.AdcLo>>16) != 0x1234 {
		t.Fatalf("Ski encode mismatch: %+v", sk)
	}
	skDpad := EncodeInput(cg.FesDe25Model3LoaderInputModeSki, model3.StdStep2InitSysP1, 0xABCD8080, 0x80808080, 0x04|0x02, 0, 0, 0, 1)
	if byte(skDpad.AdcLo) != 0xFF || byte(skDpad.AdcLo>>8) != 0xFF || (skDpad.AdcLo>>16) != 0xABCD {
		t.Fatalf("Ski dpad mismatch: %+v", skDpad)
	}
	// MagTruck (mode 11): P1/P2 pedals + inverted levers, upper 16 bits preserved.
	mt := EncodeInput(cg.FesDe25Model3LoaderInputModeMagTruck, 0xFFFFFFFF, 0x55AA8080, 0x80808080, InputR, 0x10|0x01, 0, -64, 1)
	if ((mt.SysP1>>8)&0x01) != 0 || ((mt.SysP1>>16)&0x01) != 0 || byte(mt.AdcLo) != 191 || byte(mt.AdcLo>>8) != 0xFF || (mt.AdcLo>>16) != 0x55AA {
		t.Fatalf("MagTruck encode mismatch: %+v", mt)
	}
	// AnalogJoystick (mode 12): Star Wars Trilogy.
	aj := EncodeInput(cg.FesDe25Model3LoaderInputModeAnalogJoystick, 0xFFFFFFFF, 0xDEAD8080, 0x80808080, InputX|InputY|InputR|0x10, 0, -64, 64, 1)
	if ((aj.SysP1>>8)&0x33) != 0 || byte(aj.AdcLo) != 192 || byte(aj.AdcLo>>8) != 64 || (aj.AdcLo>>16) != 0xDEAD {
		t.Fatalf("AnalogJoystick encode mismatch: %+v", aj)
	}
}

func buildTestImage(hdr model3.Header, payload []byte) []byte {
	hbytes, err := model3.EncodeHeader(hdr)
	if err != nil {
		panic(err)
	}
	return append(hbytes, payload...)
}

func TestLoaderLifecycleMirrorsAndPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	payload := make([]byte, 8192)
	for i := range payload {
		payload[i] = byte(i*7 + 3)
	}
	hdr := model3.Header{
		Version:   model3.Version,
		InputMode: model3.InputModeVehicleShift4,
		Stepping:  model3.Stepping15,
		InitSysP1: model3.VehicleShift4InitSysP1,
		InitSysB1: model3.DefaultSysB1,
		InitAdcLo: model3.VehicleInitAdcLo,
		InitAdcHi: model3.DefaultAdcHi,
		Regions: []model3.Region{
			{BankBOffset: model3.BankBSoundSamplesOffset, ByteLen: uint32(len(payload)), MirrorOffset: model3.BankBSoundSamplesMirror},
		},
	}
	img := buildTestImage(hdr, payload)

	// Unsupported Step 1.5 rejected cleanly.
	hwNo15 := newMockModel3HW(false)
	loaderNo15 := New(hwNo15.batch, nil)
	if err := loaderNo15.LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), "Step 1.5") {
		t.Fatalf("expected Step 1.5 rejection, got %v", err)
	}

	// Unsupported stepping, unknown input mode, and out-of-bounds/unaligned spans rejected before any MMIO writes.
	for _, tc := range []struct {
		name string
		mod  func(*model3.Header)
		want string
	}{
		{"bad_stepping", func(h *model3.Header) { h.Stepping = 99 }, "stepping 99"},
		{"bad_input_mode", func(h *model3.Header) { h.InputMode = cg.FesDe25Model3LoaderInputModeAnalogJoystick + 1 }, "input mode 13"},
		{"out_of_bounds", func(h *model3.Header) {
			h.Regions = append(h.Regions, model3.Region{BankBOffset: 0x18000000, ByteLen: uint32(len(payload))})
		}, "out of bounds"},
		{"unaligned_span", func(h *model3.Header) {
			h.Regions = append(h.Regions, model3.Region{BankBOffset: model3.BankBSoundSamplesOffset + 2, ByteLen: uint32(len(payload))})
		}, "unaligned"},
	} {
		badHdr := hdr
		tc.mod(&badHdr)
		if err := ValidateHeader(badHdr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s ValidateHeader got %v, want substring %q", tc.name, err, tc.want)
		}
		hwBad := newMockModel3HW(true)
		loaderBad := New(hwBad.batch, nil)
		// ValidateHeader runs inside LoadImage after size check.
		badSize := int64(model3.HeaderSize) + badHdr.PayloadSize()
		if err := loaderBad.LoadImage(ctx, badHdr, bytes.NewReader(img), badSize, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s LoadImage got %v, want substring %q", tc.name, err, tc.want)
		}
		if len(hwBad.regs) != 0 || hwBad.cfg != 0 {
			t.Fatalf("%s touched MMIO before rejecting: regs=%v cfg=%#x", tc.name, hwBad.regs, hwBad.cfg)
		}
	}

	// Readback mismatch rejected.
	hwCorrupt := newMockModel3HW(true)
	hwCorrupt.corruptRead = true
	loaderCorrupt := New(hwCorrupt.batch, nil)
	if err := loaderCorrupt.LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), "readback mismatch") {
		t.Fatalf("expected readback mismatch, got %v", err)
	}

	// Full Step 1.5 lifecycle with Backup RAM + EEPROM restore, shifting, and save.
	hw := newMockModel3HW(true)
	var savedIn Persistence
	savedIn.HasBackupRAM = true
	savedIn.BackupRAM[0] = 0x5A
	savedIn.BackupRAM[len(savedIn.BackupRAM)-1] = 0xA5
	savedIn.HasEEPROM = true
	savedIn.EEPROM[0] = 0x1234
	savedIn.EEPROM[63] = 0xABCD

	loader := New(hw.batch, nil)
	if err := loader.LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), &savedIn); err != nil {
		t.Fatalf("LoadImage: %v", err)
	}
	// Verify region and mirror written identically.
	for _, base := range []uint32{model3.BankBSoundSamplesOffset, model3.BankBSoundSamplesMirror} {
		if got := hw.bank[base]; got != binary.LittleEndian.Uint32(payload[:4]) {
			t.Fatalf("bank[%#x]=%#x want %#x", base, got, binary.LittleEndian.Uint32(payload[:4]))
		}
		if got := hw.bank[base+uint32(len(payload))-4]; got != binary.LittleEndian.Uint32(payload[len(payload)-4:]) {
			t.Fatalf("bank end[%#x]=%#x mismatch", base, got)
		}
	}
	// Release exec_hold and start guest.
	hw.mu.Lock()
	hw.bridgeStatus &^= cg.FesDe25Model3LoaderBridgeStatusExecHold
	hw.mu.Unlock()
	if err := loader.StartGuest(ctx, &savedIn); err != nil {
		t.Fatalf("StartGuest: %v", err)
	}
	if hw.eeprom[0] != 0x1234 || hw.eeprom[63] != 0xABCD {
		t.Fatalf("EEPROM preload failed: [0]=%#x [63]=%#x", hw.eeprom[0], hw.eeprom[63])
	}

	// VehicleShift4: shift up 1 -> 2, then L+R neutral chord, and reject port 2.
	if err := loader.ApplyController(0, InputR, [2]int8{32, -32}); err != nil {
		t.Fatalf("ApplyController shift up: %v", err)
	}
	if got := byte((hw.regs[cg.FesDe25Model3LoaderInputSysP1Offset] >> 8) & 0x70); got != 0x10 {
		t.Fatalf("expected gear 2 shifter bits 0x10, got %#x", got)
	}
	if err := loader.ApplyController(0, InputL|InputR, [2]int8{}); err != nil {
		t.Fatalf("ApplyController neutral: %v", err)
	}
	if got := byte((hw.regs[cg.FesDe25Model3LoaderInputSysP1Offset] >> 8) & 0x70); got != 0x70 {
		t.Fatalf("expected neutral shifter bits 0x70, got %#x", got)
	}
	if err := loader.ApplyController(2, 0x10, [2]int8{}); err == nil {
		t.Fatal("expected unsupported port 2 error")
	}

	// Mutate EEPROM + Backup RAM and StopAndSave.
	hw.eeprom[7] = 0x7777
	hw.bank[cg.FesDe25Model3LoaderBackupRamOffset+4] = 0xCAFEBABE
	savedOut, err := loader.StopAndSave(ctx, true)
	if err != nil {
		t.Fatalf("StopAndSave: %v", err)
	}
	if savedOut == nil || !savedOut.HasEEPROM || !savedOut.HasBackupRAM {
		t.Fatalf("expected both EEPROM and Backup RAM saved: %+v", savedOut != nil)
	}
	if savedOut.EEPROM[7] != 0x7777 || binary.LittleEndian.Uint32(savedOut.BackupRAM[4:8]) != 0xCAFEBABE {
		t.Fatalf("StopAndSave captured wrong values: eep7=%#x bram4=%#x", savedOut.EEPROM[7], binary.LittleEndian.Uint32(savedOut.BackupRAM[4:8]))
	}
}

func TestLoaderStep15DSB1(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	prg := make([]byte, 4096)
	mpeg := make([]byte, 4096)
	for i := range prg {
		prg[i] = byte(i*3 + 1)
		mpeg[i] = byte(i*5 + 2)
	}
	hdr := model3.Header{
		Version:   model3.Version,
		InputMode: model3.InputModeVehicleShift4,
		Stepping:  model3.Stepping15,
		InitSysP1: model3.VehicleShift4InitSysP1,
		InitSysB1: model3.DefaultSysB1,
		InitAdcLo: model3.VehicleInitAdcLo,
		InitAdcHi: model3.DefaultAdcHi,
		Regions: []model3.Region{
			{BankBOffset: model3.BankBDsb2PrgOffset, ByteLen: uint32(len(prg))},
			{BankBOffset: model3.BankBDsb2MpegOffset, ByteLen: uint32(len(mpeg))},
		},
	}
	img := buildTestImage(hdr, append(append([]byte(nil), prg...), mpeg...))

	// Reject cleanly if the loaded core does not latch CfgDsb2.
	hwNoDsb := newMockModel3HW(true)
	hwNoDsb.dsbOK = false
	if err := New(hwNoDsb.batch, nil).LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), "DSB2 MPEG") {
		t.Fatalf("expected DSB2 rejection, got %v", err)
	}

	// Stage both DSB1 spans and latch CfgStep15 | CfgDsb2.
	hw := newMockModel3HW(true)
	if err := New(hw.batch, nil).LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err != nil {
		t.Fatalf("LoadImage DSB1: %v", err)
	}
	wantCfg := cg.FesDe25Model3LoaderCfgStep15 | cg.FesDe25Model3LoaderCfgDsb2
	if hw.cfg != wantCfg {
		t.Fatalf("cfg = %#x, want %#x", hw.cfg, wantCfg)
	}
	if got := hw.bank[model3.BankBDsb2PrgOffset]; got != binary.LittleEndian.Uint32(prg[:4]) {
		t.Fatalf("DSB1 prg word0 = %#x, want %#x", got, binary.LittleEndian.Uint32(prg[:4]))
	}
	if got := hw.bank[model3.BankBDsb2MpegOffset]; got != binary.LittleEndian.Uint32(mpeg[:4]) {
		t.Fatalf("DSB1 mpeg word0 = %#x, want %#x", got, binary.LittleEndian.Uint32(mpeg[:4]))
	}
}

func TestLoaderStep2ParityAndCapabilityReadback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chunk := make([]byte, 4096)
	for i := range chunk {
		chunk[i] = byte(i*9 + 7)
	}
	hdr := model3.Header{
		Version:       model3.Version,
		InputMode:     model3.InputModeSki,
		Stepping:      model3.Stepping21,
		EncryptionKey: 0x29222AC8,
		InitSysP1:     model3.StdStep2InitSysP1,
		InitSysB1:     model3.DefaultSysB1,
		InitAdcLo:     model3.DefaultAdcLo,
		InitAdcHi:     model3.DefaultAdcHi,
		Regions: []model3.Region{
			{BankBOffset: model3.BankBVromHiOffset, ByteLen: uint32(len(chunk))},
			{BankBOffset: model3.BankBDsb2PrgOffset, ByteLen: uint32(len(chunk))},
			{BankBOffset: model3.BankBDsb2MpegOffset + 0x01000000, ByteLen: uint32(len(chunk))},
		},
	}
	payload := make([]byte, 0, len(chunk)*3)
	payload = append(payload, chunk...)
	payload = append(payload, chunk...)
	payload = append(payload, chunk...)
	img := buildTestImage(hdr, payload)

	// Verify readback failure for every capability bit + SEC_KEY.
	for _, tc := range []struct {
		name string
		mod  func(*mockModel3HW)
		want string
	}{
		{"no_dsb2_32m", func(m *mockModel3HW) { m.dsb32mOK = false }, "32 MiB DSB2 MPEG"},
		{"no_dsb2", func(m *mockModel3HW) { m.dsbOK = false }, "DSB2 MPEG"},
		{"no_vrom64", func(m *mockModel3HW) { m.vrom64OK = false }, "64 MiB VROM"},
		{"no_ski", func(m *mockModel3HW) { m.skiOK = false }, "Ski Champ drive board"},
		{"no_step21", func(m *mockModel3HW) { m.step21OK = false }, "Step 2.1"},
		{"no_seckey", func(m *mockModel3HW) { m.secKeyOK = false }, "315-5881 security board"},
	} {
		hw := newMockModel3HW(true)
		tc.mod(hw)
		if err := New(hw.batch, nil).LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s got %v, want substring %q", tc.name, err, tc.want)
		}
	}

	// Step 2.0 capability readback failure.
	hdr20 := hdr
	hdr20.Stepping = model3.Stepping20
	hwNo20 := newMockModel3HW(true)
	hwNo20.step20OK = false
	if err := New(hwNo20.batch, nil).LoadImage(ctx, hdr20, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), "Step 2.0") {
		t.Fatalf("no_step20 got %v", err)
	}

	// Full Step 2.1 + Vrom64 + Ski + DSB2 32 MiB + 315-5881 Security RAM zeroing.
	hw := newMockModel3HW(true)
	hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset] = 0xDEADBEEF
	hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset+cg.FesDe25Model3LoaderSecurityRamBytes-4] = 0xCAFEBABE
	if err := New(hw.batch, nil).LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err != nil {
		t.Fatalf("LoadImage Step 2.1 full: %v", err)
	}
	wantCfg := cg.FesDe25Model3LoaderCfgStep21 | cg.FesDe25Model3LoaderCfgVrom64 | cg.FesDe25Model3LoaderCfgSki | cg.FesDe25Model3LoaderCfgDsb2 | cg.FesDe25Model3LoaderCfgDsb232m
	if hw.cfg != wantCfg {
		t.Fatalf("cfg = %#x, want %#x", hw.cfg, wantCfg)
	}
	if hw.secKey != hdr.EncryptionKey {
		t.Fatalf("secKey = %#x, want %#x", hw.secKey, hdr.EncryptionKey)
	}
	if got := hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset]; got != 0 {
		t.Fatalf("Security RAM start not zeroed: %#x", got)
	}
	if got := hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset+cg.FesDe25Model3LoaderSecurityRamBytes-4]; got != 0 {
		t.Fatalf("Security RAM end not zeroed: %#x", got)
	}
	if got := hw.bank[model3.BankBVromHiOffset]; got != binary.LittleEndian.Uint32(chunk[:4]) {
		t.Fatalf("VromHi word0 = %#x, want %#x", got, binary.LittleEndian.Uint32(chunk[:4]))
	}
	if got := hw.bank[model3.BankBDsb2MpegOffset+0x01000000]; got != binary.LittleEndian.Uint32(chunk[:4]) {
		t.Fatalf("DSB2 bank1 word0 = %#x, want %#x", got, binary.LittleEndian.Uint32(chunk[:4]))
	}
}
