// SPDX-License-Identifier: BSD-3-Clause
// copyright-holders:Bryan McPhail,Ernesto Corvi,Andrew Prime,Zsolt Vasvari,S. Smith,David Haywood,Fabio Priuli
//
// Package mameneogeo lays a MAME Neo Geo set's ROM files out into the
// cartridge regions MAME's neogeo.cpp declares and decrypts them as MAME's
// cartridge devices do (src/devices/bus/neogeo/cmc.cpp, pcm2.cpp, sma.cpp
// and pvc.cpp decrypt_all), in memory. The set table (sets_gen.go) is
// generated from neogeo.cpp by generate.py; upstream.json names the MAME
// revision. Loading follows MAME's romload.cpp: ROMX_LOAD group, skip and
// reverse, then a big-endian 16-bit region byte-swapped to the little-endian
// order MAME holds it in on a little-endian host.
package mameneogeo

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// RegionID names a cartridge region (the cslot1:* tags of neogeo.cpp).
type RegionID int

const (
	Maincpu    RegionID = iota // cslot1:maincpu, the 68000 program (P)
	Fixed                      // cslot1:fixed, the fix layer (S)
	Audiocpu                   // cslot1:audiocpu, the Z80 program (M1)
	Audiocrypt                 // cslot1:audiocrypt, a CMC50-encrypted M1
	AdpcmA                     // cslot1:ymsnd:adpcma (V1)
	AdpcmB                     // cslot1:ymsnd:adpcmb (V2)
	Sprites                    // cslot1:sprites (C)
	numRegions
)

// OpKind is one ROM_START entry kind.
type OpKind int

const (
	Load OpKind = iota // a ROM_LOAD* (or its ROM_CONTINUE / ROM_RELOAD piece)
	Fill               // ROM_FILL
	Copy               // ROM_COPY from Source at FileOffset
)

// ROM is one file of a set, as its ROM_LOAD line names it.
type ROM struct {
	Name string
	CRC  uint32
	Size int // bytes the set's loads read from the file
}

// Op is one region entry. A Load reads Length bytes of ROM from FileOffset
// and writes them Group bytes at a time (reversed within the group when
// Reverse), stepping Group+Skip bytes, from Offset.
type Op struct {
	Kind       OpKind
	ROM        int
	Source     RegionID
	FileOffset int
	Offset     int
	Length     int
	Group      int
	Skip       int
	Reverse    bool
	Value      byte
}

// Region is one ROM_REGION of a set.
type Region struct {
	ID        RegionID
	Size      int
	Fill      byte
	BigEndian bool
	Ops       []Op
}

// Set is one GAME() of neogeo.cpp.
type Set struct {
	Name, Parent, Year, Manufacturer, Title string
	// Cart is the cartridge slot option its machine config fixes
	// (cartslot_fixed), such as "rom" or "cmc42_zupapa".
	Cart    string
	ROMs    []ROM
	Regions []Region
}

var byName = func() map[string]*Set {
	m := make(map[string]*Set, len(sets))
	for i := range sets {
		m[sets[i].Name] = &sets[i]
	}
	return m
}()

// Lookup returns the set MAME names name, or nil.
func Lookup(name string) *Set { return byName[name] }

// Names lists every set in the table, sorted.
func Names() []string {
	out := make([]string, 0, len(sets))
	for i := range sets {
		out = append(out, sets[i].Name)
	}
	sort.Strings(out)
	return out
}

