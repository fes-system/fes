// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	bios7Offset = int(cg.FesDe25NdsLoaderBios7Base - cg.FesDe25NdsLoaderRamBase)
	bios9Offset = int(cg.FesDe25NdsLoaderBios9Base - cg.FesDe25NdsLoaderRamBase)
	ramImageLen = bios9Offset + int(cg.FesDe25NdsLoaderBios9Bytes)
)

// SaveKind maps a backup byte capacity to the loader's media selector code.
func SaveKind(capacity uint32) (uint32, error) {
	switch capacity {
	case 512:
		return cg.FesDe25NdsLoaderSaveKind512, nil
	case 8192:
		return cg.FesDe25NdsLoaderSaveKind8192, nil
	case 65536:
		return cg.FesDe25NdsLoaderSaveKind65536, nil
	case 262144:
		return cg.FesDe25NdsLoaderSaveKind262144, nil
	case 524288:
		return cg.FesDe25NdsLoaderSaveKind524288, nil
	case 1048576:
		return cg.FesDe25NdsLoaderSaveKind1048576, nil
	default:
		return 0, fmt.Errorf("ndsloader: unsupported backup size %d", capacity)
	}
}

type touchAxis struct {
	adc1, adc2     int
	pixel1, pixel2 int
}

// ExtendedRegion is a DSi memory span staged after the cartridge header clear.
type ExtendedRegion struct {
	Offset uint32
	Bytes  []byte
}

// BootImage holds the direct-entry RAM/BIOS staging buffer and calibrated ADC tables.
type BootImage struct {
	RAM               []byte
	Extended          []ExtendedRegion
	InitialPublicSave []byte
	ADCX              [Width]uint16
	ADCY              [Height]uint16
}

func readWord(data []byte, at int) uint32 {
	return binary.LittleEndian.Uint32(data[at : at+4])
}

func storeWord(data []byte, at int, value uint32, lanes uint) {
	for i := uint(0); i < 4; i++ {
		if (lanes>>i)&1 != 0 {
			data[at+int(i)] = byte(value >> (8 * i))
		}
	}
}

// ValidateHeader verifies NTR header bounds, executable entry ranges, and non-overlap.
func ValidateHeader(header []byte, size int64) error {
	if len(header) < int(cg.FesDe25NdsLoaderCardMinBytes) || size < int64(cg.FesDe25NdsLoaderCardMinBytes) {
		return errors.New("ndsloader: short NTR header")
	}
	if size > int64(cg.FesDe25NdsLoaderCardMaxBytes) {
		return errors.New("ndsloader: image larger than 512 MiB")
	}
	a9Start, a9End, err := programRange(header, uint64(size), 0x20, false)
	if err != nil {
		return err
	}
	a7Start, a7End, err := programRange(header, uint64(size), 0x30, true)
	if err != nil {
		return err
	}
	if a9End > a7Start && a7End > a9Start {
		return errors.New("ndsloader: overlapping ARM9/ARM7 programs")
	}
	return nil
}

func programRange(rom []byte, size uint64, field int, sub bool) (uint64, uint64, error) {
	at := uint64(readWord(rom, field))
	pc := uint64(readWord(rom, field+4))
	dest := uint64(readWord(rom, field+8))
	n := uint64(readWord(rom, field+12))
	if at < 512 || at > size || n == 0 || n > size-at {
		return 0, 0, errors.New("ndsloader: bad program extent")
	}
	width := uint64(4)
	if pc&1 != 0 {
		width = 2
	}
	if dest&3 != 0 || (pc&2 != 0 && width != 2) || (pc&^1) < dest || (pc&^1)+width > dest+n {
		return 0, 0, errors.New("ndsloader: invalid executable entry")
	}
	if (dest >> 24) == 2 {
		off := dest & 0x3fffff
		if off >= 0x3ff800 || n > 0x3ff800-off {
			return 0, 0, errors.New("ndsloader: main RAM segment exceeds usable RAM")
		}
		return off, off + n, nil
	}
	if !sub || dest < 0x037f8000 || dest >= 0x03810000 || n > 0x03810000-dest {
		return 0, 0, errors.New("ndsloader: unsupported load address")
	}
	return 0x400000, 0x418000, nil
}

