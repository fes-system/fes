// SPDX-License-Identifier: GPL-3.0-or-later
package sst1

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"
)

// Bind the private aperture to the timing-admitted development image.
// Earlier fes.voodoo packages have no feed slave.
const (
	BridgePackage = "a5b41aaa1e9400b7c7af41a1958ab844a09197fb4d5232212f1df4b56551b6c3"
	BridgeBuild   = "2f431b19b985e105ce5327c6e78d4ef5"
)

var ErrWire = errors.New("invalid SST-1 stream")

// Batch validates the active session and provides ordered, bounded MMIO
// for the duration of use only. Never hold the programming lock across I/O
// from the network, sleeping for credit, or waiting for the next frame.
type Batch func(use func(IO) error) error

// Receive consumes FES1, then little-endian uint32 record counts and
// address/data/mask triples. A zero count explicitly ends the stream.
// An interrupted session must be restarted from the boot scene.
// FES2 also accepts a status request (count 0xffffffff). Order it
// behind all earlier writes at FIFO entry, without draining the raster.
// Count 0xfffffffe drains the card and returns a performance snapshot.
// FES3 preloads one bounded capture and returns a snapshot per swap.
// FES4 follows the setup capture with a flat IA-32 checkpoint and RAM.
// It returns both card and CPU counters for every setup and guest swap.
// Stage is optional for paired-only hosts.
func Receive(ctx context.Context, r io.Reader, replies io.Writer, stage Stage, batch Batch) (uint64, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, err
	}
	if (string(header[:]) == "FES3" || string(header[:]) == "FES4") && stage != nil && replies != nil {
		return receiveDMA(ctx, r, replies, stage, batch, header[3] == '4')
	}
	live := string(header[:]) == "FES2" && replies != nil
	if !live && string(header[:]) != "FES1" {
		return 0, ErrWire
	}
	var total uint64
	var producer *Producer
	vld := validator{tiles: 10}
	buf := make([]byte, 12*Capacity)
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return total, err
		}
		count := binary.LittleEndian.Uint32(header[:])
		query := live && count == 0xffffffff
		snapshot := live && count == SnapshotRequest
		if query || snapshot {
			count = 0
		} else if count > Capacity || (count == 0 && total == 0) {
			return total, ErrWire
		}
		b := buf[:count*12]
		if _, err := io.ReadFull(r, b); err != nil {
			return total, err
		}
		if err := vld.pack(b, total); err != nil {
			return total, err
		}
		pending := b[:count*8]
		deadline := time.Now().Add(10 * time.Second)
		emptyPolls := 0
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			if time.Now().After(deadline) {
				return total, context.DeadlineExceeded
			}
			var sent int
			var ready bool
			var status uint32
			var counters [CounterCount * 4]byte
			err := batch(func(bus IO) error {
				var err error
				if producer == nil {
					producer, err = Open(bus)
					if err != nil {
						return err
					}
				} else {
					producer.io = bus
				}
				defer func() { producer.io = nil }()
				// Older images share the feeder identity but cannot
				// suspend scanout. Never post part of a protected batch.
				if vld.needsInterlock || vld.needsDepth {
					state, e := producer.check()
					if e != nil {
						return e
					}
					if e = vld.supported(state); e != nil {
						return e
					}
				}
				if query {
					status, ready, err = producer.Status()
					return err
				}
				if count == 0 {
					ready, err = producer.Drained()
					if err == nil && ready && snapshot {
						return producer.snapshot(&counters)
					}
				} else {
					sent, err = producer.Post(pending)
				}
				return err
			})
			total += uint64(sent / 8)
			if err != nil {
				return total, fmt.Errorf("after %d submitted records: %w", total, err)
			}
			if ready {
				if query || snapshot {
					reply := counters[:]
					if query {
						binary.LittleEndian.PutUint32(header[:], status)
						reply = header[:]
					}
					n, err := replies.Write(reply)
					if err != nil {
						return total, err
					}
					if n != len(reply) {
						return total, io.ErrShortWrite
					}
					break
				}
				return total, nil
			}
			pending = pending[sent:]
			if count != 0 && len(pending) == 0 {
				break
			}
			// A short FIFO stall is often over before the scheduler can
			// wake a timer. Yield between bounded probes, outside the MMIO
			// scope. Back off on a long wait or while draining the card.
			if sent != 0 {
				emptyPolls = 0
			} else if count != 0 && emptyPolls < 64 {
				emptyPolls++
				runtime.Gosched()
			} else {
				time.Sleep(50 * time.Microsecond)
			}
		}
	}
}

