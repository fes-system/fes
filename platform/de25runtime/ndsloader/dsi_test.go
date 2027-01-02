// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"strings"
	"testing"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

func syntheticDSiROM(t *testing.T, testTitle bool, arm9i, arm7i, initialSave []byte) []byte {
	t.Helper()
	rom := make([]byte, 0x2000+len(arm9i)+len(arm7i)+len(initialSave))
	// Base ARM9 (0x02000000) and ARM7 (0x02380000) in low main RAM.
	rom[0x12] = 2
	rom[0x1c] = 1
	binary.LittleEndian.PutUint32(rom[0x20:], 0x1000)
	binary.LittleEndian.PutUint32(rom[0x24:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x28:], 0x02000000)
	binary.LittleEndian.PutUint32(rom[0x2c:], 0x100)
	binary.LittleEndian.PutUint32(rom[0x30:], 0x1100)
	binary.LittleEndian.PutUint32(rom[0x34:], 0x02380000)
	binary.LittleEndian.PutUint32(rom[0x38:], 0x02380000)
	binary.LittleEndian.PutUint32(rom[0x3c:], 0x100)

	// Map WRAM-A slot 0 to ARM9 at 0x03000000..0x03010000.
	rom[0x180] = 0x80 // enabled, owner=ARM9, offset=0
	binary.LittleEndian.PutUint32(rom[0x194:], 0x00010000)

	// ARM9i at 0x02400000 (extended main RAM) and ARM7i at 0x02410000.
	a9iOff := uint32(0x2000)
	a7iOff := a9iOff + uint32(len(arm9i))
	copy(rom[a9iOff:], arm9i)
	copy(rom[a7iOff:], arm7i)

	binary.LittleEndian.PutUint32(rom[0x1c0:], a9iOff)
	binary.LittleEndian.PutUint32(rom[0x1c8:], 0x02400000)
	binary.LittleEndian.PutUint32(rom[0x1cc:], uint32(len(arm9i)))
	binary.LittleEndian.PutUint32(rom[0x1d0:], a7iOff)
	binary.LittleEndian.PutUint32(rom[0x1d8:], 0x02410000)
	binary.LittleEndian.PutUint32(rom[0x1dc:], uint32(len(arm7i)))

	if testTitle {
		rom[0x12] = 3
		rom[0x1c] = 3
		binary.LittleEndian.PutUint32(rom[0x230:], 0x4b465345)
		binary.LittleEndian.PutUint32(rom[0x234:], 0x30004)
		binary.LittleEndian.PutUint32(rom[0x238:], uint32(len(initialSave)))
		copy(rom[0x380:0x390], "FES-CTR-TITLE-01")
		iv9 := bytes.Repeat([]byte{0x11}, 16)
		iv7 := bytes.Repeat([]byte{0x22}, 16)
		copy(rom[0x390:0x3a0], iv9)
		copy(rom[0x3a0:0x3b0], iv7)
		saveOff := a7iOff + uint32(len(arm7i))
		binary.LittleEndian.PutUint32(rom[0x3b0:], saveOff)
		copy(rom[saveOff:], initialSave)

		blk, err := aes.NewCipher([]byte("FES-CTR-TEST-001"))
		if err != nil {
			t.Fatal(err)
		}
		cipher.NewCTR(blk, iv9).XORKeyStream(rom[a9iOff:a9iOff+uint32(len(arm9i))], rom[a9iOff:a9iOff+uint32(len(arm9i))])
		cipher.NewCTR(blk, iv7).XORKeyStream(rom[a7iOff:a7iOff+uint32(len(arm7i))], rom[a7iOff:a7iOff+uint32(len(arm7i))])
	}
	return rom
}

