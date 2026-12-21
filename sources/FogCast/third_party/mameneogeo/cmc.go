// SPDX-License-Identifier: BSD-3-Clause
// copyright-holders:S. Smith,David Haywood,Fabio Priuli
//
// CMC42 and CMC50 graphics decryption, the fix layer taken from the end of
// the sprites, and CMC50 M1 decryption, ported from MAME
// src/devices/bus/neogeo/prot_cmc.cpp (keys from prot_cmc.h).

package mameneogeo

// cmcTables is one chip's set of gfx_decrypt tables.
type cmcTables struct {
	type0T03, type0T12, type1T03, type1T12         *[256]byte
	address815Xor1, address815Xor2                 *[256]byte
	address1623Xor1, address1623Xor2, address07Xor *[256]byte
}

var (
	cmc42 = cmcTables{&kof99Type0T03, &kof99Type0T12, &kof99Type1T03, &kof99Type1T12,
		&kof99Address815Xor1, &kof99Address815Xor2, &kof99Address1623Xor1, &kof99Address1623Xor2, &kof99Address07Xor}
	cmc50 = cmcTables{&kof2000Type0T03, &kof2000Type0T12, &kof2000Type1T03, &kof2000Type1T12,
		&kof2000Address815Xor1, &kof2000Address815Xor2, &kof2000Address1623Xor1, &kof2000Address1623Xor2, &kof2000Address07Xor}
)

// The *_GFX_KEY values of prot_cmc.h.
const (
	kof99GFXKey    = 0x00
	garouGFXKey    = 0x06
	mslug3GFXKey   = 0xad
	zupapaGFXKey   = 0xbd
	ganryuGFXKey   = 0x07
	s1945pGFXKey   = 0x05
	preisle2GFXKey = 0x9f
	bangbeadGFXKey = 0xf8
	nitdGFXKey     = 0xff
	sengoku3GFXKey = 0xfe
	kof2000GFXKey  = 0x00
	kof2001GFXKey  = 0x1e
	mslug4GFXKey   = 0x31
	rotdGFXKey     = 0x3f
	pnyaaGFXKey    = 0x2e
	mslug5GFXKey   = 0x19
	svcGFXKey      = 0x57
	kof2003GFXKey  = 0x9d
	jockeygpGFXKey = 0xac
)

// cmcDecrypt is cmc_prot_device::decrypt.
func (t *cmcTables) decrypt(table0hi, table0lo, table1 *[256]byte, base int, c0, c1 byte, invert bool) (r0, r1 byte) {
	tmp := table1[(base&0xff)^int(t.address07Xor[(base>>8)&0xff])]
	xor0 := (table0hi[(base>>8)&0xff] & 0xfe) | (tmp & 0x01)
	xor1 := (tmp & 0xfe) | (table0lo[(base>>8)&0xff] & 0x01)
	if invert {
		return c1 ^ xor0, c0 ^ xor1
	}
	return c0 ^ xor0, c1 ^ xor1
}

// gfxDecrypt is cmc_prot_device::gfx_decrypt on the whole sprites region.
func (t *cmcTables) gfxDecrypt(rom []byte, extraXor int) {
	romSize := len(rom)
	buf := make([]byte, romSize)
	// Data xor
	for rpos := 0; rpos < romSize/4; rpos++ {
		buf[4*rpos+0], buf[4*rpos+3] = t.decrypt(t.type0T03, t.type0T12, t.type1T03, rpos,
			rom[4*rpos+0], rom[4*rpos+3], (rpos>>8)&1 != 0)
		buf[4*rpos+1], buf[4*rpos+2] = t.decrypt(t.type0T12, t.type0T03, t.type1T12, rpos,
			rom[4*rpos+1], rom[4*rpos+2], ((rpos>>16)^int(t.address1623Xor2[(rpos>>8)&0xff]))&1 != 0)
	}
	// Address xor
	for rpos := 0; rpos < romSize/4; rpos++ {
		baser := rpos
		baser ^= extraXor
		baser ^= int(t.address815Xor1[(baser>>16)&0xff]) << 8
		baser ^= int(t.address815Xor2[baser&0xff]) << 8
		baser ^= int(t.address1623Xor1[baser&0xff]) << 16
		baser ^= int(t.address1623Xor2[(baser>>8)&0xff]) << 16
		baser ^= int(t.address07Xor[(baser>>8)&0xff])
		switch romSize {
		case 0x3000000: // special handling for preisle2
			if rpos < 0x2000000/4 {
				baser &= 0x2000000/4 - 1
			} else {
				baser = 0x2000000/4 + (baser & (0x1000000/4 - 1))
			}
		case 0x6000000: // special handling for kf2k3pcb
			if rpos < 0x4000000/4 {
				baser &= 0x4000000/4 - 1
			} else {
				baser = 0x4000000/4 + (baser & (0x1000000/4 - 1))
			}
		default: // Clamp to the real rom size
			baser &= romSize/4 - 1
		}
		copy(rom[4*rpos:4*rpos+4], buf[4*baser:4*baser+4])
	}
}

