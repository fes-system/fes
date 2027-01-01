//go:build !(tamago && arm64)

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

var hostInputSnapMu sync.RWMutex

func readInputSnapshot() InputSnapshot {
	hostInputSnapMu.RLock()
	snap := appInputSnap
	hostInputSnapMu.RUnlock()
	return snap
}

func appCounterFreqHz() uint64 { return 1_000_000_000 }

func appBuiltinEntry(_ string) AppSlotEntry { return AppSlotEntry{} }

func (s *SlotSession) launchSlotLocked(sid SlotID, _ int, ctrl *AppSlotControl) error {
	stopCh := make(chan struct{})
	s.hostStoppers = append(s.hostStoppers, func() { close(stopCh) })
	routines := append([]string(nil), s.cfgBySlot[sid].Routines...)

	s.hostWG.Add(1)
	go func() {
		defer s.hostWG.Done()
		ctrl.ready.Store(1)
		for ctrl.stopReq.Load() == 0 {
			didWork := false
			for i, name := range routines {
				t0 := uint64(time.Now().UnixNano())
				work := runHostBuiltinStep(name)
				dt := uint64(time.Now().UnixNano()) - t0
				st := &ctrl.stats[i]
				st.Calls.Add(1)
				if work {
					st.WorkSteps.Add(1)
					didWork = true
				}
				st.TotalTicks.Add(dt)
				for {
					prev := st.MaxStepTicks.Load()
					if dt <= prev || st.MaxStepTicks.CompareAndSwap(prev, dt) {
						break
					}
				}
				if ctrl.maxStepTick > 0 && dt > ctrl.maxStepTick {
					st.Overruns.Add(1)
				}
			}
			ctrl.loops.Add(1)
			if !didWork {
				select {
				case <-stopCh:
					break
				case <-time.After(100 * time.Microsecond):
				}
			}
		}
		ctrl.parked.Store(1)
	}()
	return nil
}

func (s *SlotSession) waitSlotStopped(sid SlotID, _ int) error {
	ctrl := &appSlotCtrls[sid]
	for ctrl.parked.Load() == 0 {
		time.Sleep(50 * time.Microsecond)
	}
	return nil
}

// MirrorInputSnapshotToEL0 is a no-op on host builds.
func (s *SlotSession) MirrorInputSnapshotToEL0() {}

func runHostBuiltinStep(name string) bool {
	switch name {
	case BuiltinHDMIHelper:
		req := appHelperMB.reqSeq.Load()
		if req == appHelperMB.doneSeq.Load() {
			return false
		}
		argsAddr := appHelperMB.argsAddr
		if argsAddr != 0 {
			var res uint64
			switch appHelperMB.opKind {
			case cpuHdmiOpCompositeBand:
				res = ExecuteCpuHdmiCompositeBandScalar((*CpuHdmiCompositeBandArgs)(resolveHostPtr(argsAddr)))
			case cpuHdmiOpFullFrame:
				res = ExecuteCpuHdmiCompositeFullFrameScalar((*CpuHdmiCompositeFullFrameArgs)(resolveHostPtr(argsAddr)))
			case cpuHdmiOpCopy:
				res = ExecuteCpuHdmiCopyScalar((*CpuHdmiCopyArgs)(resolveHostPtr(argsAddr)))
			default:
				res = ExecuteCpuHdmiScaleBandScalar((*CpuHdmiScaleBandArgs)(resolveHostPtr(argsAddr)))
			}
			appHelperMB.result = res
		}
		appHelperMB.doneSeq.Store(req)
		return true

	case BuiltinHDMIScanout:
		req := appPrimaryMB.reqSeq.Load()
		if req == appPrimaryMB.doneSeq.Load() {
			return false
		}
		aAddr := appPrimaryMB.bandAAddr
		bAddr := appPrimaryMB.bandBAddr
		opKind := appPrimaryMB.opKind
		helperOn := appPrimaryMB.helperActive != 0 && bAddr != 0
		var helperSeq uint64
		if helperOn {
			helperSeq = appHelperMB.reqSeq.Load() + 1
			appHelperMB.argsAddr = bAddr
			appHelperMB.opKind = opKind
			appHelperMB.reqSeq.Store(helperSeq)
		}
		runOp := func(addr uint64) uint64 {
			if addr == 0 {
				return 0
			}
			switch opKind {
			case cpuHdmiOpCompositeBand:
				return ExecuteCpuHdmiCompositeBandScalar((*CpuHdmiCompositeBandArgs)(resolveHostPtr(addr)))
			case cpuHdmiOpOverlayConvert:
				return ExecuteCpuHdmiOverlayConvertScalar((*CpuHdmiOverlayConvertArgs)(resolveHostPtr(addr)))
			case cpuHdmiOpFullFrame:
				return ExecuteCpuHdmiCompositeFullFrameScalar((*CpuHdmiCompositeFullFrameArgs)(resolveHostPtr(addr)))
			case cpuHdmiOpCopy:
				return ExecuteCpuHdmiCopyScalar((*CpuHdmiCopyArgs)(resolveHostPtr(addr)))
			default:
				return ExecuteCpuHdmiScaleBandScalar((*CpuHdmiScaleBandArgs)(resolveHostPtr(addr)))
			}
		}
		res := runOp(aAddr)
		if helperOn {
			for appHelperMB.doneSeq.Load() != helperSeq {
				time.Sleep(10 * time.Microsecond)
			}
		} else if bAddr != 0 {
			res += runOp(bAddr)
		}
		appPrimaryMB.result = res
		appPrimaryMB.doneSeq.Store(req)
		return true

	case BuiltinUSBInput:
		tail := appInputFeed.tail.Load()
		head := appInputFeed.head.Load()
		if tail == head {
			return false
		}
		hostInputSnapMu.Lock()
		seq := atomic.LoadUint64(&appInputSnap.Seq)
		atomic.StoreUint64(&appInputSnap.Seq, seq+1)
		for tail != head {
			ev := appInputFeed.events[tail%inputFeedCapacity]
			switch ev.kind {
			case inputEventKeyboard:
				appInputSnap.KbdHID = ev.data
				// Ctrl+Alt+Escape (mod Ctrl=0x11, Alt=0x44, usage=0x29).
				if ev.data[0]&0x11 != 0 && ev.data[0]&0x44 != 0 && containsUsage(ev.data[2:], 0x29) {
					appInputSnap.Armed = 0
					appInputSnap.ChordFlags |= InputChordReturn
				}
				// F12 overlay chord (usage=0x45).
				if containsUsage(ev.data[2:], 0x45) {
					appInputSnap.Armed = 0
					appInputSnap.ChordFlags |= InputChordOverlay
				}
			case inputEventPad:
				if ev.padIdx < 4 {
					appInputSnap.PadButtons[ev.padIdx] = ev.buttons
					if ev.padIdx+1 > appInputSnap.PadCount {
						appInputSnap.PadCount = ev.padIdx + 1
					}
				}
			case inputEventArm:
				appInputSnap.Armed = ev.buttons
				if ev.buttons != 0 {
					appInputSnap.ChordFlags = 0
				}
			}
			tail++
		}
		appInputFeed.tail.Store(tail)
		atomic.StoreUint64(&appInputSnap.Seq, seq+2)
		hostInputSnapMu.Unlock()
		return true

	case BuiltinAudioFIFO:
		// Check whether a host-visible buffer is queued (no-op unless attached).
		return false

	default:
		_ = unsafe.Sizeof(0)
		return false
	}
}

func containsUsage(keys []byte, want byte) bool {
	for _, k := range keys {
		if k == want {
			return true
		}
	}
	return false
}
