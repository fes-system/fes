// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"encoding/binary"
	"slices"
	"testing"
)

func neoFixture() []byte {
	buf := make([]byte, neoData+6*128)
	copy(buf, "FESNEO1\x00")
	for i, v := range []int{128 << 10, 64 << 10, 128 << 10, len(buf) - neoHeader} {
		binary.LittleEndian.PutUint32(buf[12+4*i:], uint32(v))
	}
	h := buf[neoHeader:]
	copy(h, "NEO\x01")
	for i, n := range []byte{0, 128, 128, 128, 0, 128} {
		h[4+i*4] = n
	}
	h[5] = 1
	h[40] = 0x55
	for i := range buf[neoData:] {
		buf[neoData+i] = byte(i)
	}
	buf[neoLO] = 0xb0
	return buf
}

func TestNeoGeoFileIO(t *testing.T) {
	ctx := t.Context()
	d, io := openOptionDriver(t, "NEOGEO;;")
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	buf := neoFixture()
	for _, bad := range [][]byte{buf[neoHeader:], buf[:len(buf)-1]} {
		if err := d.LoadMedia(ctx, bad); err == nil || len(io.fileCmds) > 0 {
			t.Fatal("malformed file reached FileIO")
		}
	}
	buf[8] = 1
	if err := d.LoadMedia(ctx, buf); err != nil {
		t.Fatal(err)
	}
	var slots []uint16
	words := map[uint16][]uint16{}
	var slot uint16
	for _, cmd := range io.fileCmds {
		switch cmd[0] {
		case 0x55:
			slot = cmd[1]
			slots = append(slots, slot)
			words[slot] = nil
		case 0x54:
			words[slot] = append(words[slot], cmd[1:]...)
		}
	}
	if !slices.Equal(slots, []uint16{10, 4, 8, 9, 16, 15, 0, 2, 1, 10}) || len(words[4]) != neoMiB/2 || words[4][0] != 0x0100 || words[4][128] != 0 || len(words[1]) != 64<<10 || words[1][0] != 0xb0 || !slices.Equal(words[10], []uint16{0x8000, 0, 0x3080, 0, 0}) {
		t.Fatalf("invalid downloads %v config %x", slots, words[10])
	}
	if words[8][0] != 0x1810 || words[15][0] != 0xc3c1 {
		t.Fatalf("tile order %x %x", words[8][:2], words[15][:2])
	}
	if d.statusWords[0] != 2 {
		t.Fatal("MVS BIOS not selected")
	}
}

func TestLargeNeoGeoContainer(t *testing.T) {
	const extra = 40 << 20
	small := neoFixture()
	buf := make([]byte, len(small)+extra)
	copy(buf, small)
	binary.LittleEndian.PutUint32(buf[24:], uint32(len(buf)-neoHeader))
	binary.LittleEndian.PutUint32(buf[neoHeader+24:], 128+extra)
	cart, err := ParseCartridge(buf, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseNeoGeo(cart.Game(), 64<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCartridge(buf, false); err == nil {
		t.Fatal("accepted oversized stream on another core")
	}
	buf[0] = 0
	if _, err := ParseCartridge(buf, true); err == nil {
		t.Fatal("accepted oversized raw ROM")
	}
}
