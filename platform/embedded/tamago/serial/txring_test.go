// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import (
	"bytes"
	"sync"
	"testing"
)

func TestTXRingAtomicLinesWrapAndConsume(t *testing.T) {
	var r TXRing
	if r.Len() != 0 || r.Free() != txRingSize {
		t.Fatalf("initial Len=%d Free=%d, want 0/%d", r.Len(), r.Free(), txRingSize)
	}
	if r.WriteAtomic(nil) || r.WriteAtomic([]byte{}) {
		t.Fatal("expected empty WriteAtomic to return false")
	}

	line1 := bytes.Repeat([]byte("A"), 2000)
	line2 := bytes.Repeat([]byte("B"), 1800)
	line3TooBig := bytes.Repeat([]byte("C"), 400) // 2000+1800+400 = 4200 > 4096

	if !r.WriteAtomic(line1) {
		t.Fatal("line1 should fit")
	}
	if !r.WriteAtomic(line2) {
		t.Fatal("line2 should fit")
	}
	if r.WriteAtomic(line3TooBig) {
		t.Fatal("line3TooBig should be rejected atomically")
	}
	if got := r.Len(); got != len(line1)+len(line2) {
		t.Fatalf("Len=%d after rejected write, want %d (no partial write)", got, len(line1)+len(line2))
	}

	// Drain line1 with Peek+Consume to verify wrap-around later.
	for i, want := range line1 {
		b, ok := r.Peek()
		if !ok || b != want {
			t.Fatalf("Peek at %d = (%x,%t), want (%x,true)", i, b, ok, want)
		}
		r.Consume(1)
	}
	if got := r.Len(); got != len(line2) {
		t.Fatalf("Len after draining line1 = %d, want %d", got, len(line2))
	}

	// Now 2296 bytes are free wrapping past offset 4096.
	wrapLine := bytes.Repeat([]byte("W"), 2000)
	if !r.WriteAtomic(wrapLine) {
		t.Fatalf("wrapped write of %d bytes should fit in Free=%d", len(wrapLine), r.Free())
	}

	wantAll := append(append([]byte(nil), line2...), wrapLine...)
	var gotAll []byte
	for {
		b, ok := r.Pop()
		if !ok {
			break
		}
		gotAll = append(gotAll, b)
	}
	if !bytes.Equal(gotAll, wantAll) {
		t.Fatalf("drained mismatch: len=%d want=%d", len(gotAll), len(wantAll))
	}
	if r.Len() != 0 || r.Free() != txRingSize {
		t.Fatalf("post-drain Len=%d Free=%d", r.Len(), r.Free())
	}

	if !r.WriteAtomic([]byte("reset-check\n")) || r.Len() == 0 {
		t.Fatal("expected WriteAtomic before Reset to queue bytes")
	}
	r.Reset()
	if r.Len() != 0 || r.Free() != txRingSize {
		t.Fatalf("post-Reset Len=%d Free=%d, want 0/%d", r.Len(), r.Free(), txRingSize)
	}
}

func TestTXRingConcurrentProducerAndConsumer(t *testing.T) {
	var r TXRing
	const messages = 200
	msg := []byte("FES_NATIVE_MENU_STATE {\"frames\":1}\n")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < messages; {
			if r.WriteAtomic(msg) {
				i++
			}
		}
	}()

	var drained bytes.Buffer
	wantTotal := messages * len(msg)
	for drained.Len() < wantTotal {
		if b, ok := r.Peek(); ok {
			drained.WriteByte(b)
			r.Consume(1)
		}
	}
	wg.Wait()

	want := bytes.Repeat(msg, messages)
	if !bytes.Equal(drained.Bytes(), want) {
		t.Fatalf("concurrent drain corrupted data: got %d bytes, want %d bytes", drained.Len(), len(want))
	}
}
