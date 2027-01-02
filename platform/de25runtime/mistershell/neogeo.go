// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"

	"github.com/fes-system/fes/platform/de25runtime/computer"
)

const (
	// NeoGeoMagic identifies an FESNEO1 container header.
	NeoGeoMagic = "FESNEO1\x00"
	// NeoGeoHeaderBytes is the fixed size of an FESNEO1 header.
	NeoGeoHeaderBytes = 32
	// NeoGeoMVS selects MVS system mode when set in header flags.
	NeoGeoMVS uint32 = 1 << 0
	// NeoGeoSystemBytes is the required system BIOS ROM size (128 KiB).
	NeoGeoSystemBytes uint32 = 128 << 10
	// NeoGeoLoBytes is the required LO ROM size (64 KiB).
	NeoGeoLoBytes uint32 = 64 << 10
	// NeoGeoSfixBytes is the required SFIX ROM size (128 KiB).
	NeoGeoSfixBytes uint32 = 128 << 10
	// NeoGeoSdramChipBytes is the capacity of one board SDRAM chip (64 MiB).
	NeoGeoSdramChipBytes uint32 = 64 << 20
	// NeoGeoCoreID is the package core ID for the DE25 Neo Geo MiSTer port.
	NeoGeoCoreID = "mister.neogeo"
	// NeoGeoMaximumBytes is the maximum FESNEO1 container size (160 MiB).
	NeoGeoMaximumBytes = 160 << 20

	neoHeaderBytes = 4096
	neoPSize       = 4
	neoSSize       = 8
	neoMSize       = 12
	neoV1Size      = 16
	neoV2Size      = 20
	neoCSize       = 24
	neoNGH         = 40
	neoName        = 44

	neoMiB          = 1 << 20
	neoVromBytes    = 16 * neoMiB
	neoPBase        = 2 * neoMiB
	neoCromStartMin = 3 * neoMiB
)

// NeoGeoKind describes how a section's bytes map to core FileIO download words.
type NeoGeoKind uint8

const (
	// NeoGeoWordsKind packs two bytes per word, low byte first.
	NeoGeoWordsKind NeoGeoKind = iota
	// NeoGeoBytesKind sends one byte per word (LO ROM).
	NeoGeoBytesKind
	// NeoGeoFixKind reorders bytes in FIX tile order, then packs two bytes per word.
	NeoGeoFixKind
	// NeoGeoSpriteKind swaps bytes 1 and 2 of each 32-bit word and applies burst order.
	NeoGeoSpriteKind
)

// NeoGeoSection describes one FileIO download in a planned Neo Geo load.
type NeoGeoSection struct {
	Index  uint8
	Kind   NeoGeoKind
	Offset int
	Size   int
	Padded int
	Fill   byte
}

// NeoGeoLoad is the ordered download plan and configuration word produced by
// NeoGeoPlan (matching Main_MiSTer's load_neo and neogeo_romset_tx).
type NeoGeoLoad struct {
	MVS      bool
	Config   uint32
	Sections []NeoGeoSection
}

type neoQuirk struct {
	id                                           uint16
	hw, cmc, pvc, sma, xram, mir, rwait, pwait uint8
}

var neoQuirks = [...]neoQuirk{
	{0x022, 0, 0, 0, 0, 0, 1, 0, 0}, // Blue's Journey
	{0x050, 0, 0, 0, 0, 0, 0, 1, 0}, // Ninja Commando
	{0x052, 1, 0, 0, 0, 0, 0, 0, 0}, // Super Sidekicks
	{0x047, 1, 0, 0, 0, 0, 0, 0, 0}, // Fatal Fury 2
	{0x006, 2, 0, 0, 0, 0, 0, 0, 0}, // Riding Hero
	{0x263, 0, 1, 0, 0, 0, 0, 0, 0}, // Metal Slug 4
	{0x253, 0, 1, 0, 2, 0, 0, 0, 0}, // Garou - Mark of the Wolves
	{0x251, 0, 0, 0, 1, 0, 0, 0, 0}, // King of Fighters 99
	{0x257, 0, 2, 0, 5, 0, 0, 0, 0}, // King of Fighters 2000
	{0x271, 0, 2, 1, 0, 0, 0, 0, 0}, // King of Fighters 2003
	{0x055, 0, 0, 0, 0, 0, 0, 1, 1}, // King of Fighters 94
	{0x266, 0, 2, 0, 0, 0, 0, 0, 0}, // Matrimelee
	{0x256, 0, 1, 0, 4, 0, 0, 0, 0}, // Metal Slug 3
	{0x268, 0, 0, 1, 0, 0, 0, 0, 0}, // Metal Slug 5
	{0x269, 0, 2, 1, 0, 0, 0, 0, 0}, // SNK vs Capcom
	{0x008, 0, 0, 0, 0, 1, 0, 0, 0}, // JockeyGP
	{0x3E7, 0, 0, 0, 0, 1, 0, 0, 0}, // V-Liner
}

