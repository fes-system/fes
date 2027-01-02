// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

func buildTestNTRCard(t *testing.T, extraTail int) []byte {
	t.Helper()
	size := 512 + 64 + 64 + extraTail
	rom := make([]byte, size)
	// ARM9 at 0x200 -> 0x02000000 (64 B)
	binary.LittleEndian.PutUint32(rom[0x20:], 0x200)
	binary.LittleEndian.PutUint32(rom[0x24:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x28:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x2c:], 64)
	// ARM7 at 0x240 -> 0x037ff000 (64 B, spanning into 0x03800000)
	binary.LittleEndian.PutUint32(rom[0x30:], 0x240)
	binary.LittleEndian.PutUint32(rom[0x34:], 0x037fffe0)
	binary.LittleEndian.PutUint32(rom[0x38:], 0x037fffe0)
	binary.LittleEndian.PutUint32(rom[0x3c:], 64)
	rom[0x14] = 6 // 8 MiB
	for i := 512; i < size; i++ {
		rom[i] = byte(i*7 + 3)
	}
	return rom
}

func makeCRCUserSettings(dst []byte, counter uint16) {
	binary.LittleEndian.PutUint32(dst[0x58:], 0x01000100) // adcX1, adcY1
	binary.LittleEndian.PutUint32(dst[0x5c:], 0x0ee40101) // px1=1,py1=1,adcX2=0xee4
	binary.LittleEndian.PutUint32(dst[0x60:], 0xbfff0e5c) // adcY2=0xe5c,px2=255,py2=191
	dst[0x64] = 1
	var crc uint16 = 0xffff
	for i := 0; i < 0x70; i++ {
		crc ^= uint16(dst[i])
		for b := 0; b < 8; b++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xa001
			} else {
				crc >>= 1
			}
		}
	}
	binary.LittleEndian.PutUint32(dst[0x70:], uint32(counter)|(uint32(crc)<<16))
}

type mockNDSHW struct {
	id         uint32
	version    uint32
	status     uint32
	session    uint32
	cardBytes  uint32
	media      uint32
	progress   uint32
	cursor     uint32
	keys       uint32
	touch      uint32
	mic        uint32
	rtcLow     uint32
	rtcHigh    uint32
	mem        map[uint32]uint32
	corruptAt  uint32
	corruptHit bool
}

func newMockNDSHW() *mockNDSHW {
	return &mockNDSHW{
		id:      cg.FesDe25NdsLoaderId,
		version: cg.FesDe25NdsLoaderVersion,
		status:  statusReady,
		session: sessionIdle,
		mem:     map[uint32]uint32{},
	}
}

func (m *mockNDSHW) Read32(off uint32) (uint32, error) {
	switch off {
	case cg.FesDe25NdsLoaderIdOffset:
		return m.id, nil
	case cg.FesDe25NdsLoaderVersionOffset:
		return m.version, nil
	case cg.FesDe25NdsLoaderStatusOffset:
		return m.status, nil
	case cg.FesDe25NdsLoaderSessionStatusOffset:
		return m.session, nil
	case cg.FesDe25NdsLoaderCardBytesOffset:
		return m.cardBytes, nil
	case cg.FesDe25NdsLoaderMediaOffset:
		return m.media, nil
	case cg.FesDe25NdsLoaderProgressOffset:
		return m.progress, nil
	case cg.FesDe25NdsLoaderCursorOffset:
		return m.cursor, nil
	case cg.FesDe25NdsLoaderDataOffset:
		addr := m.cursor
		m.cursor += 4
		v := m.mem[addr]
		if m.corruptAt != 0 && addr == m.corruptAt && !m.corruptHit {
			m.corruptHit = true
			v ^= 0x1
		}
		return v, nil
	default:
		return 0, nil
	}
}

