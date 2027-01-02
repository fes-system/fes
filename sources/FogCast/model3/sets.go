package model3

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// CromPatch writes a 32-bit big-endian word inside the 2 MiB fixed CROM region
// (fixed[0x600000 + Offset]) after byte-swapped interleaving.
type CromPatch struct {
	Offset uint32
	Value  uint32
}

// ROM describes a single MAME ROM entry required by a Model 3 set.
type ROM struct {
	Name string
	Size int64
	CRC  uint32
}

// CromBank places a 4-chip interleaved CROM bank (stride=8, chunk=2, byte-swapped)
// at an explicit byte offset inside banked_crom (supporting sparse banks such as
// eca's 0x0/0x1000000/0x3000000, harley's 8 MiB half-bank at 0x3800000, and
// oceanhun's 32 MiB banks at 0x2000000/0x4000000/0x6000000).
type CromBank struct {
	Offset uint32
	Chips  [4]ROM
}

// Set describes a supported Sega Model 3 Step 1.0, Step 1.5, Step 2.0, or Step 2.1 MAME ROM set.
type Set struct {
	Name           string
	Title          string
	Parent         string
	Stepping       uint32
	EncryptionKey  uint32
	InputMode      uint32
	InitSysP1      uint32
	InitAdcLo      uint32
	FixedCrom      [4]ROM // order: .20, .19, .18, .17 (stride=8, chunk=2, byte-swapped)
	BankedCrom     [][4]ROM
	BankedCromAt   []CromBank  // explicit bank offsets and chip sizes (mutually exclusive with BankedCrom)
	VROM           [16]ROM     // order: .26..41 (stride=32, chunk=2, unswapped; 2 MiB or 4 MiB chips)
	SoundPrg       ROM         // raw .21 (up to 512 KiB, zero-padded)
	SoundSamples   [2]ROM      // raw .22 + .24 (2 x 4 MiB)
	SoundSamplesHi [2]ROM      // optional raw .23 + .25 (2 x 4 MiB for 16 MiB sound boards)
	Dsb2Prg        ROM         // optional raw DSB1 (Z80) / DSB2 (68000) program ROM (up to 128 KiB, zero-padded)
	Dsb2Mpeg       []ROM       // optional raw DSB1/DSB2 MPEG Layer II ROM chips (8 MiB, 16 MiB, or 32 MiB total)
	Patches        []CromPatch // optional 32-bit fixed CROM patches
}

// BuiltStream holds the encoded FESM3R1 header and its ordered payload sections.
type BuiltStream struct {
	Header   []byte
	Sections [][]byte
	Size     int64
}

func (s *Set) allROMs() []ROM {
	out := make([]ROM, 0, 4+len(s.BankedCrom)*4+len(s.BankedCromAt)*4+16+1+4+1+len(s.Dsb2Mpeg))
	out = append(out, s.FixedCrom[:]...)
	for _, b := range s.BankedCrom {
		out = append(out, b[:]...)
	}
	for _, b := range s.BankedCromAt {
		out = append(out, b.Chips[:]...)
	}
	out = append(out, s.VROM[:]...)
	out = append(out, s.SoundPrg)
	out = append(out, s.SoundSamples[:]...)
	for _, r := range s.SoundSamplesHi {
		if r.Size > 0 {
			out = append(out, r)
		}
	}
	if s.Dsb2Prg.Size > 0 {
		out = append(out, s.Dsb2Prg)
	}
	out = append(out, s.Dsb2Mpeg...)
	return out
}

// LookupSet returns the Model 3 definition for a set name (case-insensitive).
func LookupSet(name string) *Set {
	key := strings.ToLower(strings.TrimSuffix(path.Base(name), path.Ext(name)))
	if s, ok := setsByName[key]; ok {
		return s
	}
	return nil
}

