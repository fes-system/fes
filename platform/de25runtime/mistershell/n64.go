// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/computer"
)

const (
	// N64CoreID is the package core ID for the DE25 N64 MiSTer port.
	N64CoreID = "mister.n64"
	// N64MaximumBytes is the largest cartridge stream behind its FESBOOT1 boot ROMs.
	N64MaximumBytes = (64 << 20) + (8 << 10)
	// N64PaksBytes is the combined size of four 32 KiB controller paks.
	N64PaksBytes = 128 << 10

	n64HeaderBytes  = 4096
	n64MaxROMBytes  = 64 << 20
	n64SmallRAM     = 1 << 10
	n64CtrlPak      = 1 << 11
	n64RumblePak    = 1 << 12
	n64TransferPak  = 1 << 13
	n64Clock        = 1 << 14
)

// N64Game holds the settings derived from an N64 ROM and MiSTer's database,
// matching Main_MiSTer's support/n64/n64.cpp.
type N64Game struct {
	Save          uint8 // 0 none, 1-2 EEPROM, 3-4 SRAM, 5 flash
	CIC           uint8 // 0=6101, 1=6102, 2=7101, ..., 14=5101
	PAL           bool
	SmallRAM      bool // 4 MiB RDRAM for games that fail with 8 MiB
	ControllerPak bool
	RumblePak     bool
	TransferPak   bool
	Clock         bool // cartridge real-time clock
	Known         bool // present in MiSTer's database by hash or cartridge ID
}

func n64FindMd5(digest string) (int, bool) {
	for i := range n64Md5Entries {
		if n64Md5Entries[i].digest == digest {
			return i, true
		}
	}
	return -1, false
}

func n64FindID(id string) (uint16, bool) {
	for i := range n64IDEntries {
		pat := n64IDEntries[i].id
		at := 0
		for at < len(id) && at < len(pat) && (pat[at] == '_' || pat[at] == id[at]) {
			at++
		}
		if at == len(id) || at == len(pat) {
			return n64IDEntries[i].settings, true
		}
	}
	return 0, false
}

func n64IsASCIIAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func n64PALCountry(country byte) bool {
	return country != 0 && strings.IndexByte("DFHILPSUWXYZ", country) >= 0
}

// n64BootChip infers the CIC chip from the ROM's boot code (0x40..0xfff).
// Aleck 64 games use shorter boot code, so the first 0xbc0-byte CRC is also checked.
func n64BootChip(rom []byte, game *N64Game) bool {
	part := crc32.ChecksumIEEE(rom[0x40:0xc00])
	whole := crc32.Update(part, crc32.IEEETable, rom[0xc00:0x1000])
	pal := game.PAL
	for _, crc := range [2]uint32{whole, part} {
		switch crc {
		case 0x90bb6cb5, 0x51b6203c, 0xb98ced9a, 0xcd19fef1, 0x65f63844, 0xd47bcc94,
			0x2e264bdf, 0x607478f4, 0x8cc97201, 0x1bf5705a, 0xb364bc58, 0x9a5bb9aa,
			0x02cdea0e, 0xf332e111, 0xc36199c4, 0xb531bde6, 0xaabeb54e, 0x345e1229,
			0x9dda2d36, 0xef76c372, 0x498b2f65, 0x86472013, 0x971e77d3, 0xe2d9b974,
			0x6d089c64, 0xb3b8ab39, 0xb814477b, 0xcfb39b3c, 0xc59d2f67:
			if pal {
				game.CIC = 2
			} else {
				game.CIC = 1
			}
			return true
		case 0x009e9ea3, 0x3c283826:
			game.PAL = true
			game.CIC = 3
			return true
		case 0x6170a4a1, 0x67ee130d:
			game.PAL = false
			game.CIC = 0
			return true
		case 0x0b050ee0, 0x9ce7c6e5, 0xe71c2766:
			if pal {
				game.CIC = 5
			} else {
				game.CIC = 4
			}
			return true
		case 0x98bc2c86, 0x5f8df1aa:
			if pal {
				game.CIC = 7
			} else {
				game.CIC = 6
			}
			return true
		case 0xacc8580a:
			if pal {
				game.CIC = 9
			} else {
				game.CIC = 8
			}
			return true
		case 0x0c965795, 0xbc605d0a, 0x502c4466:
			game.CIC = 10
			return true
		case 0x10c68b18:
			game.CIC = 11
			return true
		case 0x0e018159:
			game.CIC = 12
			return true
		case 0x8feba21e:
			game.CIC = 13
			return true
		case 0x587bd543, 0xe351f733, 0x3b46348c:
			game.CIC = 14
			return true
		}
	}
	if pal {
		game.CIC = 2
	} else {
		game.CIC = 1
	}
	return false
}