type validator struct {
	targetSet, back, packed565, packedDepth   bool
	tiles                                     uint32
	needsInterlock, needsDepth, frontTriangle bool
	swaps                                     []uint32
}

func (vld *validator) supported(state uint32) error {
	if vld.frontTriangle && state&256 == 0 {
		return fmt.Errorf("%w: no front triangle support", ErrRecord)
	}
	if vld.needsDepth && state&128 == 0 {
		return fmt.Errorf("%w: no packed depth support", ErrRecord)
	}
	if vld.needsInterlock && state&64 == 0 {
		return fmt.Errorf("%w: no front-buffer interlock", ErrRecord)
	}
	return nil
}

func (vld *validator) pack(b []byte, total uint64) error {
	// Validate a complete batch before issuing any part of it. Pack in
	// place, retaining the exact address (including chip selectors).
	count := uint32(len(b) / 12)
	for i := uint32(0); i < count; i++ {
		rec := b[i*12:][:12]
		a := binary.LittleEndian.Uint32(rec)
		v := binary.LittleEndian.Uint32(rec[4:])
		mask := binary.LittleEndian.Uint32(rec[8:])
		reason := ""
		switch {
		case a&0xff000003 != 0:
			reason = "invalid BAR offset"
		case mask != 0xffffffff:
			reason = "partial write"
		case a >= 0x400000 && a < 0x800000:
			width, height := uint32(640), uint32(480)
			if vld.packedDepth && vld.tiles == 13 {
				width, height = 800, 600
			}
			if (!vld.packed565 && !(vld.packedDepth && (vld.tiles == 10 || vld.tiles == 13))) ||
				(a-0x400000)/2048 >= height || a%2048 >= 2*width {
				reason = "unsupported linear framebuffer write"
			}
			vld.needsInterlock = vld.needsInterlock || vld.packed565
			vld.needsDepth = vld.needsDepth || vld.packedDepth
		case a >= 0xa00000 && a < 0xe00000:
			reason = "absent texture unit"
		case a < 0x400000 && (a&0x3c00 == 0 || a&0x400 != 0):
			switch a & 1023 {
			case 0x110:
				vld.targetSet = true
				vld.back = v&0x4000 != 0
			case 0x114:
				vld.packed565 = v&^0xd0 == 0
				vld.packedDepth = v&^0xd0 == 15
			case 0x214:
				vld.tiles = v >> 4 & 15
			case 0x80, 0x100, 0x124:
				if !vld.targetSet {
					reason = "unsafe draw target"
				}
				vld.needsInterlock = vld.needsInterlock || !vld.back
				vld.frontTriangle = vld.frontTriangle || (!vld.back && a&1023 != 0x124)
			case 0x128:
				if vld.swaps != nil {
					if len(vld.swaps) == MaxSwaps {
						return ErrWire
					}
					vld.swaps = append(vld.swaps, uint32(total)+i+1)
				}
				if v&1 == 0 {
					reason = "unsynchronised swap"
				}
			}
		}
		if reason != "" {
			return fmt.Errorf("%w at record %d BAR %#x data %#x mask %#x: %s", ErrRecord, total+uint64(i), a, v, mask, reason)
		}
		copy(b[i*8:], rec[:8])
	}

	return nil
}