func TestBuildBootImageDSiUnencryptedAndHandoff(t *testing.T) {
	a9i := bytes.Repeat([]byte{0x3c}, 0x200)
	a7i := bytes.Repeat([]byte{0x7a}, 0x100)
	rom := syntheticDSiROM(t, false, a9i, a7i, nil)

	img, err := BuildBootImage(bytes.NewReader(rom), int64(len(rom)), nil, nil, nil)
	if err != nil {
		t.Fatalf("BuildBootImage DSi: %v", err)
	}
	if !bytes.Equal(img.RAM[0x3ff900:0x3ff900+len(twl9)], twl9[:]) {
		t.Fatal("twl9 bootstrap missing")
	}
	if !bytes.Equal(img.RAM[0x3ffa00:0x3ffa00+len(twl7)], twl7[:]) {
		t.Fatal("twl7 bootstrap missing")
	}
	if !bytes.Equal(img.RAM[0x3ffb00:0x3ffb00+48], rom[0x180:0x180+48]) {
		t.Fatal("MBK records not copied to 0x3ffb00")
	}
	if len(img.Extended) != 3 {
		t.Fatalf("got %d extended regions, want 3", len(img.Extended))
	}
	if img.Extended[0].Offset != 0x1400000 || !bytes.Equal(img.Extended[0].Bytes, a9i) {
		t.Fatalf("ARM9i region mismatch: off=%#x len=%d", img.Extended[0].Offset, len(img.Extended[0].Bytes))
	}
	if img.Extended[1].Offset != 0x1410000 || !bytes.Equal(img.Extended[1].Bytes, a7i) {
		t.Fatalf("ARM7i region mismatch: off=%#x len=%d", img.Extended[1].Offset, len(img.Extended[1].Bytes))
	}
	rec := img.Extended[2]
	if rec.Offset != 0x1ffc000 || len(rec.Bytes) != 0x4000 || !bytes.Equal(rec.Bytes[:0x160], rom[:0x160]) {
		t.Fatalf("handoff records mismatch: off=%#x len=%d", rec.Offset, len(rec.Bytes))
	}
	if !bytes.Equal(rec.Bytes[0x3e00:0x3e00+0x160], rom[:0x160]) || readWord(rec.Bytes, 0x3c40)&0xffff != 1 {
		t.Fatal("handoff record header mirror or boot flag missing")
	}
}

func TestBuildBootImageDSiTestTitleDecryptAndPublicSave(t *testing.T) {
	a9i := bytes.Repeat([]byte{0x55}, 0x200)
	a7i := bytes.Repeat([]byte{0xaa}, 0x100)
	initSave := bytes.Repeat([]byte{0x12}, 65536)
	initSave[0] = 0xfe
	rom := syntheticDSiROM(t, true, a9i, a7i, initSave)

	img, err := BuildBootImage(bytes.NewReader(rom), int64(len(rom)), nil, nil, nil)
	if err != nil {
		t.Fatalf("BuildBootImage DSi test title: %v", err)
	}
	if !bytes.Equal(img.Extended[0].Bytes, a9i) || !bytes.Equal(img.Extended[1].Bytes, a7i) {
		t.Fatal("decrypted ARM9i/ARM7i mismatch")
	}
	if !bytes.Equal(img.InitialPublicSave, initSave) {
		t.Fatal("initial public save mismatch")
	}

	// Verify loader uses InitialPublicSave when no saved backup exists, and
	// stages extended regions after the cartridge header clear.
	var writeOrder []uint32
	cursor := uint32(0)
	ram := make(map[uint32]uint32)
	var cardBytes, media, progress uint32
	var status uint32 = statusReady
	sess := uint32(sessionIdle)
	ioFn := func(fn func(IO) error) error {
		return fn(&fakeDSiIO{
			read: func(off uint32) uint32 {
				switch off {
				case cg.FesDe25NdsLoaderIdOffset:
					return cg.FesDe25NdsLoaderId
				case cg.FesDe25NdsLoaderVersionOffset:
					return cg.FesDe25NdsLoaderVersion
				case cg.FesDe25NdsLoaderStatusOffset:
					return status
				case cg.FesDe25NdsLoaderSessionStatusOffset:
					return sess
				case cg.FesDe25NdsLoaderCardBytesOffset:
					return cardBytes
				case cg.FesDe25NdsLoaderMediaOffset:
					return media
				case cg.FesDe25NdsLoaderProgressOffset:
					return progress
				case cg.FesDe25NdsLoaderCursorOffset:
					return cursor
				case cg.FesDe25NdsLoaderDataOffset:
					v := ram[cursor]
					cursor += 4
					return v
				default:
					return 0
				}
			},
			write: func(off, val uint32) {
				switch off {
				case cg.FesDe25NdsLoaderCardBytesOffset:
					cardBytes = val
				case cg.FesDe25NdsLoaderMediaOffset:
					media = val
				case cg.FesDe25NdsLoaderCmdOffset:
					if val == cg.FesDe25NdsLoaderCmdLoad {
						status = statusStaging
						progress = 0
					}
				case cg.FesDe25NdsLoaderCursorOffset:
					cursor = val
					writeOrder = append(writeOrder, val)
				case cg.FesDe25NdsLoaderDataOffset:
					ram[cursor] = val
					if cursor >= cg.FesDe25NdsLoaderCardBase && cursor < cg.FesDe25NdsLoaderCardBase+uint32(len(rom)) {
						end := cursor - cg.FesDe25NdsLoaderCardBase + 4
						if end > uint32(len(rom)) {
							end = uint32(len(rom))
						}
						if end > progress {
							progress = end
						}
						if progress == uint32(len(rom)) {
							status = statusStaged
						}
					}
					cursor += 4
				}
			},
		})
	}
	ldr := New(ioFn, nil, nil)
	if err := ldr.LoadImage(context.Background(), bytes.NewReader(rom), int64(len(rom)), 65536, nil, nil, nil, nil); err != nil {
		t.Fatalf("LoadImage DSi test title: %v", err)
	}
	if ram[cg.FesDe25NdsLoaderSaveBase] != binary.LittleEndian.Uint32(initSave[:4]) {
		t.Fatalf("expected InitialPublicSave staged, got %#x", ram[cg.FesDe25NdsLoaderSaveBase])
	}
	cardPos, extPos := -1, -1
	for i, addr := range writeOrder {
		if addr == cg.FesDe25NdsLoaderCardBase && cardPos < 0 {
			cardPos = i
		}
		if addr == cg.FesDe25NdsLoaderRamBase+0x1400000 && extPos < 0 {
			extPos = i
		}
	}
	if cardPos < 0 || extPos <= cardPos {
		t.Fatalf("extended regions must be staged after card clear: cardPos=%d extPos=%d", cardPos, extPos)
	}

	// Existing per-title public save must take precedence over InitialPublicSave.
	existing := bytes.Repeat([]byte{0x99}, 65536)
	existing[0] = 0x42
	status = statusReady
	progress = 0
	ldr2 := New(ioFn, nil, nil)
	if err := ldr2.LoadImage(context.Background(), bytes.NewReader(rom), int64(len(rom)), 65536, nil, nil, nil, existing); err != nil {
		t.Fatalf("LoadImage with existing save: %v", err)
	}
	if ram[cg.FesDe25NdsLoaderSaveBase] != binary.LittleEndian.Uint32(existing[:4]) {
		t.Fatalf("expected existing save staged, got %#x", ram[cg.FesDe25NdsLoaderSaveBase])
	}
}