func neoConfig(neo []byte) (config uint32, mirrored bool, usePCM int) {
	psize := binary.LittleEndian.Uint32(neo[neoPSize : neoPSize+4])
	ssize := binary.LittleEndian.Uint32(neo[neoSSize : neoSSize+4])
	ngh := binary.LittleEndian.Uint32(neo[neoNGH : neoNGH+4])
	var hw, pvc, sma, cmc, mir, romWait, pWait, xram, ms5p uint32
	mir = 1
	for _, quirk := range neoQuirks {
		if uint32(quirk.id) != ngh {
			continue
		}
		skip := false
		switch ngh {
		case 0x0251:
			skip = psize != 9437184 // kof99 prototype vs final
		case 0x0253:
			skip = psize != 9437184 // garou prototype vs SMA versions; garouh needs SMA 3
			if neo[neoName+27] == 'A' {
				sma = 3
				cmc = 1
				mir = 0
				skip = true
			}
		case 0x0256:
			skip = psize != 9437184 // mslug3: SMA vs normal banking
		case 0x0263:
			skip = ssize != 524288 // mslug4 bootlegs vs original
		case 0x0268:
			if psize == 5242880 {
				ms5p = 1
			}
			skip = psize != 8388608 // mslug5 bootlegs vs original
		case 0x0269:
			skip = psize != 8388608 // svc bootlegs vs original
			if neo[neoName+15] == 'S' {
				cmc = 0
				pvc = 1
				skip = true // svcsplus needs PVC
			}
		case 0x0271:
			skip = psize != 9437184 // kof2003 bootlegs vs original
		}
		if skip {
			break
		}
		hw = uint32(quirk.hw)
		cmc = uint32(quirk.cmc)
		sma = uint32(quirk.sma)
		pvc = uint32(quirk.pvc)
		xram = uint32(quirk.xram)
		if quirk.mir != 0 {
			mir = 0
		} else {
			mir = 1
		}
		romWait = uint32(quirk.rwait)
		pWait = uint32(quirk.pwait)
		break
	}
	v1size := binary.LittleEndian.Uint32(neo[neoV1Size : neoV1Size+4])
	v2size := binary.LittleEndian.Uint32(neo[neoV2Size : neoV2Size+4])
	switch {
	case v2size != 0:
		usePCM = 0
	case v1size > neoVromBytes:
		usePCM = 2
	default:
		usePCM = 1
	}
	mirrored = mir != 0
	config = (ms5p&1)<<17 | (xram&1)<<18 | (hw&3)<<24 | (cmc&3)<<26
	if pvc != 0 {
		config |= 2 << 20
	} else if sma != 0 {
		config |= ((2 + sma) & 7) << 20
	}
	if usePCM != 0 {
		config |= 1 << 23
	}
	if usePCM == 2 {
		config |= 1 << 19
	}
	config |= (romWait&1)<<28 | (pWait&3)<<29
	return config, mirrored, usePCM
}

