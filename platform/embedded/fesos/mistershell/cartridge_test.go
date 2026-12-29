// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"encoding/binary"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestParseCartridgeAllows32MiBGameWithBootROM(t *testing.T) {
	biosLen := 16 << 10
	gameLen := int(protocol.MaxMediaStreamBytes)
	buf := make([]byte, 12+8+biosLen+gameLen)
	copy(buf, "FESBOOT1")
	binary.LittleEndian.PutUint32(buf[8:], 1)
	binary.LittleEndian.PutUint32(buf[12:], 0)
	binary.LittleEndian.PutUint32(buf[16:], uint32(biosLen))
	buf[20] = 0x55
	buf[20+biosLen] = 0xaa

	cart, err := ParseCartridge(buf, false)
	if err != nil {
		t.Fatalf("ParseCartridge rejected 32 MiB game + 16 KiB BIOS: %v", err)
	}
	if len(cart.boot) != 1 || len(cart.boot[0].data) != biosLen || cart.boot[0].data[0] != 0x55 {
		t.Fatalf("unexpected boot ROM: count=%d", len(cart.boot))
	}
	if len(cart.Game()) != gameLen || cart.Game()[0] != 0xaa {
		t.Fatalf("unexpected game payload: len=%d", len(cart.Game()))
	}

	// An unwrapped game over 32 MiB is still rejected.
	if _, err := ParseCartridge(make([]byte, gameLen+1), false); err == nil {
		t.Fatal("expected unwrapped >32 MiB game to fail")
	}
	// A wrapped game over 32 MiB is still rejected.
	tooBig := make([]byte, 12+8+biosLen+gameLen+1)
	copy(tooBig, "FESBOOT1")
	binary.LittleEndian.PutUint32(tooBig[8:], 1)
	binary.LittleEndian.PutUint32(tooBig[12:], 0)
	binary.LittleEndian.PutUint32(tooBig[16:], uint32(biosLen))
	if _, err := ParseCartridge(tooBig, false); err == nil {
		t.Fatal("expected wrapped >32 MiB game to fail")
	}
}