// MergedClones returns all supported clone sets whose Parent matches parentName,
// sorted by set name. parentName may be an unsupported Step 2.0 merged archive
// (for example "vs2.zip" hosting Step 1.5 "vs215" and "vs215o").
func MergedClones(parentName string) []*Set {
	key := strings.ToLower(strings.TrimSuffix(path.Base(parentName), path.Ext(parentName)))
	var out []*Set
	for _, s := range setsByName {
		if s.Parent != "" && strings.ToLower(s.Parent) == key {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// HasMergedClones reports whether parentName hosts any supported merged clones.
func HasMergedClones(parentName string) bool {
	return len(MergedClones(parentName)) > 0
}

// HasAllROMs checks ZIP directory metadata (CRC32+size then basename+size) to
// report whether zr contains every ROM required by s, without decompressing.
func (s *Set) HasAllROMs(zr *zip.Reader) bool {
	if s == nil || zr == nil {
		return false
	}
	byCRC := make(map[uint32][]uint64, len(zr.File))
	byName := make(map[string][]uint64, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		byCRC[f.CRC32] = append(byCRC[f.CRC32], f.UncompressedSize64)
		base := strings.ToLower(path.Base(f.Name))
		byName[base] = append(byName[base], f.UncompressedSize64)
	}
	for _, r := range s.allROMs() {
		found := false
		for _, sz := range byCRC[r.CRC] {
			if sz == uint64(r.Size) {
				found = true
				break
			}
		}
		if !found {
			for _, sz := range byName[strings.ToLower(r.Name)] {
				if sz == uint64(r.Size) {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

var (
	vf3VROM = [16]ROM{
		{"mpr-19211.26", 2 << 20, 0x9c8f5df1}, {"mpr-19212.27", 2 << 20, 0x75036234},
		{"mpr-19213.28", 2 << 20, 0x67b123cf}, {"mpr-19214.29", 2 << 20, 0xa6f5576b},
		{"mpr-19215.30", 2 << 20, 0xc6fd9f0d}, {"mpr-19216.31", 2 << 20, 0x201bb1ed},
		{"mpr-19217.32", 2 << 20, 0x4dadd41a}, {"mpr-19218.33", 2 << 20, 0xcff91953},
		{"mpr-19219.34", 2 << 20, 0xc610d521}, {"mpr-19220.35", 2 << 20, 0xe62924d0},
		{"mpr-19221.36", 2 << 20, 0x24f83e3c}, {"mpr-19222.37", 2 << 20, 0x61a6aa7d},
		{"mpr-19223.38", 2 << 20, 0x1a8c1980}, {"mpr-19224.39", 2 << 20, 0x0a79a1bd},
		{"mpr-19225.40", 2 << 20, 0x91a985eb}, {"mpr-19226.41", 2 << 20, 0x00091722},
	}
	vf3Banks = [][4]ROM{
		{{"mpr-19196.4", 4 << 20, 0xf386b850}, {"mpr-19195.3", 4 << 20, 0xbd5e27a3}, {"mpr-19194.2", 4 << 20, 0x66254702}, {"mpr-19193.1", 4 << 20, 0x7bab33d2}},
		{{"mpr-19200.8", 4 << 20, 0x74941091}, {"mpr-19199.7", 4 << 20, 0x9f80d6fe}, {"mpr-19198.6", 4 << 20, 0xd8ee5032}, {"mpr-19197.5", 4 << 20, 0xa22d76c9}},
		{{"mpr-19204.12", 4 << 20, 0x2f93310a}, {"mpr-19203.11", 4 << 20, 0x0afa6334}, {"mpr-19202.10", 4 << 20, 0xaaa086c6}, {"mpr-19201.9", 4 << 20, 0x7c4a8c31}},
		{{"mpr-19208.16", 4 << 20, 0x08f30f71}, {"mpr-19207.15", 4 << 20, 0x2ce1612d}, {"mpr-19206.14", 4 << 20, 0x71a98d73}, {"mpr-19205.13", 4 << 20, 0x199c328e}},
	}
	vf3SoundPrg     = ROM{"epr-19231.21", 512 << 10, 0xb416fe96}
	vf3SoundSamples = [2]ROM{{"mpr-19209.22", 4 << 20, 0x3715e38c}, {"mpr-19210.24", 4 << 20, 0xc03d6502}}

	bassVROM = [16]ROM{
		{"mpr-20270.26", 2 << 20, 0xdf68a7a7}, {"mpr-20271.27", 2 << 20, 0x4b01c3a4},
		{"mpr-20272.28", 2 << 20, 0xa658da23}, {"mpr-20273.29", 2 << 20, 0x577e9ffa},
		{"mpr-20274.30", 2 << 20, 0x7c7056ae}, {"mpr-20275.31", 2 << 20, 0xe739f77a},
		{"mpr-20276.32", 2 << 20, 0xcbf966c0}, {"mpr-20277.33", 2 << 20, 0x9c75200b},
		{"mpr-20278.34", 2 << 20, 0xdb3991ba}, {"mpr-20279.35", 2 << 20, 0x995a11b8},
		{"mpr-20280.36", 2 << 20, 0xc2c8f9f5}, {"mpr-20281.37", 2 << 20, 0xda84b967},
		{"mpr-20282.38", 2 << 20, 0x1869ff49}, {"mpr-20283.39", 2 << 20, 0x7d8fb469},
		{"mpr-20284.40", 2 << 20, 0x5c7f3a6f}, {"mpr-20285.41", 2 << 20, 0x4aadc573},
	}
	bassBanks = [][4]ROM{
		{{"mpr-20259.4", 4 << 20, 0x40052562}, {"mpr-20258.3", 4 << 20, 0x7b78b071}, {"mpr-20257.2", 4 << 20, 0x025bc06d}, {"mpr-20256.1", 4 << 20, 0x115302ac}},
		{{"mpr-20263.8", 4 << 20, 0x1cf4cba9}, {"mpr-20262.7", 4 << 20, 0x52b0674d}, {"mpr-20261.6", 4 << 20, 0xb1e9d44a}, {"mpr-20260.5", 4 << 20, 0xc56b4c10}},
		{{"mpr-20267.12", 4 << 20, 0x48989191}, {"mpr-20266.11", 4 << 20, 0xabd2db85}, {"mpr-20265.10", 4 << 20, 0x28f76e3e}, {"mpr-20264.9", 4 << 20, 0x8d995196}},
	}
	bassSoundPrg     = ROM{"epr-20313.21", 512 << 10, 0x863a7857}
	bassSoundSamples = [2]ROM{{"mpr-20268.22", 4 << 20, 0x3631e93e}, {"mpr-20269.24", 4 << 20, 0x105a3181}}

	vs2VROM = [16]ROM{
		{"mpr-19787.26", 2 << 20, 0x856cc4ad}, {"mpr-19788.27", 2 << 20, 0x72ef970a},
		{"mpr-19789.28", 2 << 20, 0x076add9a}, {"mpr-19790.29", 2 << 20, 0x74ce238c},
		{"mpr-19791.30", 2 << 20, 0x75a98f96}, {"mpr-19792.31", 2 << 20, 0x85c81633},
		{"mpr-19793.32", 2 << 20, 0x7f288cc4}, {"mpr-19794.33", 2 << 20, 0xe0c1c370},
		{"mpr-19795.34", 2 << 20, 0x90989b20}, {"mpr-19796.35", 2 << 20, 0x5d1aab8d},
		{"mpr-19797.36", 2 << 20, 0xf5edc891}, {"mpr-19798.37", 2 << 20, 0xae2da90f},
		{"mpr-19799.38", 2 << 20, 0x92b18ad7}, {"mpr-19800.39", 2 << 20, 0x4a57b16c},
		{"mpr-19801.40", 2 << 20, 0xbeb79a00}, {"mpr-19802.41", 2 << 20, 0xf2c3a7b7},
	}
	vs2Banks = [][4]ROM{
		{{"mpr-19772.4", 4 << 20, 0x6db7b9d0}, {"mpr-19771.3", 4 << 20, 0x189c510f}, {"mpr-19770.2", 4 << 20, 0x91f690b0}, {"mpr-19769.1", 4 << 20, 0xdc020031}},
		{{"mpr-19776.8", 4 << 20, 0x5b31c7c1}, {"mpr-19775.7", 4 << 20, 0xa6b32bd9}, {"mpr-19774.6", 4 << 20, 0x1d61d287}, {"mpr-19773.5", 4 << 20, 0x4e381ae7}},
		{{"mpr-19780.12", 4 << 20, 0x38508791}, {"mpr-19779.11", 4 << 20, 0x2242b21b}, {"mpr-19778.10", 4 << 20, 0x2192b189}, {"mpr-19777.9", 4 << 20, 0xc8f216a6}},
		{{"mpr-19784.16", 4 << 20, 0xa1cc70be}, {"mpr-19783.15", 4 << 20, 0x47c3d726}, {"mpr-19782.14", 4 << 20, 0x43b43eef}, {"mpr-19781.13", 4 << 20, 0x783213f4}},
	}
	vs2SoundPrg     = ROM{"epr-19807.21", 512 << 10, 0x9641cbaf}
	vs2SoundSamples = [2]ROM{{"mpr-19785.22", 4 << 20, 0xe7d190e3}, {"mpr-19786.24", 4 << 20, 0xb08d889b}}

	vs298Banks = [][4]ROM{
		{{"mpr-20894.4", 4 << 20, 0x09c065cc}, {"mpr-20893.3", 4 << 20, 0x5c83dcaa}, {"mpr-20892.2", 4 << 20, 0x8e5d3fe7}, {"mpr-20891.1", 4 << 20, 0x9ecb0b39}},
		vs2Banks[1],
		{{"mpr-20898.12", 4 << 20, 0x94040d37}, {"mpr-20897.11", 4 << 20, 0xc5cf067a}, {"mpr-20896.10", 4 << 20, 0xbf1cbd5e}, {"mpr-20895.9", 4 << 20, 0x9b51cbf5}},
		{{"mpr-20902.16", 4 << 20, 0xf4d3ff3a}, {"mpr-20901.15", 4 << 20, 0x3492ddc8}, {"mpr-20900.14", 4 << 20, 0x7a38b571}, {"mpr-20899.13", 4 << 20, 0x65422425}},
	}
	vs298SoundPrg     = ROM{"epr-20921.21", 512 << 10, 0x30f032a7}
	vs298SoundSamples = [2]ROM{{"mpr-20903.22", 4 << 20, 0xe343e131}, {"mpr-20904.24", 4 << 20, 0x21a91b84}}

	vs299Banks = [][4]ROM{
		{{"mpr-21500.4", 4 << 20, 0x8c43964b}, {"mpr-21499.3", 4 << 20, 0x2cc4c1f1}, {"mpr-21498.2", 4 << 20, 0x4f53d6e0}, {"mpr-21497.1", 4 << 20, 0x8ea759a1}},
		{{"mpr-21504.8", 4 << 20, 0x7aae557e}, {"mpr-21503.7", 4 << 20, 0xc9e1de6b}, {"mpr-21502.6", 4 << 20, 0x921486be}, {"mpr-21501.5", 4 << 20, 0x08bc2185}},
		{{"mpr-21508.12", 4 << 20, 0x2e8f798e}, {"mpr-21507.11", 4 << 20, 0x1d8eb68b}, {"mpr-21506.10", 4 << 20, 0x2c1477c7}, {"mpr-21505.9", 4 << 20, 0xe169ff72}},
		{{"mpr-21512.16", 4 << 20, 0x7cb2b05c}, {"mpr-21511.15", 4 << 20, 0x5ad9660c}, {"mpr-21510.14", 4 << 20, 0xf47489a4}, {"mpr-21509.13", 4 << 20, 0x9a65e6b4}},
	}
	vs299VROM = [16]ROM{
		{"mpr-21515.26", 2 << 20, 0x8ce9910b}, {"mpr-21516.27", 2 << 20, 0x8971a753},
		{"mpr-21517.28", 2 << 20, 0x55a4533b}, {"mpr-21518.29", 2 << 20, 0x4134026c},
		{"mpr-21519.30", 2 << 20, 0xef6757de}, {"mpr-21520.31", 2 << 20, 0xc53be8cc},
		{"mpr-21521.32", 2 << 20, 0xabb501dc}, {"mpr-21522.33", 2 << 20, 0xe3b79973},
		{"mpr-21523.34", 2 << 20, 0xfe4d1eac}, {"mpr-21524.35", 2 << 20, 0x8633b6e9},
		{"mpr-21525.36", 2 << 20, 0x3c490167}, {"mpr-21526.37", 2 << 20, 0x5fe5f9b0},
		{"mpr-21527.38", 2 << 20, 0x10d0fe7e}, {"mpr-21528.39", 2 << 20, 0x4e346a6c},
		{"mpr-21529.40", 2 << 20, 0x9a731a00}, {"mpr-21530.41", 2 << 20, 0x78400d5e},
	}
	vs299SoundPrg     = ROM{"epr-21539a.21", 512 << 10, 0xa1d3e00e}
	vs299SoundSamples = [2]ROM{{"mpr-21513.22", 4 << 20, 0xcca1cc00}, {"mpr-21514.24", 4 << 20, 0x6cedd292}}

	scudVROM = [16]ROM{
		{"mpr-19672.26", 2 << 20, 0x588c29fd}, {"mpr-19673.27", 2 << 20, 0x156abaa9},
		{"mpr-19674.28", 2 << 20, 0xc7b0f98c}, {"mpr-19675.29", 2 << 20, 0xff113396},
		{"mpr-19676.30", 2 << 20, 0xfd852ead}, {"mpr-19677.31", 2 << 20, 0xc6ac0347},
		{"mpr-19678.32", 2 << 20, 0xb8819cfe}, {"mpr-19679.33", 2 << 20, 0xe126c3e3},
		{"mpr-19680.34", 2 << 20, 0x00ea5cef}, {"mpr-19681.35", 2 << 20, 0xc949325f},
		{"mpr-19682.36", 2 << 20, 0xce5ca065}, {"mpr-19683.37", 2 << 20, 0xe5856419},
		{"mpr-19684.38", 2 << 20, 0x56f6ec97}, {"mpr-19685.39", 2 << 20, 0x42b49304},
		{"mpr-19686.40", 2 << 20, 0x84eed592}, {"mpr-19687.41", 2 << 20, 0x776ce694},
	}
	scudBanks = [][4]ROM{
		{{"mpr-19661.04", 4 << 20, 0x8e3fd241}, {"mpr-19660.03", 4 << 20, 0xd999c935}, {"mpr-19659.02", 4 << 20, 0xc47e7002}, {"mpr-19658.01", 4 << 20, 0xd523235c}},
		{{"mpr-19665.08", 4 << 20, 0xf97c78f9}, {"mpr-19664.07", 4 << 20, 0xb9d11294}, {"mpr-19663.06", 4 << 20, 0xf6af1ca4}, {"mpr-19662.05", 4 << 20, 0x3c700eff}},
		{{"mpr-19669.12", 4 << 20, 0xcdc43c61}, {"mpr-19668.11", 4 << 20, 0x0b4dd8d5}, {"mpr-19667.10", 4 << 20, 0xa8676799}, {"mpr-19666.09", 4 << 20, 0xb53dc97f}},
	}
	scudSoundPrg     = ROM{"epr-19692.21", 512 << 10, 0xa94f5521}
	scudSoundSamples = [2]ROM{{"mpr-19670.22", 4 << 20, 0xbd31cc06}, {"mpr-19671.24", 4 << 20, 0x8e8526ab}}
	scudDsb1Prg      = ROM{"epr-19612.2", 128 << 10, 0x13978fd4}
	scudDsb1Mpeg     = []ROM{
		{"mpr-19603.57", 2 << 20, 0xb1b1765f}, {"mpr-19604.58", 2 << 20, 0x6ac85b49},
		{"mpr-19605.59", 2 << 20, 0xbec891eb}, {"mpr-19606.60", 2 << 20, 0xadad46b2},
	}

	scuddxVROM = [16]ROM{
		{"mpr-19574.26", 2 << 20, 0x9be8f314}, {"mpr-19573.27", 2 << 20, 0x57b61d65},
		{"mpr-19576.28", 2 << 20, 0x85f9b587}, {"mpr-19575.29", 2 << 20, 0xdab11c34},
		{"mpr-19578.30", 2 << 20, 0xae882c42}, {"mpr-19577.31", 2 << 20, 0x36a1fe5d},
		{"mpr-19580.32", 2 << 20, 0x62503cee}, {"mpr-19579.33", 2 << 20, 0xaf9698d0},
		{"mpr-19582.34", 2 << 20, 0xc8b9cf1a}, {"mpr-19581.35", 2 << 20, 0x8863c2d7},
		{"mpr-19584.36", 2 << 20, 0x256b056c}, {"mpr-19583.37", 2 << 20, 0xc22cb5aa},
		{"mpr-19586.38", 2 << 20, 0xac37163e}, {"mpr-19585.39", 2 << 20, 0xe2598012},
		{"mpr-19588.40", 2 << 20, 0x42e20ae9}, {"mpr-19587.41", 2 << 20, 0xc288c910},
	}
	scuddxBanks = [][4]ROM{
		{{"mpr-19589.4", 4 << 20, 0x5482238f}, {"mpr-19590.3", 4 << 20, 0xa5cd4718}, {"mpr-19591.2", 4 << 20, 0x48e1aaff}, {"mpr-19592.1", 4 << 20, 0xd9003b6f}},
		{{"mpr-19593.8", 4 << 20, 0x21e48ff8}, {"mpr-19594.7", 4 << 20, 0x654c26b0}, {"mpr-19595.6", 4 << 20, 0xd06fd9d6}, {"mpr-19596.5", 4 << 20, 0x5672e3f4}},
		{{"mpr-19597.12", 4 << 20, 0x4d0ffe60}, {"mpr-19598.11", 4 << 20, 0xa081592e}, {"mpr-19599.10", 4 << 20, 0x65c1d33c}, {"mpr-19600.9", 4 << 20, 0xa25da127}},
	}
	scuddxSoundSamples = [2]ROM{{"mpr-19601.22", 4 << 20, 0xba350fcc}, {"mpr-19602.24", 4 << 20, 0xa92231c1}}

	scudplusBanks = [][4]ROM{
		scudBanks[0], scudBanks[1], scudBanks[2],
		{{"mpr-20100.16", 4 << 20, 0xc99e2c01}, {"mpr-20099.15", 4 << 20, 0xfc9bd7d9}, {"mpr-20098.14", 4 << 20, 0x8355fa41}, {"mpr-20097.13", 4 << 20, 0x269a9dbe}},
	}
	scudplusSoundPrg     = ROM{"epr-20096a.21", 512 << 10, 0x0fef288b}
	scudplusSoundSamples = [2]ROM{scudSoundSamples[0], {"mpr-20101.24", 4 << 20, 0x66d1e31f}}

	lostwsgaBanks = [][4]ROM{
		{{"mpr-19921.4", 4 << 20, 0x9af3227f}, {"mpr-19920.3", 4 << 20, 0x8df33574}, {"mpr-19919.2", 4 << 20, 0xff119949}, {"mpr-19918.1", 4 << 20, 0x95b690e9}},
		{{"mpr-19925.8", 4 << 20, 0xcfa4bb49}, {"mpr-19924.7", 4 << 20, 0x4ee3ddc5}, {"mpr-19923.6", 4 << 20, 0xed515cb2}, {"mpr-19922.5", 4 << 20, 0x4dfd7fc6}},
		{{"mpr-19929.12", 4 << 20, 0x16491f63}, {"mpr-19928.11", 4 << 20, 0x9afd5d4a}, {"mpr-19927.10", 4 << 20, 0x0c96ef11}, {"mpr-19926.9", 4 << 20, 0x05a232e0}},
		{{"mpr-19933.16", 4 << 20, 0x8e2acd3b}, {"mpr-19932.15", 4 << 20, 0x04389385}, {"mpr-19931.14", 4 << 20, 0x448a5007}, {"mpr-19930.13", 4 << 20, 0xb598c2f2}},
	}
	lostwsgaVROM = [16]ROM{
		{"mpr-19902.26", 2 << 20, 0x178bd471}, {"mpr-19903.27", 2 << 20, 0xfe575871},
		{"mpr-19904.28", 2 << 20, 0x57971d7d}, {"mpr-19905.29", 2 << 20, 0x6fa122ee},
		{"mpr-19906.30", 2 << 20, 0xa5b16dd9}, {"mpr-19907.31", 2 << 20, 0x84a425cd},
		{"mpr-19908.32", 2 << 20, 0x7702aa7c}, {"mpr-19909.33", 2 << 20, 0x8fca65f9},
		{"mpr-19910.34", 2 << 20, 0x1ef585e2}, {"mpr-19911.35", 2 << 20, 0xca26a48d},
		{"mpr-19912.36", 2 << 20, 0xffe000e0}, {"mpr-19913.37", 2 << 20, 0xc003049e},
		{"mpr-19914.38", 2 << 20, 0x3c21a953}, {"mpr-19915.39", 2 << 20, 0xfd0f2a2b},
		{"mpr-19916.40", 2 << 20, 0x10b0c52e}, {"mpr-19917.41", 2 << 20, 0x3035833b},
	}
	lostwsgaSoundSamples = [2]ROM{{"mpr-19934.22", 4 << 20, 0xc7d8e194}, {"mpr-19935.24", 4 << 20, 0x91c1b618}}

	// Step 2.0 / 2.1 64 MiB-VROM shared assets
	fvipers2VROM = [16]ROM{
		{"mpr-20580.26", 4 << 20, 0x6d42775e}, {"mpr-20581.27", 4 << 20, 0xac9eec04},
		{"mpr-20582.28", 4 << 20, 0xb202f7bd}, {"mpr-20583.29", 4 << 20, 0x0d6d508a},
		{"mpr-20584.30", 4 << 20, 0xeccf4de6}, {"mpr-20585.31", 4 << 20, 0xb383f4e5},
		{"mpr-20586.32", 4 << 20, 0xe7cd5dfb}, {"mpr-20587.33", 4 << 20, 0xe2b2abe1},
		{"mpr-20588.34", 4 << 20, 0x84f4162d}, {"mpr-20589.35", 4 << 20, 0x4e653d02},
		{"mpr-20590.36", 4 << 20, 0x527049be}, {"mpr-20591.37", 4 << 20, 0x3be20243},
		{"mpr-20592.38", 4 << 20, 0xd7985b28}, {"mpr-20593.39", 4 << 20, 0xe670c4d3},
		{"mpr-20594.40", 4 << 20, 0x35578240}, {"mpr-20595.41", 4 << 20, 0x1d4a2cad},
	}
	fvipers2BanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-20563.4", 4 << 20, 0x999848ac}, {"mpr-20562.3", 4 << 20, 0x96e4942e}, {"mpr-20561.2", 4 << 20, 0x38a0f112}, {"mpr-20560.1", 4 << 20, 0xb0f6584d}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-20567.8", 4 << 20, 0x80f4eba7}, {"mpr-20566.7", 4 << 20, 0x2901883b}, {"mpr-20565.6", 4 << 20, 0xd6bbe638}, {"mpr-20564.5", 4 << 20, 0xbe69fca0}}},
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-20571.12", 4 << 20, 0x40b459af}, {"mpr-20570.11", 4 << 20, 0x2c0d91fc}, {"mpr-20569.10", 4 << 20, 0x136c014f}, {"mpr-20568.9", 4 << 20, 0xff23cf1c}}},
		{Offset: 0x3000000, Chips: [4]ROM{{"mpr-20575.16", 4 << 20, 0xebc99d8a}, {"mpr-20574.15", 4 << 20, 0x68567771}, {"mpr-20573.14", 4 << 20, 0xe0dee793}, {"mpr-20572.13", 4 << 20, 0xd4a41a0b}}},
	}
	fvipers2SoundPrg       = ROM{"epr-20600a.21", 512 << 10, 0xf0e7db7e}
	fvipers2SoundSamples   = [2]ROM{{"mpr-20576", 4 << 20, 0x1eeb540b}, {"mpr-20578", 4 << 20, 0xd222f2d4}}
	fvipers2SoundSamplesHi = [2]ROM{{"mpr-20577", 4 << 20, 0x3b236187}, {"mpr-20579", 4 << 20, 0x08788436}}
	oceanhunVROM           = [16]ROM{
		{"mpr-21098.26", 4 << 20, 0x91e71855}, {"mpr-21099.27", 4 << 20, 0x308a2768},
		{"mpr-21100.28", 4 << 20, 0x5149b286}, {"mpr-21101.29", 4 << 20, 0xe9ed4250},
		{"mpr-21102.30", 4 << 20, 0x06c6d4fc}, {"mpr-21103.31", 4 << 20, 0x17c4b27a},
		{"mpr-21104.32", 4 << 20, 0xf6f80ffb}, {"mpr-21105.33", 4 << 20, 0x99bdb52b},
		{"mpr-21106.34", 4 << 20, 0xad2b7981}, {"mpr-21107.35", 4 << 20, 0xe108ff62},
		{"mpr-21108.36", 4 << 20, 0xcddc7a6e}, {"mpr-21109.37", 4 << 20, 0x92d6141d},
		{"mpr-21110.38", 4 << 20, 0x4d6e3148}, {"mpr-21111.39", 4 << 20, 0x0a046d7a},
		{"mpr-21112.40", 4 << 20, 0x9afd9feb}, {"mpr-21113.41", 4 << 20, 0x864bf325},
	}
	oceanhunBanksAt = []CromBank{
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21085.8", 8 << 20, 0x2b7224d3}, {"mpr-21084.7", 8 << 20, 0xc1c6b554}, {"mpr-21083.6", 8 << 20, 0xfdec6a23}, {"mpr-21082.5", 8 << 20, 0x5056ad33}}},
		{Offset: 0x4000000, Chips: [4]ROM{{"mpr-21089.12", 8 << 20, 0x2e8f88bd}, {"mpr-21088.11", 8 << 20, 0x7ed71c8c}, {"mpr-21087.10", 8 << 20, 0xcff28641}, {"mpr-21086.9", 8 << 20, 0x3f12e1d0}}},
		{Offset: 0x6000000, Chips: [4]ROM{{"mpr-21093.16", 8 << 20, 0xbdfbf357}, {"mpr-21092.15", 8 << 20, 0x5b1ced40}, {"mpr-21091.14", 8 << 20, 0x10671951}, {"mpr-21090.13", 8 << 20, 0x749d7979}}},
	}
	oceanhunSoundPrg       = ROM{"epr-21118.21", 512 << 10, 0x598c00f0}
	oceanhunSoundSamples   = [2]ROM{{"mpr-21094.22", 4 << 20, 0xc262b80a}, {"mpr-21096.24", 4 << 20, 0x0a0021a0}}
	oceanhunSoundSamplesHi = [2]ROM{{"mpr-21095.23", 4 << 20, 0x16d27a0a}, {"mpr-21097.25", 4 << 20, 0x0d8033fc}}
	lamachinVROM           = [16]ROM{
		{"mpr-21467.26", 4 << 20, 0x73635100}, {"mpr-21468.27", 4 << 20, 0x462e5c81},
		{"mpr-21469.28", 4 << 20, 0x4ba3f192}, {"mpr-21470.29", 4 << 20, 0x670f0df5},
		{"mpr-21471.30", 4 << 20, 0x1f07e6e3}, {"mpr-21472.31", 4 << 20, 0xe6dc64a3},
		{"mpr-21473.32", 4 << 20, 0xd1c9b54a}, {"mpr-21474.33", 4 << 20, 0xaa2f19ae},
		{"mpr-21475.34", 4 << 20, 0xbae9b381}, {"mpr-21476.35", 4 << 20, 0x3833df51},
		{"mpr-21477.36", 4 << 20, 0x46032c35}, {"mpr-21478.37", 4 << 20, 0x35ef75b8},
		{"mpr-21479.38", 4 << 20, 0x783e8ece}, {"mpr-21480.39", 4 << 20, 0xc947bcb8},
		{"mpr-21481.40", 4 << 20, 0x6ce566ac}, {"mpr-21482.41", 4 << 20, 0xe995f554},
	}
	lamachinBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21454.4", 4 << 20, 0x97ff94a7}, {"mpr-21453.3", 4 << 20, 0x082d98ab}, {"mpr-21452.2", 4 << 20, 0x01ac050c}, {"mpr-21451.1", 4 << 20, 0x42bdc56c}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-21458.8", 4 << 20, 0xb748f5a1}, {"mpr-21457.7", 4 << 20, 0x2034dbd4}, {"mpr-21456.6", 4 << 20, 0x73a50547}, {"mpr-21455.5", 4 << 20, 0x0b4a3cc5}}},
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21462.12", 4 << 20, 0x03d22ee8}, {"mpr-21461.11", 4 << 20, 0x33d8f0da}, {"mpr-21460.10", 4 << 20, 0x02268361}, {"mpr-21459.9", 4 << 20, 0x71a7b6b3}}},
	}
	lamachinSoundPrg       = ROM{"epr-21487.21", 512 << 10, 0xc2942448}
	lamachinSoundSamples   = [2]ROM{{"mpr-21463.22", 4 << 20, 0x0e6d6c0e}, {"mpr-21465.24", 4 << 20, 0x1a62d925}}
	lamachinSoundSamplesHi = [2]ROM{{"mpr-21464.23", 4 << 20, 0x8230c1de}, {"mpr-21466.25", 4 << 20, 0xca20359e}}
	ecaVROM                = [16]ROM{
		{"mpr-22854.26", 4 << 20, 0x97a23d16}, {"mpr-22855.27", 4 << 20, 0x7249cdc9},
		{"mpr-22856.28", 4 << 20, 0x9c0d1d1b}, {"mpr-22857.29", 4 << 20, 0x44e6ce2b},
		{"mpr-22858.30", 4 << 20, 0x0af40aae}, {"mpr-22859.31", 4 << 20, 0xc64f0158},
		{"mpr-22860.32", 4 << 20, 0x053af14b}, {"mpr-22861.33", 4 << 20, 0xd26343da},
		{"mpr-22862.34", 4 << 20, 0x38347c14}, {"mpr-22863.35", 4 << 20, 0x28b558e6},
		{"mpr-22864.36", 4 << 20, 0x31ed02f6}, {"mpr-22865.37", 4 << 20, 0x3e3a211a},
		{"mpr-22866.38", 4 << 20, 0xa863a3c8}, {"mpr-22867.39", 4 << 20, 0x1ce6c7b2},
		{"mpr-22868.40", 4 << 20, 0x2db40cf8}, {"mpr-22869.41", 4 << 20, 0xc6d62634},
	}
	ecaBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-22873.4", 4 << 20, 0xdd406330}, {"mpr-22872.3", 4 << 20, 0x4fde63a1}, {"mpr-22871.2", 4 << 20, 0xcf5bb5b5}, {"mpr-22870.1", 4 << 20, 0x52054043}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-22877.8", 4 << 20, 0xe53b8764}, {"mpr-22876.7", 4 << 20, 0xa7561249}, {"mpr-22875.6", 4 << 20, 0x1bb5c018}, {"mpr-22874.5", 4 << 20, 0x5e990497}}},
		{Offset: 0x3000000, Chips: [4]ROM{{"epr-22885.16", 4 << 20, 0x3525b46d}, {"epr-22884.15", 4 << 20, 0x254c3b63}, {"epr-22883.14", 4 << 20, 0x86d90148}, {"epr-22882.13", 4 << 20, 0xb161416f}}},
	}
	ecaSoundPrg       = ROM{"epr-22886.21", 512 << 10, 0x374ec1c6}
	ecaSoundSamples   = [2]ROM{{"mpr-22887.22", 4 << 20, 0x7d04a867}, {"mpr-22889.24", 4 << 20, 0x4f9ba45d}}
	ecaSoundSamplesHi = [2]ROM{{"mpr-22888.23", 4 << 20, 0x018fcf22}, {"mpr-22890.25", 4 << 20, 0xb638bd7c}}
	harleyVROM        = [16]ROM{
		{"mpr-20377.26", 4 << 20, 0x4d2887e5}, {"mpr-20378.27", 4 << 20, 0x5ad7c0ec},
		{"mpr-20379.28", 4 << 20, 0x1e51c9f0}, {"mpr-20380.29", 4 << 20, 0xe10d35ae},
		{"mpr-20381.30", 4 << 20, 0x76cd36a2}, {"mpr-20382.31", 4 << 20, 0xf089ae37},
		{"mpr-20383.32", 4 << 20, 0x9e96d3be}, {"mpr-20384.33", 4 << 20, 0x5bdfbb52},
		{"mpr-20385.34", 4 << 20, 0x12db1729}, {"mpr-20386.35", 4 << 20, 0xdb2ccaf8},
		{"mpr-20387.36", 4 << 20, 0xc5dde91b}, {"mpr-20388.37", 4 << 20, 0xaeaa862e},
		{"mpr-20389.38", 4 << 20, 0x49bb6593}, {"mpr-20390.39", 4 << 20, 0x1d4a8efe},
		{"mpr-20391.40", 4 << 20, 0x5dc452dc}, {"mpr-20392.41", 4 << 20, 0x892208cb},
	}
	harleyBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-20364.4", 4 << 20, 0xa2a68ef2}, {"mpr-20363.3", 4 << 20, 0x3e3cc6ff}, {"mpr-20362.2", 4 << 20, 0xf7e60dfd}, {"mpr-20361.1", 4 << 20, 0xddb66c2f}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-20368.8", 4 << 20, 0x100c9846}, {"mpr-20367.7", 4 << 20, 0x6c3f9748}, {"mpr-20366.6", 4 << 20, 0x45e3850e}, {"mpr-20365.5", 4 << 20, 0x7dd50361}}},
		{Offset: 0x3800000, Chips: [4]ROM{{"epr-20412.16", 2 << 20, 0x0d51bb34}, {"epr-20411.15", 2 << 20, 0x848daaf7}, {"epr-20410.14", 2 << 20, 0x98b126f2}, {"epr-20409.13", 2 << 20, 0x58caaa75}}},
	}
	harleySoundPrg       = ROM{"epr-20397.21", 512 << 10, 0x5b20b54a}
	harleySoundSamples   = [2]ROM{{"mpr-20373.22", 4 << 20, 0xc684e8a3}, {"mpr-20375.24", 4 << 20, 0x906ace86}}
	harleySoundSamplesHi = [2]ROM{{"mpr-20374.23", 4 << 20, 0xfcf6ea21}, {"mpr-20376.25", 4 << 20, 0xdeeed366}}
	von2VROM             = [16]ROM{
		{"mpr-20667.26", 4 << 20, 0x321e006f}, {"mpr-20668.27", 4 << 20, 0xc2dd8053},
		{"mpr-20669.28", 4 << 20, 0x63432497}, {"mpr-20670.29", 4 << 20, 0xf7b554fd},
		{"mpr-20671.30", 4 << 20, 0xfee1a49b}, {"mpr-20672.31", 4 << 20, 0xe4b8c6e6},
		{"mpr-20673.32", 4 << 20, 0xe7b6403b}, {"mpr-20674.33", 4 << 20, 0x9be22e13},
		{"mpr-20675.34", 4 << 20, 0x6a7c3862}, {"mpr-20676.35", 4 << 20, 0xdd299648},
		{"mpr-20677.36", 4 << 20, 0x3fc5f330}, {"mpr-20678.37", 4 << 20, 0x62f794a1},
		{"mpr-20679.38", 4 << 20, 0x35a37c53}, {"mpr-20680.39", 4 << 20, 0x81fec46e},
		{"mpr-20681.40", 4 << 20, 0xd517873b}, {"mpr-20682.41", 4 << 20, 0x5b43250c},
	}
	von2BanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-20650.4", 4 << 20, 0x81f96649}, {"mpr-20649.3", 4 << 20, 0xb8fd56ba}, {"mpr-20648.2", 4 << 20, 0x107309e0}, {"mpr-20647.1", 4 << 20, 0xe8586380}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-20654.8", 4 << 20, 0x763ef905}, {"mpr-20653.7", 4 << 20, 0x858e6bba}, {"mpr-20652.6", 4 << 20, 0x64c6fbb6}, {"mpr-20651.5", 4 << 20, 0x8373cab3}}},
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-20658.12", 4 << 20, 0xb80175b9}, {"mpr-20657.11", 4 << 20, 0x14bf8964}, {"mpr-20656.10", 4 << 20, 0x466bee13}, {"mpr-20655.9", 4 << 20, 0xf0a471e9}}},
		{Offset: 0x3000000, Chips: [4]ROM{{"mpr-20662.16", 4 << 20, 0x7130cb61}, {"mpr-20661.15", 4 << 20, 0x50e6189e}, {"mpr-20660.14", 4 << 20, 0xd961d385}, {"mpr-20659.13", 4 << 20, 0xedb63e7b}}},
	}
	von2SoundPrg       = ROM{"epr-20687.21", 512 << 10, 0xfa084de5}
	von2SoundSamples   = [2]ROM{{"mpr-20663.22", 4 << 20, 0x977eb6a4}, {"mpr-20665.24", 4 << 20, 0x0efc0ca8}}
	von2SoundSamplesHi = [2]ROM{{"mpr-20664.23", 4 << 20, 0x89220782}, {"mpr-20666.25", 4 << 20, 0x3ecb2606}}
	skichampVROM       = [16]ROM{
		{"mpr-20336.26", 4 << 20, 0x261e3d39}, {"mpr-20337.27", 4 << 20, 0x2c7e9eb8},
		{"mpr-20338.28", 4 << 20, 0x0aa626df}, {"mpr-20339.29", 4 << 20, 0x7af05417},
		{"mpr-20340.30", 4 << 20, 0x82ef4a21}, {"mpr-20341.31", 4 << 20, 0x9373096e},
		{"mpr-20342.32", 4 << 20, 0xef98cd37}, {"mpr-20343.33", 4 << 20, 0x9825a46b},
		{"mpr-20344.34", 4 << 20, 0xacbbcd68}, {"mpr-20345.35", 4 << 20, 0x431e7585},
		{"mpr-20346.36", 4 << 20, 0x4f87f2d2}, {"mpr-20347.37", 4 << 20, 0x389a2d98},
		{"mpr-20348.38", 4 << 20, 0x8be8d4d2}, {"mpr-20349.39", 4 << 20, 0xa3240428},
		{"mpr-20350.40", 4 << 20, 0xc48f9ace}, {"mpr-20351.41", 4 << 20, 0x1fbd3e10},
	}
	skichampBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-20321.4", 4 << 20, 0x698a97ee}, {"mpr-20320.3", 4 << 20, 0xedc9a9e5}, {"mpr-20319.2", 4 << 20, 0x228047f3}, {"mpr-20318.1", 4 << 20, 0xb0cad2c8}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-20325.8", 4 << 20, 0xcb0eb133}, {"mpr-20324.7", 4 << 20, 0x8f5848d0}, {"mpr-20323.6", 4 << 20, 0x075de2ae}, {"mpr-20322.5", 4 << 20, 0x2f69b205}}},
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-20329.12", 4 << 20, 0x0807ea33}, {"mpr-20328.11", 4 << 20, 0x5fa5e9f5}, {"mpr-20327.10", 4 << 20, 0xf55f51b2}, {"mpr-20326.9", 4 << 20, 0xb63e1cb4}}},
		{Offset: 0x3000000, Chips: [4]ROM{{"mpr-20333.16", 4 << 20, 0x76b8e0fa}, {"mpr-20332.15", 4 << 20, 0x500db1ee}, {"mpr-20331.14", 4 << 20, 0xc4c45fb1}, {"mpr-20330.13", 4 << 20, 0xfbc7bbd5}}},
	}
	skichampSoundPrg     = ROM{"epr-20356.21", 512 << 10, 0x4e4015d0}
	skichampSoundSamples = [2]ROM{{"mpr-20334.22", 4 << 20, 0xde1d67cd}, {"mpr-20335.24", 4 << 20, 0x7300d0a2}}
	magtruckVROM         = [16]ROM{
		{"mpr-21407.26", 4 << 20, 0x3ffb416c}, {"mpr-21408.27", 4 << 20, 0x3e00a7ef},
		{"mpr-21409.28", 4 << 20, 0xa4673bbf}, {"mpr-21410.29", 4 << 20, 0xc9f43b4a},
		{"mpr-21411.30", 4 << 20, 0xf14957c7}, {"mpr-21412.31", 4 << 20, 0xec24091f},
		{"mpr-21413.32", 4 << 20, 0xea9049e0}, {"mpr-21414.33", 4 << 20, 0x79bc5ffd},
		{"mpr-21415.34", 4 << 20, 0xf96fe7a2}, {"mpr-21416.35", 4 << 20, 0x84a08b3e},
		{"mpr-21417.36", 4 << 20, 0x6094975c}, {"mpr-21418.37", 4 << 20, 0x7bb868ba},
		{"mpr-21419.38", 4 << 20, 0xbe7325c2}, {"mpr-21420.39", 4 << 20, 0x8b577e7b},
		{"mpr-21421.40", 4 << 20, 0x71e4e9fc}, {"mpr-21422.41", 4 << 20, 0xfeca77a5},
	}
	magtruckBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21426.4", 4 << 20, 0xce77e26e}, {"mpr-21425.3", 4 << 20, 0xad235849}, {"mpr-21424.2", 4 << 20, 0x25358fdf}, {"mpr-21423.1", 4 << 20, 0x4ee0060a}}},
	}
	magtruckSoundPrg       = ROM{"epr-21438.21", 512 << 10, 0x6815af9e}
	magtruckSoundSamples   = [2]ROM{{"mpr-21427.22", 4 << 20, 0x884566f6}, {"mpr-21428.24", 4 << 20, 0x162d1e43}}
	magtruckSoundSamplesHi = [2]ROM{{"mpr-21431.23", 4 << 20, 0x0ef8f7bb}, {"mpr-21432.25", 4 << 20, 0x59c0f6df}}
	srally2VROM            = [16]ROM{
		{"mpr-20616.26", 4 << 20, 0xe11dcf8b}, {"mpr-20617.27", 4 << 20, 0x96acef3f},
		{"mpr-20618.28", 4 << 20, 0x6c281281}, {"mpr-20619.29", 4 << 20, 0x0fa65819},
		{"mpr-20620.30", 4 << 20, 0xee79585f}, {"mpr-20621.31", 4 << 20, 0x3a99148f},
		{"mpr-20622.32", 4 << 20, 0x0618f056}, {"mpr-20623.33", 4 << 20, 0xccf31b85},
		{"mpr-20624.34", 4 << 20, 0x90f30936}, {"mpr-20625.35", 4 << 20, 0x04f804fa},
		{"mpr-20626.36", 4 << 20, 0x2d6c97d6}, {"mpr-20627.37", 4 << 20, 0xa14ee871},
		{"mpr-20628.38", 4 << 20, 0xbba829a3}, {"mpr-20629.39", 4 << 20, 0xead2eb31},
		{"mpr-20630.40", 4 << 20, 0xcc5881b8}, {"mpr-20631.41", 4 << 20, 0x5cb69ffd},
	}
	srally2Banks = [][4]ROM{
		{{"mpr-20605.4", 4 << 20, 0x00513401}, {"mpr-20604.3", 4 << 20, 0x99c5f396}, {"mpr-20603.2", 4 << 20, 0xad0d8eb8}, {"mpr-20602.1", 4 << 20, 0x60cfa72a}},
		{{"mpr-20609.8", 4 << 20, 0xc03cc0e5}, {"mpr-20608.7", 4 << 20, 0x0c9b0571}, {"mpr-20607.6", 4 << 20, 0x6da85aa3}, {"mpr-20606.5", 4 << 20, 0x072498fd}},
		{{"mpr-20613.12", 4 << 20, 0x2938c0d9}, {"mpr-20612.11", 4 << 20, 0x721a44b6}, {"mpr-20611.10", 4 << 20, 0x5d9f8ba2}, {"mpr-20610.9", 4 << 20, 0xb6e0ff4e}},
	}
	srally2SoundPrg     = ROM{"epr-20636.21", 512 << 10, 0x7139ebf8}
	srally2SoundSamples = [2]ROM{{"mpr-20614.22", 4 << 20, 0xa3930e4a}, {"mpr-20615.24", 4 << 20, 0x62e8a94a}}
	srally2Dsb2Prg      = ROM{"epr-20641.2", 128 << 10, 0xc9b82035}
	srally2Dsb2Mpeg     = []ROM{
		{"mpr-20637.57", 4 << 20, 0xd66e8a02}, {"mpr-20638.58", 4 << 20, 0xd1513382},
		{"mpr-20639.59", 4 << 20, 0xf6603b7b}, {"mpr-20640.60", 4 << 20, 0x9eea07b7},
	}
	daytona2Dsb2Prg  = ROM{"epr-20886.ic2", 128 << 10, 0x65b05f98}
	daytona2Dsb2Mpeg = []ROM{
		{"mpr-20887.ic18", 4 << 20, 0xa0757684}, {"mpr-20888.ic20", 4 << 20, 0xb495fe65},
		{"mpr-20889.ic22", 4 << 20, 0x18eec79e}, {"mpr-20890.ic24", 4 << 20, 0xaac96fa2},
	}
	swtrilgyDsb2Prg  = ROM{"epr-21384.2", 128 << 10, 0x12fa4780}
	swtrilgyDsb2Mpeg = []ROM{
		{"mpr-21375.18", 4 << 20, 0x735157a9}, {"mpr-21376.20", 4 << 20, 0xe635f81e},
		{"mpr-21377.22", 4 << 20, 0x720621f8}, {"mpr-21378.24", 4 << 20, 0x1fcf715e},
	}
	swtrilgyBanksAt = []CromBank{
		{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21342.04", 4 << 20, 0x339525ce}, {"mpr-21341.03", 4 << 20, 0xb2a269e4}, {"mpr-21340.02", 4 << 20, 0xad36040e}, {"mpr-21339.01", 4 << 20, 0xc0ce5037}}},
		{Offset: 0x1000000, Chips: [4]ROM{{"mpr-21346.08", 4 << 20, 0xc8733594}, {"mpr-21345.07", 4 << 20, 0x6c183a21}, {"mpr-21344.06", 4 << 20, 0x87453d76}, {"mpr-21343.05", 4 << 20, 0x12552d07}}},
		{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21350.12", 4 << 20, 0x486195e7}, {"mpr-21349.11", 4 << 20, 0x3d39454b}, {"mpr-21348.10", 4 << 20, 0x1f7cc5f5}, {"mpr-21347.09", 4 << 20, 0xecb6b934}}},
	}
	swtrilgyVROM = [16]ROM{
		{"mpr-21359.26", 4 << 20, 0x34ef4122}, {"mpr-21360.27", 4 << 20, 0x2882b95e},
		{"mpr-21361.28", 4 << 20, 0x9b61c3c1}, {"mpr-21362.29", 4 << 20, 0x01a92169},
		{"mpr-21363.30", 4 << 20, 0xe7d18fed}, {"mpr-21364.31", 4 << 20, 0xcb6a5468},
		{"mpr-21365.32", 4 << 20, 0xad5449d8}, {"mpr-21366.33", 4 << 20, 0xdefb6b95},
		{"mpr-21367.34", 4 << 20, 0xdfd51029}, {"mpr-21368.35", 4 << 20, 0xae90fd21},
		{"mpr-21369.36", 4 << 20, 0xbf17eeb4}, {"mpr-21370.37", 4 << 20, 0x2321592a},
		{"mpr-21371.38", 4 << 20, 0xa68782fd}, {"mpr-21372.39", 4 << 20, 0xfc3f4e8b},
		{"mpr-21373.40", 4 << 20, 0xb76ad261}, {"mpr-21374.41", 4 << 20, 0xae6c4d28},
	}
	swtrilgySoundPrg     = ROM{"epr-21383.21", 512 << 10, 0x544d1e28}
	swtrilgySoundSamples = [2]ROM{{"mpr-21355.22", 4 << 20, 0xc1b2d326}, {"mpr-21357.24", 4 << 20, 0x02703fab}}
	srally2dxVROM = [16]ROM{
		{"mpr-20486.26", 4 << 20, 0xdab1f70f}, {"mpr-20487.27", 4 << 20, 0xffb38774},
		{"mpr-20488.28", 4 << 20, 0x0c25a1fb}, {"mpr-20489.29", 4 << 20, 0x6e8a911a},
		{"mpr-20490.30", 4 << 20, 0x93da0363}, {"mpr-20491.31", 4 << 20, 0xc4808e7a},
		{"mpr-20492.32", 4 << 20, 0xd1b27b2b}, {"mpr-20493.33", 4 << 20, 0xe43cc6af},
		{"mpr-20494.34", 4 << 20, 0xb997b531}, {"mpr-20495.35", 4 << 20, 0x72480f09},
		{"mpr-20496.36", 4 << 20, 0x96f6d3a8}, {"mpr-20497.37", 4 << 20, 0x7dc700a3},
		{"mpr-20498.38", 4 << 20, 0x4e844081}, {"mpr-20499.39", 4 << 20, 0x09d9c7d1},
		{"mpr-20500.40", 4 << 20, 0x3766fd87}, {"mpr-20501.41", 4 << 20, 0x741da4ac},
	}
	srally2dxBanks = [][4]ROM{
		{{"mpr-20475.4", 4 << 20, 0xd0f059ee}, {"mpr-20474.3", 4 << 20, 0x66cb4c8e}, {"mpr-20473.2", 4 << 20, 0xdd8e3131}, {"mpr-20472.1", 4 << 20, 0xdb8d6a00}},
		{{"mpr-20479.8", 4 << 20, 0x82ec5488}, {"mpr-20478.7", 4 << 20, 0x5dfd59f7}, {"mpr-20477.6", 4 << 20, 0x0b5ac3ad}, {"mpr-20476.5", 4 << 20, 0xcc97d758}},
		{{"mpr-20483.12", 4 << 20, 0x7d487f3a}, {"mpr-20482.11", 4 << 20, 0xd21668d1}, {"mpr-20481.10", 4 << 20, 0x42acc4f9}, {"mpr-20480.9", 4 << 20, 0x1e486a2e}},
	}
	srally2dxSoundPrg     = ROM{"epr-20506.21", 512 << 10, 0x855af67b}
	srally2dxSoundSamples = [2]ROM{{"mpr-20484.22", 4 << 20, 0x8ac3fbc4}, {"mpr-20485.24", 4 << 20, 0xcfd8c19b}}

	setsByName = map[string]*Set{
		"vf3": {
			Name: "vf3", Title: "Virtua Fighter 3 (Revision D)",
			InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom:    [4]ROM{{"epr-19230d.20", 512 << 10, 0x43c08240}, {"epr-19229d.19", 512 << 10, 0x6773f715}, {"epr-19228d.18", 512 << 10, 0xa2470c78}, {"epr-19227d.17", 512 << 10, 0x8b650966}},
			BankedCrom:   vf3Banks,
			VROM:         vf3VROM,
			SoundPrg:     vf3SoundPrg,
			SoundSamples: vf3SoundSamples,
		},
		"vf3a": {
			Name: "vf3a", Title: "Virtua Fighter 3 (Revision A)", Parent: "vf3",
			InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom:    [4]ROM{{"epr-19230a.20", 512 << 10, 0x4dff78ed}, {"epr-19229a.19", 512 << 10, 0x5f1404b8}, {"epr-19228a.18", 512 << 10, 0x82f17ab5}, {"epr-19227a.17", 512 << 10, 0x7139931a}},
			BankedCrom:   vf3Banks,
			VROM:         vf3VROM,
			SoundPrg:     vf3SoundPrg,
			SoundSamples: vf3SoundSamples,
		},
		"vf3c": {
			Name: "vf3c", Title: "Virtua Fighter 3 (Revision C)", Parent: "vf3",
			InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom:    [4]ROM{{"epr-19230c.20", 512 << 10, 0x736a9431}, {"epr-19229c.19", 512 << 10, 0x731b6b78}, {"epr-19228c.18", 512 << 10, 0x9c5727e2}, {"epr-19227c.17", 512 << 10, 0xa7df4d75}},
			BankedCrom:   vf3Banks,
			VROM:         vf3VROM,
			SoundPrg:     vf3SoundPrg,
			SoundSamples: vf3SoundSamples,
		},
		"vf3tb": {
			Name: "vf3tb", Title: "Virtua Fighter 3 Team Battle", Parent: "vf3",
			InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom: [4]ROM{{"epr-20129.20", 512 << 10, 0x0db897ce}, {"epr-20128.19", 512 << 10, 0xffbdbdc5}, {"epr-20127.18", 512 << 10, 0x5c0f694b}, {"epr-20126.17", 512 << 10, 0x27ecd3b0}},
			BankedCrom: [][4]ROM{
				{{"mpr-20133.4", 4 << 20, 0x3d9b5171}, {"mpr-20132.3", 4 << 20, 0xf7557474}, {"mpr-20131.2", 4 << 20, 0x51fa69f1}, {"mpr-20130.1", 4 << 20, 0x40640446}},
				vf3Banks[1], vf3Banks[2], vf3Banks[3],
			},
			VROM:         vf3VROM,
			SoundPrg:     vf3SoundPrg,
			SoundSamples: vf3SoundSamples,
		},
		"bassdx": {
			Name: "bassdx", Title: "Sega Bass Fishing Deluxe (USA)",
			InputMode: InputModeBass, InitSysP1: BassInitSysP1, InitAdcLo: BassInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20786.20", 512 << 10, 0xb7c7cffb}, {"epr-20785.19", 512 << 10, 0xf390076d}, {"epr-20784.18", 512 << 10, 0xbe8047d9}, {"epr-20783.17", 512 << 10, 0x3ad976f9}},
			BankedCrom:   bassBanks,
			VROM:         bassVROM,
			SoundPrg:     bassSoundPrg,
			SoundSamples: bassSoundSamples,
		},
		"getbass": {
			Name: "getbass", Title: "Get Bass (Japan)", Parent: "bassdx",
			InputMode: InputModeBass, InitSysP1: BassInitSysP1, InitAdcLo: BassInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20312.20", 512 << 10, 0x9d8b8b58}, {"epr-20311.19", 512 << 10, 0xf721050d}, {"epr-20310.18", 512 << 10, 0x4efcddc9}, {"epr-20309.17", 512 << 10, 0xa42e1033}},
			BankedCrom:   bassBanks,
			VROM:         bassVROM,
			SoundPrg:     bassSoundPrg,
			SoundSamples: bassSoundSamples,
		},
		"getbassdx": {
			Name: "getbassdx", Title: "Get Bass Deluxe (Japan)", Parent: "bassdx",
			InputMode: InputModeBass, InitSysP1: BassInitSysP1, InitAdcLo: BassInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20837.20", 512 << 10, 0x66fc2084}, {"epr-20836.19", 512 << 10, 0xf8e8ef57}, {"epr-20835.18", 512 << 10, 0xf8f19bb2}, {"epr-20834.17", 512 << 10, 0x17f466a6}},
			BankedCrom:   bassBanks,
			VROM:         bassVROM,
			SoundPrg:     bassSoundPrg,
			SoundSamples: bassSoundSamples,
		},
		"getbassur": {
			Name: "getbassur", Title: "Get Bass: Sega Bass Fishing Upright (Japan)", Parent: "bassdx",
			InputMode: InputModeBassUpright, InitSysP1: BassUprightInitSysP1, InitAdcLo: BassInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20646.20", 512 << 10, 0xd740ae06}, {"epr-20645.19", 512 << 10, 0x8eefa2b0}, {"epr-20644.18", 512 << 10, 0xc28db2b6}, {"epr-20643.17", 512 << 10, 0xdaf02716}},
			BankedCrom:   bassBanks,
			VROM:         bassVROM,
			SoundPrg:     bassSoundPrg,
			SoundSamples: bassSoundSamples,
		},
		"vs2": {
			Name: "vs2", Title: "Virtua Striker 2 (Step 2.0)",
			Stepping: Stepping20, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-20470.20", 1 << 20, 0x2f62b292}, {"epr-20469.19", 1 << 20, 0x9d7521f6}, {"epr-20468.18", 1 << 20, 0xf0f0b6ea}, {"epr-20467.17", 1 << 20, 0x25d7ae73}},
			BankedCrom:   vs2Banks,
			VROM:         vs2VROM,
			SoundPrg:     vs2SoundPrg,
			SoundSamples: vs2SoundSamples,
		},
		"vs215": {
			Name: "vs215", Title: "Virtua Striker 2 (Step 1.5)", Parent: "vs2",
			Stepping: Stepping15, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-19897.20", 512 << 10, 0x25a722a9}, {"epr-19898.19", 512 << 10, 0x4389d9ce}, {"epr-19899.18", 512 << 10, 0x8cc2be9f}, {"epr-19900.17", 512 << 10, 0x8fb6045d}},
			BankedCrom:   vs2Banks,
			VROM:         vs2VROM,
			SoundPrg:     vs2SoundPrg,
			SoundSamples: vs2SoundSamples,
		},
		"vs215o": {
			Name: "vs215o", Title: "Virtua Striker 2 (Step 1.5, older)", Parent: "vs2",
			Stepping: Stepping15, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-19803.20", 512 << 10, 0x1e55a5b8}, {"epr-19804.19", 512 << 10, 0xbbaca578}, {"epr-19805.18", 512 << 10, 0xd9e40606}, {"epr-19806.17", 512 << 10, 0x95e1b970}},
			BankedCrom:   vs2Banks,
			VROM:         vs2VROM,
			SoundPrg:     vs2SoundPrg,
			SoundSamples: vs2SoundSamples,
		},
		"vs298": {
			Name: "vs298", Title: "Virtua Striker 2 '98 (Step 2.0)",
			Stepping: Stepping20, EncryptionKey: 0x29234e96, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			// 0x2AFC1C (0x6AFC1C from CROM base / CPU 0x0AFC1C): Sega's code executes bl 0x00FC78
			// into the middle of the JTAG ASIC-ID check, printing ERROR (00) UNKNOWN ERROR CODE
			// with LR=0x0000FC84. Match Supermodel's Games.xml NOP patch.
			Patches:      []CromPatch{{Offset: 0x2AFC1C, Value: 0x60000000}},
			FixedCrom:    [4]ROM{{"epr-20920.20", 1 << 20, 0x428d05fc}, {"epr-20919.19", 1 << 20, 0x7a0713d2}, {"epr-20918.18", 1 << 20, 0x0e9cdc5b}, {"epr-20917.17", 1 << 20, 0xc3bbb270}},
			BankedCrom:   vs298Banks,
			VROM:         vs2VROM,
			SoundPrg:     vs298SoundPrg,
			SoundSamples: vs298SoundSamples,
		},
		"vs29815": {
			Name: "vs29815", Title: "Virtua Striker 2 '98 (Step 1.5)", Parent: "vs298",
			Stepping: Stepping15, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-20912.20", 512 << 10, 0xcd2c0538}, {"epr-20911.19", 512 << 10, 0xacb8fd97}, {"epr-20910.18", 512 << 10, 0xdc75a2e3}, {"epr-20909.17", 512 << 10, 0x3dff0d7e}},
			BankedCrom:   vs298Banks,
			VROM:         vs2VROM,
			SoundPrg:     vs298SoundPrg,
			SoundSamples: vs298SoundSamples,
		},
		"vs2v991": {
			Name: "vs2v991", Title: "Virtua Striker 2 '99.1 (Export, USA, Revision B)",
			Stepping: Stepping21, EncryptionKey: 0x29222ac8, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-21538b.20", 1 << 20, 0xb3f0ce2a}, {"epr-21537b.19", 1 << 20, 0xa8b3fa5c}, {"epr-21536b.18", 1 << 20, 0x1f2bd190}, {"epr-21535b.17", 1 << 20, 0x76c5fa8e}},
			BankedCrom:   vs299Banks,
			VROM:         vs299VROM,
			SoundPrg:     vs299SoundPrg,
			SoundSamples: vs299SoundSamples,
		},
		"vs299": {
			Name: "vs299", Title: "Virtua Striker 2 '99 (Export, USA)", Parent: "vs2v991",
			Stepping: Stepping21, EncryptionKey: 0x29222ac8, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-21538.20", 1 << 20, 0x02df6ac8}, {"epr-21537.19", 1 << 20, 0xfb37dc16}, {"epr-21536.18", 1 << 20, 0x9af2b0d5}, {"epr-21535.17", 1 << 20, 0x976a00bf}},
			BankedCrom:   vs299Banks,
			VROM:         vs299VROM,
			SoundPrg:     vs299SoundPrg,
			SoundSamples: vs299SoundSamples,
		},
		"vs299a": {
			Name: "vs299a", Title: "Virtua Striker 2 '99 (Export, USA, Revision A)", Parent: "vs2v991",
			Stepping: Stepping21, EncryptionKey: 0x29222ac8, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-21538a.20", 1 << 20, 0x42beba70}, {"epr-21537a.19", 1 << 20, 0xf72a8f2f}, {"epr-21536a.18", 1 << 20, 0x95d49d6e}, {"epr-21535a.17", 1 << 20, 0x8e4ec341}},
			BankedCrom:   vs299Banks,
			VROM:         vs299VROM,
			SoundPrg:     vs299SoundPrg,
			SoundSamples: vs299SoundSamples,
		},
		"vs299j": {
			Name: "vs299j", Title: "Virtua Striker 2 '99.1 (Japan, Revision B)", Parent: "vs2v991",
			Stepping: Stepping21, EncryptionKey: 0x29222ac8, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-21553b.20", 1 << 20, 0x4f280a56}, {"epr-21552b.19", 1 << 20, 0xdb31eaf6}, {"epr-21551b.18", 1 << 20, 0x0bbc40f7}, {"epr-21550b.17", 1 << 20, 0xc508e488}},
			BankedCrom:   vs299Banks,
			VROM:         vs299VROM,
			SoundPrg:     vs299SoundPrg,
			SoundSamples: vs299SoundSamples,
		},
		"vs29915": {
			Name: "vs29915", Title: "Virtua Striker 2 '99.1 (Step 1.5)", Parent: "vs2v991",
			Stepping: Stepping15, InputMode: InputModeSoccer, InitSysP1: VS2InitSysP1,
			FixedCrom:    [4]ROM{{"epr-21534b.20", 512 << 10, 0xf38c3e61}, {"epr-21533b.19", 512 << 10, 0x7b1c05a1}, {"epr-21532b.18", 512 << 10, 0xbbeaa8c2}, {"epr-21531b.17", 512 << 10, 0x62de9df5}},
			BankedCrom:   vs299Banks,
			VROM:         vs299VROM,
			SoundPrg:     vs299SoundPrg,
			SoundSamples: vs299SoundSamples,
		},
		"scud": {
			Name: "scud", Title: "Scud Race (Export, Twin/DX)",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			// Default "M3SEGA" Backup RAM LINK ID (+0x1E) from MASTER (0x01) to SINGLE (0x00)
			// so standalone cabinets do not warm-reboot when no NetBoard is present.
			Patches:      []CromPatch{{Offset: 0x187B54, Value: 0x00000000}},
			FixedCrom:    [4]ROM{{"epr-19691.20", 512 << 10, 0x83523b89}, {"epr-19690.19", 512 << 10, 0x25f007fe}, {"epr-19689.18", 512 << 10, 0xcbce6d62}, {"epr-19688.17", 512 << 10, 0xa4c85103}},
			BankedCrom:   scudBanks,
			VROM:         scudVROM,
			SoundPrg:     scudSoundPrg,
			SoundSamples: scudSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"scudau": {
			Name: "scudau", Title: "Scud Race (Australia, Twin/DX)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:      []CromPatch{{Offset: 0x187B34, Value: 0x00000000}},
			FixedCrom:    [4]ROM{{"epr-19734.20", 512 << 10, 0xbe897336}, {"epr-19733.19", 512 << 10, 0x6565e29a}, {"epr-19732.18", 512 << 10, 0x23e864bb}, {"epr-19731.17", 512 << 10, 0x3ee6447e}},
			BankedCrom:   scudBanks,
			VROM:         scudVROM,
			SoundPrg:     scudSoundPrg,
			SoundSamples: scudSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"scuddx": {
			Name: "scuddx", Title: "Scud Race (Export, Deluxe, Revision A)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-19607a.20", 512 << 10, 0x24301a12}, {"epr-19608a.19", 512 << 10, 0x1426160e}, {"epr-19609a.18", 512 << 10, 0xec418b68}, {"epr-19610a.17", 512 << 10, 0x53f5cd94}},
			BankedCrom:   scuddxBanks,
			VROM:         scuddxVROM,
			SoundPrg:     ROM{"epr-19611a.21", 256 << 10, 0x9d4a34f6},
			SoundSamples: scuddxSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"scuddxo": {
			Name: "scuddxo", Title: "Scud Race (Export, Deluxe)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-19607.20", 512 << 10, 0x365ce059}, {"epr-19608.19", 512 << 10, 0x56b46d26}, {"epr-19609.18", 512 << 10, 0x75d2675c}, {"epr-19610.17", 512 << 10, 0x3632870a}},
			BankedCrom:   scuddxBanks,
			VROM:         scuddxVROM,
			SoundPrg:     ROM{"epr-19611.21", 256 << 10, 0x8888bf36},
			SoundSamples: scuddxSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"scudplus": {
			Name: "scudplus", Title: "Scud Race Plus (Export, Twin/DX, Revision A)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:      []CromPatch{{Offset: 0x1C62B0, Value: 0x00000000}},
			FixedCrom:    [4]ROM{{"epr-20095a.20", 512 << 10, 0x58c7e393}, {"epr-20094a.19", 512 << 10, 0xdbf17a43}, {"epr-20093a.18", 512 << 10, 0x4ed2e35d}, {"epr-20092a.17", 512 << 10, 0xa94ec57e}},
			BankedCrom:   scudplusBanks,
			VROM:         scudVROM,
			SoundPrg:     scudplusSoundPrg,
			SoundSamples: scudplusSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"scudplusa": {
			Name: "scudplusa", Title: "Scud Race Plus (Export, Twin/DX)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:      []CromPatch{{Offset: 0x1C62A0, Value: 0x00000000}},
			FixedCrom:    [4]ROM{{"epr-20095.20", 512 << 10, 0x44467bc1}, {"epr-20094.19", 512 << 10, 0x299b6257}, {"epr-20093.18", 512 << 10, 0x9a85c611}, {"epr-20092.17", 512 << 10, 0x6f9161c1}},
			BankedCrom:   scudplusBanks,
			VROM:         scudVROM,
			SoundPrg:     scudplusSoundPrg,
			SoundSamples: scudplusSoundSamples,
			Dsb2Prg:      scudDsb1Prg,
			Dsb2Mpeg:     scudDsb1Mpeg,
		},
		"lemans24": {
			Name: "lemans24", Title: "Le Mans 24 (Japan, Revision B)",
			Stepping: Stepping15, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			// 0x00082C / 0x100A28: Sega's SetCROMBank encodes cmp with L=1 (ignored by 32-bit
			// MPC603e hardware, trapped as illegal by ppc603e_decode); clear L to cmpw (L=0).
			// 0x0D8C4C: standalone comm mode; 0x13FE38: game code loop increment fix.
			// 0x13F210 / 0x13F238 / 0x13F2C0 / 0x13F418: clear 8251 cmd_reg RxE (bit 2) so
			// Sound Board MIDI RX replies do not hold mainboard TxRDY-only IRQ 0x40 asserted.
			// 0x1403E8: skip NetBoard 0xC0000000 RAM probe so it does not clobber 53C810A SCNTL0..3.
			// 0x145168: skip 93C46 EEPROM DO==0 busy-phase spin when writes complete immediately,
			// preserving the subsequent DO==1 ready check and all EEPROM reads/writes.
			// 0x145C04: skip boot JTAG ASIC-ID halt check before Tilegen display enable unblanks.
			Patches: []CromPatch{
				{Offset: 0x00082C, Value: 0x7C051800},
				{Offset: 0x0D8C4C, Value: 0x00000002},
				{Offset: 0x100A28, Value: 0x7C083800},
				{Offset: 0x13F210, Value: 0x39400033},
				{Offset: 0x13F238, Value: 0x39400023},
				{Offset: 0x13F2C0, Value: 0x38C00023},
				{Offset: 0x13F418, Value: 0x39000002},
				{Offset: 0x13FE38, Value: 0x38840004},
				{Offset: 0x1403E8, Value: 0x4E800020},
				{Offset: 0x145168, Value: 0x60000000},
				{Offset: 0x145C04, Value: 0x60000000},
			},
			FixedCrom: [4]ROM{{"epr-19890b.20", 512 << 10, 0x9c16c3cc}, {"epr-19889b.19", 512 << 10, 0xd1f7e44c}, {"epr-19888b.18", 512 << 10, 0x800d763d}, {"epr-19887b.17", 512 << 10, 0x2842bb87}},
			BankedCrom: [][4]ROM{
				{{"mpr-19860.04", 4 << 20, 0x19a1ddc7}, {"mpr-19859.03", 4 << 20, 0x15906869}, {"mpr-19858.02", 4 << 20, 0x993fa656}, {"mpr-19857.01", 4 << 20, 0x82c9fcfc}},
				{{"mpr-19864.08", 4 << 20, 0xc7baab2b}, {"mpr-19863.07", 4 << 20, 0x2b2619d0}, {"mpr-19862.06", 4 << 20, 0xb0f69ae4}, {"mpr-19861.05", 4 << 20, 0x6ddf21b3}},
				{{"mpr-19868.12", 4 << 20, 0x3c43d64f}, {"mpr-19867.11", 4 << 20, 0xae610fc5}, {"mpr-19866.10", 4 << 20, 0xede5fc78}, {"mpr-19865.09", 4 << 20, 0xb2749d2b}},
			},
			VROM: [16]ROM{
				{"mpr-19871.26", 2 << 20, 0x5168e02b}, {"mpr-19872.27", 2 << 20, 0x9e65fc06},
				{"mpr-19873.28", 2 << 20, 0x0b15d7ab}, {"mpr-19874.29", 2 << 20, 0x6a28ec89},
				{"mpr-19875.30", 2 << 20, 0xa03e1173}, {"mpr-19876.31", 2 << 20, 0xc93bb036},
				{"mpr-19877.32", 2 << 20, 0xb1e3df56}, {"mpr-19878.33", 2 << 20, 0xa2acc111},
				{"mpr-19879.34", 2 << 20, 0x90c1553f}, {"mpr-19880.35", 2 << 20, 0x42504e63},
				{"mpr-19881.36", 2 << 20, 0xd06985cf}, {"mpr-19882.37", 2 << 20, 0xa86f2e2f},
				{"mpr-19883.38", 2 << 20, 0x12895d6e}, {"mpr-19884.39", 2 << 20, 0x711eebfb},
				{"mpr-19885.40", 2 << 20, 0xd1ae5473}, {"mpr-19886.41", 2 << 20, 0x278aae0b},
			},
			SoundPrg:     ROM{"epr-19891.21", 512 << 10, 0xc3ecd448},
			SoundSamples: [2]ROM{{"mpr-19869.22", 4 << 20, 0xea1ef1cc}, {"mpr-19870.24", 4 << 20, 0x49c70296}},
		},
		"lostwsga": {
			Name: "lostwsga", Title: "The Lost World: Jurassic Park (Japan, Revision A)",
			Stepping: Stepping15, InputMode: InputModeAnalogGun, InitSysP1: AnalogGunInitSysP1, InitAdcLo: AnalogGunInitAdcLo,
			// 0x1374F4: Sega's original stwbrx copy-loop bug (add r4,r4,r4 -> addi r4,r4,4, matching MAME init_lostwsga).
			// 0x13B4FC: skip NetBoard 0xC0000000 RAM probe so it does not clobber 53C810A SCNTL0..3.
			Patches: []CromPatch{
				{Offset: 0x1374F4, Value: 0x38840004},
				{Offset: 0x13B4FC, Value: 0x4E800020},
			},
			FixedCrom:    [4]ROM{{"epr-19936a.20", 512 << 10, 0x2f1ca664}, {"epr-19937a.19", 512 << 10, 0x9dbf5712}, {"epr-19938a.18", 512 << 10, 0x38afe27a}, {"epr-19939a.17", 512 << 10, 0x8788b939}},
			BankedCrom:   lostwsgaBanks,
			VROM:         lostwsgaVROM,
			SoundPrg:     ROM{"epr-19940.21", 512 << 10, 0xb06ffe5f},
			SoundSamples: lostwsgaSoundSamples,
		},
		"lostwsgp": {
			Name: "lostwsgp", Title: "The Lost World: Jurassic Park (Location Test)", Parent: "lostwsga",
			Stepping: Stepping15, InputMode: InputModeAnalogGun, InitSysP1: AnalogGunInitSysP1, InitAdcLo: AnalogGunInitAdcLo,
			Patches: []CromPatch{
				{Offset: 0x12DD6C, Value: 0x38840004},
				{Offset: 0x131D74, Value: 0x4E800020},
			},
			FixedCrom:    [4]ROM{{"ic20.20", 512 << 10, 0x50a5fd1d}, {"ic19.19", 512 << 10, 0xacf71d38}, {"ic18.18", 512 << 10, 0xa62df14c}, {"ic17.17", 512 << 10, 0x9e94afdb}},
			BankedCrom:   lostwsgaBanks,
			VROM:         lostwsgaVROM,
			SoundPrg:     ROM{"ic21.21", 512 << 10, 0x78af6bee},
			SoundSamples: lostwsgaSoundSamples,
		},
		"fvipers2": {
			Name: "fvipers2", Title: "Fighting Vipers 2 (Japan, Revision A)",
			Stepping: Stepping20, EncryptionKey: 0x29260e96, InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom:      [4]ROM{{"epr-20599a.20", 2 << 20, 0x9df02ab9}, {"epr-20598a.19", 2 << 20, 0x87bd070f}, {"epr-20597a.18", 2 << 20, 0x6fcee322}, {"epr-20596a.17", 2 << 20, 0x969ab801}},
			BankedCromAt:   fvipers2BanksAt,
			VROM:           fvipers2VROM,
			SoundPrg:       fvipers2SoundPrg,
			SoundSamples:   fvipers2SoundSamples,
			SoundSamplesHi: fvipers2SoundSamplesHi,
		},
		"fvipers2o": {
			Name: "fvipers2o", Title: "Fighting Vipers 2 (Japan)", Parent: "fvipers2",
			Stepping: Stepping20, EncryptionKey: 0x29260e96, InputMode: InputModeVF3, InitSysP1: VF3InitSysP1,
			FixedCrom:      [4]ROM{{"epr-20599.20", 2 << 20, 0x69a0009d}, {"epr-20598.19", 2 << 20, 0x71ec5183}, {"epr-20597.18", 2 << 20, 0x4279de19}, {"epr-20596.17", 2 << 20, 0xa311b4af}},
			BankedCromAt:   fvipers2BanksAt,
			VROM:           fvipers2VROM,
			SoundPrg:       fvipers2SoundPrg,
			SoundSamples:   fvipers2SoundSamples,
			SoundSamplesHi: fvipers2SoundSamplesHi,
		},
		"oceanhun": {
			Name: "oceanhun", Title: "The Ocean Hunter (Japan)",
			Stepping: Stepping21, EncryptionKey: 0x292b6a01, InputMode: InputModeAnalogGunStd, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-21117a.20", 2 << 20, 0x2ee5b67d}, {"epr-21116a.19", 2 << 20, 0xd2cd1f7e}, {"epr-21115a.18", 2 << 20, 0xac735888}, {"epr-21114a.17", 2 << 20, 0x75024695}},
			BankedCromAt:   oceanhunBanksAt,
			VROM:           oceanhunVROM,
			SoundPrg:       oceanhunSoundPrg,
			SoundSamples:   oceanhunSoundSamples,
			SoundSamplesHi: oceanhunSoundSamplesHi,
		},
		"oceanhuna": {
			Name: "oceanhuna", Title: "The Ocean Hunter (Japan, Revision A)", Parent: "oceanhun",
			Stepping: Stepping21, EncryptionKey: 0x292b6a01, InputMode: InputModeAnalogGunStd, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-21117.20", 2 << 20, 0x58d985f1}, {"epr-21116.19", 2 << 20, 0x69e31e85}, {"epr-21115.18", 2 << 20, 0x0bb9c107}, {"epr-21114.17", 2 << 20, 0x3adfcb9d}},
			BankedCromAt:   oceanhunBanksAt,
			VROM:           oceanhunVROM,
			SoundPrg:       oceanhunSoundPrg,
			SoundSamples:   oceanhunSoundSamples,
			SoundSamplesHi: oceanhunSoundSamplesHi,
		},
		"lamachin": {
			Name: "lamachin", Title: "L.A. Machineguns: Rage of the Machines (Japan)",
			Stepping: Stepping21, EncryptionKey: 0x292a2bc5, InputMode: InputModeAnalogGunStd, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-21486.20", 2 << 20, 0x64de433f}, {"epr-21485.19", 2 << 20, 0xf68f7703}, {"epr-21484.18", 2 << 20, 0x58102168}, {"epr-21483.17", 2 << 20, 0x940637c2}},
			BankedCromAt:   lamachinBanksAt,
			VROM:           lamachinVROM,
			SoundPrg:       lamachinSoundPrg,
			SoundSamples:   lamachinSoundSamples,
			SoundSamplesHi: lamachinSoundSamplesHi,
		},
		"eca": {
			Name: "eca", Title: "Emergency Call Ambulance (Export)",
			Stepping: Stepping21, EncryptionKey: 0x2923aa91, InputMode: InputModeVehicleShiftUpDown, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			// 0x51D804: nop the frame-overrun branch in AsyncTexPump (0x09D7D4) so 30-fps
			// frames (DEC < 0 setting *(0x001F0470)=1) do not starve cutscene texture uploads.
			Patches: []CromPatch{
				{Offset: 0x4A45E4, Value: 0x60000000},
				{Offset: 0x51D804, Value: 0x60000000},
			},
			FixedCrom:      [4]ROM{{"epr-22906.20", 2 << 20, 0x7f6426fc}, {"epr-22905.19", 2 << 20, 0x9755dd8c}, {"epr-22904.18", 2 << 20, 0x0ff828a8}, {"epr-22903.17", 2 << 20, 0x53882217}},
			BankedCromAt:   ecaBanksAt,
			VROM:           ecaVROM,
			SoundPrg:       ecaSoundPrg,
			SoundSamples:   ecaSoundSamples,
			SoundSamplesHi: ecaSoundSamplesHi,
		},
		"ecaj": {
			Name: "ecaj", Title: "Emergency Call Ambulance (Japan)", Parent: "eca",
			Stepping: Stepping21, EncryptionKey: 0x2923aa91, InputMode: InputModeVehicleShiftUpDown, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches: []CromPatch{
				{Offset: 0x4A45E4, Value: 0x60000000},
				{Offset: 0x51D804, Value: 0x60000000},
			},
			FixedCrom:      [4]ROM{{"epr-22894.20", 2 << 20, 0xcde48c5d}, {"epr-22905.19", 2 << 20, 0x9755dd8c}, {"epr-22904.18", 2 << 20, 0x0ff828a8}, {"epr-22891.17", 2 << 20, 0x823a251c}},
			BankedCromAt:   ecaBanksAt,
			VROM:           ecaVROM,
			SoundPrg:       ecaSoundPrg,
			SoundSamples:   ecaSoundSamples,
			SoundSamplesHi: ecaSoundSamplesHi,
		},
		"ecau": {
			Name: "ecau", Title: "Emergency Call Ambulance (USA)", Parent: "eca",
			Stepping: Stepping21, EncryptionKey: 0x2923aa91, InputMode: InputModeVehicleShiftUpDown, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches: []CromPatch{
				{Offset: 0x4A45E4, Value: 0x60000000},
				{Offset: 0x51D804, Value: 0x60000000},
			},
			FixedCrom:      [4]ROM{{"epr-22898.20", 2 << 20, 0xefb96701}, {"epr-22905.19", 2 << 20, 0x9755dd8c}, {"epr-22904.18", 2 << 20, 0x0ff828a8}, {"epr-22895.17", 2 << 20, 0x07df16a0}},
			BankedCromAt:   ecaBanksAt,
			VROM:           ecaVROM,
			SoundPrg:       ecaSoundPrg,
			SoundSamples:   ecaSoundSamples,
			SoundSamplesHi: ecaSoundSamplesHi,
		},
		"ecap": {
			Name: "ecap", Title: "Emergency Call Ambulance (Export, Prototype)", Parent: "eca",
			Stepping: Stepping21, EncryptionKey: 0x2923aa91, InputMode: InputModeVehicleShiftUpDown, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			// 0x512784: same AsyncTexPump overrun-skip nop as retail (flag at *(0x001F03E8)).
			Patches: []CromPatch{
				{Offset: 0x4A2B7C, Value: 0x60000000},
				{Offset: 0x512784, Value: 0x60000000},
			},
			FixedCrom: [4]ROM{{"qq.ic20", 2 << 20, 0xb12fe61c}, {"qq.ic19", 2 << 20, 0xa646c7e5}, {"qq.ic18", 2 << 20, 0x17b0bb2c}, {"qq.ic17", 2 << 20, 0x420b5eb8}},
			BankedCromAt: []CromBank{
				ecaBanksAt[0], ecaBanksAt[1],
				{Offset: 0x3000000, Chips: [4]ROM{{"qq.ic16", 4 << 20, 0x3634f178}, {"qq.ic15", 4 << 20, 0x91c5a2a1}, {"qq.ic14", 4 << 20, 0xb41db79b}, {"qq.ic13", 4 << 20, 0xbf3aca1b}}},
			},
			VROM:           ecaVROM,
			SoundPrg:       ROM{"qq.ic21", 512 << 10, 0x0c55ca5f},
			SoundSamples:   ecaSoundSamples,
			SoundSamplesHi: ecaSoundSamplesHi,
		},
		"harley": {
			Name: "harley", Title: "Harley-Davidson and L.A. Riders (Export, Revision B)",
			Stepping: Stepping20, InputMode: InputModeHarley, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:      [4]ROM{{"epr-20396b.20", 2 << 20, 0x9623dea7}, {"epr-20395b.19", 2 << 20, 0x88f71d76}, {"epr-20394b.18", 2 << 20, 0xb4312135}, {"epr-20393b.17", 2 << 20, 0x7d712105}},
			BankedCromAt:   harleyBanksAt,
			VROM:           harleyVROM,
			SoundPrg:       harleySoundPrg,
			SoundSamples:   harleySoundSamples,
			SoundSamplesHi: harleySoundSamplesHi,
		},
		"harleya": {
			Name: "harleya", Title: "Harley-Davidson and L.A. Riders (Export, Revision A)", Parent: "harley",
			Stepping: Stepping20, InputMode: InputModeHarley, InitSysP1: StdStep2InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:      [4]ROM{{"epr-20396a.20", 2 << 20, 0x16b0106b}, {"epr-20395a.19", 2 << 20, 0x761f4976}, {"epr-20394a.18", 2 << 20, 0xce29e2b6}, {"epr-20393a.17", 2 << 20, 0xb5646556}},
			BankedCromAt:   harleyBanksAt,
			VROM:           harleyVROM,
			SoundPrg:       harleySoundPrg,
			SoundSamples:   harleySoundSamples,
			SoundSamplesHi: harleySoundSamplesHi,
		},
		"von2": {
			Name: "von2", Title: "Cyber Troopers Virtual-On Oratorio Tangram (USA, Revision B)",
			Stepping: Stepping20, EncryptionKey: 0x292a0e97, InputMode: InputModeTwinStick, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-20686b.20", 2 << 20, 0x3ea4de9f}, {"epr-20685b.19", 2 << 20, 0xae82cb35}, {"epr-20684b.18", 2 << 20, 0x1fc15431}, {"epr-20683b.17", 2 << 20, 0x59d9c974}},
			BankedCromAt:   von2BanksAt,
			VROM:           von2VROM,
			SoundPrg:       von2SoundPrg,
			SoundSamples:   von2SoundSamples,
			SoundSamplesHi: von2SoundSamplesHi,
		},
		"von2a": {
			Name: "von2a", Title: "Cyber Troopers Virtual-On Oratorio Tangram (USA, Revision A)", Parent: "von2",
			Stepping: Stepping20, EncryptionKey: 0x292a0e97, InputMode: InputModeTwinStick, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-20686a.20", 2 << 20, 0x63e17bf5}, {"epr-20685a.19", 2 << 20, 0xdc07c404}, {"epr-20684a.18", 2 << 20, 0xc84f7f23}, {"epr-20683a.17", 2 << 20, 0x16b202e9}},
			BankedCromAt:   von2BanksAt,
			VROM:           von2VROM,
			SoundPrg:       von2SoundPrg,
			SoundSamples:   von2SoundSamples,
			SoundSamplesHi: von2SoundSamplesHi,
		},
		"von2o": {
			Name: "von2o", Title: "Cyber Troopers Virtual-On Oratorio Tangram (USA)", Parent: "von2",
			Stepping: Stepping20, EncryptionKey: 0x292a0e97, InputMode: InputModeTwinStick, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-20686.20", 2 << 20, 0xe1b0ff65}, {"epr-20685.19", 2 << 20, 0x0664c568}, {"epr-20684.18", 2 << 20, 0x5d40fedb}, {"epr-20683.17", 2 << 20, 0xbb21aea7}},
			BankedCromAt:   von2BanksAt,
			VROM:           von2VROM,
			SoundPrg:       von2SoundPrg,
			SoundSamples:   von2SoundSamples,
			SoundSamplesHi: von2SoundSamplesHi,
		},
		"von254g": {
			Name: "von254g", Title: "Cyber Troopers Virtual-On Oratorio Tangram (Japan, 5.4g)", Parent: "von2",
			Stepping: Stepping20, EncryptionKey: 0x292a0e97, InputMode: InputModeTwinStick, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:      [4]ROM{{"epr-21791.20", 2 << 20, 0xd0bb3ca3}, {"epr-21790.19", 2 << 20, 0x2ae1efd3}, {"epr-21789.18", 2 << 20, 0x3069108f}, {"epr-21788.17", 2 << 20, 0x97066bcf}},
			BankedCromAt:   von2BanksAt,
			VROM:           von2VROM,
			SoundPrg:       von2SoundPrg,
			SoundSamples:   von2SoundSamples,
			SoundSamplesHi: von2SoundSamplesHi,
		},
		"skichamp": {
			Name: "skichamp", Title: "Ski Champ (Japan)",
			Stepping: Stepping20, InputMode: InputModeSki, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom:    [4]ROM{{"epr-20355.20", 2 << 20, 0x7a784e67}, {"epr-20354.18", 2 << 20, 0xaca62bf8}, {"epr-20353.19", 2 << 20, 0xbadf5f04}, {"epr-20352.17", 2 << 20, 0xc92c2545}},
			BankedCromAt: skichampBanksAt,
			VROM:         skichampVROM,
			SoundPrg:     skichampSoundPrg,
			SoundSamples: skichampSoundSamples,
		},
		"magtruck": {
			Name: "magtruck", Title: "Magical Truck Adventure (Japan)",
			Stepping: Stepping21, EncryptionKey: 0x29266e45, InputMode: InputModeMagTruck, InitSysP1: VF3InitSysP1, InitAdcLo: DefaultAdcLo,
			// 0x14B254 / 0x14B25C: stub 8251 rx_poll (called only by boot CountryCheck at 0x00174C)
			// so CountryCheck receives Japan code 0x00 without spinning on tied-off MIDI RX.
			Patches: []CromPatch{
				{Offset: 0x14B254, Value: 0x60000000},
				{Offset: 0x14B25C, Value: 0x38600000},
			},
			FixedCrom:      [4]ROM{{"epr-21434.20", 2 << 20, 0x18f8626a}, {"epr-21436.19", 2 << 20, 0x22bcbca3}, {"epr-21433.18", 2 << 20, 0xb3b124fa}, {"epr-21435.17", 2 << 20, 0x9b169446}},
			BankedCromAt:   magtruckBanksAt,
			VROM:           magtruckVROM,
			SoundPrg:       magtruckSoundPrg,
			SoundSamples:   magtruckSoundSamples,
			SoundSamplesHi: magtruckSoundSamplesHi,
		},
		"srally2": {
			Name: "srally2", Title: "Sega Rally 2 (Export)",
			Stepping: Stepping20, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20635.20", 2 << 20, 0x7937473f}, {"epr-20634.19", 2 << 20, 0x45a09245}, {"epr-20633.18", 2 << 20, 0xf5a24f24}, {"epr-20632.17", 2 << 20, 0x6829a801}},
			BankedCrom:   srally2Banks,
			VROM:         srally2VROM,
			SoundPrg:     srally2SoundPrg,
			SoundSamples: srally2SoundSamples,
			Dsb2Prg:      srally2Dsb2Prg,
			Dsb2Mpeg:     srally2Dsb2Mpeg,
		},
		"srally2dx": {
			Name: "srally2dx", Title: "Sega Rally 2 (Export, Deluxe)", Parent: "srally2",
			Stepping: Stepping20, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-20505.20", 2 << 20, 0xc24a5097}, {"epr-20504.19", 2 << 20, 0x30bbc46d}, {"epr-20503.18", 2 << 20, 0x6e238b3d}, {"epr-20502.17", 2 << 20, 0xaf16846d}},
			BankedCrom:   srally2dxBanks,
			VROM:         srally2dxVROM,
			SoundPrg:     srally2dxSoundPrg,
			SoundSamples: srally2dxSoundSamples,
			Dsb2Prg:      srally2Dsb2Prg,
			Dsb2Mpeg:     srally2Dsb2Mpeg,
		},
		"srally2p": {
			Name: "srally2p", Title: "Sega Rally 2 (Prototype)", Parent: "srally2",
			Stepping: Stepping20, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"ic20.20", 2 << 20, 0x5cc4fea1}, {"ic19.19", 2 << 20, 0xef8c5fd0}, {"ic18.18", 2 << 20, 0xde4f06e9}, {"ic17.17", 2 << 20, 0x328796e5}},
			BankedCrom:   srally2Banks,
			VROM:         srally2VROM,
			SoundPrg:     ROM{"ic21.21", 512 << 10, 0x82a4eb2e},
			SoundSamples: srally2SoundSamples,
			Dsb2Prg:      ROM{"ic2.2", 128 << 10, 0x61c3f8bc},
			Dsb2Mpeg:     srally2Dsb2Mpeg,
		},
		"srally2pa": {
			Name: "srally2pa", Title: "Sega Rally 2 (Prototype Version A)", Parent: "srally2",
			Stepping: Stepping20, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"prog0.20", 2 << 20, 0xa904227d}, {"prog1.19", 2 << 20, 0xb486bb74}, {"prog2.18", 2 << 20, 0xac1053f8}, {"prog3.17", 2 << 20, 0xe71d3f2d}},
			BankedCrom:   srally2Banks,
			VROM:         srally2VROM,
			SoundPrg:     ROM{"ic21.21", 512 << 10, 0x82a4eb2e},
			SoundSamples: srally2SoundSamples,
			Dsb2Prg:      ROM{"ic2.2", 128 << 10, 0x61c3f8bc},
			Dsb2Mpeg:     srally2Dsb2Mpeg,
		},
		"daytona2": {
			Name: "daytona2", Title: "Daytona USA 2 - Battle on the Edge",
			Stepping: Stepping21, EncryptionKey: 0x29250e16, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			// Default "M3SEGA" Backup RAM LINK ID (+0x1E) from MASTER (0x01) to SINGLE (0x00)
			// so standalone cabinets do not halt on COMMUNICATION BOARD : NO DEVICE / NETWORK BOARD NOT READY.
			Patches:   []CromPatch{{Offset: 0x6CC4A0, Value: 0x00000000}},
			FixedCrom: [4]ROM{{"epr-20864a.20", 2 << 20, 0x5250f3a8}, {"epr-20863a.19", 2 << 20, 0x1deb4686}, {"epr-20862a.18", 2 << 20, 0xe1b2ca61}, {"epr-20861a.17", 2 << 20, 0x89ba8e78}},
			BankedCromAt: []CromBank{
				{Offset: 0x0000000, Chips: [4]ROM{{"mpr-20848.4", 8 << 20, 0x5b6c8b7d}, {"mpr-20847.3", 8 << 20, 0xeda966ee}, {"mpr-20846.2", 8 << 20, 0xf44c5c7a}, {"mpr-20845.1", 8 << 20, 0x6037712c}}},
				{Offset: 0x2000000, Chips: [4]ROM{{"mpr-20852.8", 8 << 20, 0xd606ad38}, {"mpr-20851.7", 8 << 20, 0x6e7a64b7}, {"mpr-20850.6", 8 << 20, 0xcb73758a}, {"mpr-20849.5", 8 << 20, 0x50dee4af}}},
				{Offset: 0x4000000, Chips: [4]ROM{{"mpr-20856.12", 4 << 20, 0x0367a242}, {"mpr-20855.11", 4 << 20, 0xf1ff0794}, {"mpr-20854.10", 4 << 20, 0x68d94cdf}, {"mpr-20853.9", 4 << 20, 0x3245ee68}}},
				{Offset: 0x6000000, Chips: [4]ROM{{"mpr-20860.16", 4 << 20, 0xe5ce2939}, {"mpr-20859.15", 4 << 20, 0xe14f5c46}, {"mpr-20858.14", 4 << 20, 0x407fbad5}, {"mpr-20857.13", 4 << 20, 0x1eab9c62}}},
			},
			VROM: [16]ROM{
				{"mpr-20870.26", 4 << 20, 0x7c9e573d}, {"mpr-20871.27", 4 << 20, 0x47a1b789},
				{"mpr-20872.28", 4 << 20, 0x2f55b423}, {"mpr-20873.29", 4 << 20, 0xc9000e48},
				{"mpr-20874.30", 4 << 20, 0x26a9cca2}, {"mpr-20875.31", 4 << 20, 0xbfefd21e},
				{"mpr-20876.32", 4 << 20, 0xfa701b87}, {"mpr-20877.33", 4 << 20, 0x2cd072f1},
				{"mpr-20878.34", 4 << 20, 0xe6d5bc01}, {"mpr-20879.35", 4 << 20, 0xf1d727ec},
				{"mpr-20880.36", 4 << 20, 0x8b370602}, {"mpr-20881.37", 4 << 20, 0x397322e7},
				{"mpr-20882.38", 4 << 20, 0x9185be51}, {"mpr-20883.39", 4 << 20, 0xd1e39e83},
				{"mpr-20884.40", 4 << 20, 0x63c4639a}, {"mpr-20885.41", 4 << 20, 0x61c292ca},
			},
			SoundPrg:       ROM{"epr-20865.21", 128 << 10, 0xb70c2699},
			SoundSamples:   [2]ROM{{"mpr-20866.22", 4 << 20, 0x91f40c1c}, {"mpr-20868.24", 4 << 20, 0xfa0c7ec0}},
			SoundSamplesHi: [2]ROM{{"mpr-20867.23", 4 << 20, 0xa579c884}, {"mpr-20869.25", 4 << 20, 0x1f338832}},
			Dsb2Prg:        daytona2Dsb2Prg,
			Dsb2Mpeg:       daytona2Dsb2Mpeg,
		},
		"dayto2pe": {
			Name: "dayto2pe", Title: "Daytona USA 2 - Power Edition", Parent: "daytona2",
			Stepping: Stepping21, EncryptionKey: 0x29222cc4, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			// Default "M3SEGA" Backup RAM LINK ID (+0x1E) from MASTER (0x01) to SINGLE (0x00).
			Patches:   []CromPatch{{Offset: 0x6D9CEC, Value: 0x00000000}},
			FixedCrom: [4]ROM{{"epr-21181.20", 2 << 20, 0xbf0007ed}, {"epr-21180.19", 2 << 20, 0x6e7b98ed}, {"epr-21179.18", 2 << 20, 0xd5ffb4d6}, {"epr-21178.17", 2 << 20, 0x230bf8ac}},
			BankedCromAt: []CromBank{
				{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21185.4", 4 << 20, 0xb6d5d2a1}, {"mpr-21184.3", 4 << 20, 0x25616403}, {"mpr-21183.2", 4 << 20, 0xb4b44805}, {"mpr-21182.1", 4 << 20, 0xba8e667f}}},
				{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21189.8", 4 << 20, 0xcb439c45}, {"mpr-21188.7", 4 << 20, 0x753fc2a5}, {"mpr-21187.6", 4 << 20, 0x3bd14ee6}, {"mpr-21186.5", 4 << 20, 0xa6128662}}},
				{Offset: 0x4000000, Chips: [4]ROM{{"mpr-21193.12", 4 << 20, 0x4638fef4}, {"mpr-21192.11", 4 << 20, 0x60cbb1fa}, {"mpr-21191.10", 4 << 20, 0xa2bdcfe0}, {"mpr-21190.9", 4 << 20, 0x984d56eb}}},
				{Offset: 0x6000000, Chips: [4]ROM{{"mpr-21197.16", 4 << 20, 0x04015247}, {"mpr-21196.15", 4 << 20, 0x0ab46db5}, {"mpr-21195.14", 4 << 20, 0x7f39761c}, {"mpr-21194.13", 4 << 20, 0x12c7a414}}},
			},
			VROM: [16]ROM{
				{"mpr-21198.26", 4 << 20, 0x42ec9ed4}, {"mpr-21199.27", 4 << 20, 0xfa28088c},
				{"mpr-21200.28", 4 << 20, 0xfbb5aa1d}, {"mpr-21201.29", 4 << 20, 0xe6b13469},
				{"mpr-21202.30", 4 << 20, 0xe6b4c2be}, {"mpr-21203.31", 4 << 20, 0x32d08d33},
				{"mpr-21204.32", 4 << 20, 0xef18fe0a}, {"mpr-21205.33", 4 << 20, 0x4687bea6},
				{"mpr-21206.34", 4 << 20, 0xec2d6884}, {"mpr-21207.35", 4 << 20, 0xeeaa510b},
				{"mpr-21208.36", 4 << 20, 0xb222fef0}, {"mpr-21209.37", 4 << 20, 0x170a28ce},
				{"mpr-21210.38", 4 << 20, 0x460cefe0}, {"mpr-21211.39", 4 << 20, 0xc84759ce},
				{"mpr-21212.40", 4 << 20, 0x6f8a75e0}, {"mpr-21213.41", 4 << 20, 0xde75bec6},
			},
			SoundPrg:       ROM{"epr-21325.21", 128 << 10, 0x004ad6ad},
			SoundSamples:   [2]ROM{{"mpr-21285.22", 4 << 20, 0x7cdca6ac}, {"mpr-21287.24", 4 << 20, 0x06b66f17}},
			SoundSamplesHi: [2]ROM{{"mpr-21286.23", 4 << 20, 0x749dfef0}, {"mpr-21288.25", 4 << 20, 0x14bee38e}},
			Dsb2Prg:        daytona2Dsb2Prg,
			Dsb2Mpeg:       daytona2Dsb2Mpeg,
		},
		"swtrilgy": {
			Name: "swtrilgy", Title: "Star Wars Trilogy Arcade",
			Stepping: Stepping21, EncryptionKey: 0x31272a01, InputMode: InputModeAnalogJoystick, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			// Skip WaitFeedbackLeverInit() so standalone cabinets without the Z80 CJoyBoard
			// do not halt on FAILED FEEDBACK LEVER INITIALIZE.
			Patches:      []CromPatch{{Offset: 0x0043C0, Value: 0x4E800020}},
			FixedCrom:    [4]ROM{{"epr-21382a.20", 2 << 20, 0x69baf117}, {"epr-21381a.19", 2 << 20, 0x2dd34e28}, {"epr-21380a.18", 2 << 20, 0x780fb4e7}, {"epr-21379a.17", 2 << 20, 0x24dc1555}},
			BankedCromAt: swtrilgyBanksAt,
			VROM:         swtrilgyVROM,
			SoundPrg:     swtrilgySoundPrg,
			SoundSamples: swtrilgySoundSamples,
			Dsb2Prg:      swtrilgyDsb2Prg,
			Dsb2Mpeg:     swtrilgyDsb2Mpeg,
		},
		"swtrilgya": {
			Name: "swtrilgya", Title: "Star Wars Trilogy Arcade (Revision A)", Parent: "swtrilgy",
			Stepping: Stepping21, EncryptionKey: 0x31272a01, InputMode: InputModeAnalogJoystick, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			Patches:      []CromPatch{{Offset: 0x0043C0, Value: 0x4E800020}},
			FixedCrom:    [4]ROM{{"epr-21382.20", 2 << 20, 0x0b9c44a0}, {"epr-21381.19", 2 << 20, 0xbb5757bf}, {"epr-21380.18", 2 << 20, 0x49b182f2}, {"epr-21379.17", 2 << 20, 0x61ad51d9}},
			BankedCromAt: swtrilgyBanksAt,
			VROM:         swtrilgyVROM,
			SoundPrg:     swtrilgySoundPrg,
			SoundSamples: swtrilgySoundSamples,
			Dsb2Prg:      swtrilgyDsb2Prg,
			Dsb2Mpeg:     swtrilgyDsb2Mpeg,
		},
		"swtrilgyp": {
			Name: "swtrilgyp", Title: "Star Wars Trilogy Arcade (Prototype)", Parent: "swtrilgy",
			Stepping: Stepping21, EncryptionKey: 0x31272a01, InputMode: InputModeAnalogJoystick, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom: [4]ROM{{"epr-crom0.20", 2 << 20, 0xda7d49fa}, {"epr-crom1.19", 2 << 20, 0x322b67a5}, {"epr-crom2.18", 2 << 20, 0xe4147534}, {"epr-crom3.17", 2 << 20, 0x84734e94}},
			BankedCromAt: []CromBank{
				{Offset: 0x0000000, Chips: [4]ROM{{"epr-crom00.04", 4 << 20, 0xdc0d974d}, {"epr-crom01.03", 4 << 20, 0x4d13685d}, {"epr-crom02.02", 4 << 20, 0x1d69c716}, {"epr-crom03.01", 4 << 20, 0x0ddf1f80}}},
				{Offset: 0x1000000, Chips: [4]ROM{{"epr-crom10.08", 4 << 20, 0x7ac2dfe6}, {"epr-crom11.07", 4 << 20, 0xa04f3b5e}, {"epr-crom12.06", 4 << 20, 0xfe2f392e}, {"epr-crom13.05", 4 << 20, 0xead1d983}}},
			},
			VROM: [16]ROM{
				{"epr-vrom01.26", 4 << 20, 0x750287bb}, {"epr-vrom00.27", 4 << 20, 0xac5d8de5},
				{"epr-vrom03.28", 4 << 20, 0x9fc09636}, {"epr-vrom02.29", 4 << 20, 0x34190386},
				{"epr-vrom05.30", 4 << 20, 0x2c941427}, {"epr-vrom04.31", 4 << 20, 0xee0733e2},
				{"epr-vrom07.32", 4 << 20, 0x50b9f673}, {"epr-vrom06.33", 4 << 20, 0xd1c345c6},
				{"epr-vrom11.34", 4 << 20, 0x39fe8657}, {"epr-vrom10.35", 4 << 20, 0xfd18cb56},
				{"epr-vrom13.36", 4 << 20, 0xf6efe50d}, {"epr-vrom12.37", 4 << 20, 0x6e4ac064},
				{"epr-vrom15.38", 4 << 20, 0xced63c05}, {"epr-vrom14.39", 4 << 20, 0x2bd25533},
				{"epr-vrom17.40", 4 << 20, 0x4f23de3e}, {"epr-vrom16.41", 4 << 20, 0x14f9785e},
			},
			SoundPrg:     ROM{"epr-srom0.21", 512 << 10, 0x2bb06489},
			SoundSamples: [2]ROM{{"epr-srom1.22", 4 << 20, 0x0e52e2ec}, {"epr-srom3.24", 4 << 20, 0x841ed823}},
			Dsb2Prg:      swtrilgyDsb2Prg,
			Dsb2Mpeg:     swtrilgyDsb2Mpeg,
		},
		"spikeout": {
			Name: "spikeout", Title: "Spikeout",
			Stepping: Stepping21, EncryptionKey: 0x292f2b04, InputMode: InputModeVF3, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom: [4]ROM{{"epr-21217c.20", 2 << 20, 0xea8c30ce}, {"epr-21216c.19", 2 << 20, 0x867d3a0f}, {"epr-21215c.18", 2 << 20, 0xe2878221}, {"epr-21214c.17", 2 << 20, 0x8dc0a85c}},
			BankedCromAt: []CromBank{
				{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21137.4", 8 << 20, 0x3572d417}, {"mpr-21136.3", 8 << 20, 0xb730fe50}, {"mpr-21135.2", 8 << 20, 0xf3fa7c50}, {"mpr-21134.1", 8 << 20, 0x65399935}}},
				{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21141.8", 8 << 20, 0x1d0763cb}, {"mpr-21140.7", 8 << 20, 0x1390746d}, {"mpr-21139.6", 8 << 20, 0x06d441f5}, {"mpr-21138.5", 8 << 20, 0xa9a2de2c}}},
				{Offset: 0x4000000, Chips: [4]ROM{{"mpr-21145.12", 4 << 20, 0x0e6a3ae3}, {"mpr-21144.11", 4 << 20, 0xd93d778c}, {"mpr-21143.10", 4 << 20, 0xddcada10}, {"mpr-21142.9", 4 << 20, 0xda35cd51}}},
				{Offset: 0x6000000, Chips: [4]ROM{{"mpr-21149.16", 4 << 20, 0x9e4ebe58}, {"mpr-21148.15", 4 << 20, 0x56d980ad}, {"mpr-21147.14", 4 << 20, 0xa1f2b73f}, {"mpr-21146.13", 4 << 20, 0x85f55311}}},
			},
			VROM: [16]ROM{
				{"mpr-21154.26", 4 << 20, 0x3b76f8e8}, {"mpr-21155.27", 4 << 20, 0xaca19901},
				{"mpr-21156.28", 4 << 20, 0x5c9df226}, {"mpr-21157.29", 4 << 20, 0xf6fb1279},
				{"mpr-21158.30", 4 << 20, 0x61707554}, {"mpr-21159.31", 4 << 20, 0xfcc791f5},
				{"mpr-21160.32", 4 << 20, 0xb40a38d3}, {"mpr-21161.33", 4 << 20, 0x559063f0},
				{"mpr-21162.34", 4 << 20, 0xacc4b2e4}, {"mpr-21163.35", 4 << 20, 0x653c54c7},
				{"mpr-21164.36", 4 << 20, 0x902fd1e0}, {"mpr-21165.37", 4 << 20, 0x50b3be05},
				{"mpr-21166.38", 4 << 20, 0x8f87a782}, {"mpr-21167.39", 4 << 20, 0x0f3994d0},
				{"mpr-21168.40", 4 << 20, 0xc58be980}, {"mpr-21169.41", 4 << 20, 0xaa3b2cc0},
			},
			SoundPrg:       ROM{"epr-21218.21", 512 << 10, 0x5821001a},
			SoundSamples:   [2]ROM{{"mpr-21150.22", 4 << 20, 0x125201ce}, {"mpr-21152.24", 4 << 20, 0x0afdee87}},
			SoundSamplesHi: [2]ROM{{"mpr-21151.23", 4 << 20, 0x599527b9}, {"mpr-21153.25", 4 << 20, 0x4155f307}},
			Dsb2Prg:        ROM{"epr-21219.ic2", 128 << 10, 0x4e042b21},
			Dsb2Mpeg: []ROM{
				{"mpr-21170.ic18", 4 << 20, 0xf51f7ce3}, {"mpr-21171.ic20", 4 << 20, 0x8d3bd5b6},
				{"mpr-21172.ic22", 4 << 20, 0xbe221e27}, {"mpr-21173.ic24", 4 << 20, 0xca7226d6},
			},
		},
		"spikeofe": {
			Name: "spikeofe", Title: "Spikeout Final Edition",
			Stepping: Stepping21, EncryptionKey: 0x29236fc8, InputMode: InputModeVF3, InitSysP1: StdStep2InitSysP1, InitAdcLo: DefaultAdcLo,
			FixedCrom: [4]ROM{{"epr-21656.20", 2 << 20, 0xbd2aaf64}, {"epr-21655.19", 2 << 20, 0x68a9e417}, {"epr-21654.18", 2 << 20, 0x5be245a3}, {"epr-21653.17", 2 << 20, 0xf4bd9c3c}},
			BankedCromAt: []CromBank{
				{Offset: 0x0000000, Chips: [4]ROM{{"mpr-21616.4", 8 << 20, 0x2900bdd8}, {"mpr-21615.3", 8 << 20, 0x7727a6fc}, {"mpr-21614.2", 8 << 20, 0xe21d619b}, {"mpr-21613.1", 8 << 20, 0xd039e608}}},
				{Offset: 0x2000000, Chips: [4]ROM{{"mpr-21620.8", 8 << 20, 0x476f027f}, {"mpr-21619.7", 8 << 20, 0xe1076f47}, {"mpr-21618.6", 8 << 20, 0x633530fa}, {"mpr-21617.5", 8 << 20, 0xa08c6790}}},
				{Offset: 0x4000000, Chips: [4]ROM{{"mpr-21624.12", 8 << 20, 0xa158b7da}, {"mpr-21623.11", 8 << 20, 0xd9301674}, {"mpr-21622.10", 8 << 20, 0x5f5a1563}, {"mpr-21621.9", 8 << 20, 0x551a444d}}},
				{Offset: 0x6000000, Chips: [4]ROM{{"mpr-21628.16", 4 << 20, 0xde3866ea}, {"mpr-21627.15", 4 << 20, 0xefe94608}, {"mpr-21626.14", 4 << 20, 0x1861652e}, {"mpr-21625.13", 4 << 20, 0x72a34707}}},
			},
			VROM: [16]ROM{
				{"mpr-21633.26", 4 << 20, 0x735fb67d}, {"mpr-21634.27", 4 << 20, 0x876e6788},
				{"mpr-21635.28", 4 << 20, 0x093534a8}, {"mpr-21636.29", 4 << 20, 0x2433f21c},
				{"mpr-21637.30", 4 << 20, 0xedb8f2b8}, {"mpr-21638.31", 4 << 20, 0x3773a215},
				{"mpr-21639.32", 4 << 20, 0x313d1872}, {"mpr-21640.33", 4 << 20, 0x271366be},
				{"mpr-21641.34", 4 << 20, 0x782147e4}, {"mpr-21642.35", 4 << 20, 0x844732c9},
				{"mpr-21643.36", 4 << 20, 0x9e922e9d}, {"mpr-21644.37", 4 << 20, 0x617aa65a},
				{"mpr-21645.38", 4 << 20, 0x71396f52}, {"mpr-21646.39", 4 << 20, 0x90fd9c87},
				{"mpr-21647.40", 4 << 20, 0xcf87991f}, {"mpr-21648.41", 4 << 20, 0x30f974a1},
			},
			SoundPrg:       ROM{"epr-21657.21", 512 << 10, 0x7242e8fd},
			SoundSamples:   [2]ROM{{"mpr-21629.22", 4 << 20, 0xbc9701c4}, {"mpr-21630.24", 4 << 20, 0x9f2deadd}},
			SoundSamplesHi: [2]ROM{{"mpr-21631.23", 4 << 20, 0x299036c5}, {"mpr-21632.25", 4 << 20, 0xff162f0d}},
			Dsb2Prg:        ROM{"epr-21658.ic2", 128 << 10, 0x50bad8cb},
			Dsb2Mpeg: []ROM{
				{"mpr-21649.ic18", 4 << 20, 0xdac87f47}, {"mpr-21650.ic20", 4 << 20, 0x86d90123},
				{"mpr-21651.ic22", 4 << 20, 0x81715565}, {"mpr-21652.ic24", 4 << 20, 0xe7c8c9bf},
			},
		},
		"dirtdvls": {
			Name: "dirtdvls", Title: "Dirt Devils (Export, Revision A)",
			Stepping: Stepping21, EncryptionKey: 0x29290f17, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:        dirtdvlsPatches,
			FixedCrom:      [4]ROM{{"epr-21065a.20", 2 << 20, 0x3223db1a}, {"epr-21064a.19", 2 << 20, 0x2a01f9ad}, {"epr-21063a.18", 2 << 20, 0x6ab7eb32}, {"epr-21062a.17", 2 << 20, 0x64b55254}},
			BankedCrom:     dirtdvlsBanks,
			VROM:           dirtdvlsVROM,
			SoundPrg:       dirtdvlsSoundPrg,
			SoundSamples:   dirtdvlsSoundSamples,
			SoundSamplesHi: dirtdvlsSoundSamplesHi,
		},
		"dirtdvlsu": {
			Name: "dirtdvlsu", Title: "Dirt Devils (USA, Revision A)", Parent: "dirtdvls",
			Stepping: Stepping21, EncryptionKey: 0x29290f17, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:        dirtdvlsPatches,
			FixedCrom:      [4]ROM{{"epr-21057a.20", 2 << 20, 0x36065989}, {"epr-21056a.19", 2 << 20, 0xb7c18b60}, {"epr-21055a.18", 2 << 20, 0x539b3d7f}, {"epr-21054a.17", 2 << 20, 0xe9717fc6}},
			BankedCrom:     dirtdvlsBanks,
			VROM:           dirtdvlsVROM,
			SoundPrg:       dirtdvlsSoundPrg,
			SoundSamples:   dirtdvlsSoundSamples,
			SoundSamplesHi: dirtdvlsSoundSamplesHi,
		},
		"dirtdvlsau": {
			Name: "dirtdvlsau", Title: "Dirt Devils (Australia, Revision A)", Parent: "dirtdvls",
			Stepping: Stepping21, EncryptionKey: 0x29290f17, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:        dirtdvlsPatches,
			FixedCrom:      [4]ROM{{"epr-21061a.20", 2 << 20, 0x755ca612}, {"epr-21060a.19", 2 << 20, 0x5ebe2816}, {"epr-21059a.18", 2 << 20, 0xf31a2aa4}, {"epr-21058a.17", 2 << 20, 0x4d7fdc8d}},
			BankedCrom:     dirtdvlsBanks,
			VROM:           dirtdvlsVROM,
			SoundPrg:       dirtdvlsSoundPrg,
			SoundSamples:   dirtdvlsSoundSamples,
			SoundSamplesHi: dirtdvlsSoundSamplesHi,
		},
		"dirtdvlsj": {
			Name: "dirtdvlsj", Title: "Dirt Devils (Japan, Revision A)", Parent: "dirtdvls",
			Stepping: Stepping21, EncryptionKey: 0x29290f17, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:        dirtdvlsPatches,
			FixedCrom:      [4]ROM{{"epr-21053a.20", 2 << 20, 0xade1826f}, {"epr-21052a.19", 2 << 20, 0xc37e5adb}, {"epr-21051a.18", 2 << 20, 0x84f72aa2}, {"epr-21050a.17", 2 << 20, 0x37204fe6}},
			BankedCrom:     dirtdvlsBanks,
			VROM:           dirtdvlsVROM,
			SoundPrg:       dirtdvlsSoundPrg,
			SoundSamples:   dirtdvlsSoundSamples,
			SoundSamplesHi: dirtdvlsSoundSamplesHi,
		},
		"dirtdvlsg": {
			Name: "dirtdvlsg", Title: "Dirt Devils (Export, Ver. G?)", Parent: "dirtdvls",
			Stepping: Stepping21, EncryptionKey: 0x29290f17, InputMode: InputModeVehicleShiftUpDown, InitSysP1: VehicleShiftUpDownInitSysP1, InitAdcLo: VehicleInitAdcLo,
			Patches:        dirtdvlsPatches,
			FixedCrom:      [4]ROM{{"ic20.20", 2 << 20, 0x345829b5}, {"ic19.19", 2 << 20, 0x01b2a2dc}, {"ic18.18", 2 << 20, 0xee859e65}, {"ic17.17", 2 << 20, 0xec16bcdf}},
			BankedCrom:     dirtdvlsBanks,
			VROM:           dirtdvlsVROM,
			SoundPrg:       dirtdvlsSoundPrg,
			SoundSamples:   dirtdvlsSoundSamples,
			SoundSamplesHi: dirtdvlsSoundSamplesHi,
		},
	}
)

var (
	// 0x000830 / 0x700A28: cmp with L=1 (ignored on MPC603e hardware, trapped as
	// illegal by ppc603e_decode); clear L to cmpw (L=0).
	dirtdvlsPatches = []CromPatch{
		{Offset: 0x000830, Value: 0x7C051800},
		{Offset: 0x700A28, Value: 0x7C083800},
	}
	dirtdvlsBanks = [][4]ROM{
		{{"mpr-21026.4", 4 << 20, 0xf4937e3f}, {"mpr-21025.3", 4 << 20, 0x6591c66e}, {"mpr-21024.2", 4 << 20, 0xede859b0}, {"mpr-21023.1", 4 << 20, 0x932a3724}},
		{{"mpr-21030.8", 4 << 20, 0xf8e51bec}, {"mpr-21029.7", 4 << 20, 0x89867d8a}, {"mpr-21028.6", 4 << 20, 0xdb11f50a}, {"mpr-21027.5", 4 << 20, 0x74e1496a}},
	}
	dirtdvlsVROM = [16]ROM{
		{"mpr-21034.26", 4 << 20, 0xacba5ca6}, {"mpr-21035.27", 4 << 20, 0x618b7d6a},
		{"mpr-21036.28", 4 << 20, 0x0e665bb2}, {"mpr-21037.29", 4 << 20, 0x90b98493},
		{"mpr-21038.30", 4 << 20, 0x9b59d2c2}, {"mpr-21039.31", 4 << 20, 0x61407b07},
		{"mpr-21040.32", 4 << 20, 0xb550c229}, {"mpr-21041.33", 4 << 20, 0x8f1ac988},
		{"mpr-21042.34", 4 << 20, 0x1dab621d}, {"mpr-21043.35", 4 << 20, 0x707015c8},
		{"mpr-21044.36", 4 << 20, 0x776f9580}, {"mpr-21045.37", 4 << 20, 0xa28ad02f},
		{"mpr-21046.38", 4 << 20, 0x05c995ae}, {"mpr-21047.39", 4 << 20, 0x06b7826f},
		{"mpr-21048.40", 4 << 20, 0x96849974}, {"mpr-21049.41", 4 << 20, 0x91e8161a},
	}
	dirtdvlsSoundPrg       = ROM{"epr-21066.21", 512 << 10, 0xf7ed2582}
	dirtdvlsSoundSamples   = [2]ROM{{"mpr-21031.22", 4 << 20, 0x32f6b23a}, {"mpr-21033.24", 4 << 20, 0x253d3c70}}
	dirtdvlsSoundSamplesHi = [2]ROM{{"mpr-21032.23", 4 << 20, 0x3d3ff407}}
)

// BuildFromZIPs resolves every ROM required by set across archives (first by
// CRC32+size, then by basename+size, supporting merged subdirectories) and
// constructs the validated FESM3R1 header and Bank B payload sections.
func (s *Set) BuildFromZIPs(ctx context.Context, archives []*zip.Reader) (*BuiltStream, error) {
	if s == nil {
		return nil, fmt.Errorf("nil model3 set")
	}
	byCRC := make(map[uint32][]*zip.File)
	byName := make(map[string][]*zip.File)
	for _, archive := range archives {
		for _, f := range archive.File {
			if f.FileInfo().IsDir() {
				continue
			}
			byCRC[f.CRC32] = append(byCRC[f.CRC32], f)
			base := strings.ToLower(path.Base(f.Name))
			byName[base] = append(byName[base], f)
		}
	}
	find := func(r ROM) (*zip.File, error) {
		for _, f := range byCRC[r.CRC] {
			if f.UncompressedSize64 == uint64(r.Size) {
				return f, nil
			}
		}
		for _, f := range byName[strings.ToLower(r.Name)] {
			if f.UncompressedSize64 == uint64(r.Size) {
				return f, nil
			}
		}
		return nil, fmt.Errorf("model3 set %s is missing %s (size %d, crc %08x)", s.Name, r.Name, r.Size, r.CRC)
	}
	// Pre-validate every ROM exists before allocating large buffers.
	for _, r := range s.allROMs() {
		if _, err := find(r); err != nil {
			return nil, err
		}
	}

	readROM := func(r ROM) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, err := find(r)
		if err != nil {
			return nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", f.Name, err)
		}
		defer rc.Close()
		buf := make([]byte, r.Size)
		if _, err := io.ReadFull(rc, buf); err != nil {
			return nil, fmt.Errorf("read %s: %w", f.Name, err)
		}
		var tail [1]byte
		for {
			n, err := rc.Read(tail[:])
			if n > 0 {
				return nil, fmt.Errorf("read %s: extra bytes past expected size %d", f.Name, r.Size)
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("verify %s: %w", f.Name, err)
			}
		}
		return buf, nil
	}

	// Build banked_crom (64 MiB default with mirror, or 128 MiB when BankedCromAt exceeds 64 MiB).
	if len(s.BankedCrom) > 0 && len(s.BankedCromAt) > 0 {
		return nil, fmt.Errorf("model3 set %s specifies both BankedCrom and BankedCromAt", s.Name)
	}
	var banked []byte
	bankedMirror := BankBBankedCromMirror
	if len(s.BankedCromAt) > 0 {
		var usedBanks []span
		var maxEnd uint64
		for bi, b := range s.BankedCromAt {
			chipSize := b.Chips[0].Size
			if chipSize <= 0 || chipSize%2 != 0 {
				return nil, fmt.Errorf("model3 set %s bank %d has invalid chip size %d", s.Name, bi, chipSize)
			}
			for ci := 1; ci < 4; ci++ {
				if b.Chips[ci].Size != chipSize {
					return nil, fmt.Errorf("model3 set %s bank %d has mismatched chip size for %s", s.Name, bi, b.Chips[ci].Name)
				}
			}
			if b.Offset%8 != 0 {
				return nil, fmt.Errorf("model3 set %s bank %d offset 0x%x is not 8-byte aligned", s.Name, bi, b.Offset)
			}
			start := uint64(b.Offset)
			end := start + uint64(chipSize)*4
			if end > uint64(BankBBankedCromMaxSize) {
				return nil, fmt.Errorf("model3 set %s bank %d [0x%x..0x%x) exceeds 128 MiB banked CROM", s.Name, bi, start, end)
			}
			for _, u := range usedBanks {
				if start < u.end && u.start < end {
					return nil, fmt.Errorf("model3 set %s bank %d overlaps another bank at 0x%x", s.Name, bi, start)
				}
			}
			usedBanks = append(usedBanks, span{start, end})
			if end > maxEnd {
				maxEnd = end
			}
		}
		if maxEnd > uint64(BankBBankedCromSize) {
			banked = make([]byte, BankBBankedCromMaxSize)
			bankedMirror = 0
		} else {
			banked = make([]byte, BankBBankedCromSize)
		}
		for _, b := range s.BankedCromAt {
			base := int(b.Offset)
			for ci, rom := range b.Chips {
				data, err := readROM(rom)
				if err != nil {
					return nil, err
				}
				for i := 0; i < len(data); i += 2 {
					off := base + (i/2)*8 + ci*2
					banked[off] = data[i+1]
					banked[off+1] = data[i]
				}
			}
		}
	} else {
		banked = make([]byte, BankBBankedCromSize)
		for bi, bank := range s.BankedCrom {
			base := bi * (16 << 20)
			for ci, rom := range bank {
				data, err := readROM(rom)
				if err != nil {
					return nil, err
				}
				for i := 0; i < len(data); i += 2 {
					off := base + (i/2)*8 + ci*2
					banked[off] = data[i+1]
					banked[off+1] = data[i]
				}
			}
		}
	}

	// Build fixed_crom (8 MiB: banked[0:fixedBase] + 4 fixed CROM chips at fixedBase).
	cromSize := int(s.FixedCrom[0].Size) * 4
	if cromSize <= 0 || cromSize > int(BankBFixedCromSize) || cromSize%4 != 0 {
		return nil, fmt.Errorf("model3 set %s has invalid fixed CROM size %d", s.Name, cromSize)
	}
	fixedWindow := cromSize
	if fixedWindow < (2 << 20) {
		fixedWindow = 2 << 20
	}
	fixedBase := int(BankBFixedCromSize) - fixedWindow
	fixed := make([]byte, BankBFixedCromSize)
	copy(fixed[:fixedBase], banked[:fixedBase])
	for ci, rom := range s.FixedCrom {
		if rom.Size != s.FixedCrom[0].Size {
			return nil, fmt.Errorf("model3 set %s has mismatched fixed CROM chip size for %s", s.Name, rom.Name)
		}
		data, err := readROM(rom)
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(data); i += 2 {
			off := fixedBase + (i/2)*8 + ci*2
			fixed[off] = data[i+1]
			fixed[off+1] = data[i]
		}
	}
	for _, p := range s.Patches {
		if p.Offset%4 != 0 || uint64(p.Offset)+4 > uint64(fixedWindow) {
			return nil, fmt.Errorf("model3 set %s has invalid CROM patch offset 0x%x", s.Name, p.Offset)
		}
		binary.BigEndian.PutUint32(fixed[fixedBase+int(p.Offset):fixedBase+int(p.Offset)+4], p.Value)
	}

	// Build vrom (32 MiB: 16 x 2 MiB, or 64 MiB: 16 x 4 MiB, stride=32 chunk=2, NO byte-swap).
	vromChipSize := s.VROM[0].Size
	if vromChipSize != (2<<20) && vromChipSize != (4<<20) {
		return nil, fmt.Errorf("model3 set %s has invalid VROM chip size %d", s.Name, vromChipSize)
	}
	for ci := 1; ci < len(s.VROM); ci++ {
		if s.VROM[ci].Size != vromChipSize {
			return nil, fmt.Errorf("model3 set %s has mismatched VROM chip size for %s", s.Name, s.VROM[ci].Name)
		}
	}
	vrom := make([]byte, int(vromChipSize)*len(s.VROM))
	for ci, rom := range s.VROM {
		data, err := readROM(rom)
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(data); i += 2 {
			off := (i/2)*32 + ci*2
			vrom[off] = data[i]
			vrom[off+1] = data[i+1]
		}
	}

	// Sound program (up to 512 KiB raw, zero-padded to BankBSoundPrgSize) and samples (8 MiB or 16 MiB raw concat).
	if s.SoundPrg.Size <= 0 || s.SoundPrg.Size > int64(BankBSoundPrgSize) {
		return nil, fmt.Errorf("model3 set %s has invalid sound program size %d", s.Name, s.SoundPrg.Size)
	}
	rawSndPrg, err := readROM(s.SoundPrg)
	if err != nil {
		return nil, err
	}
	sndPrg := make([]byte, BankBSoundPrgSize)
	copy(sndPrg, rawSndPrg)
	hasHiSamples := s.SoundSamplesHi[0].Size > 0 || s.SoundSamplesHi[1].Size > 0
	var sndSamples []byte
	sndMirror := BankBSoundSamplesMirror
	s0, err := readROM(s.SoundSamples[0])
	if err != nil {
		return nil, err
	}
	s1, err := readROM(s.SoundSamples[1])
	if err != nil {
		return nil, err
	}
	if hasHiSamples {
		if s.SoundSamplesHi[0].Size != (4<<20) || (s.SoundSamplesHi[1].Size != 0 && s.SoundSamplesHi[1].Size != (4<<20)) {
			return nil, fmt.Errorf("model3 set %s has invalid upper sound sample sizes (%d, %d)", s.Name, s.SoundSamplesHi[0].Size, s.SoundSamplesHi[1].Size)
		}
		s2, err := readROM(s.SoundSamplesHi[0])
		if err != nil {
			return nil, err
		}
		sndSamples = make([]byte, BankBSoundSamplesMaxSize)
		copy(sndSamples[0:4<<20], s0)
		copy(sndSamples[4<<20:8<<20], s1)
		copy(sndSamples[8<<20:12<<20], s2)
		if s.SoundSamplesHi[1].Size > 0 {
			s3, err := readROM(s.SoundSamplesHi[1])
			if err != nil {
				return nil, err
			}
			copy(sndSamples[12<<20:16<<20], s3)
		}
		sndMirror = 0
	} else {
		sndSamples = make([]byte, BankBSoundSamplesSize)
		copy(sndSamples[:4<<20], s0)
		copy(sndSamples[4<<20:], s1)
	}

	initAdcLo := s.InitAdcLo
	if initAdcLo == 0 {
		initAdcLo = DefaultAdcLo
	}
	regions := make([]Region, 0, 6)
	sections := make([][]byte, 0, 6)
	regions = append(regions, Region{BankBOffset: BankBFixedCromOffset, ByteLen: BankBFixedCromSize})
	sections = append(sections, fixed)
	if len(vrom) == int(BankBVromMaxSize) {
		regions = append(regions,
			Region{BankBOffset: BankBVromOffset, ByteLen: BankBVromSize},
			Region{BankBOffset: BankBVromHiOffset, ByteLen: BankBVromSize},
		)
		sections = append(sections, vrom[:BankBVromSize], vrom[BankBVromSize:])
	} else {
		regions = append(regions, Region{BankBOffset: BankBVromOffset, ByteLen: BankBVromSize})
		sections = append(sections, vrom)
	}
	regions = append(regions,
		Region{BankBOffset: BankBSoundPrgOffset, ByteLen: BankBSoundPrgSize},
		Region{BankBOffset: BankBSoundSamplesOffset, ByteLen: uint32(len(sndSamples)), MirrorOffset: sndMirror},
		Region{BankBOffset: BankBBankedCromOffset, ByteLen: uint32(len(banked)), MirrorOffset: bankedMirror},
	)
	sections = append(sections, sndPrg, sndSamples, banked)

	// Optional DSB1 (Z80) / DSB2 (68000) program ROM (raw, zero-padded to 128 KiB)
	// and raw MPEG Layer II stream ROM (8 MiB, 16 MiB, or 32 MiB).
	if s.Dsb2Prg.Size > 0 || len(s.Dsb2Mpeg) > 0 {
		if s.Dsb2Prg.Size <= 0 || s.Dsb2Prg.Size > int64(BankBDsb2PrgSize) {
			return nil, fmt.Errorf("model3 set %s has invalid DSB program size %d", s.Name, s.Dsb2Prg.Size)
		}
		if len(s.Dsb2Mpeg) == 0 {
			return nil, fmt.Errorf("model3 set %s has DSB program without MPEG music ROMs", s.Name)
		}
		rawDsb2Prg, err := readROM(s.Dsb2Prg)
		if err != nil {
			return nil, err
		}
		dsb2Prg := make([]byte, BankBDsb2PrgSize)
		copy(dsb2Prg, rawDsb2Prg)
		var mpegTotal int64
		for _, r := range s.Dsb2Mpeg {
			if r.Size <= 0 {
				return nil, fmt.Errorf("model3 set %s has invalid DSB MPEG ROM size %d for %s", s.Name, r.Size, r.Name)
			}
			mpegTotal += r.Size
		}
		if mpegTotal != int64(BankBDsb1MpegSize) && mpegTotal != int64(BankBDsb2MpegBankSize) && mpegTotal != int64(BankBDsb2MpegMaxSize) {
			return nil, fmt.Errorf("model3 set %s has invalid DSB MPEG total size %d (want 8 MiB, 16 MiB, or 32 MiB)", s.Name, mpegTotal)
		}
		dsb2Mpeg := make([]byte, 0, mpegTotal)
		for _, r := range s.Dsb2Mpeg {
			part, err := readROM(r)
			if err != nil {
				return nil, err
			}
			dsb2Mpeg = append(dsb2Mpeg, part...)
		}
		regions = append(regions,
			Region{BankBOffset: BankBDsb2PrgOffset, ByteLen: BankBDsb2PrgSize},
			Region{BankBOffset: BankBDsb2MpegOffset, ByteLen: uint32(len(dsb2Mpeg))},
		)
		sections = append(sections, dsb2Prg, dsb2Mpeg)
	}
	hdr := Header{
		Version:       Version,
		InputMode:     s.InputMode,
		Stepping:      s.Stepping,
		EncryptionKey: s.EncryptionKey,
		InitSysP1:     s.InitSysP1,
		InitSysB1:     DefaultSysB1,
		InitAdcLo:     initAdcLo,
		InitAdcHi:     DefaultAdcHi,
		Regions:       regions,
	}
	enc, err := EncodeHeader(hdr)
	if err != nil {
		return nil, err
	}
	return &BuiltStream{
		Header:   enc,
		Sections: sections,
		Size:     int64(len(enc)) + hdr.PayloadSize(),
	}, nil
}