// cmc42GFXDecrypt is cmc_prot_device::cmc42_gfx_decrypt.
func cmc42GFXDecrypt(rom []byte, extraXor int) { cmc42.gfxDecrypt(rom, extraXor) }

// cmc50GFXDecrypt is cmc_prot_device::cmc50_gfx_decrypt.
func cmc50GFXDecrypt(rom []byte, extraXor int) { cmc50.gfxDecrypt(rom, extraXor) }

// sfixDecrypt is cmc_prot_device::sfix_decrypt: the S data comes from the
// end of the C data.
func sfixDecrypt(rom, fixed []byte) {
	src := rom[len(rom)-len(fixed):]
	for i := range fixed {
		fixed[i] = src[(i&^0x1f)+((i&7)<<2)+((^i&8)>>2)+((i&0x10)>>4)]
	}
}

// bitswap is MAME's bitswap<N>(val, B(N-1), ..., B0): bit N-1-k of the
// result is bit bits[k] of val.
func bitswap(val int, bits ...int) int {
	r := 0
	for _, b := range bits {
		r = r<<1 | (val>>b)&1
	}
	return r
}

var m1P1 = [8][16]int{
	{15, 14, 10, 7, 1, 2, 3, 8, 0, 12, 11, 13, 6, 9, 5, 4},
	{7, 1, 8, 11, 15, 9, 2, 3, 5, 13, 4, 14, 10, 0, 6, 12},
	{8, 6, 14, 3, 10, 7, 15, 1, 4, 0, 2, 5, 13, 11, 12, 9},
	{2, 8, 15, 9, 3, 4, 11, 7, 13, 6, 0, 10, 1, 12, 14, 5},
	{1, 13, 6, 15, 14, 3, 8, 10, 9, 4, 7, 12, 5, 2, 0, 11},
	{11, 15, 3, 4, 7, 0, 9, 2, 6, 14, 12, 1, 8, 5, 10, 13},
	{10, 5, 13, 8, 6, 15, 1, 14, 11, 9, 3, 0, 12, 7, 4, 2},
	{9, 3, 7, 0, 2, 12, 4, 11, 14, 10, 5, 8, 15, 13, 1, 6},
}

// m1AddressScramble is cmc_prot_device::m1_address_scramble.
func m1AddressScramble(address int, key uint16) int {
	block := (address >> 16) & 7
	aux := address & 0xffff
	aux ^= bitswap(int(key), 12, 0, 2, 4, 8, 15, 7, 13, 10, 1, 3, 6, 11, 9, 14, 5)
	p := &m1P1[block]
	aux = bitswap(aux, p[15], p[14], p[13], p[12], p[11], p[10], p[9], p[8],
		p[7], p[6], p[5], p[4], p[3], p[2], p[1], p[0])
	aux ^= int(m1Address07Xor[(aux>>8)&0xff])
	aux ^= int(m1Address815Xor[aux&0xff]) << 8
	aux = bitswap(aux, 7, 15, 14, 6, 5, 13, 12, 4, 11, 3, 10, 2, 9, 1, 8, 0)
	return block<<16 | aux
}

// cmc50M1Decrypt is cmc_prot_device::cmc50_m1_decrypt: romcrypt is the
// 0x80000 audiocrypt region, romaudio the 0x90000 audiocpu region.
func cmc50M1Decrypt(romcrypt, romaudio []byte) {
	const romSize = 0x80000
	rom := romcrypt
	buffer := make([]byte, romSize)
	// The CMC50 hardware does a checksum of the first 64kb of the M1 rom, and
	// uses this checksum as the basis of the key with which to decrypt the rom
	var key uint16
	for _, b := range rom[:0x10000] {
		key += uint16(b)
	}
	for i := 0; i < romSize; i++ {
		buffer[i] = rom[m1AddressScramble(i, key)]
	}
	copy(rom, buffer)
	copy(romaudio, rom[:0x10000])
	copy(romaudio[0x10000:], rom[:0x80000])
}
