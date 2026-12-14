//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/tamago/psci"
	"github.com/fes-system/fes/platform/embedded/tamago/smp"
)

// OpenWorkerPool attempts to power on DE25-Nano secondary CPUs via PSCI
// SMC_CPU_ON with Cortex-A76 performance cores (0x300, 0x200) ordered first.
// While BL31 locks secondary CPU release on cold-proof profiles, Start skips
// denied cores cleanly and returns a Pool with 0 online workers (local CPU 0 fallback).
func OpenWorkerPool() (*smp.Pool, error) {
	if err := InitDevices(); err != nil {
		return nil, err
	}
	if err := arm64map.EnsureUncachedAttribute(profileRAMStart, profileRAMSize); err != nil {
		return nil, err
	}
	pool, err := smp.NewNativePool(PSCI(), psci.ConduitSMC, arm64map.LiveCPUState())
	if err != nil {
		return nil, err
	}
	if _, err := pool.Start(smp.DE25NanoTargets(pool.Primary().MPIDR)); err != nil {
		_ = pool.Shutdown()
		return nil, err
	}
	return pool, nil
}
