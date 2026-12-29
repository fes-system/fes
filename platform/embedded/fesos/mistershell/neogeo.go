// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// Neo Geo has no ordinary file picker. Mirror libmister-runtime's
// MisterNeoGeoPlan and LoadNeoGeo for the host's FESNEO1 stream.
const (
	neoMiB    = 1 << 20
	neoSystem = 32
	neoLO     = neoSystem + 128<<10
	neoSFix   = neoLO + 64<<10
	neoHeader = neoSFix + 128<<10
	neoData   = neoHeader + 4096
)

type neoSection struct {
	slot   uint8
	data   []byte
	padded int
}
type neoPlan struct {
	mvs      bool
	config   uint32
	sections []neoSection
}

func parseNeoGeo(data []byte, capacity int) (neoPlan, error) {
	bad := func(reason string) (neoPlan, error) {
		return neoPlan{}, fmt.Errorf("%w: Neo Geo %s", computer.ErrArgument, reason)
	}
	if len(data) < neoData || string(data[:8]) != "FESNEO1\x00" || string(data[neoHeader:neoHeader+4]) != "NEO\x01" {
		return bad("requires an FESNEO1 cartridge with BIOS")
	}
	le := binary.LittleEndian.Uint32
	if le(data[8:]) > 1 || le(data[28:]) != 0 || le(data[12:]) != 128<<10 || le(data[16:]) != 64<<10 || le(data[20:]) != 128<<10 || int(le(data[24:])) != len(data)-neoHeader {
		return bad("invalid container sizes or flags")
	}
	h := data[neoHeader:neoData]
	var sizes [6]int
	remaining := len(data) - neoData
	for i := range sizes {
		n := int(le(h[4+4*i:]))
		if n < 0 || n > remaining {
			return bad("truncated section")
		}
		sizes[i] = n
		remaining -= n
	}
	p, s, m, v1, v2, c := sizes[0], sizes[1], sizes[2], sizes[3], sizes[4], sizes[5]
	if p == 0 || s > 512<<10 || m > 512<<10 || v2 > 16*neoMiB || v1 > 32*neoMiB || v2 > 0 && v1 > 16*neoMiB {
		return bad("section exceeds its region")
	}
	padded := (p + neoMiB - 1) &^ (neoMiB - 1)
	if 2*neoMiB+padded+c > capacity {
		return bad("cartridge exceeds SDRAM")
	}
	config, unmirrored := neoConfig(le(h[40:]), h[44:], p, s)
	if v2 == 0 {
		config |= 1 << 23
		if v1 > 16*neoMiB {
			config |= 1 << 19
		}
	}
	plan := neoPlan{mvs: le(data[8:]) == 1, config: config}
	off := neoData
	for i, slot := range []uint8{4, 8, 9, 16, 48, 15} {
		n := sizes[i]
		if n == 0 {
			continue
		}
		length := n
		if slot == 4 {
			length = padded
		}
		if unmirrored && (slot == 16 || slot == 48) {
			length = max(n, 16*neoMiB)
		}
		plan.sections = append(plan.sections, neoSection{slot, data[off : off+n], length})
		off += n
	}
	plan.sections = append(plan.sections, neoSection{0, data[neoSystem:neoLO], 128 << 10}, neoSection{2, data[neoSFix:neoHeader], 128 << 10}, neoSection{1, data[neoLO:neoSFix], 128 << 10})
	return plan, nil
}

