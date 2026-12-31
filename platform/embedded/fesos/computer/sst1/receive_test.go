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
	n, err := Receive(t.Context(), iotest.OneByteReader(bytes.NewReader(data)), nil, nil, batch)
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
		_, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, func(func(IO) error) error {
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
	if n, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, send); n != 1 || !errors.Is(err, io.EOF) {
		t.Fatal(n, err)
	}
	if _, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, send); !errors.Is(err, ErrSession) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Receive(ctx, bytes.NewReader(data), nil, nil, send); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPackedDepth(t *testing.T) {
	const all = 0xffffffff
	data := packet(2, 0x614, 0xd8, all, 0x514, 0x8f, all,
		2, 0x52be3c, 0xabcd0123, all, 0x214, 0xa8, all, 0)
	for _, enabled := range []bool{false, true} {
		f := fresh()
		f.state |= 64
		if enabled {
			f.state |= 128
		}
		n, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, func(use func(IO) error) error {
			if f.accepted == 4 {
				f.state &^= 16
				f.issued = 4
			}
			return use(f)
		})
		if enabled {
			if err != nil || n != 4 || f.accepted != 4 {
				t.Fatal(n, err, f.writes)
			}
		} else if !errors.Is(err, ErrRecord) || f.accepted != 2 {
			t.Fatal(n, err, f.writes)
		}
	}
	for _, bad := range [][]byte{
		packet(2, 0x114, 15, all, 0x52be3c, 0, all),
		packet(3, 0x214, 0xd0, all, 0x114, 15, all, 0x52be40, 0, all),
		packet(3, 0x214, 0xd0, all, 0x114, 15, all, 0x52c000, 0, all),
		packet(3, 0xa14, 0xd0, all, 0x114, 15, all, 0x52be3c, 0, all),
		packet(3, 0x214, 0xb0, all, 0x114, 15, all, 0x400000, 0, all),
	} {
		_, err := Receive(t.Context(), bytes.NewReader(bad), nil, nil, func(func(IO) error) error { t.Fatal("touched bus"); return nil })
		if !errors.Is(err, ErrRecord) {
			t.Fatal(err)
		}
	}
}

func TestFrontTriangles(t *testing.T) {
	const all = 0xffffffff
	data := packet(3, 0x510, 0x300, all, 0x480, 0, all, 0x100, 0, all, 0)
	for _, caps := range []uint32{64, 256, 320} {
		f := fresh()
		f.state |= caps
		n, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, func(use func(IO) error) error {
			if f.accepted == 3 {
				f.state &^= 16
				f.issued = 3
			}
			return use(f)
		})
		if caps == 320 {
			if err != nil || n != 3 {
				t.Fatal(n, err, f.writes)
			}
		} else if !errors.Is(err, ErrRecord) || len(f.writes) != 0 {
			t.Fatal(n, err, f.writes)
		}
	}
}

func TestFrontInterlock(t *testing.T) {
	const all = 0xffffffff
	data := packet(3, 0x510, 0x201, all, 0x524, 0, all, 0x514, 0x80, all,
		1, 0x432100, 0x1234dead, all, 0)
	for _, enabled := range []bool{false, true} {
		f := fresh()
		if enabled {
			f.state |= 64
		}
		n, err := Receive(t.Context(), bytes.NewReader(data), nil, nil, func(use func(IO) error) error {
			if f.accepted == 4 {
				f.state &^= 16
				f.issued = 4
			}
			return use(f)
		})
		if enabled {
			if err != nil || n != 4 || f.writes[7][1] != 0x432100 {
				t.Fatal(n, err, f.writes)
			}
		} else if !errors.Is(err, ErrRecord) || len(f.writes) != 0 {
			t.Fatal(n, err, f.writes)
		}
	}
	for _, bad := range [][]byte{
		packet(1, 0x80, 0, all),
		packet(2, 0x114, 0x100, all, 0x432100, 0, all),
		packet(2, 0x114, 0, all, 0x400500, 0, all),
		packet(2, 0x114, 0, all, 0x4f0000, 0, all),
	} {
		_, err := Receive(t.Context(), bytes.NewReader(bad), nil, nil, func(func(IO) error) error { t.Fatal("touched bus"); return nil })
		if !errors.Is(err, ErrRecord) {
			t.Fatal(err)
		}
	}
}

func TestLiveStatus(t *testing.T) {
	const query = 0xffffffff
	data := packet(query, 1, 0x120, 0, 0xffffffff, query, 0)
	copy(data, "FES2")
	f := fresh()
	calls := 0
	var replies bytes.Buffer
	n, err := Receive(t.Context(), iotest.OneByteReader(bytes.NewReader(data)), &replies, nil, func(use func(IO) error) error {
		calls++
		switch calls {
		case 3:
			f.state |= 16 // accepted but not issued
		case 4:
			f.issued = f.accepted // issued, still busy
		case 5:
			f.state &^= 16
		}
		return use(f)
	})
	if err != nil || n != 1 || calls != 5 || !bytes.Equal(replies.Bytes(), packet(0x1ffff23f, 0x1ffff23f)[4:]) {
		t.Fatalf("writes=%d calls=%d replies=%x err=%v", n, calls, replies.Bytes(), err)
	}
	f = fresh()
	f.fail = 28
	replies.Reset()
	_, err = Receive(t.Context(), bytes.NewReader(data), &replies, nil, func(use func(IO) error) error { return use(f) })
	if !errors.Is(err, errBus) || replies.Len() != 0 {
		t.Fatalf("read failure %v, replies %x", err, replies.Bytes())
	}
}

type counterBus struct {
	*fake
	version, index uint32
}

func (c *counterBus) Read32(a uint32) (uint32, error) {
	switch a {
	case 8:
		c.index = 0
		return c.version, nil
	case 12:
		c.index++
		if c.index == c.fail {
			return 0, errBus
		}
		return c.index, nil
	}
	return c.fake.Read32(a)
}

func TestCounterSnapshot(t *testing.T) {
	data := packet(1, 0x120, 0, 0xffffffff, SnapshotRequest, 0)
	copy(data, "FES2")
	for _, test := range []struct {
		id, fail uint32
		want     error
	}{{0x31504617, 99, nil}, {0, 99, ErrSession}, {0x31504617, 11, errBus}} {
		f := &counterBus{fake: fresh(), version: test.id}
		f.fail = test.fail
		var replies bytes.Buffer
		calls := 0
		n, err := Receive(t.Context(), bytes.NewReader(data), &replies, nil, func(use func(IO) error) error {
			calls++
			if calls == 2 {
				f.state |= 16
			}
			if calls == 3 {
				if f.index != 0 {
					t.Fatal("read counters before drain")
				}
				f.state &^= 16
				f.issued = f.accepted
			}
			return use(f)
		})
		if n != 1 || !errors.Is(err, test.want) {
			t.Fatalf("writes=%d error=%v", n, err)
		}
		if err != nil {
			if replies.Len() != 0 {
				t.Fatal("partial snapshot")
			}
			continue
		}
		if calls != 4 || replies.Len() != CounterCount*4 {
			t.Fatalf("calls=%d bytes=%d", calls, replies.Len())
		}
		for i := 1; i <= CounterCount; i++ {
			if binary.LittleEndian.Uint32(replies.Next(4)) != uint32(i) {
				t.Fatal(i)
			}
		}
	}
}