func (m *mockNDSHW) Write32(off, val uint32) error {
	switch off {
	case cg.FesDe25NdsLoaderCardBytesOffset:
		m.cardBytes = val
	case cg.FesDe25NdsLoaderMediaOffset:
		m.media = val
	case cg.FesDe25NdsLoaderCursorOffset:
		m.cursor = val
	case cg.FesDe25NdsLoaderDataOffset:
		addr := m.cursor
		m.mem[addr] = val
		m.cursor += 4
		if addr >= cg.FesDe25NdsLoaderCardBase && addr < cg.FesDe25NdsLoaderCardBase+m.cardBytes {
			end := addr - cg.FesDe25NdsLoaderCardBase + 4
			if end > m.cardBytes {
				end = m.cardBytes
			}
			if end > m.progress {
				m.progress = end
			}
			if m.progress == m.cardBytes {
				m.status = statusStaged
			}
		}
	case cg.FesDe25NdsLoaderCmdOffset:
		switch val {
		case cg.FesDe25NdsLoaderCmdLoad:
			m.status = statusStaging
			m.progress = 0
		case cg.FesDe25NdsLoaderCmdRun:
			m.status = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusRunning
			m.session = cg.FesDe25NdsLoaderSessionGrantValid | cg.FesDe25NdsLoaderSessionRunning
		case cg.FesDe25NdsLoaderCmdStop:
			m.status = statusReady
			m.session = sessionIdle
		}
	case cg.FesDe25NdsLoaderKeysOffset:
		m.keys = val
	case cg.FesDe25NdsLoaderTouchOffset:
		m.touch = val
	case cg.FesDe25NdsLoaderMicOffset:
		m.mic = val
	case cg.FesDe25NdsLoaderRtcLowOffset:
		m.rtcLow = val
	case cg.FesDe25NdsLoaderRtcHighOffset:
		m.rtcHigh = val
	}
	return nil
}

func TestTouchPixel(t *testing.T) {
	if _, _, ok := TouchPixel(StackedRect, 400, 359); ok {
		t.Fatal("top LCD must not accept touch")
	}
	px, py, ok := TouchPixel(StackedRect, 400, 360)
	if !ok || px != 0 || py != 0 {
		t.Fatalf("stacked origin = (%d,%d,%v)", px, py, ok)
	}
	px, py, ok = TouchPixel(StackedRect, 879, 719)
	if !ok || px != 255 || py != 191 {
		t.Fatalf("stacked bottom-right = (%d,%d,%v)", px, py, ok)
	}
	if _, _, ok := TouchPixel(SideBySideRect, 639, 300); ok {
		t.Fatal("left panel must not accept touch")
	}
	px, py, ok = TouchPixel(SideBySideRect, 640, 180)
	if !ok || px != 0 || py != 0 {
		t.Fatalf("side-by-side origin = (%d,%d,%v)", px, py, ok)
	}
	if _, _, ok := TouchPixel(image.Rect(0, 0, 1280, 720), 640, 360); ok {
		t.Fatal("unknown picture rect must reject touch")
	}
}

func TestValidateHeaderAndFirmwareProfile(t *testing.T) {
	card := buildTestNTRCard(t, 0)
	if err := ValidateHeader(card, int64(len(card))); err != nil {
		t.Fatalf("ValidateHeader valid: %v", err)
	}
	bad := append([]byte(nil), card...)
	binary.LittleEndian.PutUint32(bad[0x28:], 0x03800000) // ARM9 in WRAM rejected
	if err := ValidateHeader(bad, int64(len(bad))); err == nil {
		t.Fatal("expected ARM9 WRAM rejection")
	}

	fw := make([]byte, cg.FesDe25NdsLoaderFirmwareBytes)
	binary.LittleEndian.PutUint32(fw[0x20:], 0x3fe00/8)
	makeCRCUserSettings(fw[0x3fe00:0x3fe74], 5)
	fw[0x3ff00] = 0x07 // Newer slot wins
	makeCRCUserSettings(fw[0x3ff00:0x3ff74], 6)
	img, err := BuildBootImage(bytes.NewReader(card), int64(len(card)), fw, nil, nil)
	if err != nil {
		t.Fatalf("BuildBootImage with firmware: %v", err)
	}
	if img.RAM[0x3ffc80] != 0x07 {
		t.Fatalf("expected newer firmware profile slot, got %#x", img.RAM[0x3ffc80])
	}
}

