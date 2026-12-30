// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

func readU64(buf []byte, off uint32) uint64 {
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&buf[off])))
}

func writeU64(buf []byte, off uint32, v uint64) {
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&buf[off])), v)
}

type recordingSink struct {
	mu      sync.Mutex
	events  []TxEvent
	audio   bool
	resets  int
	counter int16
}

func (r *recordingSink) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resets++
	r.events = nil
	r.counter = 0
}

func (r *recordingSink) OnMidiTx(ev TxEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recordingSink) HasAudio() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.audio
}

func (r *recordingSink) RenderPcm(outLR []int16) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	frames := len(outLR) / 2
	for i := 0; i < frames; i++ {
		outLR[i*2] = r.counter
		outLR[i*2+1] = -r.counter
		r.counter++
	}
	return frames
}

func TestWindowInitAndShutdown(t *testing.T) {
	buf := make([]byte, RequiredRegionBytes)
	for i := range buf {
		buf[i] = 0xaa
	}
	reg, err := newRegionMem(buf, nil)
	if err != nil {
		t.Fatalf("newRegionMem: %v", err)
	}
	if _, err := newRegionMem(buf[:len(buf)-1], nil); err == nil {
		t.Fatal("expected error for undersized buffer")
	}
	if _, err := newRegionMem(buf[1:], nil); err == nil {
		t.Fatal("expected error for unaligned buffer")
	}

	var svc WindowService
	if err := svc.Init(reg, 0, false); err == nil {
		t.Fatal("expected error for zero generation")
	}
	if err := svc.Init(reg, 7, true); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ctl := readU64(buf, cg.FesPc386Mpu401HostCtlOffset)
	if uint32(ctl) != cg.FesPc386Mpu401Magic {
		t.Fatalf("magic = %#x want %#x", uint32(ctl), cg.FesPc386Mpu401Magic)
	}
	if uint16(ctl>>32) != 7 {
		t.Fatalf("gen = %d want 7", uint16(ctl>>32))
	}
	flags := uint32(ctl >> 48)
	if flags&cg.FesPc386Mpu401HostCtlPcmEnableBit == 0 || flags&cg.FesPc386Mpu401HostCtlMidiEnableBit == 0 {
		t.Fatalf("flags = %#x want pcm+midi enabled", flags)
	}
	if got := readU64(buf, cg.FesPc386Mpu401HostTxConsumedOffset); got != uint64(7)<<32 {
		t.Fatalf("HostTxConsumed = %#x", got)
	}
	if got := readU64(buf, cg.FesPc386Mpu401HostRxProducedOffset); got != uint64(7)<<32 {
		t.Fatalf("HostRxProduced = %#x", got)
	}
	if got := readU64(buf, cg.FesPc386Mpu401HostPcmProducedOffset); got != uint64(7)<<32 {
		t.Fatalf("HostPcmProduced = %#x", got)
	}

	svc.SetPcmEnabled(reg, false)
	ctl2 := readU64(buf, cg.FesPc386Mpu401HostCtlOffset)
	flags2 := uint32(ctl2 >> 48)
	if flags2&cg.FesPc386Mpu401HostCtlPcmEnableBit != 0 || flags2&cg.FesPc386Mpu401HostCtlMidiEnableBit == 0 {
		t.Fatalf("after SetPcmEnabled(false), flags = %#x", flags2)
	}

	svc.Shutdown(reg)
	if got := readU64(buf, cg.FesPc386Mpu401HostCtlOffset); got != 0 {
		t.Fatalf("after Shutdown HostCtl = %#x want 0", got)
	}
}

func TestWindowMidiTxRxWrapAndStaleGen(t *testing.T) {
	buf := make([]byte, RequiredRegionBytes)
	reg, _ := newRegionMem(buf, nil)
	var svc WindowService
	if err := svc.Init(reg, 3, false); err != nil {
		t.Fatal(err)
	}

	var coreProd uint32
	var expected uint32
	for round := 0; round < 5; round++ {
		const batch = 600
		for i := uint32(0); i < batch; i++ {
			slot := coreProd % cg.FesPc386Mpu401TxRingSlots
			ts := uint64(1000) + uint64(coreProd)*13
			b := byte(coreProd)
			writeU64(buf, cg.FesPc386Mpu401TxRingOffset+slot*8, (ts<<8)|uint64(b))
			coreProd++
		}
		writeU64(buf, cg.FesPc386Mpu401CoreTxProducedOffset, (uint64(1)<<48)|(uint64(3)<<32)|uint64(coreProd))
		var got []TxEvent
		for {
			var n int
			got, n = svc.PollMidiTx(reg, got, 128)
			if n == 0 {
				break
			}
		}
		if len(got) != batch {
			t.Fatalf("round %d got %d events want %d", round, len(got), batch)
		}
		for _, ev := range got {
			if ev.Byte != byte(expected) || ev.TimestampClocks != uint64(1000)+uint64(expected)*13 {
				t.Fatalf("event mismatch at %d: %+v", expected, ev)
			}
			expected++
		}
		if gotCons := readU64(buf, cg.FesPc386Mpu401HostTxConsumedOffset); gotCons != (uint64(3)<<32)|uint64(coreProd) {
			t.Fatalf("HostTxConsumed = %#x want %#x", gotCons, (uint64(3)<<32)|uint64(coreProd))
		}
	}

	rx := make([]byte, cg.FesPc386Mpu401RxRingSlots+10)
	for i := range rx {
		rx[i] = 0x90
	}
	if put := svc.PushMidiRx(reg, rx); put != int(cg.FesPc386Mpu401RxRingSlots) {
		t.Fatalf("PushMidiRx = %d want %d", put, cg.FesPc386Mpu401RxRingSlots)
	}
	if put := svc.PushMidiRx(reg, rx[:1]); put != 0 {
		t.Fatalf("PushMidiRx when full = %d want 0", put)
	}
	writeU64(buf, cg.FesPc386Mpu401CoreRxConsumedOffset, (uint64(3)<<32)|512)
	if put := svc.PushMidiRx(reg, rx[:1000]); put != 512 {
		t.Fatalf("PushMidiRx after drain = %d want 512", put)
	}

	// Stale generation status must be ignored.
	writeU64(buf, cg.FesPc386Mpu401CoreStatusOffset, (uint64(3)<<48)|(uint64(2)<<32)|99)
	st := svc.Stats(reg)
	if st.PcmUnderruns != 0 || st.TxOverflow || st.PcmActive || !st.UartMode {
		t.Fatalf("unexpected status with stale gen: %+v", st)
	}
	// Current generation status must be decoded.
	writeU64(buf, cg.FesPc386Mpu401CoreStatusOffset, (uint64(3)<<48)|(uint64(3)<<32)|42)
	st = svc.Stats(reg)
	if st.PcmUnderruns != 42 || !st.TxOverflow || !st.PcmActive {
		t.Fatalf("unexpected status with current gen: %+v", st)
	}
}

