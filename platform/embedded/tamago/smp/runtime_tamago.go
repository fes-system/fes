//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"errors"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/tamago/psci"
)

const workerStackBytes = 16 << 10

// Static no-pointer BSS arenas guarantee identity-mapped physical addresses
// that never move across Go GC cycles.
var (
	workerSlotArena [MaxWorkers*unsafe.Sizeof(workerSlot{}) + 64]byte
	workerStacks    [MaxWorkers][workerStackBytes]byte
)

func alignedWorkerSlots() []*workerSlot {
	base := (uintptr(unsafe.Pointer(&workerSlotArena[0])) + 63) &^ 63
	slots := make([]*workerSlot, MaxWorkers)
	for i := range slots {
		slots[i] = (*workerSlot)(unsafe.Pointer(base + uintptr(i)*unsafe.Sizeof(workerSlot{})))
	}
	return slots
}

type nativeBackend struct {
	client  *psci.Client
	conduit uint64
	mmu     arm64map.CPUState
	primary CPUInfo
	slots   []*workerSlot
	stacks  []uintptr
}

// NewNativePool builds a hardware-backed Pool using PSCI on conduit and
// adopting CPU 0's live EL1 page-table configuration (mmu).
func NewNativePool(client *psci.Client, conduit psci.ConduitKind, mmu arm64map.CPUState) (*Pool, error) {
	if client == nil {
		return nil, errors.New("smp: nil PSCI client")
	}
	var cID uint64
	switch conduit {
	case psci.ConduitSMC:
		cID = conduitSMC
	case psci.ConduitHVC:
		cID = conduitHVC
	default:
		return nil, errors.New("smp: PSCI SMC or HVC conduit required")
	}
	if mmu.EL != 4 || mmu.SCTLR&0x1005 != 0x1005 || mmu.TTBR0 == 0 {
		return nil, errors.New("smp: invalid primary EL1 MMU configuration")
	}

	midr := readMIDR()
	mpidr := readMPIDR()
	imp, part := DecodeMIDR(midr)
	slots := alignedWorkerSlots()
	stacks := make([]uintptr, MaxWorkers)
	for i := range workerStacks {
		end := uintptr(unsafe.Pointer(&workerStacks[i][len(workerStacks[i])-1])) + 1
		stacks[i] = end &^ 15
	}

	b := &nativeBackend{
		client:  client,
		conduit: cID,
		mmu:     mmu,
		primary: CPUInfo{
			MPIDR:       mpidr & mpidrAffMask,
			MIDR:        midr,
			Implementer: imp,
			Part:        part,
			BootEL:      1,
			Online:      true,
		},
		slots:  slots,
		stacks: stacks,
	}
	return NewPool(b)
}

func (b *nativeBackend) Primary() CPUInfo                  { return b.primary }
func (b *nativeBackend) Slots() ([]*workerSlot, []uintptr) { return b.slots, b.stacks }
func (b *nativeBackend) BootConfig() (uint64, uint64, uint64, uint64, uint64, uint64) {
	return b.mmu.TTBR0, b.mmu.TCR, b.mmu.MAIR, b.mmu.SCTLR, uint64(secondaryVectorsAddr()), b.conduit
}
func (b *nativeBackend) EntryPoint() uintptr          { return secondaryEntryAddr() }
func (b *nativeBackend) CleanRange(addr, size uintptr) { cleanCacheRange(addr, size) }
func (b *nativeBackend) CPUOn(targetMPIDR, entryPoint, slotAddr uint64) error {
	return b.client.CPUOn(targetMPIDR, entryPoint, slotAddr)
}
func (b *nativeBackend) AffinityInfo(targetMPIDR uint64) (psci.AffinityState, error) {
	return b.client.AffinityInfo(targetMPIDR, 0)
}
func (b *nativeBackend) SendEvent()        { sendEvent() }
func (b *nativeBackend) WaitEvent()        { waitEvent() }
func (b *nativeBackend) WindowWriteFence() { windowWriteFence() }
func (b *nativeBackend) ExecLocal(k Kernel, arg0, arg1, arg2, arg3 uint64) uint64 {
	if k.Entry != 0 {
		return callKernel(uint64(k.Entry), arg0, arg1, arg2, arg3)
	}
	if k.HostFunc != nil {
		return k.HostFunc(arg0, arg1, arg2, arg3)
	}
	return 0
}
func (b *nativeBackend) Now() time.Time { return time.Now() }

func copyWordsEntry() uintptr
func fill32Entry() uintptr
func rgbaToXRGBEntry() uintptr
func rgbaToXRGBDualEntry() uintptr

func secondaryEntryAddr() uintptr
func secondaryVectorsAddr() uintptr
func readMIDR() uint64
func readMPIDR() uint64
func cleanCacheRange(addr, size uintptr)
func sendEvent()
func waitEvent()
func windowWriteFence()
func callKernel(fn, arg0, arg1, arg2, arg3 uint64) uint64
