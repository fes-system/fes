// SPDX-License-Identifier: GPL-3.0-or-later
package sst1

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

func packet(words ...uint32) []byte {
	b := []byte("FES1")
	for _, w := range words {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

func TestReceive(t *testing.T) {
	f := fresh()
	f.credits = 1
	calls := 0
	batch := func(use func(IO) error) error {
		calls++
		if calls == 3 {
			f.credits = Capacity
		}
		if calls == 6 {
			f.state &^= 16
			f.issued = f.accepted
		}
		return use(f)
	}
	const all = 0xffffffff
	data := packet(2, 0x510, 0x4000, all, 0x124, 0, all, 1, 0x128, 1, all, 0)
	n, err := Receive(t.Context(), iotest.OneByteReader(bytes.NewReader(data)), batch)
	if err != nil || n != 3 || calls != 6 || len(f.writes) != 7 || f.writes[0][1] != 0x510 || f.writes[5][1] != 0x128 {
		t.Fatalf("sent %d, calls %d, %v, %v", n, calls, f.writes, err)
	}
}

func TestWireErrors(t *testing.T) {
	for _, data := range [][]byte{
		nil, []byte("FES2"), packet(0), packet(Capacity + 1), packet(1, 0, 0),
		packet(1, 1, 0, 0xffffffff), packet(1, 0x1000000, 0, 0xffffffff),
		packet(1, 0x800000, 0, 65535), packet(1, 0x400000, 0, 0xffffffff),
		packet(1, 0xa00000, 0, 0xffffffff), packet(1, 0x128, 0, 0xffffffff),
		packet(2, 0x910, 0x4000, 0xffffffff, 0x124, 0, 0xffffffff),
	} {
		_, err := Receive(t.Context(), bytes.NewReader(data), func(func(IO) error) error {
			t.Fatalf("accessed hardware on %x", data)
			return nil
		})
		if err == nil {
			t.Errorf("accepted %x", data)
		}
	}
}

func TestStreamInterruption(t *testing.T) {
	data := packet(1, 0x120, 0, 0xffffffff)
	f := fresh()
	send := func(fn func(IO) error) error { return fn(f) }
	if n, err := Receive(t.Context(), bytes.NewReader(data), send); n != 1 || !errors.Is(err, io.EOF) {
		t.Fatal(n, err)
	}
	if _, err := Receive(t.Context(), bytes.NewReader(data), send); !errors.Is(err, ErrSession) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Receive(ctx, bytes.NewReader(data), send); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