// Clones lists the sets whose parent is s, sorted.
func (s *Set) Clones() []*Set {
	var out []*Set
	for i := range sets {
		if sets[i].Parent == s.Name {
			out = append(out, &sets[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ErrUnsupported marks a set whose cartridge protection FES does not handle.
var ErrUnsupported = errors.New("unsupported Neo Geo cartridge")

// cart is what a cartridge device's decrypt_all does.
type cart struct {
	p        func([]byte) // the 68k program decryption, or nil
	pSize    int          // the maincpu bytes p needs
	gfx      *cmcTables   // CMC42 or CMC50 graphics, or nil
	key      int          // the *_GFX_KEY
	m1       bool         // cmc50_m1_decrypt
	sfix     bool         // sfix_decrypt
	pcm2     int          // pcm2_prot_device::decrypt value, 0 for none
	pcm2Swap int          // pcm2_prot_device::swap value, -1 for none
}

// carts are the neogeo_cart slot options neogeo.cpp's GAME()s fix, by the
// decrypt_all of their device in cmc.cpp, pcm2.cpp, sma.cpp and pvc.cpp.
var carts = map[string]cart{
	"rom":         {pcm2Swap: -1},
	"rom_fatfur2": {pcm2Swap: -1}, // protection is in the cartridge's PAL, not the ROMs
	"rom_mslugx":  {pcm2Swap: -1},
	"rom_vliner":  {pcm2Swap: -1},

	"cmc42_zupapa":   {gfx: &cmc42, key: zupapaGFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_mslug3h":  {gfx: &cmc42, key: mslug3GFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_ganryu":   {gfx: &cmc42, key: ganryuGFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_s1945p":   {gfx: &cmc42, key: s1945pGFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_preisle2": {gfx: &cmc42, key: preisle2GFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_bangbead": {gfx: &cmc42, key: bangbeadGFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_nitd":     {gfx: &cmc42, key: nitdGFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_sengoku3": {gfx: &cmc42, key: sengoku3GFXKey, sfix: true, pcm2Swap: -1},
	"cmc42_kof99k":   {gfx: &cmc42, key: kof99GFXKey, sfix: true, pcm2Swap: -1},
	"cmc50_kof2001":  {gfx: &cmc50, key: kof2001GFXKey, m1: true, sfix: true, pcm2Swap: -1},
	"cmc50_kof2000n": {gfx: &cmc50, key: kof2000GFXKey, m1: true, sfix: true, pcm2Swap: -1},
	"cmc50_jockeygp": {gfx: &cmc50, key: jockeygpGFXKey, m1: true, sfix: true, pcm2Swap: -1},

	"pcm2_mslug4": {gfx: &cmc50, key: mslug4GFXKey, m1: true, sfix: true, pcm2: 8, pcm2Swap: -1},
	"pcm2_ms4p":   {gfx: &cmc50, key: mslug4GFXKey, m1: true, pcm2: 8, pcm2Swap: -1},
	"pcm2_rotd":   {gfx: &cmc50, key: rotdGFXKey, m1: true, sfix: true, pcm2: 16, pcm2Swap: -1},
	"pcm2_pnyaa":  {gfx: &cmc50, key: pnyaaGFXKey, m1: true, sfix: true, pcm2: 4, pcm2Swap: -1},

	"sma_kof99":   {p: kof99Decrypt68k, pSize: 0x900000, gfx: &cmc42, key: kof99GFXKey, sfix: true, pcm2Swap: -1},
	"sma_garou":   {p: garouDecrypt68k, pSize: 0x900000, gfx: &cmc42, key: garouGFXKey, sfix: true, pcm2Swap: -1},
	"sma_garouh":  {p: garouhDecrypt68k, pSize: 0x900000, gfx: &cmc42, key: garouGFXKey, sfix: true, pcm2Swap: -1},
	"sma_mslug3":  {p: mslug3Decrypt68k, pSize: 0x900000, gfx: &cmc42, key: mslug3GFXKey, sfix: true, pcm2Swap: -1},
	"sma_mslug3a": {p: mslug3aDecrypt68k, pSize: 0x900000, gfx: &cmc42, key: mslug3GFXKey, sfix: true, pcm2Swap: -1},
	"sma_kof2k":   {p: kof2000Decrypt68k, pSize: 0x900000, gfx: &cmc50, key: kof2000GFXKey, m1: true, sfix: true, pcm2Swap: -1},

	"pvc_mslug5": {p: mslug5Decrypt68k, pSize: 0x800000, gfx: &cmc50, key: mslug5GFXKey, m1: true, sfix: true, pcm2Swap: 2},
	"pvc_svc":    {p: svcPxDecrypt, pSize: 0x800000, gfx: &cmc50, key: svcGFXKey, m1: true, sfix: true, pcm2Swap: 3},
	"pvc_kf2k3":  {p: kof2003Decrypt68k, pSize: 0x900000, gfx: &cmc50, key: kof2003GFXKey, m1: true, sfix: true, pcm2Swap: 5},
	"pvc_kf2k3h": {p: kof2003hDecrypt68k, pSize: 0x900000, gfx: &cmc50, key: kof2003GFXKey, m1: true, sfix: true, pcm2Swap: 5},
}

// Unsupported says why FES refuses the set's cartridge, or "" when it
// handles it.
func (s *Set) Unsupported() string {
	switch {
	case strings.HasPrefix(s.Cart, "boot_"):
		return "it is a bootleg with its own protection"
	case strings.HasPrefix(s.Cart, "k2k2_"):
		return "its KOF2002-family program encryption is not supported"
	case s.Cart == "rom_kof98":
		return "its encrypted 68k program (KOF98) is not supported"
	}
	if _, ok := carts[s.Cart]; !ok {
		return "its cartridge type " + s.Cart + " is not supported"
	}
	return ""
}

// Kind classifies the set's cartridge for reports: "plain", "CMC",
// "CMC+PCM2", "SMA", "PVC" or "refused".
func (s *Set) Kind() string {
	c, ok := carts[s.Cart]
	switch {
	case s.Unsupported() != "" || !ok:
		return "refused"
	case c.pcm2Swap >= 0:
		return "PVC"
	case c.p != nil:
		return "SMA"
	case c.pcm2 != 0:
		return "CMC+PCM2"
	case c.gfx != nil:
		return "CMC"
	}
	return "plain"
}

func (s *Set) region(id RegionID) *Region {
	for i := range s.Regions {
		if s.Regions[i].ID == id {
			return &s.Regions[i]
		}
	}
	return nil
}

// extent is the end of the region's last entry.
func (r *Region) extent() int {
	end := 0
	for _, op := range r.Ops {
		n := op.Length
		if op.Kind == Load {
			n = (op.Length+op.Group-1)/op.Group*(op.Group+op.Skip) - op.Skip
		}
		end = max(end, op.Offset+n)
	}
	return min(end, r.Size)
}

// Sections are a cartridge's .neo sections.
type Sections struct {
	P, S, M, V1, V2, C []byte
}

// SectionSizes returns the P and C section sizes Build makes, from the
// table alone.
func (s *Set) SectionSizes() (p, c int) {
	c0 := carts[s.Cart]
	if r := s.region(Maincpu); r != nil {
		p = r.extent()
		if c0.p != nil {
			p = r.Size
		}
	}
	if r := s.region(Sprites); r != nil {
		c = r.extent()
		if c0.gfx != nil {
			c = r.Size
		}
	}
	return p, c
}

// Build lays the set's ROM files out into its regions, decrypts them as its
// cartridge device does and returns the .neo sections: P the maincpu region,
// S the fix region, M the M1 ROM as the audiocpu region holds it from
// 0x10000, V1 and V2 the ADPCM-A and ADPCM-B regions and C the sprites. A
// region a cartridge decrypts is whole; an untouched one ends at its last
// load. read returns ROMs[i]'s bytes, at least Size of them.
func (s *Set) Build(read func(i int) ([]byte, error)) (Sections, error) {
	if why := s.Unsupported(); why != "" {
		return Sections{}, fmt.Errorf("%w: %s: %s", ErrUnsupported, s.Name, why)
	}
	c := carts[s.Cart]
	files := make([][]byte, len(s.ROMs))
	for i, rom := range s.ROMs {
		data, err := read(i)
		if err != nil {
			return Sections{}, err
		}
		if len(data) < rom.Size {
			return Sections{}, fmt.Errorf("%s: %s is %d bytes, the set loads %d", s.Name, rom.Name, len(data), rom.Size)
		}
		files[i] = data
	}
	var regions [numRegions][]byte
	var ends [numRegions]int
	for _, r := range s.Regions {
		buf := make([]byte, r.Size)
		if r.Fill != 0 {
			for i := range buf {
				buf[i] = r.Fill
			}
		}
		regions[r.ID] = buf // a ROM_COPY may read the region it fills
		for _, op := range r.Ops {
			if err := apply(buf, op, files, &regions); err != nil {
				return Sections{}, fmt.Errorf("%s: %w", s.Name, err)
			}
		}
		if r.BigEndian {
			for i := 0; i+1 < len(buf); i += 2 {
				buf[i], buf[i+1] = buf[i+1], buf[i]
			}
		}
		ends[r.ID] = r.extent()
	}
	need := func(id RegionID, size int, what string) error {
		if len(regions[id]) < size {
			return fmt.Errorf("%s: %s needs a %#x-byte %s region", s.Name, s.Cart, size, what)
		}
		return nil
	}
	if c.p != nil {
		if err := need(Maincpu, c.pSize, "maincpu"); err != nil {
			return Sections{}, err
		}
		c.p(regions[Maincpu])
		ends[Maincpu] = len(regions[Maincpu])
	}
	if c.pcm2Swap >= 0 {
		if err := need(AdpcmA, 0x1000000, "adpcma"); err != nil {
			return Sections{}, err
		}
		pcm2Swap(regions[AdpcmA], c.pcm2Swap)
		ends[AdpcmA] = len(regions[AdpcmA])
	}
	if c.m1 {
		if err := need(Audiocrypt, 0x80000, "audiocrypt"); err != nil {
			return Sections{}, err
		}
		if err := need(Audiocpu, 0x90000, "audiocpu"); err != nil {
			return Sections{}, err
		}
		cmc50M1Decrypt(regions[Audiocrypt], regions[Audiocpu])
		ends[Audiocpu] = 0x90000
	}
	if c.gfx != nil {
		if err := need(Sprites, 4, "sprites"); err != nil {
			return Sections{}, err
		}
		c.gfx.gfxDecrypt(regions[Sprites], c.key)
		ends[Sprites] = len(regions[Sprites])
	}
	if c.sfix {
		if err := need(Fixed, 1, "fixed"); err != nil {
			return Sections{}, err
		}
		sfixDecrypt(regions[Sprites], regions[Fixed])
		ends[Fixed] = len(regions[Fixed])
	}
	if c.pcm2 != 0 {
		pcm2Decrypt(regions[AdpcmA], c.pcm2)
		ends[AdpcmA] = len(regions[AdpcmA])
	}
	var m []byte
	if ends[Audiocpu] > 0x10000 {
		m = regions[Audiocpu][0x10000:ends[Audiocpu]]
	}
	return Sections{
		P: regions[Maincpu][:ends[Maincpu]], S: regions[Fixed][:ends[Fixed]], M: m,
		V1: regions[AdpcmA][:ends[AdpcmA]], V2: regions[AdpcmB][:ends[AdpcmB]], C: regions[Sprites][:ends[Sprites]],
	}, nil
}

// apply is one ROM_START entry, as romload.cpp's read_rom_data, fill_rom_data
// and copy_rom_data do it.
func apply(buf []byte, op Op, files [][]byte, regions *[numRegions][]byte) error {
	switch op.Kind {
	case Fill:
		if op.Offset+op.Length > len(buf) {
			return fmt.Errorf("fill past the region end")
		}
		for i := op.Offset; i < op.Offset+op.Length; i++ {
			buf[i] = op.Value
		}
	case Copy:
		src := regions[op.Source]
		if op.FileOffset+op.Length > len(src) || op.Offset+op.Length > len(buf) {
			return fmt.Errorf("copy outside its regions")
		}
		copy(buf[op.Offset:op.Offset+op.Length], src[op.FileOffset:])
	case Load:
		data := files[op.ROM][op.FileOffset : op.FileOffset+op.Length]
		step := op.Group + op.Skip
		at := op.Offset
		for i := 0; i < len(data); i += op.Group {
			group := data[i:min(i+op.Group, len(data))]
			if at+len(group) > len(buf) {
				return fmt.Errorf("load past the region end")
			}
			for k := range group {
				if op.Reverse {
					buf[at+k] = group[len(group)-1-k]
				} else {
					buf[at+k] = group[k]
				}
			}
			at += step
		}
	}
	return nil
}