func TestWindowPcmStepAndPacking(t *testing.T) {
	buf := make([]byte, RequiredRegionBytes)
	reg, _ := newRegionMem(buf, nil)
	var svc WindowService
	sink := &recordingSink{audio: true}
	if err := svc.Init(reg, 5, true); err != nil {
		t.Fatal(err)
	}

	// First step renders up to DefaultMaxPcmFrames (512), second reaches DefaultTargetPcmFrames (1024), third pushes 0.
	svc.Step(reg, sink, DefaultMaxPcmFrames, DefaultTargetPcmFrames)
	if got := svc.Stats(reg).PcmFramesPushed; got != DefaultMaxPcmFrames {
		t.Fatalf("step 1 pushed %d want %d", got, DefaultMaxPcmFrames)
	}
	svc.Step(reg, sink, DefaultMaxPcmFrames, DefaultTargetPcmFrames)
	if got := svc.Stats(reg).PcmFramesPushed; got != DefaultTargetPcmFrames {
		t.Fatalf("step 2 pushed %d want %d", got, DefaultTargetPcmFrames)
	}
	svc.Step(reg, sink, DefaultMaxPcmFrames, DefaultTargetPcmFrames)
	if got := svc.Stats(reg).PcmFramesPushed; got != DefaultTargetPcmFrames {
		t.Fatalf("step 3 pushed %d want %d (target met)", got, DefaultTargetPcmFrames)
	}

	// Verify word 0 packing: {R1, L1, R0, L0} = {-1, 1, 0, 0}.
	w0 := readU64(buf, cg.FesPc386Mpu401PcmRingOffset)
	l0 := int16(w0)
	r0 := int16(w0 >> 16)
	l1 := int16(w0 >> 32)
	r1 := int16(w0 >> 48)
	if l0 != 0 || r0 != 0 || l1 != 1 || r1 != -1 {
		t.Fatalf("packed word 0 = (%d,%d,%d,%d) want (0,0,1,-1)", l0, r0, l1, r1)
	}

	// Wrap PCM ring completely (ring holds 65536 frames).
	consumedWords := uint32(0)
	for i := 0; i < 150; i++ {
		consumedWords = uint32(svc.Stats(reg).PcmFramesPushed / FramesPerWord)
		writeU64(buf, cg.FesPc386Mpu401CorePcmConsumedOffset, (uint64(5)<<32)|uint64(consumedWords))
		svc.Step(reg, sink, DefaultMaxPcmFrames, DefaultTargetPcmFrames)
	}
	if svc.Stats(reg).PcmFramesPushed <= uint64(cg.FesPc386Mpu401PcmRingWords)*FramesPerWord {
		t.Fatalf("expected PCM ring wrap, total=%d", svc.Stats(reg).PcmFramesPushed)
	}
}

func TestServiceOpenStopAndNullSink(t *testing.T) {
	buf := make([]byte, RequiredRegionBytes)
	svc, err := Open(buf, nil, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !svc.Running() {
		t.Fatal("expected Running() == true")
	}
	ctl := readU64(buf, cg.FesPc386Mpu401HostCtlOffset)
	gen := uint16(ctl >> 32)
	if gen == 0 || uint32(ctl) != cg.FesPc386Mpu401Magic {
		t.Fatalf("unexpected HostCtl: %#x", ctl)
	}
	if uint32(ctl>>48)&cg.FesPc386Mpu401HostCtlPcmEnableBit != 0 {
		t.Fatal("NullSink must leave pcm_enable=0")
	}

	// Push one TX byte and verify background goroutine drains it.
	writeU64(buf, cg.FesPc386Mpu401TxRingOffset, (uint64(42)<<8)|0x90)
	writeU64(buf, cg.FesPc386Mpu401CoreTxProducedOffset, (uint64(gen)<<32)|1)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if svc.Stats().TxBytes == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := svc.Stats().TxBytes; got != 1 {
		t.Fatalf("expected worker to drain 1 TX byte, got %d", got)
	}

	svc.Stop()
	svc.Stop() // idempotent
	if svc.Running() {
		t.Fatal("expected Running() == false after Stop")
	}
	if got := readU64(buf, cg.FesPc386Mpu401HostCtlOffset); got != 0 {
		t.Fatalf("expected HostCtl cleared after Stop, got %#x", got)
	}
}
