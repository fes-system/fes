// SPDX-License-Identifier: BSD-3-Clause
// copyright-holders:S. Smith,David Haywood,Fabio Priuli, Razoola, Mr.K
//
// SMA P ROM decryption, ported from MAME
// src/devices/bus/neogeo/prot_sma.cpp (thanks to Razoola and Mr K for the
// decode and banking information). base is the 0x900000 maincpu region in
// the order MAME holds it on a little-endian host: 16-bit words, low byte
// first.

package mameneogeo

import "encoding/binary"

// smaWords views a byte region as MAME's uint16_t pointer does.
type smaWords []byte

func (w smaWords) get(i int) int    { return int(binary.LittleEndian.Uint16(w[2*i:])) }
func (w smaWords) set(i int, v int) { binary.LittleEndian.PutUint16(w[2*i:], uint16(v)) }

// smaSwapData swaps data lines on the whole ROMs: rom[i] = bitswap<16>(rom[i], bits...).
func smaSwapData(rom smaWords, words int, bits ...int) {
	for i := 0; i < words; i++ {
		rom.set(i, bitswap(rom.get(i), bits...))
	}
}

// smaSwapBanked swaps address lines within each block of the banked part:
// rom[i+j] = buffer[bitswap<N>(j, bits...)].
func smaSwapBanked(rom smaWords, words, blockBytes int, bits ...int) {
	buffer := make([]byte, blockBytes)
	index := make([]int, blockBytes/2)
	for j := range index {
		index[j] = bitswap(j, bits...)
	}
	for i := 0; i < words; i += blockBytes / 2 {
		copy(buffer, rom[2*i:2*i+blockBytes])
		for j, k := range index {
			rom.set(i+j, smaWords(buffer).get(k))
		}
	}
}

// smaRelocateFixed swaps address lines and relocates the fixed part:
// rom[i] = rom[from/2 + bitswap<19>(i, bits...)] for the first 0xc0000 bytes.
func smaRelocateFixed(base []byte, from int, bits ...int) {
	rom := smaWords(base)
	for i := 0; i < 0x0c0000/2; i++ {
		rom.set(i, rom.get(from/2+bitswap(i, bits...)))
	}
}

// kof99Decrypt68k is sma_prot_device::kof99_decrypt_68k.
func kof99Decrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 13, 7, 3, 0, 9, 4, 5, 6, 1, 12, 8, 14, 10, 11, 2, 15)
	smaSwapBanked(rom, 0x600000/2, 0x800, 6, 2, 4, 9, 8, 3, 1, 7, 0, 5)
	smaRelocateFixed(base, 0x700000, 18, 11, 6, 14, 17, 16, 5, 8, 10, 12, 0, 4, 3, 2, 7, 9, 15, 13, 1)
}

// garouDecrypt68k is sma_prot_device::garou_decrypt_68k.
func garouDecrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 13, 12, 14, 10, 8, 2, 3, 1, 5, 9, 11, 4, 15, 0, 6, 7)
	smaRelocateFixed(base, 0x710000, 18, 4, 5, 16, 14, 7, 9, 6, 13, 17, 15, 3, 1, 2, 12, 11, 8, 10, 0)
	smaSwapBanked(rom, 0x800000/2, 0x8000, 9, 4, 8, 3, 13, 6, 2, 7, 0, 12, 1, 11, 10, 5)
}

// garouhDecrypt68k is sma_prot_device::garouh_decrypt_68k.
func garouhDecrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 14, 5, 1, 11, 7, 4, 10, 15, 3, 12, 8, 13, 0, 2, 9, 6)
	smaRelocateFixed(base, 0x7f8000, 18, 5, 16, 11, 2, 6, 7, 17, 3, 12, 8, 14, 4, 0, 9, 1, 10, 15, 13)
	smaSwapBanked(rom, 0x800000/2, 0x8000, 12, 8, 1, 7, 11, 3, 13, 10, 6, 9, 5, 4, 0, 2)
}

// mslug3Decrypt68k is sma_prot_device::mslug3_decrypt_68k.
func mslug3Decrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 4, 11, 14, 3, 1, 13, 0, 7, 2, 8, 12, 15, 10, 9, 5, 6)
	smaRelocateFixed(base, 0x5d0000, 18, 15, 2, 1, 13, 3, 0, 9, 6, 16, 4, 11, 5, 7, 12, 17, 14, 10, 8)
	smaSwapBanked(rom, 0x800000/2, 0x10000, 2, 11, 0, 14, 6, 4, 13, 8, 9, 3, 10, 7, 5, 12, 1)
}

// mslug3aDecrypt68k is sma_prot_device::mslug3a_decrypt_68k.
func mslug3aDecrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 2, 11, 12, 14, 9, 3, 1, 4, 13, 7, 6, 8, 10, 15, 0, 5)
	smaRelocateFixed(base, 0x5d0000, 18, 1, 16, 14, 7, 17, 5, 8, 4, 15, 6, 3, 2, 0, 13, 10, 12, 9, 11)
	smaSwapBanked(rom, 0x800000/2, 0x10000, 12, 0, 11, 3, 4, 13, 6, 8, 14, 7, 5, 2, 10, 9, 1)
}

// kof2000Decrypt68k is sma_prot_device::kof2000_decrypt_68k.
func kof2000Decrypt68k(base []byte) {
	rom := smaWords(base[0x100000:])
	smaSwapData(rom, 0x800000/2, 12, 8, 11, 3, 15, 14, 7, 0, 10, 13, 6, 5, 9, 2, 1, 4)
	smaSwapBanked(rom, 0x63a000/2, 0x800, 4, 1, 3, 8, 6, 2, 7, 0, 9, 5)
	smaRelocateFixed(base, 0x73a000, 18, 8, 4, 15, 13, 3, 14, 16, 2, 6, 17, 7, 12, 10, 0, 5, 11, 1, 9)
}
