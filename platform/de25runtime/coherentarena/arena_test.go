// SPDX-License-Identifier: GPL-3.0-or-later
package coherentarena

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/generated"
)

type fakeIO struct {
	regs map[uint32]uint32
}

func newFakeIO() *fakeIO {
	return &fakeIO{regs: map[uint32]uint32{
		generated.FesDe25CoherentArenaIdOffset:      generated.FesDe25CoherentArenaIdentity,
		generated.FesDe25CoherentArenaVersionOffset: generated.FesDe25CoherentArenaVersion,
		generated.FesDe25CoherentArenaStatusOffset:  generated.FesDe25CoherentArenaStatusHeld | generated.FesDe25CoherentArenaStatusDrained,
	}}
}

func (f *fakeIO) Read32(off uint32) uint32 { return f.regs[off] }
func (f *fakeIO) Write32(off, val uint32) {
	if off == generated.FesDe25CoherentArenaCommandOffset {
		switch val {
		case generated.FesDe25CoherentArenaCommandGrant:
			f.regs[generated.FesDe25CoherentArenaStatusOffset] |= generated.FesDe25CoherentArenaStatusGranted
		case generated.FesDe25CoherentArenaCommandClear:
			f.regs[generated.FesDe25CoherentArenaStatusOffset] &^= generated.FesDe25CoherentArenaStatusGranted | generated.FesDe25CoherentArenaStatusFault
			f.regs[generated.FesDe25CoherentArenaFaultOffset] = 0
		}
		return
	}
	f.regs[off] = val
}

func TestOpenAndRelease(t *testing.T) {
	io := newFakeIO()
	a, err := Open(io, GrantConfig{
		Base:         0x84000000,
		Span:         uint64(generated.FesDe25CoherentArenaMinSpan),
		Generation:   7,
		PollInterval: time.Microsecond,
		DrainTimeout: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !a.Ready() {
		t.Fatal("expected Ready")
	}
	io.regs[generated.FesDe25CoherentArenaDoorbellCountOffset] = 3
	if got := a.DoorbellCount(); got != 3 {
		t.Fatalf("DoorbellCount = %d, want 3", got)
	}
	if err := a.ReleaseAfterQuiesce(context.Background()); err != nil {
		t.Fatalf("ReleaseAfterQuiesce: %v", err)
	}
	if a.Ready() {
		t.Fatal("expected not Ready after release")
	}
}

func TestOpenRejectsInvalidConfigs(t *testing.T) {
	io := newFakeIO()
	bad := []GrantConfig{
		{Base: 0x84000000, Span: 128 << 10, Generation: 1},
		{Base: 0x84000000, Span: 300 << 10, Generation: 1},
		{Base: 0x84000000, Span: 4 << 20, Generation: 1},
		{Base: 0x84001000, Span: 256 << 10, Generation: 1},
		{Base: 0xffff0000, Span: 256 << 10, Generation: 1},
		{Base: 0x84000000, Span: 256 << 10, Generation: 0},
	}
	for _, cfg := range bad {
		if _, err := Open(io, cfg); !errors.Is(err, ErrConfig) {
			t.Fatalf("cfg %+v: got %v, want ErrConfig", cfg, err)
		}
	}
}

func TestFaultText(t *testing.T) {
	got := FaultText(generated.FesDe25CoherentArenaFaultOutside | generated.FesDe25CoherentArenaFaultResponse)
	if got != "outside-span,axi-response" {
		t.Fatalf("FaultText = %q", got)
	}
}
