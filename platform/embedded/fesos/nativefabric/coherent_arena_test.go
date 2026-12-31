// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"errors"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestCoherentArenaLifecycleAndQuarantine(t *testing.T) {
	backing := make([]byte, 256<<10)
	backing[0] = 0x5a
	backing[len(backing)-1] = 0xa5

	var calls []string
	p := &programService{
		coherentOpen: func(_ context.Context, bytes uint64, generation uint64) (*activeCoherentArena, error) {
			calls = append(calls, "open")
			if bytes != 256<<10 || generation != 7 {
				t.Fatalf("unexpected open args: bytes=%d gen=%d", bytes, generation)
			}
			return &activeCoherentArena{
				backing: backing,
				release: func(_ context.Context) error {
					calls = append(calls, "release")
					return nil
				},
			}, nil
		},
	}
	prog := &selectedProgram{
		coherentArena: true,
		descriptor: corepackage.Descriptor{
			CPU: &corepackage.CPUDeclaration{
				FPGACoupling: &corepackage.CPUFPGACoupling{
					CoherentBytes: 256 << 10,
				},
			},
		},
	}
	if err := p.openCoherentArenaWhileHeld(context.Background(), prog, 7); err != nil {
		t.Fatalf("openCoherentArenaWhileHeld: %v", err)
	}
	if err := p.openCoherentArenaWhileHeld(context.Background(), prog, 8); err == nil {
		t.Fatal("expected double open to fail")
	}
	if err := p.releaseCoherentArena(context.Background()); err != nil {
		t.Fatalf("releaseCoherentArena: %v", err)
	}
	if p.coherent != nil {
		t.Fatal("expected coherent cleared after confirmed release")
	}
	if backing[0] != 0 || backing[len(backing)-1] != 0 {
		t.Fatal("expected backing zeroed after confirmed release")
	}

	// Failed release must quarantine backing (leave untouched), poison, and fail closed.
	qBacking := make([]byte, 256<<10)
	qBacking[0] = 0xde
	qErr := errors.New("still unheld")
	releases := 0
	p.coherentOpen = func(_ context.Context, _ uint64, _ uint64) (*activeCoherentArena, error) {
		return &activeCoherentArena{
			backing: qBacking,
			release: func(_ context.Context) error {
				releases++
				return qErr
			},
		}, nil
	}
	if err := p.openCoherentArenaWhileHeld(context.Background(), prog, 9); err != nil {
		t.Fatalf("second open: %v", err)
	}
	if err := p.releaseCoherentArena(context.Background()); !errors.Is(err, qErr) {
		t.Fatalf("expected quarantine error %v, got %v", qErr, err)
	}
	if p.coherent == nil || !p.coherent.poisoned {
		t.Fatal("expected poisoned coherent state retained on failed release")
	}
	if qBacking[0] != 0xde {
		t.Fatal("expected quarantined backing left unzeroed while DMA may be live")
	}
	if err := p.releaseCoherentArena(context.Background()); !errors.Is(err, qErr) {
		t.Fatalf("expected repeat release to stay poisoned with %v, got %v", qErr, err)
	}
	if releases != 1 {
		t.Fatalf("expected single release attempt on poisoned grant, got %d", releases)
	}
}
