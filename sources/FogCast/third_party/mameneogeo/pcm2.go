// SPDX-License-Identifier: BSD-3-Clause
// copyright-holders:S. Smith,David Haywood,Fabio Priuli
//
// NEO-PCM2 V ROM decryption, ported from MAME
// src/devices/bus/neogeo/prot_pcm2.cpp (thanks to Elsemi for the NEO-PCM2
// info). Words are little-endian, as MAME reads them on a little-endian host.

package mameneogeo

import "encoding/binary"

// pcm2Decrypt is pcm2_prot_device::decrypt: swap address lines on the whole
// ROMs.
func pcm2Decrypt(ymrom []byte, value int) {
	size := len(ymrom)
	buffer := make([]byte, value)
	for i := 0; i < size/2; i += value / 2 {
		copy(buffer, ymrom[2*i:2*i+value])
		for j := 0; j < value/2; j++ {
			k := j ^ (value / 4)
			binary.LittleEndian.PutUint16(ymrom[2*(i+j):], binary.LittleEndian.Uint16(buffer[2*k:]))
		}
	}
}

var pcm2SwapAddrs = [7][2]int{
	{0x000000, 0xa5000},
	{0xffce20, 0x01000},
	{0xfe2cf6, 0x4e001},
	{0xffac28, 0xc2000},
	{0xfeb2c0, 0x0a000},
	{0xff14ea, 0xa7001},
	{0xffb440, 0x02000},
}

var pcm2SwapXor = [7][8]byte{
	{0xf9, 0xe0, 0x5d, 0xf3, 0xea, 0x92, 0xbe, 0xef},
	{0xc4, 0x83, 0xa8, 0x5f, 0x21, 0x27, 0x64, 0xaf},
	{0xc3, 0xfd, 0x81, 0xac, 0x6d, 0xe7, 0xbf, 0x9e},
	{0xc3, 0xfd, 0x81, 0xac, 0x6d, 0xe7, 0xbf, 0x9e},
	{0xcb, 0x29, 0x7d, 0x43, 0xd2, 0x3a, 0xc2, 0xb4},
	{0x4b, 0xa4, 0x63, 0x46, 0xf0, 0x91, 0xea, 0x62},
	{0x4b, 0xa4, 0x63, 0x46, 0xf0, 0x91, 0xea, 0x62},
}

// pcm2Swap is pcm2_prot_device::swap, the later PCM2 games' additional
// scrambling of the first 16 MiB.
func pcm2Swap(ymrom []byte, value int) {
	buf := make([]byte, 0x1000000)
	src := ymrom
	copy(buf, src[:0x1000000])
	for i := 0; i < 0x1000000; i++ {
		// bitswap<24>(i,23,22,21,20,19,18,17,0,15,14,13,12,11,10,9,8,7,6,5,4,3,2,1,16):
		// address bits 0 and 16 trade places.
		j := i&^0x10001 | (i&1)<<16 | (i>>16)&1
		j ^= pcm2SwapAddrs[value][1]
		d := (i + pcm2SwapAddrs[value][0]) & 0xffffff
		src[j] = buf[d] ^ pcm2SwapXor[value][j&0x7]
	}
}
