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

// Set describes a supported Sega Model 3 Step 1.0, Step 1.5, Step 2.0, or Step 2.1 MAME ROM set.
type Set struct {
	Name          string
	Title         string
	Parent        string
	Stepping      uint32
	EncryptionKey uint32
	InputMode     uint32
	InitSysP1     uint32
	InitAdcLo     uint32
	FixedCrom     [4]ROM // order: .20, .19, .18, .17 (stride=8, chunk=2, byte-swapped)
	BankedCrom    [][4]ROM
	VROM          [16]ROM // order: .26..41 (stride=32, chunk=2, unswapped)
	SoundPrg      ROM         // raw .21 (up to 512 KiB, zero-padded)
	SoundSamples  [2]ROM      // raw .22 + .24 (2 x 4 MiB)
	Patches       []CromPatch // optional 32-bit fixed CROM patches
}

// BuiltStream holds the encoded FESM3R1 header and its ordered payload sections.
type BuiltStream struct {
	Header   []byte
	Sections [][]byte
	Size     int64
}

func (s *Set) allROMs() []ROM {
	out := make([]ROM, 0, 4+len(s.BankedCrom)*4+16+1+2)
	out = append(out, s.FixedCrom[:]...)
	for _, b := range s.BankedCrom {
		out = append(out, b[:]...)
	}
	out = append(out, s.VROM[:]...)
	out = append(out, s.SoundPrg)
	out = append(out, s.SoundSamples[:]...)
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
		},
		"scuddx": {
			Name: "scuddx", Title: "Scud Race (Export, Deluxe, Revision A)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-19607a.20", 512 << 10, 0x24301a12}, {"epr-19608a.19", 512 << 10, 0x1426160e}, {"epr-19609a.18", 512 << 10, 0xec418b68}, {"epr-19610a.17", 512 << 10, 0x53f5cd94}},
			BankedCrom:   scuddxBanks,
			VROM:         scuddxVROM,
			SoundPrg:     ROM{"epr-19611a.21", 256 << 10, 0x9d4a34f6},
			SoundSamples: scuddxSoundSamples,
		},
		"scuddxo": {
			Name: "scuddxo", Title: "Scud Race (Export, Deluxe)", Parent: "scud",
			Stepping: Stepping15, InputMode: InputModeVehicleShift4, InitSysP1: VehicleShift4InitSysP1, InitAdcLo: VehicleInitAdcLo,
			FixedCrom:    [4]ROM{{"epr-19607.20", 512 << 10, 0x365ce059}, {"epr-19608.19", 512 << 10, 0x56b46d26}, {"epr-19609.18", 512 << 10, 0x75d2675c}, {"epr-19610.17", 512 << 10, 0x3632870a}},
			BankedCrom:   scuddxBanks,
			VROM:         scuddxVROM,
			SoundPrg:     ROM{"epr-19611.21", 256 << 10, 0x8888bf36},
			SoundSamples: scuddxSoundSamples,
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
	}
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

	// Build banked_crom (64 MiB: up to 4 x 16 MiB banks, stride=8 chunk=2 byte-swapped).
	banked := make([]byte, BankBBankedCromSize)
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

	// Build vrom (32 MiB: 16 x 2 MiB chips, stride=32 chunk=2, NO byte-swap).
	vrom := make([]byte, BankBVromSize)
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

	// Sound program (up to 512 KiB raw, zero-padded to BankBSoundPrgSize) and samples (8 MiB raw concat).
	if s.SoundPrg.Size <= 0 || s.SoundPrg.Size > int64(BankBSoundPrgSize) {
		return nil, fmt.Errorf("model3 set %s has invalid sound program size %d", s.Name, s.SoundPrg.Size)
	}
	rawSndPrg, err := readROM(s.SoundPrg)
	if err != nil {
		return nil, err
	}
	sndPrg := make([]byte, BankBSoundPrgSize)
	copy(sndPrg, rawSndPrg)
	sndSamples := make([]byte, BankBSoundSamplesSize)
	s0, err := readROM(s.SoundSamples[0])
	if err != nil {
		return nil, err
	}
	s1, err := readROM(s.SoundSamples[1])
	if err != nil {
		return nil, err
	}
	copy(sndSamples[:4<<20], s0)
	copy(sndSamples[4<<20:], s1)

	initAdcLo := s.InitAdcLo
	if initAdcLo == 0 {
		initAdcLo = DefaultAdcLo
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
		Regions: []Region{
			{BankBOffset: BankBFixedCromOffset, ByteLen: BankBFixedCromSize},
			{BankBOffset: BankBVromOffset, ByteLen: BankBVromSize},
			{BankBOffset: BankBSoundPrgOffset, ByteLen: BankBSoundPrgSize},
			{BankBOffset: BankBSoundSamplesOffset, ByteLen: BankBSoundSamplesSize, MirrorOffset: BankBSoundSamplesMirror},
			{BankBOffset: BankBBankedCromOffset, ByteLen: BankBBankedCromSize, MirrorOffset: BankBBankedCromMirror},
		},
	}
	enc, err := EncodeHeader(hdr)
	if err != nil {
		return nil, err
	}
	return &BuiltStream{
		Header:   enc,
		Sections: [][]byte{fixed, vrom, sndPrg, sndSamples, banked},
		Size:     int64(len(enc)) + hdr.PayloadSize(),
	}, nil
}
