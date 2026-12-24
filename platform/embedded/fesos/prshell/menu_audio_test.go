// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type menuAudioWrite struct {
	offset uint32
	value  uint32
}

type fakeMenuAudioIO struct {
	readCSR    uint32
	readErr    error
	writeErr   error
	failWriteN int
	reads      []uint32
	writes     []menuAudioWrite
}

func (f *fakeMenuAudioIO) Read32(offset uint32) (uint32, error) {
	f.reads = append(f.reads, offset)
	if f.readErr != nil {
		return 0, f.readErr
	}
	return f.readCSR, nil
}

func (f *fakeMenuAudioIO) Write32(offset, value uint32) error {
	if f.writeErr != nil && (f.failWriteN == 0 || len(f.writes) >= f.failWriteN-1) {
		return f.writeErr
	}
	f.writes = append(f.writes, menuAudioWrite{offset: offset, value: value})
	return nil
}

type fakeBatchMenuAudioIO struct {
	fakeMenuAudioIO
	batchCalls int
}

func (f *fakeBatchMenuAudioIO) WithMenuAudioBatch(send func(BridgeMMIO) error) error {
	f.batchCalls++
	return send(&f.fakeMenuAudioIO)
}

func TestBridgeGPPlayMenuAudioPCMPackingAndClear(t *testing.T) {
	io := &fakeMenuAudioIO{readCSR: (bridgeMenuAudioMagic << 16) | 0x1000}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	pcm := []int16{
		-32768, 32767,
		-1, 0,
		1234, -5678,
		99, // trailing odd sample must be ignored
	}
	if !gp.PlayMenuAudioPCM(pcm) {
		t.Fatal("expected PlayMenuAudioPCM to succeed")
	}
	if len(io.reads) != 1 || io.reads[0] != bridgeComputerMenuAudioOffset {
		t.Fatalf("unexpected reads: %+v", io.reads)
	}
	wantWrites := []menuAudioWrite{
		{offset: bridgeComputerStatusOffset, value: bridgeMenuAudioClearBit},
		{offset: bridgeComputerMenuAudioOffset, value: 0x80007fff},
		{offset: bridgeComputerMenuAudioOffset, value: 0xffff0000},
		{offset: bridgeComputerMenuAudioOffset, value: 0x04d2e9d2},
	}
	if len(io.writes) != len(wantWrites) {
		t.Fatalf("got %d writes, want %d: %+v", len(io.writes), len(wantWrites), io.writes)
	}
	for i, want := range wantWrites {
		if io.writes[i] != want {
			t.Fatalf("write[%d] = %+v, want %+v", i, io.writes[i], want)
		}
	}
}

func TestBridgeGPPlayMenuAudioPCMSmallSlicesNoOp(t *testing.T) {
	io := &fakeMenuAudioIO{readCSR: bridgeMenuAudioMagic << 16}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	for _, pcm := range [][]int16{nil, {}, {123}} {
		if gp.PlayMenuAudioPCM(pcm) {
			t.Fatalf("expected false for len=%d", len(pcm))
		}
	}
	if len(io.reads) != 0 || len(io.writes) != 0 {
		t.Fatalf("expected zero MMIO ops, got reads=%v writes=%v", io.reads, io.writes)
	}
}

func TestBridgeGPPlayMenuAudioPCMCapsAtFIFODepth(t *testing.T) {
	io := &fakeMenuAudioIO{readCSR: (bridgeMenuAudioMagic << 16) | 0x1000}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	pcm := make([]int16, (bridgeMenuAudioFIFODepth+100)*2)
	if !gp.PlayMenuAudioPCM(pcm) {
		t.Fatal("expected PlayMenuAudioPCM to succeed")
	}
	// 1 clear write + 2048 stereo sample writes
	if got, want := len(io.writes), 1+bridgeMenuAudioFIFODepth; got != want {
		t.Fatalf("got %d writes, want %d", got, want)
	}
}

func TestBridgeGPPlayMenuAudioPCMUsesBatcher(t *testing.T) {
	io := &fakeBatchMenuAudioIO{fakeMenuAudioIO: fakeMenuAudioIO{readCSR: bridgeMenuAudioMagic << 16}}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	if !gp.PlayMenuAudioPCM([]int16{10, 20, 30, 40}) {
		t.Fatal("expected PlayMenuAudioPCM batch to succeed")
	}
	if io.batchCalls != 1 {
		t.Fatalf("got batchCalls=%d, want 1", io.batchCalls)
	}
	if len(io.writes) != 3 {
		t.Fatalf("got %d writes, want 3 (1 clear + 2 samples)", len(io.writes))
	}
}

