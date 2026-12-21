// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import "sync/atomic"

// MaxWorkers is the maximum number of secondary worker CPUs managed by a Pool.
const MaxWorkers = 3

// Worker execution states stored atomically in workerSlot.state.
const (
	StateOffline uint64 = 0
	StateOnline  uint64 = 1
	StateFaulted uint64 = 2
)

// Mailbox commands stored in workerSlot.cmd before incrementing jobSeq.
const (
	cmdNone     uint64 = 0
	cmdRun      uint64 = 1
	cmdShutdown uint64 = 2
)

// PSCI conduit identifiers passed to worker assembly for CPU_OFF shutdown.
const (
	conduitNone uint64 = 0
	conduitSMC  uint64 = 1
	conduitHVC  uint64 = 2
)

// workerSlot is the cache-line-partitioned shared mailbox between CPU 0 and one
// secondary worker CPU. Offsets are fixed by entry_tamago.s and checked by test:
//
//	0x00..0x3f  boot config (CPU 0 writes & cleans to PoC before PSCI_CPU_ON)
//	0x40..0x7f  worker readback (secondary writes MIDR/MPIDR/state/faults)
//	0x80..0xbf  job request (CPU 0 writes args, then release-stores jobSeq + SEV)
//	0xc0..0xff  job completion (worker writes DSB SY + result + release-stores doneSeq + SEV)
type workerSlot struct {
	// Cache line 0: boot configuration
	ttbr0       uint64
	tcr         uint64
	mair        uint64
	sctlr       uint64
	vbar        uint64
	stackTop    uint64
	conduit     uint64
	targetMPIDR uint64

	// Cache line 1: worker state & identity
	state         atomic.Uint64
	midr          uint64
	mpidr         uint64
	bootEL        uint64
	jobsCompleted atomic.Uint64
	faultESR      uint64
	faultELR      uint64
	faultFAR      uint64

	// Cache line 2: job submission
	jobSeq atomic.Uint64
	cmd    uint64
	fn     uint64
	arg0   uint64
	arg1   uint64
	arg2   uint64
	arg3   uint64
	_      uint64

	// Cache line 3: job completion
	doneSeq atomic.Uint64
	result  uint64
	_       [6]uint64
}
