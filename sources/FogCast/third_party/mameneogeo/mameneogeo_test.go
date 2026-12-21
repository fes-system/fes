// SPDX-License-Identifier: BSD-3-Clause

package mameneogeo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// synth is the deterministic test pattern the reference vectors were made
// from: byte i is bits 15..22 of i*0x9E3779B1+seed (mod 2^32).
func synth(n int, seed uint32) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((uint32(i)*0x9E3779B1 + seed) >> 15)
	}
	return b
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// The vectors below are SHA-256 digests of the reference implementations'
// output on synth input: a Python port of prot_cmc.cpp for CMC42/CMC50,
// sfix, CMC50 M1 and NEO-PCM2 decrypt (its CMC output matched real decrypted
// sets), and line-for-line Python transcriptions of prot_sma.cpp,
// prot_pvc.cpp and pcm2_prot_device::swap for the rest.
func TestDecryptorsMatchReferenceVectors(t *testing.T) {
	cases := []struct {
		name string
		size int
		seed uint32
		run  func([]byte) []byte
		want string
	}{
		{"cmc42 zupapa", 0x10000, 1, func(b []byte) []byte { cmc42GFXDecrypt(b, zupapaGFXKey); return b },
			"ea392550683c34357dccd6ec83e4af0046f979add2c5432cdabd443f6a1c94de"},
		{"cmc42 zupapa sfix", 0x10000, 1, func(b []byte) []byte {
			cmc42GFXDecrypt(b, zupapaGFXKey)
			s := make([]byte, 0x2000)
			sfixDecrypt(b, s)
			return s
		}, "7c71cc0e26c29a690eeb1e060c2b42b9d851b302c8dd3fb1334d2baa4d6a4e5c"},
		{"cmc50 pnyaa", 0x10000, 2, func(b []byte) []byte { cmc50GFXDecrypt(b, pnyaaGFXKey); return b },
			"b08f34035f60497df6dec51a7b4ee86358261523640a9a51fa07f02553241999"},
		{"cmc50 m1", 0x20000, 3, func(b []byte) []byte {
			crypt := make([]byte, 0x80000)
			copy(crypt, b)
			audio := make([]byte, 0x90000)
			cmc50M1Decrypt(crypt, audio)
			return audio[0x10000:]
		}, "503179a6fd3ad56a82d66d320f066b81e72cb974c8ddd48e3e0a480ed818ca68"},
		{"pcm2 decrypt 4", 0x1000, 4, func(b []byte) []byte { pcm2Decrypt(b, 4); return b },
			"028712a48ca560cc1f43b868edfed4c92b2947f69756adecb03a2b7a466440b6"},
		{"pcm2 decrypt 16", 0x1000, 5, func(b []byte) []byte { pcm2Decrypt(b, 16); return b },
			"a36b80b59a8d60db2e27771a00def14333a0b20cec2f980d277a64cf0c2e00c6"},
		{"pcm2 swap 2", 0x1000000, 6, func(b []byte) []byte { pcm2Swap(b, 2); return b },
			"4905ed1342e0c70d75fd14d9f8c110d495a72701aa28027ed167ce130e7073c6"},
		{"pcm2 swap 5", 0x1000000, 7, func(b []byte) []byte { pcm2Swap(b, 5); return b },
			"9ceea7cc76f1bf28158aa20e7c12baf82b47433858298d7263b40e7f99a1a276"},
		{"sma kof99", 0x900000, 11, func(b []byte) []byte { kof99Decrypt68k(b); return b },
			"7a0f4cae6ad31d9b9e4775da2aa6b715d9618c668f881593c30dfb9b3162077e"},
		{"sma garou", 0x900000, 11, func(b []byte) []byte { garouDecrypt68k(b); return b },
			"a389690d0d4b496c9a8d030bcfb52b356fc3b174f14cf9c0a2ff0680f25640ad"},
		{"sma garouh", 0x900000, 11, func(b []byte) []byte { garouhDecrypt68k(b); return b },
			"bcd5ee889311138449bbe354653e3d089d24f1e6120825f2a5add311c4e7fad4"},
		{"sma mslug3", 0x900000, 11, func(b []byte) []byte { mslug3Decrypt68k(b); return b },
			"f488c6229eb8e4d8d746c4ebf6bc847d03e469011f32bdd99cac84f288cf8842"},
		{"sma mslug3a", 0x900000, 11, func(b []byte) []byte { mslug3aDecrypt68k(b); return b },
			"6109a9ff80df0e862f44f0e10833563ad59146b2eef4df3b2e89b4bc92d86430"},
		{"sma kof2000", 0x900000, 11, func(b []byte) []byte { kof2000Decrypt68k(b); return b },
			"01007121f7a8553cb419e34da23304dd96779c4e3714e0ad7f39f09967289d72"},
		{"pvc mslug5", 0x800000, 11, func(b []byte) []byte { mslug5Decrypt68k(b); return b },
			"a33fb863a2c3b8e7d06f27720da9942dc3d8fa649ab88bc5052e3b4adaf50243"},
		{"pvc svc", 0x800000, 11, func(b []byte) []byte { svcPxDecrypt(b); return b },
			"f50ed2f23238b6eacc32eb544bb4d68dfead80e40142373f82ce7142cf7327d8"},
		{"pvc kof2003", 0x900000, 11, func(b []byte) []byte { kof2003Decrypt68k(b); return b },
			"fbfd46e71062b1e0908e1247c4d9025b09a648cd8f8dcd7788d0972711b3c33b"},
		{"pvc kof2003h", 0x900000, 11, func(b []byte) []byte { kof2003hDecrypt68k(b); return b },
			"58f3a01d1f6676246b1ef8a2d4337e4e3367f0c281c1a604b4ae620fd7b36e80"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := sum(c.run(synth(c.size, c.seed))); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func files(roms ...[]byte) func(int) ([]byte, error) {
	return func(i int) ([]byte, error) { return roms[i], nil }
}

func TestBuildLaysOutLoadsAsMAME(t *testing.T) {
	p1 := synth(0x20, 1)
	odd := []byte{0xa0, 0xa1, 0xa2, 0xa3}
	swap := []byte{0x10, 0x11, 0x12, 0x13}
	c1, c2 := synth(0x8, 2), synth(0x8, 3)
	m1 := synth(0x100, 4)
	plane := synth(0xe, 5)
	set := Set{Name: "layout", Cart: "rom",
		ROMs: []ROM{{Name: "p1", Size: 0x20}, {Name: "odd", Size: 4}, {Name: "c1", Size: 8}, {Name: "c2", Size: 8},
			{Name: "m1", Size: 0x100}, {Name: "swap", Size: 4}, {Name: "plane", Size: 0xe}},
		Regions: []Region{
			{ID: Maincpu, Size: 0x40, BigEndian: true, Ops: []Op{
				// The 2 MiB P layout: ROM_LOAD16_WORD_SWAP at the upper half, ROM_CONTINUE at 0.
				{Kind: Load, ROM: 0, Offset: 0x10, Length: 0x10, Group: 2, Reverse: true},
				{Kind: Load, ROM: 0, FileOffset: 0x10, Offset: 0, Length: 0x10, Group: 2, Reverse: true},
				// ROM_LOAD16_BYTE at an even (68k high byte) offset.
				{Kind: Load, ROM: 1, Offset: 0x20, Length: 4, Group: 1, Skip: 1},
				// A plain ROM_LOAD into the big-endian region.
				{Kind: Load, ROM: 5, Offset: 0x28, Length: 4, Group: 1},
			}},
			{ID: Fixed, Size: 0x20, Ops: []Op{{Kind: Fill, Offset: 0, Length: 0x10, Value: 0x5a}}},
			{ID: Audiocpu, Size: 0x200, Ops: []Op{
				{Kind: Load, ROM: 4, Offset: 0, Length: 0x100, Group: 1},
			}},
			{ID: AdpcmA, Size: 0x40, Fill: 0xff, Ops: []Op{{Kind: Load, ROM: 6, Offset: 8, Length: 0xe, Group: 1, Skip: 3}}},
			{ID: AdpcmB, Size: 0x10, Ops: []Op{{Kind: Copy, Source: AdpcmA, FileOffset: 8, Offset: 0, Length: 4}}},
			{ID: Sprites, Size: 0x40, Ops: []Op{
				{Kind: Load, ROM: 2, Offset: 0, Length: 8, Group: 1, Skip: 1},
				{Kind: Load, ROM: 3, Offset: 1, Length: 8, Group: 1, Skip: 1},
			}},
		},
	}
	got, err := set.Build(files(p1, odd, c1, c2, m1, swap, plane))
	if err != nil {
		t.Fatal(err)
	}
	wantP := make([]byte, 0x2c)
	copy(wantP, p1[0x10:])
	copy(wantP[0x10:], p1[:0x10])
	for i, b := range odd {
		wantP[0x20+2*i+1] = b // the high byte lands odd once the region is little-endian
	}
	wantP[0x28], wantP[0x29], wantP[0x2a], wantP[0x2b] = swap[1], swap[0], swap[3], swap[2]
	if !bytes.Equal(got.P, wantP) {
		t.Fatalf("P\n got %x\nwant %x", got.P, wantP)
	}
	if !bytes.Equal(got.S, bytes.Repeat([]byte{0x5a}, 0x10)) {
		t.Fatalf("S %x", got.S)
	}
	// M is the audiocpu region from 0x10000 to its end; this region is
	// shorter, so a short audiocpu gives no M.
	if got.M != nil {
		t.Fatalf("M %x", got.M)
	}
	wantV := bytes.Repeat([]byte{0xff}, 8+0xe*4-3)
	for i, b := range plane {
		wantV[8+4*i] = b
	}
	if !bytes.Equal(got.V1, wantV) || !bytes.Equal(got.V2, []byte{plane[0], 0xff, 0xff, 0xff}) {
		t.Fatalf("V1 %x V2 %x", got.V1, got.V2)
	}
	wantC := make([]byte, 0x10)
	for i := range c1 {
		wantC[2*i], wantC[2*i+1] = c1[i], c2[i]
	}
	if !bytes.Equal(got.C, wantC) {
		t.Fatalf("C %x", got.C)
	}
}

func TestBuildTakesM1FromTheAudioRegionMirror(t *testing.T) {
	m1 := synth(0x20000, 9)
	set := Set{Name: "m1", Cart: "rom", ROMs: []ROM{{Name: "m1", Size: 0x20000}},
		Regions: []Region{{ID: Audiocpu, Size: 0x30000, Ops: []Op{
			{Kind: Load, ROM: 0, Offset: 0, Length: 0x20000, Group: 1},
			{Kind: Load, ROM: 0, Offset: 0x10000, Length: 0x20000, Group: 1}, // ROM_RELOAD
		}}}}
	got, err := set.Build(files(m1))
	if err != nil || !bytes.Equal(got.M, m1) {
		t.Fatalf("M is not the M1 ROM: %v", err)
	}
}

// interleave splits b into the even and odd bytes LOAD16_BYTE pairs load.
func interleave(b []byte) (even, odd []byte) {
	for i := 0; i < len(b); i += 2 {
		even, odd = append(even, b[i]), append(odd, b[i+1])
	}
	return even, odd
}

func TestBuildDecryptsCMC42Cart(t *testing.T) {
	c1, c2 := interleave(synth(0x10000, 1))
	set := Set{Name: "cmc42", Cart: "cmc42_zupapa", ROMs: []ROM{{Name: "c1", Size: 0x8000}, {Name: "c2", Size: 0x8000}},
		Regions: []Region{
			{ID: Fixed, Size: 0x2000, Ops: []Op{{Kind: Fill, Length: 0x2000}}},
			{ID: Sprites, Size: 0x10000, Ops: []Op{
				{Kind: Load, ROM: 0, Length: 0x8000, Group: 1, Skip: 1},
				{Kind: Load, ROM: 1, Offset: 1, Length: 0x8000, Group: 1, Skip: 1},
			}},
		}}
	got, err := set.Build(files(c1, c2))
	if err != nil {
		t.Fatal(err)
	}
	if sum(got.C) != "ea392550683c34357dccd6ec83e4af0046f979add2c5432cdabd443f6a1c94de" ||
		sum(got.S) != "7c71cc0e26c29a690eeb1e060c2b42b9d851b302c8dd3fb1334d2baa4d6a4e5c" {
		t.Fatalf("CMC42 C %s S %s", sum(got.C), sum(got.S))
	}
}

func TestBuildDecryptsCMC50PCM2Cart(t *testing.T) {
	c1, c2 := interleave(synth(0x10000, 2))
	set := Set{Name: "pcm2", Cart: "pcm2_pnyaa",
		ROMs: []ROM{{Name: "c1", Size: 0x8000}, {Name: "c2", Size: 0x8000}, {Name: "m1", Size: 0x20000}, {Name: "v1", Size: 0x1000}},
		Regions: []Region{
			{ID: Fixed, Size: 0x2000, Ops: []Op{{Kind: Fill, Length: 0x2000}}},
			{ID: Audiocpu, Size: 0x90000, Fill: 0xff},
			{ID: Audiocrypt, Size: 0x80000, Ops: []Op{{Kind: Load, ROM: 2, Length: 0x20000, Group: 1}}},
			{ID: AdpcmA, Size: 0x1000, Ops: []Op{{Kind: Load, ROM: 3, Length: 0x1000, Group: 1}}},
			{ID: Sprites, Size: 0x10000, Ops: []Op{
				{Kind: Load, ROM: 0, Length: 0x8000, Group: 1, Skip: 1},
				{Kind: Load, ROM: 1, Offset: 1, Length: 0x8000, Group: 1, Skip: 1},
			}},
		}}
	got, err := set.Build(files(c1, c2, synth(0x20000, 3), synth(0x1000, 4)))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what string
		data []byte
		want string
	}{
		{"C", got.C, "b08f34035f60497df6dec51a7b4ee86358261523640a9a51fa07f02553241999"},
		{"S", got.S, "cb6b21fd2b6dff986db729901ab4f74b841e9e45fa25ff4f21c0e9f064e5ff65"},
		{"M", got.M, "503179a6fd3ad56a82d66d320f066b81e72cb974c8ddd48e3e0a480ed818ca68"},
		{"V1", got.V1, "028712a48ca560cc1f43b868edfed4c92b2947f69756adecb03a2b7a466440b6"},
	} {
		if sum(c.data) != c.want {
			t.Errorf("%s = %s, want %s", c.what, sum(c.data), c.want)
		}
	}
}

func TestBuildRefusesUnsupportedCarts(t *testing.T) {
	for _, name := range []string{"kof2002", "kof98", "kof10th", "matrim"} {
		set := Lookup(name)
		if set == nil {
			t.Fatalf("%s is not in the table", name)
		}
		if _, err := set.Build(files()); !errors.Is(err, ErrUnsupported) || set.Kind() != "refused" {
			t.Fatalf("%s (%s): %v", name, set.Cart, err)
		}
	}
}

func TestSetTable(t *testing.T) {
	kinds := map[string]int{}
	for _, name := range Names() {
		set := Lookup(name)
		kinds[set.Kind()]++
		if set.Unsupported() == "" {
			if _, ok := carts[set.Cart]; !ok {
				t.Errorf("%s: cart %s has no decrypt steps", name, set.Cart)
			}
		}
		if set.Parent != "" && Lookup(set.Parent) == nil {
			t.Errorf("%s: parent %s is not in the table", name, set.Parent)
		}
		if set.Title == "" || len(set.ROMs) == 0 || set.region(Maincpu) == nil || set.region(Sprites) == nil {
			t.Errorf("%s: incomplete entry", name)
		}
		for _, r := range set.Regions {
			for _, op := range r.Ops {
				if op.Kind == Load && op.FileOffset+op.Length > set.ROMs[op.ROM].Size {
					t.Errorf("%s: a load reads past %s", name, set.ROMs[op.ROM].Name)
				}
			}
		}
	}
	t.Logf("%d sets: %v", len(sets), kinds)
	for _, c := range []struct{ name, cart, kind string }{
		{"mslug", "rom", "plain"}, {"zupapa", "cmc42_zupapa", "CMC"}, {"kof2001", "cmc50_kof2001", "CMC"},
		{"mslug4", "pcm2_mslug4", "CMC+PCM2"}, {"kof99", "sma_kof99", "SMA"}, {"mslug5", "pvc_mslug5", "PVC"},
		{"kof2003", "pvc_kf2k3", "PVC"},
	} {
		if set := Lookup(c.name); set == nil || set.Cart != c.cart || set.Kind() != c.kind {
			t.Errorf("%s: %+v", c.name, set)
		}
	}
	// kof99's P: the SMA ROM, then P1 and P2, word-swapped, in the 9 MiB region.
	kof99 := Lookup("kof99")
	if p, _ := kof99.SectionSizes(); p != 0x900000 || kof99.ROMs[0].Name != "ka.neo-sma" ||
		!strings.HasPrefix(kof99.Title, "The King of Fighters '99") {
		t.Errorf("kof99: P %#x, %+v", p, kof99.ROMs[0])
	}
}
