// SPDX-License-Identifier: GPL-3.0-or-later

// Package coherentarena manages the DE25-Nano Tier B bounded coherent arena
// (fes.fabric.de25-coherent-arena 1.0, ADR 0020 Phase 4).
package coherentarena

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	defaultPollInterval = time.Millisecond
	defaultDrainTimeout = 250 * time.Millisecond
)

var (
	ErrConfig   = errors.New("coherentarena: invalid coherent arena configuration")
	ErrPoisoned = errors.New("coherentarena: arena is poisoned")
	ErrFault    = errors.New("coherentarena: hardware fault")
	ErrTimeout  = errors.New("coherentarena: timed out waiting for quiesce drain")
)

// IO accesses the 32-bit coherent arena control CSRs at LWH2F 0x10800.
type IO interface {
	Read32(offset uint32) uint32
	Write32(offset uint32, value uint32)
}

// GrantConfig describes the Normal-WB Inner-Shareable backing region to grant.
type GrantConfig struct {
	Base         uint64
	Span         uint64
	Generation   uint64
	PollInterval time.Duration
	DrainTimeout time.Duration
}

// FaultText formats a latched coherent arena FAULT CSR value.
func FaultText(fault uint32) string {
	var reasons []string
	if fault&generated.FesDe25CoherentArenaFaultNoGrant != 0 {
		reasons = append(reasons, "no-grant")
	}
	if fault&generated.FesDe25CoherentArenaFaultOutside != 0 {
		reasons = append(reasons, "outside-span")
	}
	if fault&generated.FesDe25CoherentArenaFaultCommand != 0 {
		reasons = append(reasons, "invalid-command")
	}
	if fault&generated.FesDe25CoherentArenaFaultResponse != 0 {
		reasons = append(reasons, "axi-response")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, fmt.Sprintf("fault=0x%08x", fault))
	}
	return strings.Join(reasons, ",")
}

// Arena tracks one active DE25 coherent arena grant.
type Arena struct {
	mu       sync.Mutex
	io       IO
	cfg      GrantConfig
	granted  bool
	poisoned bool
	fault    uint32
}

func isValidSpan(span uint64) bool {
	minSpan := uint64(generated.FesDe25CoherentArenaMinSpan)
	maxSpan := uint64(generated.FesDe25CoherentArenaMaxSpan)
	return span >= minSpan && span <= maxSpan && (span&(span-1)) == 0
}

