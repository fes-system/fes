// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

type sst1Platform interface {
	WithSST1Batch(func(computer.IO) error) error
}

// WithSST1Session reserves the running card across wire reads without
// holding the operation mutex or a live bridge mapping while waiting.
func (s *ProgramService) WithSST1Session(ctx context.Context, generation uint64, run func(sst1.Batch, sst1.Stage) error) error {
	p, v, err := s.begin(ctx)
	if err != nil {
		return err
	}
	if run == nil || !p.validSST1(v, generation) {
		p.operation.Unlock()
		return sst1.ErrSession
	}
	if !p.sst1Writer.CompareAndSwap(nil, &generation) {
		p.operation.Unlock()
		return ErrProgramBusy
	}
	p.operation.Unlock()
	defer p.sst1Writer.Store(nil)
	return run(func(use func(sst1.IO) error) error { return s.withSST1Batch(ctx, &generation, use) },
		func(records []byte) error { return s.stageSST1(ctx, &generation, records) })
}

// The HPS window verifies its own device mapping. Keep this outside the
// peripheral batch, which already holds the board's stable-mapping lock.
func (s *ProgramService) stageSST1(ctx context.Context, owner *uint64, records []byte) error {
	p, v, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if owner == nil || p.sst1Writer.Load() != owner || !p.validSST1(v, *owner) ||
		p.window == nil || p.window.Config().Generation != *owner ||
		len(records) == 0 || len(records) > sst1.DMABytes || len(records)%8 != 0 {
		return sst1.ErrSession
	}
	// The DMA port always fetches a whole 128-bit beat. Include and
	// zero the unused half of an odd tail, as the Linux owner does.
	span := (len(records) + 15) &^ 15
	dst, err := p.window.GrantSlice(sst1.DMAOffset, uint64(span))
	if err != nil {
		return err
	}
	if len(dst) != span {
		return sst1.ErrSession
	}
	copy(dst, records)
	clear(dst[len(records):])
	p.window.Barrier()
	return p.window.Check()
}

func (p *programService) validSST1(v ProgramServiceStatus, generation uint64) bool {
	return v.State == ProgramRunning && !v.Held && v.Generation == generation && generation != 0 &&
		v.Identity.CoreID == "fes.voodoo" && v.Identity.PackageID == sst1.BridgePackage &&
		v.Identity.BuildID == sst1.BridgeBuild && !p.closed && p.computer != nil && p.computer.port != nil
}

// Keep bridge ownership and generation checks local to each mapped burst.
func (s *ProgramService) withSST1Batch(ctx context.Context, owner *uint64, use func(sst1.IO) error) error {
	p, v, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if owner == nil || p.sst1Writer.Load() != owner || !p.validSST1(v, *owner) || use == nil {
		return sst1.ErrSession
	}
	port := p.computer.port
	board, ok := port.cpu.(sst1Platform)
	if !ok || !port.standardScanout || !port.coreV2 {
		return sst1.ErrSession
	}
	// A producer error (e.g. a held controller button) invalidates this
	// stream, not the mailbox used to stop the session.
	var sessionErr error
	err = port.withDataBatch(func(bus computer.IO) error {
		sessionErr = use(bus)
		return nil
	}, func(_ uint64, send func(computer.IO) error) error { return board.WithSST1Batch(send) })
	if err != nil {
		return err
	}
	return sessionErr
}
