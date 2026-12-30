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

// WithSST1Batch serializes only the live MMIO burst against stop/reprogram.
func (s *ProgramService) WithSST1Batch(ctx context.Context, generation uint64, use func(sst1.IO) error) error {
	p, v, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if v.State != ProgramRunning || v.Held || v.Generation != generation || generation == 0 ||
		v.Identity.CoreID != "fes.voodoo" || v.Identity.PackageID != sst1.BridgePackage ||
		v.Identity.BuildID != sst1.BridgeBuild || p.closed || p.computer == nil || p.computer.port == nil || use == nil {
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