func readExactAt(r io.ReaderAt, off int64, dst []byte) error {
	if len(dst) == 0 {
		return nil
	}
	n, err := r.ReadAt(dst, off)
	if err != nil && !(err == io.EOF && n == len(dst)) {
		return err
	}
	if n != len(dst) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func userSettingsGeneration(data []byte, base int) int {
	record := readWord(data, base+0x70)
	counter := int(record & 0xffff)
	if counter > 127 {
		return -1
	}
	var crc uint16 = 0xffff
	for i := 0; i < 0x70; i++ {
		crc ^= uint16(data[base+i])
		for bit := 0; bit < 8; bit++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0xa001
			} else {
				crc >>= 1
			}
		}
	}
	if crc == uint16(record>>16) {
		return counter
	}
	return -1
}

func (b *BootImage) defaultProfile() {
	for i := 0; i < 0x70; i++ {
		b.RAM[0x3ffc80+i] = 0
	}
	storeWord(b.RAM, 0x3ffc80, 0x01000005, 15)
	storeWord(b.RAM, 0x3ffc84, 0x00460001, 15)
	storeWord(b.RAM, 0x3ffc88, 0x00530045, 15)
	b.RAM[0x3ffc9a] = 3
	storeWord(b.RAM, 0x3ffcd8, 0x01000100, 15)
	storeWord(b.RAM, 0x3ffcdc, 0x0ee40101, 15)
	storeWord(b.RAM, 0x3ffce0, 0xbfff0e5c, 15)
	b.RAM[0x3ffce4] = 1
	b.captureCalibration()
}

func (b *BootImage) applyFirmwareProfile(firmware []byte) error {
	if len(firmware) != int(cg.FesDe25NdsLoaderFirmwareBytes) {
		return errors.New("ndsloader: expected 256 KiB DS firmware")
	}
	base := int(readWord(firmware, 0x20)&0xffff) * 8
	if base+0x174 > len(firmware) {
		return errors.New("ndsloader: invalid user profile location")
	}
	storeWord(b.RAM, 0x3ff868, uint32(base), 15)
	storeWord(b.RAM, 0x3ff874, readWord(firmware, 0x26), 3)
	first := userSettingsGeneration(firmware, base)
	second := userSettingsGeneration(firmware, base+256)
	bad := first < 0 && second < 0
	if bad {
		storeWord(b.RAM, 0x3ff864, 1, 15)
		b.defaultProfile()
		return nil
	}
	storeWord(b.RAM, 0x3ff864, 0, 15)
	if first < 0 || second == ((first+1)&127) {
		base += 256
	}
	copy(b.RAM[0x3ffc80:0x3ffc80+0x70], firmware[base:base+0x70])
	b.captureCalibration()
	return nil
}

func (b *BootImage) captureCalibration() {
	const base = 0x3ffcd8
	var axes [2]touchAxis
	for i := 0; i < 2; i++ {
		axes[i] = touchAxis{
			adc1:   int(readWord(b.RAM, base+2*i) & 4095),
			adc2:   int(readWord(b.RAM, base+6+2*i) & 4095),
			pixel1: int(b.RAM[base+4+i]) - 1,
			pixel2: int(b.RAM[base+10+i]) - 1,
		}
	}
	calc := func(axis int, c touchAxis, pixel int) uint16 {
		if c.pixel1 == c.pixel2 {
			scale := 14
			if axis == 1 {
				scale = 18
			}
			v := 256 + pixel*scale
			if v < 0 {
				return 0
			}
			if v > 4095 {
				return 4095
			}
			return uint16(v)
		}
		raw := c.adc1 + (pixel-c.pixel1)*(c.adc2-c.adc1)/(c.pixel2-c.pixel1)
		if raw < 0 {
			return 0
		}
		if raw > 4095 {
			return 4095
		}
		return uint16(raw)
	}
	for x := 0; x < Width; x++ {
		b.ADCX[x] = calc(0, axes[0], x)
	}
	for y := 0; y < Height; y++ {
		b.ADCY[y] = calc(1, axes[1], y)
	}
}