// N64Prepare converts a .z64, .n64, or .v64 ROM image in-place to the
// cartridge's native big-endian byte order, determines its core settings from
// MiSTer's database or homebrew header fields, and applies database patches.
func N64Prepare(rom []byte) (N64Game, error) {
	var game N64Game
	if len(rom) < n64HeaderBytes || len(rom) > n64MaxROMBytes {
		return game, fmt.Errorf("%w: an N64 ROM is 4 KiB to 64 MiB", computer.ErrArgument)
	}
	first := rom[0]
	switch first {
	case 0x37, 0x27:
		for at := 0; at+1 < len(rom); at += 2 {
			rom[at], rom[at+1] = rom[at+1], rom[at]
		}
	case 0x40, 0x41:
		for at := 0; at+3 < len(rom); at += 4 {
			rom[at], rom[at+1], rom[at+2], rom[at+3] = rom[at+3], rom[at+2], rom[at+1], rom[at]
		}
	case 0x80:
	default:
		return game, fmt.Errorf("%w: not an N64 ROM", computer.ErrArgument)
	}

	const hexDigits = "0123456789ABCDEF"
	var idBuf [6]byte
	for i := 0; i < 4; i++ {
		b := rom[0x3b+i]
		if n64IsASCIIAlnum(b) {
			idBuf[i] = b
		} else {
			idBuf[i] = '?'
		}
	}
	country := idBuf[3]
	idBuf[4] = hexDigits[rom[0x3f]>>4]
	idBuf[5] = hexDigits[rom[0x3f]&15]
	id := string(idBuf[:])

	// Main_MiSTer order: first 4 KiB MD5, full ROM MD5, then cartridge ID.
	headSum := md5.Sum(rom[:n64HeaderBytes])
	exactIdx, hasExact := n64FindMd5(hex.EncodeToString(headSum[:]))
	if !hasExact {
		fullSum := md5.Sum(rom)
		exactIdx, hasExact = n64FindMd5(hex.EncodeToString(fullSum[:]))
	}
	var settings uint16
	if hasExact {
		settings = n64Md5Entries[exactIdx].settings
	} else if !strings.ContainsRune(id, '?') {
		if s, ok := n64FindID(id); ok {
			settings = s
		}
	}
	pads := rom[0x34:0x38]
	if settings != 0 || hasExact {
		game.Known = true
	} else {
		for _, pad := range pads {
			if pad == 1 {
				settings |= n64RumblePak
			}
			if pad == 2 {
				settings |= n64CtrlPak
			}
		}
		if pads[0] == 3 {
			settings |= n64TransferPak
		}
		if id[1] == 'E' && id[2] == 'D' {
			save := uint16(rom[0x3f] >> 4)
			if save <= 5 {
				settings |= save
			}
			if rom[0x3f]&1 != 0 {
				settings |= n64Clock
			}
		}
	}
	game.Save = uint8(settings & 7)
	game.SmallRAM = settings&n64SmallRAM != 0
	game.ControllerPak = settings&n64CtrlPak != 0
	game.RumblePak = settings&n64RumblePak != 0
	game.TransferPak = settings&n64TransferPak != 0
	game.Clock = settings&n64Clock != 0
	cic := (settings >> 4) & 15
	region := (settings >> 8) & 3
	if cic != 0 && region != 0 {
		game.CIC = uint8(cic - 1)
		game.PAL = region == 2
	} else {
		game.PAL = n64PALCountry(country)
		n64BootChip(rom, &game)
	}

	if hasExact {
		index := uint16(exactIdx)
		for _, patch := range n64Patches {
			at := int(patch.word) * 4
			if patch.entry != index || at+4 > len(rom) {
				continue
			}
			for b := uint(0); b < 4; b++ {
				rom[at+int(b)] ^= byte(patch.bits >> (8 * b))
			}
		}
	}
	return game, nil
}

// N64SaveBytes returns the combined save image size for game (cartridge save
// plus 128 KiB of controller paks when the game uses any).
func N64SaveBytes(game N64Game) int {
	sizes := [6]int{0, 512, 2 << 10, 32 << 10, 96 << 10, 128 << 10}
	total := 0
	if int(game.Save) < len(sizes) {
		total = sizes[game.Save]
	}
	if game.ControllerPak || game.TransferPak {
		total += N64PaksBytes
	}
	return total
}

