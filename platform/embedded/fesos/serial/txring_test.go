// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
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

	if !r.WriteAtomic([]byte("reset-check\n")) || r.Len() == 0 || r.emptyNoSplit() {
		t.Fatal("expected WriteAtomic before Reset to queue bytes")
	}
	if b, ok := r.popNoSplit(); !ok || b != 'r' {
		t.Fatalf("popNoSplit=(%q,%t), want ('r',true)", b, ok)
	}
	r.Reset()
	if r.Len() != 0 || r.Free() != txRingSize || !r.emptyNoSplit() {
		t.Fatalf("post-Reset Len=%d Free=%d empty=%t, want 0/%d/true", r.Len(), r.Free(), r.emptyNoSplit(), txRingSize)
	}
}

func TestTXConsolePrintkAndDrainSerialization(t *testing.T) {
	type simArbiter struct {
		ring       TXRing
		writeMu    sync.Mutex
		hwLock     atomic.Uint32
		syncInLine atomic.Bool
		irqActive  atomic.Bool
		txIRQOn    atomic.Bool

		outMu sync.Mutex
		out   bytes.Buffer
	}
	emitBlocking := func(s *simArbiter, c byte) {
		s.outMu.Lock()
		s.out.WriteByte(c)
		s.outMu.Unlock()
	}
	acquire := func(s *simArbiter, maxSpins int) bool {
		for i := 0; i < maxSpins; i++ {
			if s.hwLock.CompareAndSwap(0, 1) {
				return true
			}
		}
		return false
	}
	release := func(s *simArbiter) { s.hwLock.Store(0) }
	printk := func(s *simArbiter, c byte, maxSpins int) bool {
		if !acquire(s, maxSpins) {
			return false
		}
		if !s.syncInLine.Load() && !s.ring.emptyNoSplit() {
			for i := 0; i < txRingSize; i++ {
				b, ok := s.ring.popNoSplit()
				if !ok {
					break
				}
				emitBlocking(s, b)
			}
			if s.irqActive.Load() {
				s.txIRQOn.Store(false)
			}
		}
		emitBlocking(s, c)
		if c == '\n' {
			s.syncInLine.Store(false)
			if s.irqActive.Load() && !s.ring.emptyNoSplit() {
				s.txIRQOn.Store(true)
			}
		} else {
			s.syncInLine.Store(true)
		}
		release(s)
		return true
	}
	drainMax := func(s *simArbiter, maxBytes, maxSpins int) bool {
		if !acquire(s, maxSpins) {
			return false
		}
		defer release(s)
		if s.syncInLine.Load() {
			if s.irqActive.Load() {
				s.txIRQOn.Store(false)
			}
			return true
		}
		for i := 0; i < maxBytes; i++ {
			b, ok := s.ring.Peek()
			if !ok {
				break
			}
			emitBlocking(s, b)
			s.ring.Consume(1)
		}
		if s.irqActive.Load() {
			s.txIRQOn.Store(!s.ring.emptyNoSplit())
		}
		return true
	}

	// Case 1: Sync Printk arriving mid-async-line drains the remaining async line before emitting sync bytes.
	s1 := &simArbiter{}
	s1.irqActive.Store(true)
	asyncLine1 := "FES_NATIVE_MENU_STATE {\"frames\":42}\n"
	if !s1.ring.WriteAtomic([]byte(asyncLine1)) {
		t.Fatal("WriteAtomic failed")
	}
	const spinCap = 100000
	drainMax(s1, 10, spinCap) // FIFO full after 10 bytes
	if !s1.txIRQOn.Load() {
		t.Fatal("expected TX IRQ armed with remaining bytes")
	}
	for _, b := range []byte("FES_NATIVE_USB_HUB event=attach\n") {
		if !printk(s1, b, spinCap) {
			t.Fatal("unexpected lock timeout in case 1")
		}
	}
	want1 := asyncLine1 + "FES_NATIVE_USB_HUB event=attach\n"
	if got1 := s1.out.String(); got1 != want1 {
		t.Fatalf("case 1 interleaved output:\ngot:  %q\nwant: %q", got1, want1)
	}

	// Case 2: Async Drain arriving mid-sync-line defers draining until Printk('\n') completes.
	s2 := &simArbiter{}
	s2.irqActive.Store(true)
	syncMsg := "FES_NATIVE_USB_HUB event=detach addr=2\n"
	for i := 0; i < 15; i++ {
		if !printk(s2, syncMsg[i], spinCap) {
			t.Fatal("unexpected lock timeout in case 2 prefix")
		}
	}
	if !s2.syncInLine.Load() {
		t.Fatal("expected syncInLine=true mid-line")
	}
	if !s2.ring.WriteAtomic([]byte(asyncLine1)) {
		t.Fatal("WriteAtomic failed")
	}
	drainMax(s2, txRingSize, spinCap) // Must defer and turn off TX IRQ while syncInLine=true.
	if s2.ring.Len() != len(asyncLine1) || s2.txIRQOn.Load() {
		t.Fatalf("expected async line deferred without IRQ storm: len=%d irq=%t", s2.ring.Len(), s2.txIRQOn.Load())
	}
	for i := 15; i < len(syncMsg); i++ {
		if !printk(s2, syncMsg[i], spinCap) {
			t.Fatal("unexpected lock timeout in case 2 suffix")
		}
	}
	if !s2.txIRQOn.Load() {
		t.Fatal("expected Printk('\\n') to re-arm TX IRQ for deferred async line")
	}
	drainMax(s2, txRingSize, spinCap)
	want2 := syncMsg + asyncLine1
	if got2 := s2.out.String(); got2 != want2 {
		t.Fatalf("case 2 interleaved output:\ngot:  %q\nwant: %q", got2, want2)
	}

	// Case 3: Concurrent sync lines and async telemetry lines under -race produce zero corrupted lines.
	s3 := &simArbiter{}
	s3.irqActive.Store(true)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			s3.writeMu.Lock()
			if s3.ring.WriteAtomic([]byte(asyncLine1)) {
				s3.txIRQOn.Store(true)
			}
			s3.writeMu.Unlock()
			drainMax(s3, 8, spinCap)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			for _, b := range []byte("FES_NATIVE_SYNC_OK\n") {
				printk(s3, b, spinCap)
			}
		}
	}()
	wg.Wait()
	drainMax(s3, txRingSize, spinCap)
	for _, line := range strings.Split(strings.TrimSuffix(s3.out.String(), "\n"), "\n") {
		if line != "FES_NATIVE_MENU_STATE {\"frames\":42}" && line != "FES_NATIVE_SYNC_OK" {
			t.Fatalf("corrupted concurrent line: %q", line)
		}
	}

	// Case 4: Lock acquisition failure leaves txRing, UART output, and irq state untouched.
	s4 := &simArbiter{}
	s4.irqActive.Store(true)
	if !s4.ring.WriteAtomic([]byte(asyncLine1)) {
		t.Fatal("WriteAtomic failed")
	}
	s4.hwLock.Store(1) // Simulate another context holding hwLock (e.g. between Peek and Consume).
	if printk(s4, 'X', 4) {
		t.Fatal("expected bounded printk to fail when hwLock is held")
	}
	if drainMax(s4, 1, 4) {
		t.Fatal("expected bounded drainMax to fail when hwLock is held")
	}
	if s4.ring.Len() != len(asyncLine1) || s4.out.Len() != 0 || s4.syncInLine.Load() {
		t.Fatalf("lock timeout touched protected state: len=%d out=%d sync=%t", s4.ring.Len(), s4.out.Len(), s4.syncInLine.Load())
	}
	s4.hwLock.Store(0)
	if !drainMax(s4, txRingSize, spinCap) || s4.out.String() != asyncLine1 {
		t.Fatalf("post-release drain mismatch: %q want %q", s4.out.String(), asyncLine1)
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