func TestBridgeGPPlayMenuAudioPCMMagicAndErrorsDoNotPoison(t *testing.T) {
	t.Run("old bitstream magic", func(t *testing.T) {
		io := &fakeMenuAudioIO{readCSR: 0x00001000}
		gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
		if err != nil {
			t.Fatalf("NewBridgeGP: %v", err)
		}
		if gp.PlayMenuAudioPCM([]int16{1, 2}) {
			t.Fatal("expected false on missing 0x4d41 magic")
		}
		if len(io.writes) != 0 || gp.Poisoned() {
			t.Fatalf("unexpected writes=%v poisoned=%v", io.writes, gp.Poisoned())
		}
	})
	t.Run("read error", func(t *testing.T) {
		io := &fakeMenuAudioIO{readErr: errors.New("boom")}
		gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
		if err != nil {
			t.Fatalf("NewBridgeGP: %v", err)
		}
		if gp.PlayMenuAudioPCM([]int16{1, 2}) {
			t.Fatal("expected false on read error")
		}
		if gp.Poisoned() {
			t.Fatal("menu audio read error must not poison BridgeGP")
		}
	})
	t.Run("write error", func(t *testing.T) {
		io := &fakeMenuAudioIO{
			readCSR:    bridgeMenuAudioMagic << 16,
			writeErr:   errors.New("boom"),
			failWriteN: 2,
		}
		gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
		if err != nil {
			t.Fatalf("NewBridgeGP: %v", err)
		}
		if gp.PlayMenuAudioPCM([]int16{1, 2, 3, 4}) {
			t.Fatal("expected false on write error")
		}
		if gp.Poisoned() {
			t.Fatal("menu audio write error must not poison BridgeGP")
		}
	})
}

func TestBridgeGPPlayMenuAudioPCMTryLockContended(t *testing.T) {
	io := &fakeMenuAudioIO{readCSR: bridgeMenuAudioMagic << 16}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	gp.mu.Lock()
	ok := gp.PlayMenuAudioPCM([]int16{1, 2})
	gp.mu.Unlock()
	if ok {
		t.Fatal("expected false when BridgeGP mutex is held")
	}
	if len(io.reads) != 0 || len(io.writes) != 0 {
		t.Fatalf("expected zero MMIO ops when contended, got reads=%v writes=%v", io.reads, io.writes)
	}
}

func TestSessionPlayMenuAudioPCMGating(t *testing.T) {
	var nilSess *Session
	if nilSess.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false on nil session")
	}

	io := &fakeMenuAudioIO{readCSR: bridgeMenuAudioMagic << 16}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	s := &Session{gp: gp}

	// Inactive
	if s.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false when inactive")
	}
	// Active but scanout inactive
	s.active = true
	if s.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false when scanout inactive")
	}
	// Poisoned
	s.scanoutActive = true
	s.poisoned = true
	if s.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false when poisoned")
	}
	s.poisoned = false
	// Mutex held (TryLock miss)
	s.mu.Lock()
	if s.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false when session mutex is held")
	}
	s.mu.Unlock()
	// Nil gp
	s.gp = nil
	if s.PlayMenuAudioPCM([]int16{1, 2}) {
		t.Fatal("expected false when gp is nil")
	}
	if len(io.writes) != 0 {
		t.Fatalf("expected zero writes across rejected states, got %v", io.writes)
	}

	// Allowed in idle persona (coreRunning == false)
	s.gp = gp
	if !s.PlayMenuAudioPCM([]int16{100, -100}) {
		t.Fatal("expected true in active idle session")
	}
	// Allowed in overlay over running core (coreRunning == true)
	s.coreRunning = true
	if !s.PlayMenuAudioPCM([]int16{200, -200}) {
		t.Fatal("expected true in active session with coreRunning=true")
	}
	if got := len(io.writes); got != 4 {
		t.Fatalf("got %d writes across two 1-frame bursts, want 4", got)
	}
}

type drainingMenuAudioIO struct {
	mu           sync.Mutex
	drainPerRead int
	level        int
	clears       int
	samples      []uint32
	unsupported  bool
}

