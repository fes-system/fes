// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Cartridge refers to the caller's immutable stream until FileIO finishes.
// The host's library digest names the game alone, excluding any boot ROMs.
type Cartridge struct {
	boot []bootROM
	game []byte
}

type bootROM struct {
	index uint8
	data  []byte
}

func (c Cartridge) Game() []byte { return c.game }

// ParseCartridge validates FogCast's optional FESBOOT1 envelope before
// touching hardware. Each little-endian descriptor is an index and a size.
func ParseCartridge(data []byte) (Cartridge, error) {
	if len(data) == 0 || int64(len(data)) > protocol.MaxMediaStreamBytes {
		return Cartridge{}, fmt.Errorf("%w: invalid MiSTer media length %d", computer.ErrArgument, len(data))
	}
	if !bytes.HasPrefix(data, []byte("FESBOOT1")) {
		return Cartridge{game: data}, nil
	}
	invalid := fmt.Errorf("%w: invalid MiSTer boot ROM envelope", computer.ErrArgument)
	if len(data) < 12 {
		return Cartridge{}, invalid
	}
	count := binary.LittleEndian.Uint32(data[8:])
	if count == 0 || count > 4 || len(data) < 12+8*int(count) {
		return Cartridge{}, invalid
	}
	file := data[12+8*int(count):]
	c := Cartridge{}
	for i := 0; i < int(count); i++ {
		at := 12 + i*8
		index := binary.LittleEndian.Uint32(data[at:])
		size := binary.LittleEndian.Uint32(data[at+4:])
		if index > 255 || size == 0 || size >= uint32(len(file)) {
			return Cartridge{}, invalid
		}
		c.boot = append(c.boot, bootROM{index: uint8(index), data: file[:size]})
		file = file[size:]
	}
	c.game = file
	return c, nil
}