// Cartridge-specific banking, protection, wait states and ADPCM mirroring.
// Some alternate releases reuse an NGH number with different ROM sizes.
func neoConfig(id uint32, name []byte, p, s int) (uint32, bool) {
	const (
		cmc = 1 << 26
		pvc = 2 << 20
	)
	switch id {
	case 0x022:
		return 0, true
	case 0x050:
		return 1 << 28, false
	case 0x052, 0x047:
		return 1 << 24, false
	case 0x006:
		return 2 << 24, false
	case 0x263:
		if s == 512<<10 {
			return cmc, false
		}
	case 0x253:
		if name[27] == 'A' {
			return cmc | 5<<20, true
		}
		if p == 9*neoMiB {
			return cmc | 4<<20, false
		}
	case 0x251:
		if p == 9*neoMiB {
			return cmc | 3<<20, false
		}
	case 0x257:
		return 2*cmc | 7<<20, false
	case 0x271:
		if p == 9*neoMiB {
			return 2*cmc | pvc, false
		}
	case 0x055:
		return 3 << 28, false
	case 0x266:
		return 2 * cmc, false
	case 0x256:
		if p == 9*neoMiB {
			return cmc | 6<<20, false
		}
	case 0x268:
		if p == 5*neoMiB {
			return 1 << 17, false
		}
		if p == 8*neoMiB {
			return pvc, false
		}
	case 0x269:
		if name[15] == 'S' {
			return pvc, false
		}
		if p == 8*neoMiB {
			return 2*cmc | pvc, false
		}
	case 0x008, 0x3e7:
		return 1 << 18, false
	}
	return 0, false
}

func (s neoSection) block(dst []byte, start int) {
	// Blocks are multiples of a 128-byte sprite group except the last.
	for i := range dst {
		j := start + i
		switch s.slot {
		case 1: // LO uses one byte per 16-bit word.
			if j&1 != 0 {
				dst[i] = 0
				continue
			}
			j /= 2
		case 2, 8: // Fixed layer tile lines.
			j = j&^31 | (j>>2)&7 | (j&1)<<3 | ((j & 2) << 3) ^ 16
		case 15: // Rearrange the sprite planes and swap the middle bytes of each longword.
			w := j / 2
			from := w&^63 | (w^1)&1 | (w>>1)&30 | ((w&2)^2)<<4
			j = 2*from + j%2
			if j%4 == 1 || j%4 == 2 {
				j ^= 3
			}
		}
		switch {
		case j < len(s.data):
			dst[i] = s.data[j]
		case s.slot == 16 || s.slot == 48:
			dst[i] = 8
		default:
			dst[i] = 0
		}
	}
}

func (d *Driver) loadNeoGeo(ctx context.Context, c Cartridge, resolve OptionResolver, deadline time.Time) error {
	if !d.wide || len(c.boot) != 0 {
		return fmt.Errorf("%w: invalid Neo Geo file port or boot list", computer.ErrArgument)
	}
	capacity := 64 * neoMiB
	if d.minor >= 7 {
		status, err := d.io.Read32(g.FesMisterShellStatusOffset)
		if err != nil {
			return err
		}
		if status&g.FesMisterShellStatusSdramTwoChips != 0 {
			capacity *= 2
		}
	}
	plan, err := parseNeoGeo(c.game, capacity)
	if err != nil {
		return err
	}
	if resolve != nil {
		if err = d.configureOptions(ctx, resolve, true); err != nil {
			return err
		}
	}
	d.fileSent = true
	d.statusWords[0] &^= 2
	if plan.mvs {
		d.statusWords[0] |= 2
	}
	if err = d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	if capacity == 128*neoMiB {
		if _, err = d.exchange(ctx, targetUserIO, []uint16{0x31, 0x8003}, deadline); err != nil {
			return err
		}
	}
	config := func(v uint32) error {
		var record [10]byte
		binary.LittleEndian.PutUint16(record[:], 0x8000)
		binary.LittleEndian.PutUint32(record[2:], v)
		return d.sendFile(ctx, FileEntry{Slot: 10}, record[:], deadline)
	}
	if err = config(0); err != nil {
		return err
	}
	var buf [mediaChunkBytes]byte
	for _, part := range plan.sections {
		err = d.download(ctx, FileEntry{Slot: part.slot}, part.padded, deadline, func(start, end int) []byte {
			b := buf[:end-start]
			part.block(b, start)
			return b
		})
		if err != nil {
			return err
		}
	}
	if err = config(plan.config); err != nil {
		return err
	}
	return d.status(ctx, d.statusWords, false, deadline)
}
