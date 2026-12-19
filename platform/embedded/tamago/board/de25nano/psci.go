//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package de25nano

import (
	"context"

	"github.com/fes-system/fes/platform/embedded/tamago/psci"
)

var psciClient = psci.New(psci.SMC())

// PSCI returns the ARM PSCI / SMCCC TRNG client backed by TF-A BL31 SMC #0.
func PSCI() *psci.Client { return psciClient }

// PowerOff requests an orderly SoC power-off via PSCI_SYSTEM_OFF.
func PowerOff() error { return psciClient.SystemOff() }

// Reset requests a cold SoC reboot via PSCI_SYSTEM_RESET.
func Reset() error { return psciClient.SystemReset() }

// Shutdown runs coordinated teardown steps before invoking PSCI reset or power-off.
func Shutdown(ctx context.Context, action psci.PowerAction, cfg psci.ShutdownConfig) error {
	return psci.Shutdown(ctx, psciClient, action, cfg)
}

// EntropySource reports the active entropy backend discovered at boot.
func EntropySource() psci.EntropySource { return psci.HardwareEntropySource() }

// RefreshEntropySource returns the active hardware entropy source, re-probing
// TF-A BL31 once if early initRNG ran before the SDM TRNG became available.
func RefreshEntropySource() psci.EntropySource {
	if src := psci.HardwareEntropySource(); src.IsHardware() {
		return src
	}
	return psci.InitHardwareEntropy(psci.ConduitSMC)
}
