//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package qemuvirt

import (
	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/tamago/psci"
	"github.com/fes-system/fes/platform/embedded/tamago/smp"
)

// OpenWorkerPool powers on up to maxCPUs-1 secondary QEMU virt CPUs via PSCI
// HVC_CPU_ON and returns an active worker Pool. When virtualization=on
// disables HVC from EL1, or PSCI denies secondary cores, it returns a pool
// with zero online workers (falling back locally on CPU 0).
func OpenWorkerPool(maxCPUs int) (*smp.Pool, error) {
	if psci.HasEL2() {
		return nil, psci.ErrUnsupported
	}
	pool, err := smp.NewNativePool(PSCI(), psci.ConduitHVC, arm64map.LiveCPUState())
	if err != nil {
		return nil, err
	}
	if _, err := pool.Start(smp.QEMUVirtTargets(pool.Primary().MPIDR, maxCPUs)); err != nil {
		_ = pool.Shutdown()
		return nil, err
	}
	return pool, nil
}
