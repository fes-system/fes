// SPDX-License-Identifier: GPL-3.0-or-later
package hpswindow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

type fakeController struct {
	mu           sync.Mutex
	regs         map[uint32]uint32
	dropWriteKey uint32
	drainAfter   int
	drainChecks  int
	faultAfter   int
	faultValue   uint32
}

func newFakeController() *fakeController {
	return &fakeController{
		regs: map[uint32]uint32{
			generated.FesDe25HpsWindowIdOffset:      generated.FesDe25HpsWindowIdentity,
			generated.FesDe25HpsWindowVersionOffset: generated.FesDe25HpsWindowVersion,
			generated.FesDe25HpsWindowStatusOffset:  generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained,
		},
	}
}

func (f *fakeController) Read32(offset uint32) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if offset == generated.FesDe25HpsWindowStatusOffset {
		if f.faultAfter > 0 {
			f.faultAfter--
			if f.faultAfter == 0 {
				f.regs[generated.FesDe25HpsWindowStatusOffset] |= generated.FesDe25HpsWindowStatusFault
				f.regs[generated.FesDe25HpsWindowFaultOffset] = f.faultValue
			}
		} else if f.drainAfter > 0 {
			f.drainChecks++
			if f.drainChecks >= f.drainAfter {
				f.drainAfter = 0
				f.regs[generated.FesDe25HpsWindowStatusOffset] |= generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
			}
		}
	}
	return f.regs[offset]
}

func (f *fakeController) Write32(offset uint32, value uint32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dropWriteKey == offset {
		return
	}
	f.regs[offset] = value
	if offset == generated.FesDe25HpsWindowCommandOffset {
		switch value {
		case generated.FesDe25HpsWindowCommandGrant:
			f.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusGranted | generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
		case generated.FesDe25HpsWindowCommandClear:
			f.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
		}
	}
}

type fakeMemory struct {
	mu       sync.Mutex
	buf      []byte
	barriers int
}

func newFakeMemory(size int) *fakeMemory {
	return &fakeMemory{buf: make([]byte, size)}
}

func (m *fakeMemory) Slice(offset, length uint64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if offset+length > uint64(len(m.buf)) {
		return nil, errors.New("out of range")
	}
	return m.buf[offset : offset+length], nil
}

func (m *fakeMemory) Barrier() {
	m.mu.Lock()
	m.barriers++
	m.mu.Unlock()
}

func TestFaultTextFormatting(t *testing.T) {
	got := FaultText(0)
	if got != "port none, fault=0x00000000" {
		t.Fatalf("unexpected FaultText(0): %q", got)
	}
	fault := uint32(1<<0) | uint32(1<<2) | generated.FesDe25HpsWindowFaultNoGrant | generated.FesDe25HpsWindowFaultOutside | generated.FesDe25HpsWindowFaultCommand
	got = FaultText(fault)
	want := "port 0+2, no-grant,outside-span,invalid-command"
	if got != want {
		t.Fatalf("FaultText mismatch: got %q, want %q", got, want)
	}
}

func TestWindowOpenZeroAndRelease(t *testing.T) {
	ctrl := newFakeController()
	mem := newFakeMemory(1 << 20)
	for i := range mem.buf {
		mem.buf[i] = 0xa5
	}

	cfg := GrantConfig{
		Base:       0x2000_0000,
		Span:       1 << 20,
		Generation: 0x1_0000_0042,
	}
	w, err := Open(ctrl, mem, cfg)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if !w.Ready() {
		t.Fatalf("expected window ready after Open")
	}
	if err := w.ZeroGuestMemory(4096, 8192); err != nil {
		t.Fatalf("ZeroGuestMemory failed: %v", err)
	}
	for i := 4096; i < 4096+8192; i++ {
		if mem.buf[i] != 0 {
			t.Fatalf("expected byte %d zeroed, got 0x%x", i, mem.buf[i])
		}
	}
	if mem.buf[4095] != 0xa5 || mem.buf[4096+8192] != 0xa5 {
		t.Fatalf("ZeroGuestMemory touched bytes outside requested slice")
	}
	if _, err := w.GrantSlice(cfg.Span-4096, 8192); !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig for out-of-range slice, got %v", err)
	}
	if err := w.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	if w.Ready() {
		t.Fatalf("expected window not ready after Release")
	}
	if ctrl.regs[generated.FesDe25HpsWindowStatusOffset]&generated.FesDe25HpsWindowStatusGranted != 0 {
		t.Fatalf("expected hardware granted bit cleared")
	}
}

func TestWindowOpenRejections(t *testing.T) {
	cfg := GrantConfig{Base: 0x1000, Span: 0x10000, Generation: 1}
	mem := newFakeMemory(0x10000)

	if _, err := Open(nil, mem, cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig on nil IO, got %v", err)
	}
	if _, err := Open(newFakeController(), mem, GrantConfig{Base: 0x1001, Span: 0x1000}); !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig on unaligned base, got %v", err)
	}
	if _, err := Open(newFakeController(), mem, GrantConfig{Base: 0x1000, Span: uint64(generated.FesDe25HpsWindowSpan) + 0x1000}); !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig on oversized span, got %v", err)
	}

	ctrl := newFakeController()
	ctrl.regs[generated.FesDe25HpsWindowIdOffset] = 0xdeadbeef
	if _, err := Open(ctrl, mem, cfg); err == nil || !strings.Contains(err.Error(), "unexpected identity") {
		t.Fatalf("expected identity error, got %v", err)
	}

	ctrl = newFakeController()
	ctrl.regs[generated.FesDe25HpsWindowVersionOffset] = 0x20000
	if _, err := Open(ctrl, mem, cfg); err == nil || !strings.Contains(err.Error(), "unexpected version") {
		t.Fatalf("expected version error, got %v", err)
	}

	ctrl = newFakeController()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusHeld // not drained
	if _, err := Open(ctrl, mem, cfg); err == nil || !strings.Contains(err.Error(), "not held and drained") {
		t.Fatalf("expected not drained error, got %v", err)
	}

	ctrl = newFakeController()
	ctrl.dropWriteKey = generated.FesDe25HpsWindowGrantSpanOffset
	if _, err := Open(ctrl, mem, cfg); err == nil || !strings.Contains(err.Error(), "readback mismatch") {
		t.Fatalf("expected readback mismatch error, got %v", err)
	}
}

