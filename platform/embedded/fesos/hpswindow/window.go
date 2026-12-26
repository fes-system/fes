// SPDX-License-Identifier: GPL-3.0-or-later

// Package hpswindow manages the DE25-Nano bounded HPS DDR DMA window controller.
package hpswindow

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const (
	defaultPollInterval = time.Millisecond
	defaultDrainTimeout = 250 * time.Millisecond
)

var (
	ErrConfig   = errors.New("hpswindow: invalid window configuration")
	ErrPoisoned = errors.New("hpswindow: window is poisoned")
	ErrFault    = errors.New("hpswindow: hardware fault")
	ErrTimeout  = errors.New("hpswindow: timed out waiting for quiesce drain")
)

// IO accesses the 32-bit HPS window control registers.
type IO interface {
	Read32(offset uint32) uint32
	Write32(offset uint32, value uint32)
}

// Memory provides bounded byte-slice access and ordering barriers over the
// granted HPS DDR window region. Offsets are relative to the granted base.
type Memory interface {
	Slice(offset, length uint64) ([]byte, error)
	Barrier()
}

// GrantConfig describes the bounded HPS RAM range and generation to publish.
type GrantConfig struct {
	Base         uint64
	Span         uint64
	Generation   uint64
	PollInterval time.Duration
	DrainTimeout time.Duration
}

// FaultText decodes a latched window FAULT register value into human-readable text.
func FaultText(fault uint32) string {
	var ports []string
	portBits := fault & generated.FesDe25HpsWindowFaultPortMask
	for port := uint32(0); port < generated.FesDe25HpsWindowPortCount; port++ {
		if portBits&(1<<port) != 0 {
			ports = append(ports, fmt.Sprintf("%d", port))
		}
	}
	portSummary := "none"
	if len(ports) > 0 {
		portSummary = strings.Join(ports, "+")
	}

	var reasons []string
	if fault&generated.FesDe25HpsWindowFaultNoGrant != 0 {
		reasons = append(reasons, "no-grant")
	}
	if fault&generated.FesDe25HpsWindowFaultOutside != 0 {
		reasons = append(reasons, "outside-span")
	}
	if fault&generated.FesDe25HpsWindowFaultCommand != 0 {
		reasons = append(reasons, "invalid-command")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, fmt.Sprintf("fault=0x%08x", fault))
	}
	return fmt.Sprintf("port %s, %s", portSummary, strings.Join(reasons, ","))
}

// Window holds an active DE25 HPS DDR window grant and fails closed on any
// hardware fault, register mismatch, or quiesce/release failure.
type Window struct {
	mu       sync.Mutex
	io       IO
	mem      Memory
	cfg      GrantConfig
	granted  bool
	poisoned bool
	fault    uint32
}

