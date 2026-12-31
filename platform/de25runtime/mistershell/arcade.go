// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// ArcadeMagic identifies a FogCast-assembled FESMRA1 arcade launch envelope.
	ArcadeMagic = "FESMRA1\x00"
	// ArcadeHeaderBytes is the fixed header size preceding the download table.
	ArcadeHeaderBytes = 32
	// Cps1CoreID, Cps15CoreID, and Cps2CoreID identify the supported Capcom CPS core IDs.
	Cps1CoreID  = "mister.jtcps1"
	Cps15CoreID = "mister.jtcps15"
	Cps2CoreID  = "mister.jtcps2"
	// Cps2MaximumBytes caps the whole FESMRA1 stream (header included) for CPS-2 games.
	Cps2MaximumBytes uint32 = 64 << 20
)

// ErrInvalidArcadeStream reports a malformed, truncated, or oversized FESMRA1 stream.
var ErrInvalidArcadeStream = errors.New("mistershell: invalid FESMRA1 arcade launch stream")

// ArcadeDownload describes one ordered hps_io file transfer inside a FESMRA1 stream.
type ArcadeDownload struct {
	Index  uint8
	Offset int
	Size   int
}

// ArcadeLoad is the parsed launch plan extracted from a FESMRA1 stream.
type ArcadeLoad struct {
	ButtonNames    string
	ButtonDefaults string
	Downloads      []ArcadeDownload
	Turn           uint8
	NVRAMIndex     uint8
	NVRAMSize      int
}

// IsArcadeStream reports whether stream begins with ArcadeMagic.
func IsArcadeStream(stream []byte) bool {
	return len(stream) >= len(ArcadeMagic) && bytes.Equal(stream[:len(ArcadeMagic)], []byte(ArcadeMagic))
}

// PlanArcadeLoad validates and parses a FESMRA1 stream, matching MisterArcadePlan
// in sources/libmister-runtime/src/native/mister_arcade.cpp.
func PlanArcadeLoad(stream []byte) (*ArcadeLoad, error) {
	if !IsArcadeStream(stream) || len(stream) < ArcadeHeaderBytes {
		return nil, fmt.Errorf("%w: not an FESMRA1 stream", ErrInvalidArcadeStream)
	}
	count := uint64(binary.LittleEndian.Uint32(stream[8:12]))
	namesLen := uint64(binary.LittleEndian.Uint32(stream[12:16]))
	defaultsLen := uint64(binary.LittleEndian.Uint32(stream[16:20]))
	nvram := binary.LittleEndian.Uint32(stream[20:24])
	nvramSize := binary.LittleEndian.Uint32(stream[24:28])
	turn := binary.LittleEndian.Uint32(stream[28:32])
	if turn > 4 || nvram > 0xff {
		return nil, fmt.Errorf("%w: unknown FESMRA1 header", ErrInvalidArcadeStream)
	}
	left := uint64(len(stream) - ArcadeHeaderBytes)
	if count > left/8 {
		return nil, fmt.Errorf("%w: download list is cut short", ErrInvalidArcadeStream)
	}
	left -= count * 8
	if namesLen > left || defaultsLen > left-namesLen {
		return nil, fmt.Errorf("%w: button names are cut short", ErrInvalidArcadeStream)
	}
	left -= namesLen + defaultsLen

	plan := &ArcadeLoad{
		Turn:       uint8(turn),
		NVRAMIndex: uint8(nvram),
		NVRAMSize:  int(nvramSize),
		Downloads:  make([]ArcadeDownload, 0, count),
	}
	at := ArcadeHeaderBytes + int(count*8)
	plan.ButtonNames = string(stream[at : at+int(namesLen)])
	at += int(namesLen)
	plan.ButtonDefaults = string(stream[at : at+int(defaultsLen)])
	at += int(defaultsLen)

	for i := uint64(0); i < count; i++ {
		entry := ArcadeHeaderBytes + int(i*8)
		index := binary.LittleEndian.Uint32(stream[entry : entry+4])
		size := uint64(binary.LittleEndian.Uint32(stream[entry+4 : entry+8]))
		if index > 0xff || size == 0 || size > left {
			return nil, fmt.Errorf("%w: download %d does not fit the stream", ErrInvalidArcadeStream, i)
		}
		plan.Downloads = append(plan.Downloads, ArcadeDownload{
			Index:  uint8(index),
			Offset: at,
			Size:   int(size),
		})
		at += int(size)
		left -= size
	}
	if left != 0 {
		return nil, fmt.Errorf("%w: stream is longer than its downloads", ErrInvalidArcadeStream)
	}
	return plan, nil
}
