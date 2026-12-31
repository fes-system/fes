// SPDX-License-Identifier: GPL-3.0-or-later
package sst1

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

type dmaBus struct {
	*fake
	ends        []uint32
	seq, cursor int
	problem     string
	posted      uint32
	staged      []byte
}

func (b *dmaBus) Read32(a uint32) (uint32, error) {
	switch a {
	case 4:
		if b.problem == "skip" || b.problem == "tear" && b.cursor > 0 {
			return uint32(b.seq + 2), nil
		}
		return uint32(b.seq + 1), nil
	case 8:
		b.cursor = 0
		return 0x31504617, nil
	case 12:
		b.cursor++
		switch b.cursor - 1 {
		case 21:
			if b.problem == "record" {
				return 0, nil
			}
			return b.ends[b.seq], nil
		case 22:
			if b.problem == "bank" {
				return 0, nil
			}
			return uint32(b.seq + 1), nil
		}
		return uint32(123 + b.seq), nil
	}
	return b.fake.Read32(a)
}
func (b *dmaBus) Write32(off, n uint32) error {
	if off != 20 || n == 0 || len(b.staged) != int(n)*8 || b.posted != 0 {
		panic("unexpected doorbell")
	}
	b.posted = n
	b.state = dmaRunning | 3
	if b.problem == "launch" {
		b.state |= 8
	}
	b.accepted = n
	b.issued = n
	if b.problem == "issued" {
		b.issued--
	}
	return nil
}
func (b *dmaBus) stage(p []byte) error {
	if b.problem == "barrier" {
		return errBus
	}
	if b.problem == "lost" {
		b.state = 0
	}
	b.staged = bytes.Clone(p)
	return nil
}

func TestDMA(t *testing.T) {
	const all = 0xffffffff
	// Cross both a validation block and a swap. The draw depends on the
	// previous block's fbzMode and the first selector is TMU-only.
	wire := packet(Capacity + 3)
	wire[3] = '3'
	var packed []byte
	add := func(a, v uint32) {
		wire = append(wire, packet(a, v, all)[4:]...)
		packed = append(packed, packet(a, v)[4:]...)
	}
	for i := 0; i < Capacity-2; i++ {
		add(0x928, uint32(i))
	}
	add(0x510, 0x4000)
	add(0x528, 1)
	add(0x80, 0)
	add(0x120, 0)
	add(0x128, 1)
	for _, problem := range []string{"", "ready", "lost", "barrier", "launch", "record", "bank", "skip", "tear", "issued"} {
		t.Run("case"+problem, func(t *testing.T) {
			b := dmaBus{fake: fresh(), ends: []uint32{Capacity, Capacity + 3}, problem: problem}
			if problem != "ready" {
				b.state |= dmaReady
			}
			batch := func(use func(IO) error) error {
				err := use(&b)
				if b.cursor == CounterCount {
					b.seq++
					b.cursor = 0
				}
				return err
			}
			var replies bytes.Buffer
			n, err := Receive(t.Context(), iotest.OneByteReader(bytes.NewReader(wire)), &replies, b.stage, batch)
			if problem == "" {
				if err != nil || n != Capacity+3 || b.posted != uint32(n) || !bytes.Equal(b.staged, packed) || replies.Len() != 2*CounterCount*4 {
					t.Fatal(n, err, b.posted, replies.Len())
				}
				for i, end := range b.ends {
					src := replies.Bytes()[i*CounterCount*4:]
					if binary.LittleEndian.Uint32(src[21*4:]) != end || binary.LittleEndian.Uint32(src[22*4:]) != uint32(i+1) {
						t.Fatal(i)
					}
				}
			} else {
				if err == nil || n != 0 {
					t.Fatal(problem, n, err)
				}
				if (problem == "ready" || problem == "lost" || problem == "barrier") && b.posted != 0 {
					t.Fatal("doorbell on failed validation")
				}
				if problem == "barrier" && !errors.Is(err, errBus) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDMASwapLimit(t *testing.T) {
	// A full set is legal. Reject the extra swap before it can touch
	// the command store, even when it begins a new validation block.
	v := validator{swaps: make([]uint32, 0, MaxSwaps)}
	swap := packet(0x128, 1, 0xffffffff)[4:]
	if err := v.pack(bytes.Repeat(swap, MaxSwaps), 0); err != nil || len(v.swaps) != MaxSwaps || v.swaps[MaxSwaps-1] != MaxSwaps {
		t.Fatal(err, len(v.swaps))
	}
	if err := v.pack(swap, MaxSwaps); !errors.Is(err, ErrWire) || len(v.swaps) != MaxSwaps {
		t.Fatal(err, len(v.swaps))
	}
}

func TestDMARejectsBeforeStaging(t *testing.T) {
	const all = 0xffffffff
	for _, words := range [][]uint32{
		{0}, {DMABytes/8 + 1}, {1, 0x120, 0, all}, {1, 0x128, 1}, {1, 0x128, 0, all},
		{2, 0x110, 0x4000, all, 0x128, 1, 1}, {2, 0x80, 0, all, 0x128, 1, all},
	} {
		w := packet(words...)
		w[3] = '3'
		_, err := Receive(t.Context(), bytes.NewReader(w), io.Discard, func([]byte) error { t.Fatal("staged"); return nil },
			func(func(IO) error) error { t.Fatal("mapped"); return nil })
		if err == nil {
			t.Fatal("bad capture accepted")
		}
	}
}