// Open validates the window controller identity, verifies the idle/held/drained
// state, writes and reads back the grant parameters, and issues COMMAND_GRANT.
func Open(io IO, mem Memory, cfg GrantConfig) (*Window, error) {
	if io == nil || mem == nil {
		return nil, fmt.Errorf("%w: io and memory are required", ErrConfig)
	}
	align := uint64(generated.FesDe25HpsWindowGrantAlignment)
	maxSpan := uint64(generated.FesDe25HpsWindowSpan)
	if cfg.Span == 0 || cfg.Span > maxSpan || cfg.Base%align != 0 || cfg.Span%align != 0 {
		return nil, fmt.Errorf("%w: base=0x%x span=0x%x must be aligned to 0x%x and <= 0x%x",
			ErrConfig, cfg.Base, cfg.Span, align, maxSpan)
	}
	if cfg.Base > math.MaxUint64-cfg.Span {
		return nil, fmt.Errorf("%w: address overflow", ErrConfig)
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = defaultDrainTimeout
	}

	id := io.Read32(generated.FesDe25HpsWindowIdOffset)
	if id != generated.FesDe25HpsWindowIdentity {
		return nil, fmt.Errorf("hpswindow: unexpected identity 0x%08x (want 0x%08x)", id, generated.FesDe25HpsWindowIdentity)
	}
	version := io.Read32(generated.FesDe25HpsWindowVersionOffset)
	if version != generated.FesDe25HpsWindowVersion {
		return nil, fmt.Errorf("hpswindow: unexpected version 0x%08x (want 0x%08x)", version, generated.FesDe25HpsWindowVersion)
	}

	status := io.Read32(generated.FesDe25HpsWindowStatusOffset)
	if status&generated.FesDe25HpsWindowStatusFault != 0 {
		fault := io.Read32(generated.FesDe25HpsWindowFaultOffset)
		return nil, fmt.Errorf("%w: %s", ErrFault, FaultText(fault))
	}
	if status&generated.FesDe25HpsWindowStatusGranted != 0 {
		return nil, fmt.Errorf("hpswindow: window already granted (status=0x%08x)", status)
	}
	idleReady := generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
	if status&idleReady != idleReady {
		return nil, fmt.Errorf("hpswindow: window not held and drained before grant (status=0x%08x)", status)
	}

	grantLo := uint32(cfg.Base)
	grantHi := uint32(cfg.Base >> 32)
	grantSpan := uint32(cfg.Span)
	genLo := uint32(cfg.Generation)
	genHi := uint32(cfg.Generation >> 32)

	// The save memory's control records of an earlier session would be taken for
	// this one's, and a granted core may read them at once.
	if offset, bytes := uint64(generated.FesDe25SaveMemoryWindowOffset), uint64(generated.FesDe25SaveMemoryRestoreImageOffset); cfg.Span >= offset+bytes {
		page, err := mem.Slice(offset, bytes)
		if err != nil {
			return nil, err
		}
		clear(page)
	}

	io.Write32(generated.FesDe25HpsWindowGrantLoOffset, grantLo)
	io.Write32(generated.FesDe25HpsWindowGrantHiOffset, grantHi)
	io.Write32(generated.FesDe25HpsWindowGrantSpanOffset, grantSpan)
	io.Write32(generated.FesDe25HpsWindowGenerationLoOffset, genLo)
	io.Write32(generated.FesDe25HpsWindowGenerationHiOffset, genHi)
	mem.Barrier()

	if got := io.Read32(generated.FesDe25HpsWindowGrantLoOffset); got != grantLo {
		return nil, fmt.Errorf("hpswindow: grant_lo readback mismatch: got 0x%08x want 0x%08x", got, grantLo)
	}
	if got := io.Read32(generated.FesDe25HpsWindowGrantHiOffset); got != grantHi {
		return nil, fmt.Errorf("hpswindow: grant_hi readback mismatch: got 0x%08x want 0x%08x", got, grantHi)
	}
	if got := io.Read32(generated.FesDe25HpsWindowGrantSpanOffset); got != grantSpan {
		return nil, fmt.Errorf("hpswindow: grant_span readback mismatch: got 0x%08x want 0x%08x", got, grantSpan)
	}
	if got := io.Read32(generated.FesDe25HpsWindowGenerationLoOffset); got != genLo {
		return nil, fmt.Errorf("hpswindow: generation_lo readback mismatch: got 0x%08x want 0x%08x", got, genLo)
	}
	if got := io.Read32(generated.FesDe25HpsWindowGenerationHiOffset); got != genHi {
		return nil, fmt.Errorf("hpswindow: generation_hi readback mismatch: got 0x%08x want 0x%08x", got, genHi)
	}

	status = io.Read32(generated.FesDe25HpsWindowStatusOffset)
	if status&generated.FesDe25HpsWindowStatusFault != 0 {
		fault := io.Read32(generated.FesDe25HpsWindowFaultOffset)
		return nil, fmt.Errorf("%w during setup: %s", ErrFault, FaultText(fault))
	}

	io.Write32(generated.FesDe25HpsWindowCommandOffset, generated.FesDe25HpsWindowCommandGrant)
	mem.Barrier()

	status = io.Read32(generated.FesDe25HpsWindowStatusOffset)
	if status&generated.FesDe25HpsWindowStatusFault != 0 {
		fault := io.Read32(generated.FesDe25HpsWindowFaultOffset)
		return nil, fmt.Errorf("%w after grant: %s", ErrFault, FaultText(fault))
	}
	if status&generated.FesDe25HpsWindowStatusGranted == 0 {
		return nil, fmt.Errorf("hpswindow: grant command did not assert granted status (status=0x%08x)", status)
	}

	return &Window{
		io:      io,
		mem:     mem,
		cfg:     cfg,
		granted: true,
	}, nil
}

