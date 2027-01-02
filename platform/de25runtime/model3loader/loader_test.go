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
	dsbOK        bool
	corruptRead  bool
	bridgeStatus uint32
	status       uint32
	cfg          uint32
	clearStatus  uint32
	regs         map[uint32]uint32
	bank         map[uint32]uint32
	eeprom       [cg.FesDe25Model3LoaderEepromWords]uint16
}

func newMockModel3HW(step15OK bool) *mockModel3HW {
	return &mockModel3HW{
		step15OK:     step15OK,
		dsbOK:        true,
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
				if !m.dsbOK {
					m.cfg &^= cg.FesDe25Model3LoaderCfgDsb2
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

	// Unsupported steppings, encrypted streams, and AnalogGun input mode rejected before any MMIO writes.
	for _, tc := range []struct {
		name string
		mod  func(*model3.Header)
		want string
	}{
		{"step20", func(h *model3.Header) { h.Stepping = model3.Stepping20 }, "stepping 2"},
		{"step21", func(h *model3.Header) { h.Stepping = model3.Stepping21 }, "stepping 3"},
		{"encrypted", func(h *model3.Header) { h.EncryptionKey = 0x29222ac8 }, "encrypted"},
		{"analog_gun", func(h *model3.Header) { h.InputMode = model3.InputModeAnalogGun }, "input mode 6"},
		{"ski", func(h *model3.Header) { h.InputMode = model3.InputModeSki }, "input mode 10"},
		{"vrom64", func(h *model3.Header) {
			h.Regions = append(h.Regions, model3.Region{BankBOffset: model3.BankBVromHiOffset, ByteLen: uint32(len(payload))})
		}, "64 MiB VROM"},
		{"dsb2_prg_step10", func(h *model3.Header) {
			h.Stepping = model3.Stepping10
			h.Regions = append(h.Regions, model3.Region{BankBOffset: model3.BankBDsb2PrgOffset, ByteLen: uint32(len(payload))})
		}, "DSB2 MPEG"},
		{"dsb2_mpeg_step10", func(h *model3.Header) {
			h.Stepping = model3.Stepping10
			h.Regions = append(h.Regions, model3.Region{BankBOffset: model3.BankBDsb2MpegOffset, ByteLen: uint32(len(payload))})
		}, "DSB2 MPEG"},
		{"dsb2_mpeg_32m", func(h *model3.Header) {
			h.Regions = append(h.Regions, model3.Region{BankBOffset: model3.BankBDsb2MpegOffset, ByteLen: model3.BankBDsb2MpegMaxSize})
		}, "DSB2 MPEG"},
	} {
		badHdr := hdr
		tc.mod(&badHdr)
		var badImg []byte
		if tc.name == "vrom64" || tc.name == "dsb2_prg_step10" || tc.name == "dsb2_mpeg_step10" {
			extra := append(append([]byte(nil), payload...), payload...)
			badImg = buildTestImage(badHdr, extra)
		} else if tc.name == "dsb2_mpeg_32m" {
			// ValidateHeader rejects before reading the full payload; avoid allocating 32 MiB.
			badImg = append([]byte(nil), payload...)
			if err := ValidateHeader(badHdr); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s ValidateHeader got %v, want substring %q", tc.name, err, tc.want)
			}
			continue
		} else {
			badImg = buildTestImage(badHdr, payload)
		}
		if err := ValidateHeader(badHdr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s ValidateHeader got %v, want substring %q", tc.name, err, tc.want)
		}
		hwBad := newMockModel3HW(true)
		loaderBad := New(hwBad.batch, nil)
		if err := loaderBad.LoadImage(ctx, badHdr, bytes.NewReader(badImg), int64(len(badImg)), nil); err == nil || !strings.Contains(err.Error(), tc.want) {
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
	if err := New(hwNoDsb.batch, nil).LoadImage(ctx, hdr, bytes.NewReader(img), int64(len(img)), nil); err == nil || !strings.Contains(err.Error(), "DSB1 MPEG") {
		t.Fatalf("expected DSB1 rejection, got %v", err)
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