// NeoGeoPlan validates an FESNEO1 container and builds its ordered FileIO
// download plan for an image exposing sdramBytes of SDRAM.
func NeoGeoPlan(container []byte, sdramBytes uint32) (NeoGeoLoad, error) {
	refused := func(msg string) (NeoGeoLoad, error) {
		return NeoGeoLoad{}, fmt.Errorf("%w: Neo Geo launch: %s", computer.ErrArgument, msg)
	}
	if len(container) < NeoGeoHeaderBytes || !bytes.Equal(container[:len(NeoGeoMagic)], []byte(NeoGeoMagic)) {
		return refused("not an FESNEO1 container")
	}
	flags := binary.LittleEndian.Uint32(container[8:12])
	system := binary.LittleEndian.Uint32(container[12:16])
	lo := binary.LittleEndian.Uint32(container[16:20])
	sfix := binary.LittleEndian.Uint32(container[20:24])
	neoLen := binary.LittleEndian.Uint32(container[24:28])
	reserved := binary.LittleEndian.Uint32(container[28:32])
	if flags&^NeoGeoMVS != 0 || reserved != 0 {
		return refused("unknown FESNEO1 flags")
	}
	if system != NeoGeoSystemBytes || lo != NeoGeoLoBytes || sfix != NeoGeoSfixBytes {
		return refused("the system ROM, LO and SFIX must be 128 KiB, 64 KiB and 128 KiB")
	}
	systemAt := NeoGeoHeaderBytes
	loAt := systemAt + int(system)
	sfixAt := loAt + int(lo)
	neoAt := sfixAt + int(sfix)
	if neoLen < neoHeaderBytes || uint64(len(container)) != uint64(neoAt)+uint64(neoLen) {
		return refused("the container's sizes do not match its length")
	}
	neo := container[neoAt:]
	if neo[0] != 'N' || neo[1] != 'E' || neo[2] != 'O' || neo[3] != 1 {
		return refused("the cartridge is not a version 1 .neo file")
	}
	psize := binary.LittleEndian.Uint32(neo[neoPSize : neoPSize+4])
	ssize := binary.LittleEndian.Uint32(neo[neoSSize : neoSSize+4])
	msize := binary.LittleEndian.Uint32(neo[neoMSize : neoMSize+4])
	v1size := binary.LittleEndian.Uint32(neo[neoV1Size : neoV1Size+4])
	v2size := binary.LittleEndian.Uint32(neo[neoV2Size : neoV2Size+4])
	csize := binary.LittleEndian.Uint32(neo[neoCSize : neoCSize+4])
	v1Limit := uint32(2 * neoVromBytes)
	if v2size != 0 {
		v1Limit = neoVromBytes
	}
	if psize == 0 || ssize > (512<<10) || msize > (512<<10) || v2size > neoVromBytes || v1size > v1Limit {
		return refused("a cartridge section is larger than the core's region for it")
	}
	ppadded := (uint64(psize) + neoMiB - 1) &^ (neoMiB - 1)
	cromStart := uint64(neoCromStartMin)
	if uint64(neoPBase)+ppadded > cromStart {
		cromStart = uint64(neoPBase) + ppadded
	}
	if cromStart+uint64(csize) > uint64(sdramBytes) {
		return refused(fmt.Sprintf("the cartridge needs more than the %d MiB of SDRAM this DE25 shell image drives", sdramBytes>>20))
	}
	sectionsTotal := uint64(psize) + uint64(ssize) + uint64(msize) + uint64(v1size) + uint64(v2size) + uint64(csize)
	if uint64(neoHeaderBytes)+sectionsTotal > uint64(neoLen) {
		return refused("the .neo file is shorter than its header says")
	}

	config, mirrored, _ := neoConfig(neo)
	plan := NeoGeoLoad{
		MVS:    flags&NeoGeoMVS != 0,
		Config: config,
	}
	add := func(index uint8, kind NeoGeoKind, at, size, padded int, fill byte) {
		if size == 0 {
			return
		}
		if padded < size {
			padded = size
		}
		plan.Sections = append(plan.Sections, NeoGeoSection{
			Index:  index,
			Kind:   kind,
			Offset: at,
			Size:   size,
			Padded: padded,
			Fill:   fill,
		})
	}
	at := neoAt + neoHeaderBytes
	add(4, NeoGeoWordsKind, at, int(psize), int(ppadded), 0)
	at += int(psize)
	add(8, NeoGeoFixKind, at, int(ssize), 0, 0)
	at += int(ssize)
	add(9, NeoGeoWordsKind, at, int(msize), 0, 0)
	at += int(msize)
	vPad := neoVromBytes
	if mirrored {
		vPad = 0
	}
	add(16, NeoGeoWordsKind, at, int(v1size), vPad, 0x08)
	at += int(v1size)
	add(48, NeoGeoWordsKind, at, int(v2size), vPad, 0x08)
	at += int(v2size)
	add(15, NeoGeoSpriteKind, at, int(csize), 0, 0)
	// System ROMs after cartridge sections (matching neogeo_romset_tx).
	add(0, NeoGeoWordsKind, systemAt, int(system), 0, 0)
	add(2, NeoGeoFixKind, sfixAt, int(sfix), 0, 0)
	add(1, NeoGeoBytesKind, loAt, int(lo), 0, 0)
	return plan, nil
}