// Config returns the configuration this window was opened with.
func (w *Window) Config() GrantConfig {
	if w == nil {
		return GrantConfig{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Ready reports whether the window is currently granted and not poisoned.
func (w *Window) Ready() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.granted && !w.poisoned
}

func (w *Window) checkLocked() error {
	if w.poisoned {
		if w.fault != 0 {
			return fmt.Errorf("%w: %s", ErrPoisoned, FaultText(w.fault))
		}
		return ErrPoisoned
	}
	status := w.io.Read32(generated.FesDe25HpsWindowStatusOffset)
	if status&generated.FesDe25HpsWindowStatusFault != 0 {
		w.fault = w.io.Read32(generated.FesDe25HpsWindowFaultOffset)
		w.poisoned = true
		return fmt.Errorf("%w: %s", ErrFault, FaultText(w.fault))
	}
	return nil
}

// Check inspects the window STATUS register and poisons the window if a
// hardware fault is latched.
func (w *Window) Check() error {
	if w == nil {
		return ErrPoisoned
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.checkLocked()
}

// ZeroGuestMemory zeroes a bounded range inside the granted window and issues a barrier.
func (w *Window) ZeroGuestMemory(offset, length uint64) error {
	slice, err := w.GrantSlice(offset, length)
	if err != nil {
		return err
	}
	clear(slice)
	w.mem.Barrier()
	return nil
}

// GrantSlice returns a byte slice over [offset, offset+length) relative to the
// granted window base if the window is healthy and granted.
func (w *Window) GrantSlice(offset, length uint64) ([]byte, error) {
	if w == nil {
		return nil, ErrPoisoned
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.granted || w.poisoned {
		return nil, ErrPoisoned
	}
	if err := w.checkLocked(); err != nil {
		return nil, err
	}
	if length == 0 || offset > w.cfg.Span || length > w.cfg.Span-offset {
		return nil, fmt.Errorf("%w: slice [0x%x,+0x%x) outside window span 0x%x", ErrConfig, offset, length, w.cfg.Span)
	}
	return w.mem.Slice(offset, length)
}

// Barrier issues the backing memory barrier when the window is valid.
func (w *Window) Barrier() {
	if w == nil {
		return
	}
	w.mem.Barrier()
}

func (w *Window) releaseLocked() error {
	if err := w.checkLocked(); err != nil {
		return err
	}
	if !w.granted {
		return nil
	}
	status := w.io.Read32(generated.FesDe25HpsWindowStatusOffset)
	idleReady := generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
	if status&idleReady != idleReady {
		w.poisoned = true
		return fmt.Errorf("hpswindow: release rejected while not held and drained (status=0x%08x)", status)
	}

	w.io.Write32(generated.FesDe25HpsWindowCommandOffset, generated.FesDe25HpsWindowCommandClear)
	w.mem.Barrier()

	status = w.io.Read32(generated.FesDe25HpsWindowStatusOffset)
	if status&generated.FesDe25HpsWindowStatusFault != 0 {
		w.fault = w.io.Read32(generated.FesDe25HpsWindowFaultOffset)
		w.poisoned = true
		return fmt.Errorf("%w during release: %s", ErrFault, FaultText(w.fault))
	}
	if status&generated.FesDe25HpsWindowStatusGranted != 0 || status&generated.FesDe25HpsWindowStatusDrained == 0 {
		w.poisoned = true
		return fmt.Errorf("hpswindow: clear failed to release grant cleanly (status=0x%08x)", status)
	}
	w.granted = false
	return nil
}

// Release verifies Held|Drained and no Fault, then issues COMMAND_CLEAR. Any
// failure poisons the window.
func (w *Window) Release() error {
	if w == nil {
		return ErrPoisoned
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.releaseLocked()
}

func (w *Window) waitForQuiesceLocked(ctx context.Context) error {
	if err := w.checkLocked(); err != nil {
		return err
	}
	if !w.granted {
		return nil
	}

	deadline := time.Now().Add(w.cfg.DrainTimeout)
	idleReady := generated.FesDe25HpsWindowStatusHeld | generated.FesDe25HpsWindowStatusDrained
	for {
		status := w.io.Read32(generated.FesDe25HpsWindowStatusOffset)
		if status&generated.FesDe25HpsWindowStatusFault != 0 {
			w.fault = w.io.Read32(generated.FesDe25HpsWindowFaultOffset)
			w.poisoned = true
			return fmt.Errorf("%w while waiting for quiesce: %s", ErrFault, FaultText(w.fault))
		}
		if status&idleReady == idleReady {
			return nil
		}
		if time.Now().After(deadline) {
			w.poisoned = true
			return fmt.Errorf("%w (last status=0x%08x)", ErrTimeout, status)
		}
		timer := time.NewTimer(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			w.poisoned = true
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// WaitForQuiesce waits for held, drained ports without revoking the grant.
// Paged media can keep serving accepted requests while the guest drains.
func (w *Window) WaitForQuiesce(ctx context.Context) error {
	if w == nil {
		return ErrPoisoned
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.waitForQuiesceLocked(ctx)
}

// ReleaseAfterQuiesce waits for held, drained ports, then clears the grant.
func (w *Window) ReleaseAfterQuiesce(ctx context.Context) error {
	if w == nil {
		return ErrPoisoned
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.waitForQuiesceLocked(ctx); err != nil {
		return err
	}
	return w.releaseLocked()
}
