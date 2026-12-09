// SPDX-License-Identifier: GPL-3.0-or-later

// Package smp manages bare-metal ARM64 secondary worker CPUs booted via PSCI
// alongside TamaGo's single-core Go runtime on CPU 0.
package smp

// ARM MIDR_EL1 implementer and part numbers used to select worker cores.
const (
	ARMImplementer uint8  = 0x41
	PartCortexA53  uint16 = 0xd03
	PartCortexA55  uint16 = 0xd05
	PartCortexA76  uint16 = 0xd0b

	mpidrAffMask uint64 = 0xff00ffffff
)

// CPUInfo describes an online or observed CPU core.
type CPUInfo struct {
	MPIDR       uint64
	MIDR        uint64
	Implementer uint8
	Part        uint16
	BootEL      uint8
	Online      bool
}

// DecodeMIDR extracts the 8-bit implementer and 12-bit primary part number from MIDR_EL1.
func DecodeMIDR(midr uint64) (implementer uint8, part uint16) {
	return uint8((midr >> 24) & 0xff), uint16((midr >> 4) & 0xfff)
}

// IsCortexA76 reports whether midr identifies an ARM Cortex-A76 core (0x41 / 0xD0B).
func IsCortexA76(midr uint64) bool {
	imp, part := DecodeMIDR(midr)
	return imp == ARMImplementer && part == PartCortexA76
}

// IsCortexA55 reports whether midr identifies an ARM Cortex-A55 core (0x41 / 0xD05).
func IsCortexA55(midr uint64) bool {
	imp, part := DecodeMIDR(midr)
	return imp == ARMImplementer && part == PartCortexA55
}

// IsCortexA53 reports whether midr identifies an ARM Cortex-A53 core (0x41 / 0xD03).
func IsCortexA53(midr uint64) bool {
	imp, part := DecodeMIDR(midr)
	return imp == ARMImplementer && part == PartCortexA53
}

// DE25NanoTargets returns the Agilex 5 secondary CPU MPIDR affinities excluding
// the booting primary core, ordered with the Cortex-A76 performance cores first
// (0x300, 0x200) followed by the Cortex-A55 efficiency cores (0x100, 0x000).
func DE25NanoTargets(primaryMPIDR uint64) []uint64 {
	primary := primaryMPIDR & mpidrAffMask
	all := [4]uint64{0x300, 0x200, 0x100, 0x000}
	targets := make([]uint64, 0, len(all)-1)
	for _, aff := range all {
		if aff != primary {
			targets = append(targets, aff)
		}
	}
	return targets
}

// QEMUVirtTargets returns QEMU virt flat Aff0 secondary CPU affinities [0..maxCPUs)
// excluding the booting primary core, bounded to MaxWorkers entries.
func QEMUVirtTargets(primaryMPIDR uint64, maxCPUs int) []uint64 {
	if maxCPUs <= 1 {
		return nil
	}
	if maxCPUs > MaxWorkers+1 {
		maxCPUs = MaxWorkers + 1
	}
	primary := primaryMPIDR & mpidrAffMask
	targets := make([]uint64, 0, maxCPUs-1)
	for cpu := 0; cpu < maxCPUs && len(targets) < MaxWorkers; cpu++ {
		aff := uint64(cpu)
		if aff != primary {
			targets = append(targets, aff)
		}
	}
	return targets
}