func TestStageInputRTCAndStopSave(t *testing.T) {
	ctx := context.Background()
	card := buildTestNTRCard(t, 3) // Trimmed non-4-byte tail
	hw := newMockNDSHW()
	fixedNow := time.Date(2026, time.December, 30, 14, 25, 36, 0, time.UTC)
	kicks := 0
	loader := New(func(use func(IO) error) error { return use(hw) }, func() { kicks++ }, func() time.Time { return fixedNow })

	// 1. Direct boot with trimmed tail & 512B backup.
	if err := loader.LoadImage(ctx, bytes.NewReader(card), int64(len(card)), 512, nil, nil, nil, nil); err != nil {
		t.Fatalf("LoadImage: %v", err)
	}
	if kicks == 0 {
		t.Fatal("expected watchdog kicks during staging")
	}
	wantLow := uint32((3 << 24) | (0x14 << 16) | (0x25 << 8) | 0x36) // Wed
	wantHigh := uint32((0x26 << 16) | (0x12 << 8) | 0x30)
	if hw.rtcLow != wantLow || hw.rtcHigh != wantHigh {
		t.Fatalf("RTC = (%#x,%#x) want (%#x,%#x)", hw.rtcLow, hw.rtcHigh, wantLow, wantHigh)
	}
	hw.session |= cg.FesDe25NdsLoaderSessionGrantValid
	if err := loader.StartGuest(ctx); err != nil {
		t.Fatalf("StartGuest: %v", err)
	}
	// Protocol 2 Up(bit0) on P1 + R(bit11) on P2 -> NDS bit6 | bit8
	if err := loader.ApplyController(0, 1<<0); err != nil {
		t.Fatal(err)
	}
	if err := loader.ApplyController(1, 1<<11); err != nil {
		t.Fatal(err)
	}
	if hw.keys != ((1 << 6) | (1 << 8)) {
		t.Fatalf("keys = %#x want %#x", hw.keys, (1<<6)|(1<<8))
	}
	// Pad A, B, X, Y (bottom, right, left, top) -> DS B, A, Y, X.
	if err := loader.ApplyController(1, 0); err != nil {
		t.Fatal(err)
	}
	for bit, want := range map[int]uint32{4: 1 << 1, 5: 1 << 0, 8: 1 << 11, 9: 1 << 10} {
		if err := loader.ApplyController(0, 1<<bit); err != nil {
			t.Fatal(err)
		}
		if hw.keys != want {
			t.Fatalf("pad bit %d: keys = %#x want %#x", bit, hw.keys, want)
		}
	}
	if err := loader.SetTouch(10, 20, true); err != nil {
		t.Fatal(err)
	}
	if hw.touch&cg.FesDe25NdsLoaderPenDown == 0 {
		t.Fatalf("expected pen down bit, got %#x", hw.touch)
	}
	if err := loader.SetTouch(0, 0, false); err != nil {
		t.Fatal(err)
	}
	if hw.touch != 0 {
		t.Fatalf("expected pen release 0, got %#x", hw.touch)
	}

	// Untouched 0xFF first boot must suppress persistence write.
	if b, changed, err := loader.StopAndSave(ctx, true); err != nil || changed || b != nil {
		t.Fatalf("untouched StopAndSave = (len=%d changed=%v err=%v), want no write", len(b), changed, err)
	}

	// 2. Modified backup must be captured on StopAndSave.
	if err := loader.LoadImage(ctx, bytes.NewReader(card), int64(len(card)), 512, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	hw.session |= cg.FesDe25NdsLoaderSessionGrantValid
	if err := loader.StartGuest(ctx); err != nil {
		t.Fatal(err)
	}
	hw.mem[cg.FesDe25NdsLoaderSaveBase] = 0x12345678
	b, changed, err := loader.StopAndSave(ctx, true)
	if err != nil || !changed || binary.LittleEndian.Uint32(b[:4]) != 0x12345678 {
		t.Fatalf("modified StopAndSave = (changed=%v err=%v)", changed, err)
	}

	// 3. Readback mismatch fails LoadImage.
	hw.corruptAt = cg.FesDe25NdsLoaderRamBase
	if err := loader.LoadImage(ctx, bytes.NewReader(card), int64(len(card)), 512, nil, nil, nil, nil); err == nil {
		t.Fatal("expected readback mismatch error")
	}
}