// BuildBootImage constructs the direct-entry DS RAM/BIOS image and calibrated ADC tables.
// Optional firmware, bios7, and bios9 may be empty for direct boot.
func BuildBootImage(card io.ReaderAt, size int64, firmware, bios7, bios9 []byte) (*BootImage, error) {
	if card == nil {
		return nil, errors.New("ndsloader: missing card reader")
	}
	if size < int64(cg.FesDe25NdsLoaderCardMinBytes) {
		return nil, errors.New("ndsloader: short NTR header")
	}
	if size > int64(cg.FesDe25NdsLoaderCardMaxBytes) {
		return nil, errors.New("ndsloader: image larger than 512 MiB")
	}
	var rom [512]byte
	if err := readExactAt(card, 0, rom[:]); err != nil {
		return nil, err
	}
	if err := ValidateHeader(rom[:], size); err != nil {
		return nil, err
	}
	img := &BootImage{RAM: make([]byte, ramImageLen)}
	for _, field := range []int{0x20, 0x30} {
		at := int64(readWord(rom[:], field))
		dest := readWord(rom[:], field+8)
		n := int(readWord(rom[:], field+12))
		if (dest >> 24) == 2 {
			off := int(dest & 0x3fffff)
			if err := readExactAt(card, at, img.RAM[off:off+n]); err != nil {
				return nil, err
			}
			continue
		}
		if dest < 0x03800000 {
			shared := int(0x03800000 - dest)
			if shared > n {
				shared = n
			}
			off := 0x410000 + int(dest&0x7fff)
			if err := readExactAt(card, at, img.RAM[off:off+shared]); err != nil {
				return nil, err
			}
			at += int64(shared)
			dest += uint32(shared)
			n -= shared
		}
		if n > 0 {
			off := 0x400000 + int(dest&65535)
			if err := readExactAt(card, at, img.RAM[off:off+n]); err != nil {
				return nil, err
			}
		}
	}
	copy(img.RAM[0x3ffe00:0x3ffe00+0x170], rom[:0x170])
	copy(img.RAM[0x3ff900:0x3ff900+len(boot9)], boot9[:])
	copy(img.RAM[0x3ffa00:0x3ffa00+len(boot7)], boot7[:])
	storeWord(img.RAM, 0x3ffc40, 1, 3)

	exponent := rom[0x14]
	mib := uint64(8)
	if exponent >= 6 && exponent <= 12 {
		mib = uint64(1) << (exponent - 3)
	}
	for (mib << 20) < uint64(size) {
		mib *= 2
	}
	code := mib - 1
	if mib > 128 {
		code = 0x100 - mib/256
	}
	chipID := uint32((code << 8) | 0xc2)
	idWord := (readWord(rom[:], 0x6c) << 16) | (readWord(rom[:], 0x15c) >> 16)
	for _, base := range []int{0x3ff800, 0x3ffc00} {
		storeWord(img.RAM, base, chipID, 15)
		storeWord(img.RAM, base+4, chipID, 15)
		storeWord(img.RAM, base+8, idWord, 15)
	}
	storeWord(img.RAM, 0x3ff860, readWord(rom[:], 0x38), 15)
	storeWord(img.RAM, 0x3ff868, 0x3fe00, 15)
	storeWord(img.RAM, 0x3ff880, 7, 15)
	storeWord(img.RAM, 0x3ff884, 6, 15)
	img.defaultProfile()

	if len(bios7) > 0 {
		if len(bios7) != int(cg.FesDe25NdsLoaderBios7Bytes) {
			return nil, errors.New("ndsloader: wrong ARM7 BIOS size")
		}
		copy(img.RAM[bios7Offset:bios7Offset+len(bios7)], bios7)
	}
	if len(bios9) > 0 {
		if len(bios9) != int(cg.FesDe25NdsLoaderBios9Bytes) {
			return nil, errors.New("ndsloader: wrong ARM9 BIOS size")
		}
		copy(img.RAM[bios9Offset:bios9Offset+len(bios9)], bios9)
	}
	if len(firmware) > 0 {
		if err := img.applyFirmwareProfile(firmware); err != nil {
			return nil, err
		}
	}
	if rom[0x12] == 2 || (rom[0x12] == 3 && (rom[0x1c]&1) != 0) {
		if size < 4096 {
			return nil, errors.New("ndsloader: short DSi cartridge header")
		}
		var dsiHeader [4096]byte
		if err := readExactAt(card, 0, dsiHeader[:]); err != nil {
			return nil, err
		}
		if err := img.prepareTWL(dsiHeader[:], uint64(size), card, chipID); err != nil {
			return nil, err
		}
	}
	return img, nil
}

