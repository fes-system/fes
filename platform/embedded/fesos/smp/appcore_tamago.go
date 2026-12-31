//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"unsafe"
)

func readInputSnapshot() InputSnapshot {
	for {
		seq1 := atomic.LoadUint64(&appInputSnap.Seq)
		if seq1&1 != 0 {
			runtime.Gosched()
			continue
		}
		snap := appInputSnap
		seq2 := atomic.LoadUint64(&appInputSnap.Seq)
		if seq1 == seq2 {
			return snap
		}
	}
}

func appCounterFreqHz() uint64     { return readCNTFRQ() }
func readCNTFRQ() uint64
func appSlotLoopEntry() uintptr
func appStepHDMIScanoutEntry() uintptr
func appStepHDMIHelperEntry() uintptr
func appStepUSBInputEntry() uintptr
func appStepAudioFIFOEntry() uintptr
func appStepNoopEntry() uintptr

func appBuiltinEntry(name string) AppSlotEntry {
	switch name {
	case BuiltinHDMIScanout:
		return AppSlotEntry{
			StepFn:  uint64(appStepHDMIScanoutEntry()),
			CtxAddr: uint64(uintptr(unsafe.Pointer(&appPrimaryMB))),
		}
	case BuiltinHDMIHelper:
		return AppSlotEntry{
			StepFn:  uint64(appStepHDMIHelperEntry()),
			CtxAddr: uint64(uintptr(unsafe.Pointer(&appHelperMB))),
		}
	case BuiltinUSBInput:
		return AppSlotEntry{
			StepFn:  uint64(appStepUSBInputEntry()),
			CtxAddr: uint64(uintptr(unsafe.Pointer(&appUSBCtx[0]))),
		}
	case BuiltinAudioFIFO:
		return AppSlotEntry{
			StepFn:  uint64(appStepAudioFIFOEntry()),
			CtxAddr: uint64(uintptr(unsafe.Pointer(&appAudioRing))),
		}
	default:
		return AppSlotEntry{
			StepFn: uint64(appStepNoopEntry()),
		}
	}
}

func (s *SlotSession) launchSlotLocked(sid SlotID, wIdx int, ctrl *AppSlotControl) error {
	k := Kernel{Name: "app_slot_" + sid.String(), Entry: appSlotLoopEntry()}
	if err := s.pool.Dispatch(wIdx, k, uint64(uintptr(unsafe.Pointer(ctrl))), 0, 0, 0); err != nil {
		return err
	}
	deadline := s.pool.backend.Now().Add(defaultBootTimeout)
	for ctrl.ready.Load() == 0 {
		if s.pool.slots[wIdx].state.Load() == StateFaulted {
			return fmt.Errorf("smp: app slot %s (worker %d) faulted during start: ESR=%#x ELR=%#x FAR=%#x",
				sid, wIdx, s.pool.slots[wIdx].faultESR, s.pool.slots[wIdx].faultELR, s.pool.slots[wIdx].faultFAR)
		}
		if !s.pool.backend.Now().Before(deadline) {
			return fmt.Errorf("smp: timed out waiting for app slot %s ready", sid)
		}
		runtime.Gosched()
	}
	return nil
}

func (s *SlotSession) waitSlotStopped(_ SlotID, wIdx int) error {
	_, err := s.pool.Wait(wIdx)
	return err
}

// MirrorInputSnapshotToEL0 copies the latest InputSnapshot into the RO EL0t alias page.
func (s *SlotSession) MirrorInputSnapshotToEL0() {
	snap := readInputSnapshot()
	page := appSnapAliasPagePtr()
	*(*InputSnapshot)(unsafe.Pointer(&page[0])) = snap
	cleanCacheRange(uintptr(unsafe.Pointer(&page[0])), unsafe.Sizeof(snap))
}
