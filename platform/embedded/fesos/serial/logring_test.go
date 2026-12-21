// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import (
	"bytes"
	"sync"
	"testing"
)

func TestLogRingBasicAndWrapAround(t *testing.T) {
	var r LogRing

	empty := r.Snapshot(0, 0)
	if empty.StartOffset != 0 || empty.NextOffset != 0 || empty.TotalBytes != 0 || empty.Truncated || len(empty.Data) != 0 {
		t.Fatalf("unexpected empty snapshot: %+v", empty)
	}
	total, buffered, capBytes, dropped := r.Stats()
	if total != 0 || buffered != 0 || capBytes != ConsoleLogRingSize || dropped != 0 {
		t.Fatalf("unexpected initial stats: total=%d buffered=%d cap=%d dropped=%d", total, buffered, capBytes, dropped)
	}

	msg1 := []byte("hello ")
	for _, b := range msg1 {
		r.AppendByte(b)
	}
	msg2 := []byte("tamago\n")
	r.Append(msg2)

	s1 := r.Snapshot(0, 0)
	if s1.StartOffset != 0 || s1.NextOffset != uint64(len(msg1)+len(msg2)) || s1.TotalBytes != s1.NextOffset || s1.Truncated {
		t.Fatalf("unexpected snapshot after appends: %+v", s1)
	}
	if got := string(s1.Data); got != "hello tamago\n" {
		t.Fatalf("snapshot data = %q, want %q", got, "hello tamago\n")
	}

	// Incremental poll from NextOffset returns empty without truncation.
	s2 := r.Snapshot(s1.NextOffset, 0)
	if s2.StartOffset != s1.NextOffset || s2.NextOffset != s1.NextOffset || len(s2.Data) != 0 || s2.Truncated {
		t.Fatalf("unexpected empty incremental snapshot: %+v", s2)
	}

	// Exceeding capacity by 100 bytes wraps cleanly and flags Truncated for since=0.
	extra := bytes.Repeat([]byte("A"), ConsoleLogRingSize+100-int(s1.NextOffset))
	for i := range extra {
		extra[i] = byte('a' + (i % 26))
	}
	r.Append(extra)

	total, buffered, _, _ = r.Stats()
	wantTotal := uint64(ConsoleLogRingSize + 100)
	if total != wantTotal || buffered != ConsoleLogRingSize {
		t.Fatalf("wrapped stats: total=%d want=%d buffered=%d wantCap=%d", total, wantTotal, buffered, ConsoleLogRingSize)
	}

	wrapped := r.Snapshot(0, 0)
	if !wrapped.Truncated || wrapped.StartOffset != 100 || wrapped.NextOffset != wantTotal || len(wrapped.Data) != ConsoleLogRingSize {
		t.Fatalf("unexpected wrapped snapshot metadata: start=%d next=%d len=%d trunc=%t",
			wrapped.StartOffset, wrapped.NextOffset, len(wrapped.Data), wrapped.Truncated)
	}
	wantSuffix := extra[100-int(s1.NextOffset):]
	if !bytes.Equal(wrapped.Data, wantSuffix) {
		t.Fatalf("wrapped data mismatch")
	}

	// MaxBytes clamp on Snapshot.
	chunk1 := r.Snapshot(100, 64)
	if chunk1.StartOffset != 100 || chunk1.NextOffset != 164 || len(chunk1.Data) != 64 || chunk1.Truncated {
		t.Fatalf("unexpected clamped chunk: %+v", chunk1)
	}
	if !bytes.Equal(chunk1.Data, wantSuffix[:64]) {
		t.Fatalf("clamped chunk bytes differ")
	}

	// Oversized single Append keeps only trailing ConsoleLogRingSize bytes.
	r.Reset()
	big := make([]byte, ConsoleLogRingSize+512)
	for i := range big {
		big[i] = byte(i)
	}
	r.Append(big)
	tailAll := r.Tail(0)
	if tailAll.StartOffset != 512 || tailAll.NextOffset != uint64(len(big)) || !bytes.Equal(tailAll.Data, big[512:]) {
		t.Fatalf("oversized append tail mismatch: start=%d next=%d len=%d", tailAll.StartOffset, tailAll.NextOffset, len(tailAll.Data))
	}

	tail16 := r.Tail(16)
	if tail16.StartOffset != uint64(len(big)-16) || tail16.NextOffset != uint64(len(big)) || !bytes.Equal(tail16.Data, big[len(big)-16:]) {
		t.Fatalf("tail(16) mismatch: start=%d next=%d len=%d", tail16.StartOffset, tail16.NextOffset, len(tail16.Data))
	}
}

func TestLogRingConcurrentRace(t *testing.T) {
	var r LogRing
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			line := []byte("worker-line-0123456789\n")
			for i := 0; i < 500; i++ {
				if i%3 == 0 {
					r.AppendByte(byte('0' + id))
				} else {
					r.Append(line)
				}
			}
		}(w)
	}
	for rd := 0; rd < 2; rd++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var cursor uint64
			for i := 0; i < 400; i++ {
				snap := r.Snapshot(cursor, 256)
				cursor = snap.NextOffset
				_ = r.Tail(128)
				_, _, _, _ = r.Stats()
			}
		}()
	}
	wg.Wait()
	if ConsoleLog() == nil {
		t.Fatal("ConsoleLog returned nil")
	}
}
