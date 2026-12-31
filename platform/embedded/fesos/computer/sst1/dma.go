// SPDX-License-Identifier: GPL-3.0-or-later
package sst1

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

const (
	DMAOffset  = 64 << 20 // relative to the granted HPS window
	DMABytes   = 64 << 20
	MaxSwaps   = 4096
	dmaReady   = 1 << 9
	dmaRunning = 1 << 10
)

// Stage copies packed pairs to the fixed command store and completes the
// CPU-to-DDR visibility barrier before returning. Like Batch, it must check
// the session lease. Never call it inside a live peripheral mapping.
type Stage func(records []byte) error

func receiveDMA(ctx context.Context, r io.Reader, replies io.Writer, stage Stage, batch Batch) (uint64, error) {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return 0, err
	}
	if count == 0 || count > DMABytes/8 {
		return 0, ErrWire
	}
	// Bound both the capture and the temporary wire buffer. No part of a
	// malformed capture reaches the active window or the FIFO.
	v := validator{tiles: 10, swaps: make([]uint32, 0, 64)}
	records := make([]byte, count*8)
	buf := make([]byte, Capacity*12)
	for pos := uint32(0); pos < count; {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n := min(count-pos, Capacity)
		if _, err := io.ReadFull(r, buf[:n*12]); err != nil {
			return 0, err
		}
		if err := v.pack(buf[:n*12], uint64(pos)); err != nil {
			return 0, err
		}
		copy(records[pos*8:], buf[:n*8])
		pos += n
	}
	if len(v.swaps) == 0 || v.swaps[len(v.swaps)-1] != count {
		return 0, fmt.Errorf("%w: DMA capture must end at a swap", ErrWire)
	}
	fresh := func(bus IO) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := Open(bus); err != nil {
			return err
		}
		state, err := bus.Read32(16)
		if err != nil {
			return err
		}
		if state&(dmaRunning|dmaReady|31) != dmaReady|1 {
			return ErrSession
		}
		return v.supported(state)
	}
	if err := batch(fresh); err != nil {
		return 0, err
	}
	if err := stage(records); err != nil {
		return 0, err
	}
	if err := batch(func(bus IO) error {
		if err := fresh(bus); err != nil {
			return err
		}
		if err := bus.Write32(20, count); err != nil {
			return err
		}
		_, err := dmaState(bus)
		return err
	}); err != nil {
		return 0, err
	}
	if err := collectSwaps(ctx, replies, batch, v.swaps); err != nil {
		return 0, err
	}
	return uint64(count), nil
}

func dmaState(bus IO) (uint32, error) {
	state, err := bus.Read32(16)
	if err == nil && state&(dmaRunning|dmaReady|15) != dmaRunning|3 {
		return 0, ErrSession
	}
	return state, err
}

// In DMA mode the card publishes the last committed swap in register 4.
// A missed or torn bank invalidates the run. Replies and sleeps are outside
// the short MMIO batches. No CPU acknowledgement gates the next frame.
func collectSwaps(ctx context.Context, replies io.Writer, batch Batch, ends []uint32) error {
	for i, end := range ends {
		want := uint32(i + 1)
		deadline := time.Now().Add(10 * time.Second)
		var sample [CounterCount * 4]byte
		ready := false
		for !ready {
			if err := ctx.Err(); err != nil {
				return err
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("swap %d: %w", want, context.DeadlineExceeded)
			}
			err := batch(func(bus IO) error {
				state, err := dmaState(bus)
				if err != nil {
					return err
				}
				seq, err := bus.Read32(4)
				if err != nil {
					return err
				}
				if seq == want-1 {
					return nil
				}
				if seq != want {
					return fmt.Errorf("%w: expected swap %d, saw %d", ErrSession, want, seq)
				}
				if i == len(ends)-1 {
					if state&16 != 0 {
						return nil
					}
					for _, off := range []uint32{20, 24} {
						n, e := bus.Read32(off)
						if e != nil {
							return e
						}
						if n != end {
							return fmt.Errorf("%w: register %d counted %d, want %d", ErrSession, off, n, end)
						}
					}
				}
				if err := readSnapshot(bus, &sample); err != nil {
					return err
				}
				after, err := bus.Read32(4)
				if err != nil {
					return err
				}
				consumed := binary.LittleEndian.Uint32(sample[21*4:])
				swaps := binary.LittleEndian.Uint32(sample[22*4:])
				if after != seq || consumed != end || swaps != seq {
					return fmt.Errorf("%w: swap %d/%d/%d, consumed %d, want %d", ErrSession, seq, swaps, after, consumed, end)
				}
				if _, err := dmaState(bus); err != nil {
					return err
				}
				ready = true
				return nil
			})
			if err != nil {
				return err
			}
			if !ready {
				time.Sleep(250 * time.Microsecond)
			}
		}
		n, err := replies.Write(sample[:])
		if err != nil {
			return err
		}
		if n != len(sample) {
			return io.ErrShortWrite
		}
	}
	return nil
}