// twlOffset maps a DSi extended main RAM or MBK-mapped new WRAM address to its
// stopped-loader RAM window offset, matching twl_offset in de25_nds_image.hpp.
func twlOffset(h []byte, addr uint32, arm7 bool) (uint32, error) {
	if (addr >> 24) == 2 {
		off := addr & 0xffffff
		if off < 0x400000 {
			return off, nil
		}
		return 0x1000000 | off, nil
	}
	if (addr >> 24) != 3 {
		return 0, errors.New("ndsloader: unsupported DSi program destination")
	}
	var arm7Bit uint32
	if arm7 {
		arm7Bit = 1
	}
	for bank := uint32(0); bank < 3; bank++ {
		shift := uint32(15)
		regShift := uint32(3)
		winBase := 0x194
		first := 4
		slotCount := uint32(8)
		pageMask := uint32(0x3ff)
		if bank == 0 {
			shift = 16
			regShift = 4
			first = 0
			slotCount = 4
			pageMask = 0x1ff
		} else if bank == 2 {
			first = 12
		}
		if arm7 {
			winBase = 0x1a0
		}
		window := readWord(h, winBase+int(4*bank))
		page := (addr & 0xffffff) >> shift
		if page < ((window&0xfff)>>regShift) || page >= ((window>>(16+regShift))&pageMask) {
			continue
		}
		mode := (window >> 12) & 3
		var mask uint32
		if bank != 0 {
			mask = (uint32(1) << mode) - 1
		} else if mode >= 2 {
			mask = (uint32(1) << (mode - 1)) - 1
		}
		ownerMask := uint32(3)
		slotShiftMask := uint32(7)
		if bank == 0 {
			ownerMask = 1
			slotShiftMask = 3
		}
		for slot := uint32(0); slot < slotCount; slot++ {
			v := uint32(h[0x180+first+int(slot)])
			if (v&0x80) != 0 && (v&ownerMask) == arm7Bit && ((v>>2)&slotShiftMask) == (page&mask) {
				return 0x440000 + (bank << 18) + (slot << shift) + (addr & ((uint32(1) << shift) - 1)), nil
			}
		}
		return 0, errors.New("ndsloader: DSi program in unmapped WRAM slot")
	}
	return 0, errors.New("ndsloader: DSi program outside mapped new WRAM")
}

