// SPDX-License-Identifier: GPL-3.0-or-later
package sst1

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func checkpoint() []byte {
	data := make([]byte, CheckpointBytes)
	for i, v := range map[int]uint32{0: 0x32335846, 1: 0x11000, 2: 0x202, 3: 0x168, 8: 0x100000,
		12: 0x037f, 13: 0x10000, 14: 0x12000, 15: 0x20000, 17: 2, 18: 1} {
		binary.LittleEndian.PutUint32(data[i*4:], v)
	}
	return data
}

func TestGuestHeader(t *testing.T) {
	for _, tc := range [][2]uint32{{0, 0}, {1, 0x12000}, {2, 0x602}, {3, 0x10000}, {12, 0x13f},
		{13, 0x11001}, {14, GuestBytes}, {15, 0x11000}, {15, GuestBytes}, {15, 7}, {17, 0}, {17, MaxSwaps}, {18, 2}, {31, 1}} {
		data := checkpoint()
		binary.LittleEndian.PutUint32(data[tc[0]*4:], tc[1])
		if _, err := checkGuest(data, 1); !errors.Is(err, ErrWire) {
			t.Fatalf("accepted %v: %v", tc, err)
		}
	}
	data := checkpoint()
	binary.LittleEndian.PutUint32(data[18*4:], 0)
	if frames, err := checkGuest(data, 1); err != nil || frames != 2 {
		t.Fatal(frames, err)
	}
}

type applicationBus struct {
	*fake
	seq, cursor int
	problem     string
}

func (b *applicationBus) Write32(off, n uint32) error {
	if off != 20 || n != appStart|1 || b.accepted != 0 {
		panic("unexpected application doorbell")
	}
	b.state = dmaRunning | appMode | appRunning | appCapable | 3
	b.accepted, b.issued = 17, 17
	return nil
}
func (b *applicationBus) Read32(a uint32) (uint32, error) {
	switch a {
	case 4:
		return uint32(b.seq + 1), nil
	case 8:
		b.cursor = 0
		if b.problem == "version" {
			return 0x31504617, nil
		}
		return 0x32504623, nil
	case 12:
		b.cursor++
		switch b.cursor - 1 {
		case 21:
			return uint32(1 + 8*b.seq), nil
		case 22:
			return uint32(1 + b.seq), nil
		case 23:
			if b.problem == "sequence" && b.seq == 1 {
				return 2, nil
			}
			return uint32(b.seq), nil
		case 31:
			if b.problem == "torn" && b.seq == 2 {
				return 8, nil
			}
			return uint32(8 * b.seq), nil
		}
		return 0, nil
	}
	return b.fake.Read32(a)
}

func (b *applicationBus) batch(use func(IO) error) error {
	if b.seq == 2 && b.problem != "early" {
		b.state |= appComplete
	}
	if b.seq == 1 && b.problem == "trap" {
		b.state = appTrap | appMode | 8
		b.accepted, b.issued = 7, 0x1000
	}
	err := use(b)
	if b.cursor == GuestCounterCount {
		b.seq++
		b.cursor = 0
	}
	return err
}
func TestApplication(t *testing.T) {
	head := packet(1, 0x128, 1, 0xffffffff)
	head[3] = '4'
	head = append(head, checkpoint()...)
	input := func(n int64) io.Reader {
		return io.MultiReader(bytes.NewReader(head), io.LimitReader(zeroReader{}, n-1), bytes.NewReader([]byte{77}))
	}
	b := applicationBus{fake: fresh()}
	b.state |= dmaReady | appCapable
	staged := false
	stage := func(p []byte) error {
		staged = true
		if len(p) != DMABytes || !bytes.Equal(p[:8], packet(0x128, 1)[4:]) ||
			!bytes.Equal(p[checkpointOffset:checkpointOffset+CheckpointBytes], checkpoint()) ||
			p[DMABytes-1] != 77 {
			t.Fatal("wrong staging layout")
		}
		return nil
	}
	var output bytes.Buffer
	n, err := Receive(t.Context(), input(GuestBytes), &output, stage, b.batch)
	if err != nil || n != 17 || output.Len() != 3*GuestCounterCount*4 || !staged {
		t.Fatal(n, err, output.Len(), staged)
	}
	staged = false
	if _, err := Receive(t.Context(), input(GuestBytes-1), &output, stage, b.batch); !errors.Is(err, io.ErrUnexpectedEOF) || staged {
		t.Fatal("short RAM image staged", err)
	}
	for _, problem := range []string{"version", "sequence", "torn", "trap", "early"} {
		b := applicationBus{fake: fresh(), problem: problem}
		if err := b.Write32(20, appStart|1); err != nil {
			t.Fatal(err)
		}
		n, err := collectSwaps(t.Context(), io.Discard, b.batch, []uint32{1}, 2)
		if !errors.Is(err, ErrSession) || n != 0 || (problem == "trap" && !strings.Contains(err.Error(), "trap 7 at EIP 0x1000")) {
			t.Fatal(problem, n, err)
		}
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