// NeoGeoWords converts bytes [at, at+count) of section into FileIO download
// words according to section.Kind.
func NeoGeoWords(container []byte, section NeoGeoSection, at, count int) []uint16 {
	groups := (count + 127) &^ 127
	in := make([]byte, groups)
	if section.Fill != 0 {
		for i := range in {
			in[i] = section.Fill
		}
	}
	if at < section.Size {
		have := section.Size - at
		if count < have {
			have = count
		}
		copy(in[:have], container[section.Offset+at:section.Offset+at+have])
	}
	var out []byte
	switch section.Kind {
	case NeoGeoWordsKind, NeoGeoBytesKind:
		out = in
	case NeoGeoFixKind:
		out = make([]byte, groups)
		for i := 0; i < groups; i++ {
			from := (i &^ 0x1f) | ((i >> 2) & 7) | ((i & 1) << 3) | (((i & 2) << 3) ^ 0x10)
			out[i] = in[from]
		}
	case NeoGeoSpriteKind:
		for i := 0; i < groups; i += 4 {
			in[i+1], in[i+2] = in[i+2], in[i+1]
		}
		out = make([]byte, groups)
		for i := 0; i < groups/2; i++ {
			from := (i &^ 0x3f) | ((i ^ 1) & 1) | ((i >> 1) & 0x1e) | (((i & 2) ^ 2) << 4)
			out[2*i] = in[2*from]
			out[2*i+1] = in[2*from+1]
		}
	default:
		out = in
	}
	if section.Kind == NeoGeoBytesKind {
		words := make([]uint16, count)
		for i := 0; i < count; i++ {
			words[i] = uint16(out[i])
		}
		return words
	}
	words := make([]uint16, (count+1)/2)
	for i := 0; i < count; i += 2 {
		w := uint16(out[i])
		if i+1 < count {
			w |= uint16(out[i+1]) << 8
		}
		words[i/2] = w
	}
	return words
}

// NeoGeoConfigRecord returns the index-10 FileIO record that sets the core's
// configuration word (bit 15 marks a configuration record).
func NeoGeoConfigRecord(config uint32) []uint16 {
	return []uint16{0x8000, uint16(config), uint16(config >> 16), 0, 0}
}

// NeoGeoReadBound reads a staged FESNEO1 container whole and verifies its
// SHA-256 digest against expectedDigest.
func NeoGeoReadBound(ctx context.Context, r io.ReaderAt, size int64, expectedDigest string) ([]byte, error) {
	if ctx == nil || r == nil || size < NeoGeoHeaderBytes || size > NeoGeoMaximumBytes {
		return nil, fmt.Errorf("%w: Neo Geo launch: invalid bound container", computer.ErrArgument)
	}
	container := make([]byte, size)
	hash := sha256.New()
	const block = 128 << 10
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := block
		if size-off < int64(n) {
			n = int(size - off)
		}
		got, err := readExactAt(r, container[off:off+int64(n)], off)
		if err != nil || got != n {
			return nil, fmt.Errorf("%w: Neo Geo launch: bound container read failed", computer.ErrArgument)
		}
		_, _ = hash.Write(container[off : off+int64(got)])
		off += int64(got)
	}
	if hex.EncodeToString(hash.Sum(nil)) != expectedDigest {
		return nil, fmt.Errorf("%w: Neo Geo launch: library cartridge digest changed", computer.ErrArgument)
	}
	return container, nil
}