func TestBuildBootImageDSiRejections(t *testing.T) {
	a9i := bytes.Repeat([]byte{0x11}, 0x100)
	a7i := bytes.Repeat([]byte{0x22}, 0x100)

	// Protected non-test cartridge rejected.
	prot := syntheticDSiROM(t, false, a9i, a7i, nil)
	prot[0x1c] = 3
	if _, err := BuildBootImage(bytes.NewReader(prot), int64(len(prot)), nil, nil, nil); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("expected protected error, got %v", err)
	}
	// Overlapping ARM9i and ARM7i rejected.
	ov := syntheticDSiROM(t, false, a9i, a7i, nil)
	binary.LittleEndian.PutUint32(ov[0x1d8:], 0x02400080)
	if _, err := BuildBootImage(bytes.NewReader(ov), int64(len(ov)), nil, nil, nil); err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Fatalf("expected overlap error, got %v", err)
	}
	// Unmapped WRAM destination rejected.
	wram := syntheticDSiROM(t, false, a9i, a7i, nil)
	binary.LittleEndian.PutUint32(wram[0x1c8:], 0x03700000)
	if _, err := BuildBootImage(bytes.NewReader(wram), int64(len(wram)), nil, nil, nil); err == nil || !strings.Contains(err.Error(), "WRAM") {
		t.Fatalf("expected WRAM error, got %v", err)
	}
	// Base ARM9 outside low main RAM rejected.
	high := syntheticDSiROM(t, false, a9i, a7i, nil)
	binary.LittleEndian.PutUint32(high[0x28:], 0x02400000)
	if _, err := BuildBootImage(bytes.NewReader(high), int64(len(high)), nil, nil, nil); err == nil {
		t.Fatal("expected high main RAM base error")
	}
}

type fakeDSiIO struct {
	read  func(off uint32) uint32
	write func(off, val uint32)
}

func (f *fakeDSiIO) Read32(off uint32) (uint32, error)  { return f.read(off), nil }
func (f *fakeDSiIO) Write32(off, val uint32) error      { f.write(off, val); return nil }
