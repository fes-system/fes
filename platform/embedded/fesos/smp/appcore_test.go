// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestAppCoreStructOffsets(t *testing.T) {
	var c AppSlotControl
	ctrlChecks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"stopReq", unsafe.Offsetof(c.stopReq), 0x00},
		{"mode", unsafe.Offsetof(c.mode), 0x08},
		{"maxStepTick", unsafe.Offsetof(c.maxStepTick), 0x10},
		{"numRoutines", unsafe.Offsetof(c.numRoutines), 0x18},
		{"ready", unsafe.Offsetof(c.ready), 0x20},
		{"parked", unsafe.Offsetof(c.parked), 0x28},
		{"loops", unsafe.Offsetof(c.loops), 0x30},
		{"entries", unsafe.Offsetof(c.entries), 0x40},
		{"stats", unsafe.Offsetof(c.stats), 0x140},
	}
	for _, tc := range ctrlChecks {
		if tc.got != tc.want {
			t.Fatalf("AppSlotControl.%s offset=%#x, want %#x", tc.name, tc.got, tc.want)
		}
	}
	if got := unsafe.Sizeof(AppSlotEntry{}); got != 0x20 {
		t.Fatalf("sizeof(AppSlotEntry)=%#x, want 0x20", got)
	}
	if got := unsafe.Sizeof(AppSlotStats{}); got != 0x40 {
		t.Fatalf("sizeof(AppSlotStats)=%#x, want 0x40", got)
	}

	var f InputFeedRing
	if unsafe.Offsetof(f.head) != 0x00 || unsafe.Offsetof(f.tail) != 0x40 || unsafe.Offsetof(f.events) != 0x80 {
		t.Fatalf("InputFeedRing offsets changed: head=%#x tail=%#x events=%#x",
			unsafe.Offsetof(f.head), unsafe.Offsetof(f.tail), unsafe.Offsetof(f.events))
	}
	if got := unsafe.Sizeof(InputFeedEvent{}); got != 24 {
		t.Fatalf("sizeof(InputFeedEvent)=%d, want 24", got)
	}
	var ev InputFeedEvent
	if unsafe.Offsetof(ev.kind) != 0 || unsafe.Offsetof(ev.padIdx) != 4 ||
		unsafe.Offsetof(ev.buttons) != 8 || unsafe.Offsetof(ev.data) != 16 {
		t.Fatalf("InputFeedEvent layout mismatch")
	}

	var sn InputSnapshot
	if unsafe.Offsetof(sn.Seq) != 0x00 || unsafe.Offsetof(sn.Armed) != 0x08 ||
		unsafe.Offsetof(sn.ChordFlags) != 0x0c || unsafe.Offsetof(sn.PadCount) != 0x10 ||
		unsafe.Offsetof(sn.PadButtons) != 0x18 || unsafe.Offsetof(sn.KbdHID) != 0x58 {
		t.Fatalf("InputSnapshot layout mismatch")
	}

	var hmb CpuHdmiHelperMailbox
	if unsafe.Offsetof(hmb.reqSeq) != 0x00 || unsafe.Offsetof(hmb.argsAddr) != 0x08 ||
		unsafe.Offsetof(hmb.opKind) != 0x10 || unsafe.Offsetof(hmb.doneSeq) != 0x40 ||
		unsafe.Offsetof(hmb.result) != 0x48 {
		t.Fatalf("CpuHdmiHelperMailbox layout mismatch")
	}
	var pmb CpuHdmiPrimaryMailbox
	if unsafe.Offsetof(pmb.reqSeq) != 0x00 || unsafe.Offsetof(pmb.bandAAddr) != 0x08 ||
		unsafe.Offsetof(pmb.bandBAddr) != 0x10 || unsafe.Offsetof(pmb.helperActive) != 0x18 ||
		unsafe.Offsetof(pmb.helperMBAddr) != 0x20 || unsafe.Offsetof(pmb.opKind) != 0x28 ||
		unsafe.Offsetof(pmb.doneSeq) != 0x40 || unsafe.Offsetof(pmb.result) != 0x48 {
		t.Fatalf("CpuHdmiPrimaryMailbox layout mismatch")
	}
}