// Open validates controller identity/version, checks held+drained state,
// publishes the grant, and issues COMMAND_GRANT.
func Open(io IO, cfg GrantConfig) (*Arena, error) {
	if io == nil {
		return nil, fmt.Errorf("%w: io is required", ErrConfig)
	}
	if !isValidSpan(cfg.Span) {
		return nil, fmt.Errorf("%w: span=0x%x must be power-of-two in 256KiB..2MiB", ErrConfig, cfg.Span)
	}
	if cfg.Base&(cfg.Span-1) != 0 {
		return nil, fmt.Errorf("%w: base=0x%x must be aligned to span=0x%x", ErrConfig, cfg.Base, cfg.Span)
	}
	if cfg.Base > math.MaxUint32 || cfg.Base+cfg.Span > (uint64(1)<<32) {
		return nil, fmt.Errorf("%w: range [0x%x, +0x%x) exceeds 32-bit DMA space", ErrConfig, cfg.Base, cfg.Span)
	}
	if cfg.Generation == 0 {
		return nil, fmt.Errorf("%w: generation must be nonzero", ErrConfig)
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = defaultDrainTimeout
	}

	id := io.Read32(generated.FesDe25CoherentArenaIdOffset)
	if id != generated.FesDe25CoherentArenaIdentity {
		return nil, fmt.Errorf("coherentarena: unexpected identity 0x%08x (want 0x%08x)", id, generated.FesDe25CoherentArenaIdentity)
	}
	ver := io.Read32(generated.FesDe25CoherentArenaVersionOffset)
	if ver != generated.FesDe25CoherentArenaVersion {
		return nil, fmt.Errorf("coherentarena: unexpected version 0x%08x (want 0x%08x)", ver, generated.FesDe25CoherentArenaVersion)
	}

	status := io.Read32(generated.FesDe25CoherentArenaStatusOffset)
	if status&generated.FesDe25CoherentArenaStatusFault != 0 {
		fault := io.Read32(generated.FesDe25CoherentArenaFaultOffset)
		return nil, fmt.Errorf("%w: %s", ErrFault, FaultText(fault))
	}
	if status&generated.FesDe25CoherentArenaStatusGranted != 0 {
		return nil, fmt.Errorf("coherentarena: already granted (status=0x%08x)", status)
	}
	idleReady := generated.FesDe25CoherentArenaStatusHeld | generated.FesDe25CoherentArenaStatusDrained
	if status&idleReady != idleReady {
		return nil, fmt.Errorf("coherentarena: not held and drained (status=0x%08x)", status)
	}

	io.Write32(generated.FesDe25CoherentArenaGrantLoOffset, uint32(cfg.Base))
	io.Write32(generated.FesDe25CoherentArenaGrantHiOffset, 0)
	io.Write32(generated.FesDe25CoherentArenaGrantSpanOffset, uint32(cfg.Span))
	io.Write32(generated.FesDe25CoherentArenaGenerationLoOffset, uint32(cfg.Generation))
	io.Write32(generated.FesDe25CoherentArenaGenerationHiOffset, uint32(cfg.Generation>>32))
	io.Write32(generated.FesDe25CoherentArenaCommandOffset, generated.FesDe25CoherentArenaCommandGrant)

	deadline := time.Now().Add(cfg.DrainTimeout)
	for {
		status = io.Read32(generated.FesDe25CoherentArenaStatusOffset)
		if status&generated.FesDe25CoherentArenaStatusFault != 0 {
			fault := io.Read32(generated.FesDe25CoherentArenaFaultOffset)
			return nil, fmt.Errorf("%w: %s", ErrFault, FaultText(fault))
		}
		if status&generated.FesDe25CoherentArenaStatusGranted != 0 {
			return &Arena{io: io, cfg: cfg, granted: true}, nil
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("%w: grant did not latch (status=0x%08x)", ErrTimeout, status)
		}
		time.Sleep(cfg.PollInterval)
	}
}

// DoorbellCount reads the hardware-counted coherent doorbell writes.
func (a *Arena) DoorbellCount() uint32 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.io.Read32(generated.FesDe25CoherentArenaDoorbellCountOffset)
}

// Ready reports whether the grant is active and unpoisoned.
func (a *Arena) Ready() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.granted && !a.poisoned
}

// ReleaseAfterQuiesce waits for Held|Drained, issues COMMAND_CLEAR, and verifies
// the grant and sticky fault state are cleared.
func (a *Arena) ReleaseAfterQuiesce(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.granted {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(a.cfg.DrainTimeout)
	idleReady := generated.FesDe25CoherentArenaStatusHeld | generated.FesDe25CoherentArenaStatusDrained
	for {
		status := a.io.Read32(generated.FesDe25CoherentArenaStatusOffset)
		if status&idleReady == idleReady {
			break
		}
		if err := ctx.Err(); err != nil {
			a.poisoned = true
			return err
		}
		if !time.Now().Before(deadline) {
			a.poisoned = true
			return fmt.Errorf("%w: status=0x%08x", ErrTimeout, status)
		}
		time.Sleep(a.cfg.PollInterval)
	}

	a.io.Write32(generated.FesDe25CoherentArenaCommandOffset, generated.FesDe25CoherentArenaCommandClear)
	deadline = time.Now().Add(a.cfg.DrainTimeout)
	for {
		status := a.io.Read32(generated.FesDe25CoherentArenaStatusOffset)
		fault := a.io.Read32(generated.FesDe25CoherentArenaFaultOffset)
		if status&(generated.FesDe25CoherentArenaStatusGranted|generated.FesDe25CoherentArenaStatusFault) == 0 && fault == 0 {
			a.granted = false
			a.fault = 0
			return nil
		}
		if err := ctx.Err(); err != nil {
			a.poisoned = true
			return err
		}
		if !time.Now().Before(deadline) {
			a.poisoned = true
			a.fault = fault
			return fmt.Errorf("%w: clear did not complete (status=0x%08x fault=0x%08x)", ErrTimeout, status, fault)
		}
		time.Sleep(a.cfg.PollInterval)
	}
}