// prepareTWL validates and stages DSi ARM9i/ARM7i sections, MBK registers,
// bootstrap stubs, and handoff records, matching prepare_twl in de25_nds_image.hpp.
func (b *BootImage) prepareTWL(h []byte, size uint64, card io.ReaderAt, chipID uint32) error {
	const (
		testTitleMagic = "FES-CTR-TITLE-01"
		testTitleKey   = "FES-CTR-TEST-001"
		publicSaveSize = 65536
		maxKeyedBytes  = 16 << 20
	)
	testTitle := h[0x12] == 3 &&
		readWord(h, 0x234) == 0x30004 &&
		readWord(h, 0x230) == 0x4b465345 &&
		bytes.Equal(h[0x380:0x390], []byte(testTitleMagic))
	if (h[0x1c]&2) != 0 && !testTitle {
		return errors.New("ndsloader: DSi cartridge requires protected program sections")
	}
	var publicSaveOffset uint32
	if testTitle {
		if h[0x1c] != 3 || readWord(h, 0x238) != publicSaveSize || readWord(h, 0x23c) != 0 {
			return errors.New("ndsloader: invalid test title save or section flags")
		}
		publicSaveOffset = readWord(h, 0x3b0)
		if publicSaveOffset < 4096 || uint64(publicSaveOffset)+publicSaveSize != size {
			return errors.New("ndsloader: invalid initial public save extent")
		}
		b.InitialPublicSave = make([]byte, publicSaveSize)
		if err := readExactAt(card, int64(publicSaveOffset), b.InitialPublicSave); err != nil {
			return err
		}
	}
	type span struct{ start, end uint32 }
	occupied := []span{{0x3ff800, 0x400000}, {0x1ffc000, 0x2000000}}
	for _, field := range []int{0x20, 0x30} {
		start, end, err := programRange(h, size, field, field == 0x30)
		if err != nil {
			return err
		}
		occupied = append(occupied, span{uint32(start), uint32(end)})
		dest := readWord(h, field+8)
		if (dest>>24) == 2 && dest >= 0x02400000 {
			return errors.New("ndsloader: DSi base program outside low main RAM")
		}
	}
	for _, field := range []int{0x1c0, 0x1d0} {
		at := readWord(h, field)
		dest := readWord(h, field+8)
		n := readWord(h, field+12)
		if testTitle && n == 0 {
			return errors.New("ndsloader: missing encrypted title section")
		}
		if (h[0x1c]&1) == 0 || n == 0 {
			continue
		}
		if at < 4096 || uint64(at) > size || uint64(n) > size-uint64(at) || (dest&3) != 0 || (n&3) != 0 || uint64(dest)+uint64(n) > 0x04000000 {
			return errors.New("ndsloader: bad DSi program extent")
		}
		var plaintext []byte
		sectionStart := at
		if testTitle {
			if n > maxKeyedBytes || uint64(at)+uint64(n) > uint64(publicSaveOffset) {
				return errors.New("ndsloader: invalid encrypted section extent")
			}
			plaintext = make([]byte, n)
			if err := readExactAt(card, int64(at), plaintext); err != nil {
				return err
			}
			block, err := aes.NewCipher([]byte(testTitleKey))
			if err != nil {
				return err
			}
			ivOff := 0x390
			if field == 0x1d0 {
				ivOff = 0x3a0
			}
			cipher.NewCTR(block, h[ivOff:ivOff+16]).XORKeyStream(plaintext, plaintext)
		}
		for n > 0 {
			off, err := twlOffset(h, dest, field == 0x1d0)
			if err != nil {
				return err
			}
			count := 0x8000 - (dest & 0x7fff)
			if count > n {
				count = n
			}
			for _, r := range occupied {
				if off+count > r.start && r.end > off {
					return errors.New("ndsloader: overlapping DSi program")
				}
			}
			occupied = append(occupied, span{off, off + count})
			var dst []byte
			if off < 0x400000 {
				dst = b.RAM[off : off+count]
			} else {
				dst = make([]byte, count)
				b.Extended = append(b.Extended, ExtendedRegion{Offset: off, Bytes: dst})
			}
			if testTitle {
				copy(dst, plaintext[at-sectionStart:at-sectionStart+count])
			} else {
				if err := readExactAt(card, int64(at), dst); err != nil {
					return err
				}
			}
			n -= count
			dest += count
			at += count
		}
	}
	copy(b.RAM[0x3ff900:0x3ff900+len(twl9)], twl9[:])
	copy(b.RAM[0x3ffa00:0x3ffa00+len(twl7)], twl7[:])
	copy(b.RAM[0x3ffb00:0x3ffb00+48], h[0x180:0x180+48])
	records := make([]byte, 0x4000)
	copy(records[0:4096], h[:4096])
	copy(records[0x2000:0x2000+4096], h[:4096])
	copy(records[0x3a80:0x3a80+0x160], h[:0x160])
	copy(records[0x3e00:0x3e00+0x160], h[:0x160])
	storeWord(records, 0x3c00, chipID, 15)
	storeWord(records, 0x3c40, 1, 3)
	b.Extended = append(b.Extended, ExtendedRegion{Offset: 0x1ffc000, Bytes: records})
	return nil
}