func (d *drainingMenuAudioIO) Read32(offset uint32) (uint32, error) {
	if offset != bridgeComputerMenuAudioOffset {
		return 0, errors.New("unexpected offset")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unsupported {
		return 0, nil
	}
	if d.drainPerRead > 0 && d.level > 0 {
		d.level -= d.drainPerRead
		if d.level < 0 {
			d.level = 0
		}
	}
	csr := bridgeMenuAudioMagic << bridgeMenuAudioMagicShift
	if d.level == 0 {
		csr |= bridgeMenuAudioEmptyBit
	}
	if d.level >= bridgeMenuAudioFIFODepth {
		csr |= bridgeMenuAudioFullBit
	}
	csr |= uint32(d.level) & bridgeMenuAudioLevelMask
	return csr, nil
}

func (d *drainingMenuAudioIO) Write32(offset, value uint32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch offset {
	case bridgeComputerStatusOffset:
		if value&bridgeMenuAudioClearBit != 0 {
			d.clears++
			d.level = 0
		}
	case bridgeComputerMenuAudioOffset:
		d.samples = append(d.samples, value)
		d.level++
	default:
		return errors.New("unexpected write offset")
	}
	return nil
}

func TestMenuAudioStatusAndStreamPacing(t *testing.T) {
	// 1. Status decoding (supported + level + full/empty + unsupported).
	io := &drainingMenuAudioIO{level: 123, drainPerRead: 0}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io})
	if err != nil {
		t.Fatalf("NewBridgeGP: %v", err)
	}
	s := &Session{gp: gp}
	st, err := s.MenuAudioStatus()
	if err != nil || st.SessionActive || st.Supported {
		t.Fatalf("inactive status = %+v, err=%v", st, err)
	}
	s.active = true
	s.scanoutActive = true
	st, err = s.MenuAudioStatus()
	if err != nil || !st.SessionActive || !st.ScanoutActive || !st.Supported || st.Level != 123 || st.Empty || st.Full || st.Depth != bridgeMenuAudioFIFODepth {
		t.Fatalf("active status = %+v, err=%v", st, err)
	}
	io.unsupported = true
	st, err = s.MenuAudioStatus()
	if err != nil || st.Supported {
		t.Fatalf("unsupported status = %+v, err=%v", st, err)
	}
	io.unsupported = false

	// 2. Multi-chunk streaming drains smoothly without losing samples.
	io.drainPerRead = 600
	totalFrames := bridgeMenuAudioFIFODepth + 700
	pcm := make([]int16, totalFrames*2)
	for i := 0; i < totalFrames; i++ {
		pcm[i*2] = int16(i)
		pcm[i*2+1] = int16(-i)
	}
	if err := s.streamMenuAudioPCM(context.Background(), pcm, time.Millisecond); err != nil {
		t.Fatalf("streamMenuAudioPCM: %v", err)
	}
	if io.clears != 1 {
		t.Fatalf("expected exactly 1 initial clear, got %d", io.clears)
	}
	if len(io.samples) != totalFrames {
		t.Fatalf("pushed %d frames, want %d", len(io.samples), totalFrames)
	}
	for _, idx := range []int{0, 100, bridgeMenuAudioFIFODepth, totalFrames - 1} {
		want := uint32(uint16(pcm[idx*2]))<<16 | uint32(uint16(pcm[idx*2+1]))
		if io.samples[idx] != want {
			t.Fatalf("sample[%d] = 0x%08x, want 0x%08x", idx, io.samples[idx], want)
		}
	}

	// 3. Stall detection when FIFO never drains.
	io.drainPerRead = 0
	io.samples = nil
	io.clears = 0
	if err := s.streamMenuAudioPCM(context.Background(), pcm, time.Millisecond); err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Fatalf("expected stall error, got %v", err)
	}

	// 4. Context cancellation clears FIFO.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clearsBefore := io.clears
	if err := s.streamMenuAudioPCM(ctx, pcm, time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if io.clears != clearsBefore+1 {
		t.Fatalf("expected FIFO clear on cancellation, clears before=%d after=%d", clearsBefore, io.clears)
	}

	// 5. Concurrent stream and UI feedback burst rejected via audioStreamMu TryLock.
	clearsBefore = io.clears
	samplesBefore := len(io.samples)
	s.audioStreamMu.Lock()
	err = s.streamMenuAudioPCM(context.Background(), pcm[:4], time.Millisecond)
	feedbackPlayed := s.PlayMenuAudioPCM([]int16{1234, -1234})
	s.audioStreamMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "already playing") {
		t.Fatalf("expected concurrent rejection, got %v", err)
	}
	if feedbackPlayed || io.clears != clearsBefore || len(io.samples) != samplesBefore {
		t.Fatalf("expected UI feedback skipped while stream owns FIFO, played=%t clears=%d->%d samples=%d->%d",
			feedbackPlayed, clearsBefore, io.clears, samplesBefore, len(io.samples))
	}

	// 6. Inactive session rejected cleanly.
	s.active = false
	if err := s.streamMenuAudioPCM(context.Background(), pcm[:4], time.Millisecond); err == nil || !strings.Contains(err.Error(), "inactive") {
		t.Fatalf("expected inactive error, got %v", err)
	}
}
