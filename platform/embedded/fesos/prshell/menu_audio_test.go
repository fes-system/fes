// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"errors"
	"testing"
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