// N64BlankSave returns an erased cartridge save image with formatted, empty
// controller paks matching Main_MiSTer's format.
func N64BlankSave(game N64Game) []byte {
	const pakBytes = 32 << 10
	const pageBytes = 256
	image := make([]byte, N64SaveBytes(game))
	for i := range image {
		image[i] = 0xff
	}
	if !game.ControllerPak && !game.TransferPak {
		return image
	}
	paks := len(image) - N64PaksBytes
	clear(image[paks:])
	for pak := 0; pak < 4; pak++ {
		data := image[paks+pak*pakBytes : paks+(pak+1)*pakBytes]
		var serial [32]byte
		copy(serial[:], "FES PAK ")
		serial[8] = byte('1' + pak)
		serial[0x19] = 0x81
		serial[0x1a] = 0x01
		var sum uint16
		for at := 0; at < 0x1c; at += 2 {
			sum += uint16(serial[at])<<8 | uint16(serial[at+1])
		}
		inverse := uint16(0xfff2) - sum
		serial[0x1c] = byte(sum >> 8)
		serial[0x1d] = byte(sum)
		serial[0x1e] = byte(inverse >> 8)
		serial[0x1f] = byte(inverse)
		for _, block := range [4]int{1, 3, 4, 6} {
			copy(data[block*32:(block+1)*32], serial[:])
		}
		var table [pageBytes]byte
		for entry := 5; entry < pageBytes/2; entry++ {
			table[2*entry+1] = 3
		}
		var check byte
		for at := 2; at < pageBytes; at++ {
			check += table[at]
		}
		table[1] = check
		copy(data[pageBytes:2*pageBytes], table[:])
		copy(data[2*pageBytes:3*pageBytes], table[:])
		// The core moves paks as 32-bit words, last byte first.
		for at := 0; at < 3*pageBytes; at += 4 {
			data[at], data[at+1], data[at+2], data[at+3] = data[at+3], data[at+2], data[at+1], data[at]
		}
	}
	return image
}

// N64StatusOptions applies the database-derived N64 status bits and pad 1 pak
// selection to statusWords (matching De25MisterShellCoreDriver::PrepareN64).
func N64StatusOptions(statusWords *[8]uint16, game N64Game) {
	set := func(low, width uint, val uint16) {
		for bit := uint(0); bit < width; bit++ {
			pos := low + bit
			word := pos / 16
			shift := pos % 16
			statusWords[word] &^= 1 << shift
			if (val>>bit)&1 != 0 {
				statusWords[word] |= 1 << shift
			}
		}
	}
	boolBit := func(b bool) uint16 {
		if b {
			return 1
		}
		return 0
	}
	set(65, 4, uint16(game.CIC))
	set(70, 1, boolBit(game.SmallRAM))
	set(71, 1, boolBit(game.ControllerPak))
	set(72, 1, boolBit(game.RumblePak))
	set(73, 1, boolBit(game.TransferPak))
	set(74, 1, boolBit(game.Clock))
	set(75, 3, uint16(game.Save))
	set(79, 2, boolBit(game.PAL))
	var pad1 uint16
	switch {
	case game.ControllerPak:
		pad1 = 2
	case game.RumblePak:
		pad1 = 3
	}
	set(49, 3, pad1)
}

// N64ReadBound reads a staged FESBOOT1 cartridge stream whole up to
// N64MaximumBytes, honoring context cancellation.
func N64ReadBound(ctx context.Context, r io.ReaderAt, size int64) ([]byte, error) {
	if ctx == nil || r == nil || size <= 0 || size > N64MaximumBytes {
		return nil, fmt.Errorf("%w: N64 launch: invalid bound cartridge stream", computer.ErrArgument)
	}
	stream := make([]byte, size)
	const block = 128 << 10
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := block
		if size-off < int64(n) {
			n = int(size - off)
		}
		got, err := readExactAt(r, stream[off:off+int64(n)], off)
		if err != nil || got != n {
			return nil, fmt.Errorf("%w: N64 launch: bound cartridge stream read failed", computer.ErrArgument)
		}
		off += int64(got)
	}
	return stream, nil
}

// n64Stick stretches a pad's stick onto the octagon of the console's own: 85
// along an axis and 69 on each axis of a diagonal. It mirrors MisterN64Stick in
// sources/libmister-runtime/src/native/mister_n64.cpp.
func n64Stick(x, y int8) (int8, int8) {
	const along, diagonal, full = 85.0, 69.0, 127.0
	across, down := math.Abs(float64(x)), math.Abs(float64(y))
	length := math.Hypot(across, down)
	if length == 0 {
		return 0, 0
	}
	// The octagon's edge in this direction: the line from (85, 0) to (69, 69),
	// mirrored into every octant.
	major, minor := math.Max(across, down)/length, math.Min(across, down)/length
	edge := along / (major + (along-diagonal)/diagonal*minor)
	scale := math.Min(length/full, 1) * edge / length
	return int8(math.Round(float64(x) * scale)), int8(math.Round(float64(y) * scale))
}