func TestSlotSessionDefaultAndSingleHDMIAndLeaseSkip(t *testing.T) {
	var localCalls atomic.Int32
	noopKernel := Kernel{
		Name:  "noop",
		Entry: 1,
		HostFunc: func(_, _, _, _ uint64) uint64 {
			localCalls.Add(1)
			return 1
		},
	}
	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{1: noopKernel})
	pool, err := NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := pool.Start(DE25NanoTargets(0)); err != nil || n != 3 {
		t.Fatalf("Start=(%d, %v)", n, err)
	}

	// Default topology leases all 3 slots (perf1=0, perf0=1, eff0=2).
	sess, err := pool.AcquireSlotSession(DefaultTopologyConfig())
	if err != nil {
		t.Fatalf("AcquireSlotSession default: %v", err)
	}
	if !sess.HasHDMIScanout() || !sess.HasHDMIHelper() || !sess.HasUSBInput() || !sess.HasAudioFIFO() {
		t.Fatalf("expected all default routines active")
	}
	if _, err := pool.AcquireSlotSession(DefaultTopologyConfig()); !errors.Is(err, ErrSlotsActive) {
		t.Fatalf("expected ErrSlotsActive, got %v", err)
	}

	// Pool.ParallelBands must skip leased workers and fall back to CPU 0 cleanly without ErrWorkerBusy.
	beforeLocal := localCalls.Load()
	if err := pool.ParallelBands(64, 16, func(y0, y1 int) (Kernel, uint64, uint64, uint64, uint64) {
		return noopKernel, uint64(y0), uint64(y1), 0, 0
	}); err != nil {
		t.Fatalf("ParallelBands with all workers leased: %v", err)
	}
	if localCalls.Load() != beforeLocal+1 {
		t.Fatalf("expected CPU 0 fallback while all workers leased")
	}

	// Feed pad + keyboard + Ctrl+Alt+Escape chord to eff0 usb_input.
	sess.InputFeed().PushPad(0, 0x15)
	sess.InputFeed().PushKeyboard([8]byte{0x00, 0x00, 0x04}) // 'a'
	deadline := time.Now().Add(200 * time.Millisecond)
	var snap InputSnapshot
	for time.Now().Before(deadline) {
		snap = sess.InputSnapshot()
		if snap.PadButtons[0] == 0x15 && snap.KbdHID[2] == 0x04 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if snap.Armed != 1 || snap.PadButtons[0] != 0x15 || snap.KbdHID[2] != 0x04 {
		t.Fatalf("unexpected snapshot before chord: %+v", snap)
	}
	sess.InputFeed().PushKeyboard([8]byte{0x05, 0x00, 0x29}) // LCtrl+LAlt+Esc
	deadline = time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		snap = sess.InputSnapshot()
		if snap.Armed == 0 && snap.ChordFlags&InputChordReturn != 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if snap.Armed != 0 || snap.ChordFlags&InputChordReturn == 0 {
		t.Fatalf("chord did not disarm guest input: %+v", snap)
	}

	// Calling ScaleCpuHdmiBands with nil bandA is safe; real band scaling runs through peer mailbox.
	if err := sess.ScaleCpuHdmiBands(nil, nil); err != nil {
		t.Fatalf("ScaleCpuHdmiBands nil: %v", err)
	}
	if st := sess.Status(); len(st) != 3 {
		t.Fatalf("expected 3 active slot statuses, got %d", len(st))
	}
	if err := sess.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Idempotent Stop.
	if err := sess.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}

	// Single-HDMI override: perf0=off leaves worker 1 unleased.
	single := TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeExclusive, Routines: []string{BuiltinHDMIScanout}},
		Perf0: SlotConfig{Mode: SlotModeOff},
		Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput}, MaxStepUS: 100},
	}
	sess2, err := pool.AcquireSlotSession(single)
	if err != nil {
		t.Fatalf("AcquireSlotSession single: %v", err)
	}
	if !sess2.HasHDMIScanout() || sess2.HasHDMIHelper() || sess2.IsSlotActive(SlotPerf0) {
		t.Fatalf("expected perf0 inactive in single-HDMI override")
	}
	if err := sess2.Stop(); err != nil {
		t.Fatalf("Stop single: %v", err)
	}

	// No-HDMI override returns ErrHDMISlotDisabled.
	offAll := TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeOff},
		Perf0: SlotConfig{Mode: SlotModeOff},
		Eff0:  SlotConfig{Mode: SlotModeOff},
	}
	sess3, err := pool.AcquireSlotSession(offAll)
	if err != nil {
		t.Fatalf("AcquireSlotSession all-off: %v", err)
	}
	if err := sess3.ScaleCpuHdmiBands(&CpuHdmiScaleBandArgs{}, nil); !errors.Is(err, ErrHDMISlotDisabled) {
		t.Fatalf("expected ErrHDMISlotDisabled, got %v", err)
	}
	if err := pool.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	b.wg.Wait()
}