func TestWindowCheckAndFaultPoisoning(t *testing.T) {
	ctrl := newFakeController()
	mem := newFakeMemory(0x10000)
	w, err := Open(ctrl, mem, GrantConfig{Base: 0x1000, Span: 0x10000, Generation: 2})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if err := w.Check(); err != nil {
		t.Fatalf("Check failed when healthy: %v", err)
	}

	ctrl.mu.Lock()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] |= generated.FesDe25HpsWindowStatusFault
	ctrl.regs[generated.FesDe25HpsWindowFaultOffset] = (1 << 1) | generated.FesDe25HpsWindowFaultOutside
	ctrl.mu.Unlock()

	err = w.Check()
	if !errors.Is(err, ErrFault) || !strings.Contains(err.Error(), "port 1, outside-span") {
		t.Fatalf("expected ErrFault with decoded port/reason, got %v", err)
	}
	if w.Ready() {
		t.Fatalf("expected poisoned window not ready")
	}
	if _, err := w.GrantSlice(0, 4096); !errors.Is(err, ErrPoisoned) {
		t.Fatalf("expected ErrPoisoned on subsequent slice, got %v", err)
	}
}

func TestWindowWaitForQuiesceRetainsGrant(t *testing.T) {
	ctrl := newFakeController()
	mem := newFakeMemory(0x10000)
	w, err := Open(ctrl, mem, GrantConfig{Base: 0x1000, Span: 0x10000, Generation: 2,
		PollInterval: time.Millisecond, DrainTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusGranted
	ctrl.drainAfter = 3
	ctrl.mu.Unlock()
	if err := w.WaitForQuiesce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !w.Ready() {
		t.Fatal("drain wait revoked the grant")
	}
	if _, err := w.GrantSlice(0, 4096); err != nil {
		t.Fatalf("media lost its grant before retirement: %v", err)
	}
	if err := w.ReleaseAfterQuiesce(context.Background()); err != nil || w.Ready() {
		t.Fatalf("release after media retirement: %v", err)
	}
}

func TestWindowReleaseAfterQuiesce(t *testing.T) {
	// Case 1: Delayed drain succeeds.
	ctrl := newFakeController()
	mem := newFakeMemory(0x10000)
	w, err := Open(ctrl, mem, GrantConfig{
		Base:         0x1000,
		Span:         0x10000,
		Generation:   3,
		PollInterval: time.Millisecond,
		DrainTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusGranted // busy draining
	ctrl.drainAfter = 3
	ctrl.mu.Unlock()

	if err := w.ReleaseAfterQuiesce(context.Background()); err != nil {
		t.Fatalf("ReleaseAfterQuiesce failed: %v", err)
	}
	if w.Ready() {
		t.Fatalf("expected window not ready after quiesce release")
	}

	// Case 2: Drain times out -> poisons window.
	ctrl = newFakeController()
	w, err = Open(ctrl, mem, GrantConfig{
		Base:         0x1000,
		Span:         0x10000,
		Generation:   4,
		PollInterval: time.Millisecond,
		DrainTimeout: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusGranted
	ctrl.mu.Unlock()

	err = w.ReleaseAfterQuiesce(context.Background())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if w.Ready() {
		t.Fatalf("expected timeout to poison window")
	}

	// Case 3: Fault during drain -> poisons window.
	ctrl = newFakeController()
	w, err = Open(ctrl, mem, GrantConfig{
		Base:         0x1000,
		Span:         0x10000,
		Generation:   5,
		PollInterval: time.Millisecond,
		DrainTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.regs[generated.FesDe25HpsWindowStatusOffset] = generated.FesDe25HpsWindowStatusGranted
	ctrl.faultAfter = 2
	ctrl.faultValue = (1 << 0) | generated.FesDe25HpsWindowFaultNoGrant
	ctrl.mu.Unlock()

	err = w.ReleaseAfterQuiesce(context.Background())
	if !errors.Is(err, ErrFault) {
		t.Fatalf("expected ErrFault, got %v", err)
	}
}

// A granted core reads its save memory's control records at once, so those of
// an earlier session are gone before the grant.
func TestWindowOpenClearsSaveMemoryControl(t *testing.T) {
	base, images := int(generated.FesDe25SaveMemoryWindowOffset), int(generated.FesDe25SaveMemoryRestoreImageOffset)
	mem := newFakeMemory(base + images + 4096)
	for i := base - 1; i < len(mem.buf); i++ {
		mem.buf[i] = 0xa5
	}
	w, err := Open(newFakeController(), mem, GrantConfig{Base: 0x2000_0000, Span: uint64(len(mem.buf)), Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Release()
	for i := base; i < base+images; i++ {
		if mem.buf[i] != 0 {
			t.Fatalf("byte %#x is %#x", i, mem.buf[i])
		}
	}
	if mem.buf[base-1] != 0xa5 || mem.buf[base+images] != 0xa5 {
		t.Fatal("cleared more than the control page")
	}
}
