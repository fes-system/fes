// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const (
	uploadShellScanoutCPUBase = 0x20010200
	scanoutDMARejected        = 1 << 8
)

// pollDMAReject observes only the live, fixed scanout aperture of an owned
// shared-shell session. The bit requests Stop. It grants no drain or release.
func (s *ProgramService) pollDMAReject(ctx context.Context) (uint64, bool, error) {
	p := s.state
	if (!p.loader.sharedCoreShell && !p.loader.de25StandardScanout) || s.Status().State != ProgramRunning || !p.operation.TryLock() {
		return 0, false, nil
	}
	defer p.operation.Unlock()
	view := s.Status()
	if view.State != ProgramRunning || p.plan == nil || !p.plan.state.program.role.isUploadShell() {
		return 0, false, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if d := p.computer.dreamcast; d != nil {
		select {
		case <-d.done:
			return view.Generation, true, nil
		default:
		}
		p.cpuHdmi.mu.Lock()
		failed := p.cpuHdmi.worker != nil && p.cpuHdmi.worker.Status().State == "failed"
		p.cpuHdmi.mu.Unlock()
		if failed {
			return view.Generation, true, nil
		}
	} else if !p.loader.sharedCoreShell {
		return 0, false, nil
	}
	port := p.computer.port
	port.mu.Lock()
	defer port.mu.Unlock()
	if port.retired || port.closing {
		return 0, false, ErrProgramRetired
	}
	if err := port.observeAperture(); err != nil {
		return 0, false, errors.Join(errors.New("native fabric: scanout fault poll lost control ownership"), err)
	}
	status, err := port.cpu.ReadPhysical32(uploadShellScanoutCPUBase + uint64(cg.FesDe25ScanoutStatusOffset))
	if err != nil {
		return 0, false, err
	}
	if err := port.observeAperture(); err != nil {
		return 0, false, errors.Join(errors.New("native fabric: scanout fault poll ownership changed"), err)
	}
	return view.Generation, status&scanoutDMARejected != 0, nil
}
