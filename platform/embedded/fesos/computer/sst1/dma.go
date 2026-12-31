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
	DMAOffset   = 64 << 20 // relative to the granted HPS window
	DMABytes    = 64 << 20
	MaxSwaps    = 4096
	dmaReady    = 1 << 9
	dmaRunning  = 1 << 10
	appCapable  = 1 << 11
	appMode     = 1 << 12
	appRunning  = 1 << 13
	appComplete = 1 << 14
	appTrap     = 1 << 15
	appStart    = 1 << 31

	GuestBytes        = 32 << 20
	CheckpointBytes   = 128
	GuestCounterCount = CounterCount + 12
	checkpointOffset  = DMABytes - GuestBytes - CheckpointBytes
)

// Stage copies packed pairs to the fixed command store and completes the
// CPU-to-DDR visibility barrier before returning. Like Batch, it must check
// the session lease. Never call it inside a live peripheral mapping.
type Stage func(records []byte) error

func receiveDMA(ctx context.Context, r io.Reader, replies io.Writer, stage Stage, batch Batch, application bool) (uint64, error) {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return 0, err
	}
	if count == 0 || count > DMABytes/8 || (application && count > checkpointOffset/8) {
		return 0, ErrWire
	}
	// Bound both the capture and the temporary wire buffer. No part of a
	// malformed capture reaches the active window or the FIFO.
	v := validator{tiles: 10, swaps: make([]uint32, 0, 64)}
	size := count * 8
	if application {
		size = DMABytes
	}
	records := make([]byte, size)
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
	var frames uint32
	doorbell := count
	if application {
		guest := records[checkpointOffset:]
		if _, err := io.ReadFull(r, guest[:CheckpointBytes]); err != nil {
			return 0, err
		}
		var err error
		if frames, err = checkGuest(guest[:CheckpointBytes], len(v.swaps)); err != nil {
			return 0, err
		}
		if _, err = io.ReadFull(r, guest[CheckpointBytes:]); err != nil {
			return 0, err
		}
		doorbell |= appStart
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
		if state&(dmaRunning|dmaReady|31) != dmaReady|1 || (application && state&appCapable == 0) {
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
		if err := bus.Write32(20, doorbell); err != nil {
			return err
		}
		_, err := dmaState(bus, application)
		return err
	}); err != nil {
		return 0, err
	}
	return collectSwaps(ctx, replies, batch, v.swaps, frames)
}

func checkGuest(header []byte, setupSwaps int) (uint32, error) {
	word := func(i int) uint32 { return binary.LittleEndian.Uint32(header[i*4:]) }
	pc, flags, control := word(1), word(2), word(12)
	lo, hi, timer, frames := word(13), word(14), word(15), word(17)
	if word(0) != 0x32335846 || word(3) > 0xffff || flags&0xfffff528 != 0 || flags&2 == 0 ||
		control&63 != 63 || control&0x300 == 0x100 ||
		pc < lo || pc >= hi || hi > GuestBytes-32 || timer > GuestBytes-4 || timer&3 != 0 ||
		(timer < hi && timer+4 > lo) || frames == 0 || frames > MaxSwaps || int(frames)+setupSwaps > MaxSwaps || word(18) > 1 {
		return 0, fmt.Errorf("%w: invalid protected-mode checkpoint", ErrWire)
	}
	for _, v := range header[19*4:] {
		if v != 0 {
			return 0, fmt.Errorf("%w: reserved checkpoint field", ErrWire)
		}
	}
	return frames, nil
}

func dmaState(bus IO, application bool) (uint32, error) {
	state, err := bus.Read32(16)
	if err != nil {
		return 0, err
	}
	if application && state&appTrap != 0 {
		reason, err := bus.Read32(20)
		if err != nil {
			return 0, err
		}
		pc, err := bus.Read32(24)
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("%w: IA-32 trap %d at EIP %#x", ErrSession, reason, pc)
	}
	if state&(dmaRunning|dmaReady|15) != dmaRunning|3 || (state&appMode != 0) != application {
		return 0, ErrSession
	}
	return state, nil
}

// In DMA mode the card publishes the last committed swap in register 4.
// A missed or torn bank invalidates the run. Replies and sleeps are outside
// the short MMIO batches. No CPU acknowledgement gates the next frame.
func collectSwaps(ctx context.Context, replies io.Writer, batch Batch, ends []uint32, frames uint32) (uint64, error) {
	application := frames != 0
	total := len(ends) + int(frames)
	var last uint32
	var bank [GuestCounterCount * 4]byte
	sample := bank[:CounterCount*4]
	id := uint32(0x31504600 | CounterCount)
	if application {
		sample = bank[:]
		id = 0x32504600 | GuestCounterCount
	}
	field := func(i int) uint32 { return binary.LittleEndian.Uint32(sample[i*4:]) }
	for i := 0; i < total; i++ {
		want := uint32(i + 1)
		deadline := time.Now().Add(10 * time.Second)
		ready := false
		for !ready {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			if time.Now().After(deadline) {
				return 0, fmt.Errorf("swap %d: %w", want, context.DeadlineExceeded)
			}
			err := batch(func(bus IO) error {
				state, err := dmaState(bus, application)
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
				if i == total-1 && state&16 != 0 {
					return nil
				}
				if err := readSnapshot(bus, sample, id); err != nil {
					return err
				}
				after, err := bus.Read32(4)
				if err != nil {
					return err
				}
				consumed, swaps := field(21), field(22)
				if after != seq || swaps != seq || consumed <= last {
					return fmt.Errorf("%w: swap %d/%d/%d, consumed %d after %d", ErrSession, seq, swaps, after, consumed, last)
				}
				if i < len(ends) {
					if consumed != ends[i] || (application && (field(23) != 0 || field(31) != 0)) {
						return fmt.Errorf("%w: setup swap %d consumed %d, want %d", ErrSession, seq, consumed, ends[i])
					}
				} else {
					// The CPU produces its own writes. Check its independent
					// publication count against actual GPU dequeues on this swap.
					if state&appRunning == 0 || field(23) != seq-uint32(len(ends)) ||
						field(31) != consumed-ends[len(ends)-1] {
						return fmt.Errorf("%w: CPU/GPU mismatch at swap %d, guest %d writes %d, consumed %d",
							ErrSession, seq, field(23), field(31), consumed)
					}
				}
				if i == total-1 {
					for _, off := range []uint32{20, 24} {
						n, e := bus.Read32(off)
						if e != nil {
							return e
						}
						if n != consumed {
							return fmt.Errorf("%w: register %d counted %d, want %d", ErrSession, off, n, consumed)
						}
					}
				}
				if state, err = dmaState(bus, application); err != nil {
					return err
				}
				if application && i == total-1 && state&appComplete == 0 {
					return ErrSession
				}
				last = consumed
				ready = true
				return nil
			})
			if err != nil {
				return 0, err
			}
			if !ready {
				time.Sleep(250 * time.Microsecond)
			}
		}
		n, err := replies.Write(sample)
		if err != nil {
			return 0, err
		}
		if n != len(sample) {
			return 0, io.ErrShortWrite
		}
	}
	return uint64(last), nil
}
