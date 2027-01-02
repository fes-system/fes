// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"encoding/binary"
	"errors"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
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
		{"isCustom", unsafe.Offsetof(c.isCustom), 0x340},
		{"slotTTBR0", unsafe.Offsetof(c.slotTTBR0), 0x348},
		{"core0TTBR0", unsafe.Offsetof(c.core0TTBR0), 0x350},
		{"core0VBAR", unsafe.Offsetof(c.core0VBAR), 0x358},
		{"fuseTicks", unsafe.Offsetof(c.fuseTicks), 0x360},
		{"userStackTop", unsafe.Offsetof(c.userStackTop), 0x368},
		{"userTrampRet", unsafe.Offsetof(c.userTrampRet), 0x370},
		{"faulted", unsafe.Offsetof(c.faulted), 0x378},
		{"faultESR", unsafe.Offsetof(c.faultESR), 0x380},
		{"faultELR", unsafe.Offsetof(c.faultELR), 0x388},
		{"faultFAR", unsafe.Offsetof(c.faultFAR), 0x390},
		{"fuseTrips", unsafe.Offsetof(c.fuseTrips), 0x398},
		{"forcedPark", unsafe.Offsetof(c.forcedPark), 0x3a0},
		{"svcLogs", unsafe.Offsetof(c.svcLogs), 0x3a8},
		{"irqCount", unsafe.Offsetof(c.irqCount), 0x3b0},
		{"el1SP", unsafe.Offsetof(c.el1SP), 0x3b8},
		{"el1ReturnPC", unsafe.Offsetof(c.el1ReturnPC), 0x3c0},
		{"el1ReturnStatus", unsafe.Offsetof(c.el1ReturnStatus), 0x3c8},
		{"el0RetVal", unsafe.Offsetof(c.el0RetVal), 0x3d0},
		{"inEL0", unsafe.Offsetof(c.inEL0), 0x3d8},
		{"logRingAddr", unsafe.Offsetof(c.logRingAddr), 0x3e0},
		{"activeRoutineIdx", unsafe.Offsetof(c.activeRoutineIdx), 0x3e8},
		{"activeIsExclusive", unsafe.Offsetof(c.activeIsExclusive), 0x3f0},
		{"curOnIRQ", unsafe.Offsetof(c.curOnIRQ), 0x3f8},
		{"curCtxVA", unsafe.Offsetof(c.curCtxVA), 0x400},
		{"entryIsEL0", unsafe.Offsetof(c.entryIsEL0), 0x408},
		{"entryRetired", unsafe.Offsetof(c.entryRetired), 0x448},
		{"entryIsExclusive", unsafe.Offsetof(c.entryIsExclusive), 0x488},
		{"entryOnIRQ", unsafe.Offsetof(c.entryOnIRQ), 0x4c8},
		{"el1Callee", unsafe.Offsetof(c.el1Callee), 0x508},
		{"stopPagePtr", unsafe.Offsetof(c.stopPagePtr), 0x568},
		{"isPresenter", unsafe.Offsetof(c.isPresenter), 0x570},
		{"svcPresents", unsafe.Offsetof(c.svcPresents), 0x578},
		{"presenterMBAddr", unsafe.Offsetof(c.presenterMBAddr), 0x580},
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

	var prmb AppPresenterMailbox
	if unsafe.Offsetof(prmb.reqSeq) != 0x00 || unsafe.Offsetof(prmb.doneSeq) != 0x08 ||
		unsafe.Offsetof(prmb.slotIndex) != 0x10 || unsafe.Offsetof(prmb.crop960) != 0x18 ||
		unsafe.Offsetof(prmb.backSlot) != 0x20 || unsafe.Offsetof(prmb.cropAllowed) != 0x28 ||
		unsafe.Offsetof(prmb.overlayActive) != 0x30 || unsafe.Offsetof(prmb.result) != 0x38 ||
		unsafe.Offsetof(prmb.l2TableAddr) != 0x40 || unsafe.Offsetof(prmb.slotL2Desc) != 0x48 ||
		unsafe.Offsetof(prmb.hwScanoutSlots) != 0x68 || unsafe.Offsetof(prmb.stagingAddr) != 0x78 ||
		unsafe.Offsetof(prmb.compArgs) != 0x80 || unsafe.Offsetof(prmb.didComposite) != 0xc8 {
		t.Fatalf("AppPresenterMailbox layout mismatch")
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

	// Feed pad + keyboard + Ctrl+Alt+Escape chord to eff0 usb_input and verify SEV wakeups.
	sendEventsBefore := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.sendEvents
	}
	ev0 := sendEventsBefore()
	sess.InputFeed().PushPad(0, 0x15)
	if got := sendEventsBefore(); got != ev0+1 {
		t.Fatalf("PushPad sendEvents=%d, want %d", got, ev0+1)
	}
	sess.InputFeed().PushKeyboard([8]byte{0x00, 0x00, 0x04}) // 'a'
	if got := sendEventsBefore(); got != ev0+2 {
		t.Fatalf("PushKeyboard sendEvents=%d, want %d", got, ev0+2)
	}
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
	evArm := sendEventsBefore()
	sess.InputFeed().SetArmed(true)
	if got := sendEventsBefore(); got != evArm+1 {
		t.Fatalf("SetArmed sendEvents=%d, want %d", got, evArm+1)
	}
	deadline = time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		snap = sess.InputSnapshot()
		if snap.Armed == 1 && snap.ChordFlags == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if snap.Armed != 1 || snap.ChordFlags != 0 {
		t.Fatalf("SetArmed(true) did not re-arm snapshot: %+v", snap)
	}

	// Verify SlotSession overlay conversion and compositing match scalar reference.
	rgba := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	argbSlot := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	argbRef := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	var maskSlot, maskRef [CpuHdmiOutHeight]uint8
	rgba[3*CpuHdmiOutWidth+12] = 0x80332211
	rgba[25*CpuHdmiOutWidth+500] = 0x40ABCDEF
	rgbaPtr := unsafe.Pointer(&rgba[0])
	argbSlotPtr := unsafe.Pointer(&argbSlot[0])
	argbRefPtr := unsafe.Pointer(&argbRef[0])
	maskSlotPtr := unsafe.Pointer(&maskSlot[0])
	maskRefPtr := unsafe.Pointer(&maskRef[0])
	var sumRef [4]uint32
	sumRefPtr := unsafe.Pointer(&sumRef[0])
	RegisterCpuHdmiHostBuffer(rgbaPtr, uintptr(len(rgba))*4)
	RegisterCpuHdmiHostBuffer(argbSlotPtr, uintptr(len(argbSlot))*4)
	RegisterCpuHdmiHostBuffer(argbRefPtr, uintptr(len(argbRef))*4)
	RegisterCpuHdmiHostBuffer(maskSlotPtr, uintptr(len(maskSlot)))
	RegisterCpuHdmiHostBuffer(maskRefPtr, uintptr(len(maskRef)))
	RegisterCpuHdmiHostBuffer(sumRefPtr, unsafe.Sizeof(sumRef))
	defer func() {
		UnregisterCpuHdmiHostBuffer(rgbaPtr)
		UnregisterCpuHdmiHostBuffer(argbSlotPtr)
		UnregisterCpuHdmiHostBuffer(argbRefPtr)
		UnregisterCpuHdmiHostBuffer(maskSlotPtr)
		UnregisterCpuHdmiHostBuffer(maskRefPtr)
		UnregisterCpuHdmiHostBuffer(sumRefPtr)
	}()
	lSlot, rSlot, cSlot, err := sess.ConvertRGBAToPremultARGB(uintptr(rgbaPtr), CpuHdmiOutWidth*4, uintptr(argbSlotPtr), CpuHdmiOutWidth*4, &maskSlot)
	if err != nil {
		t.Fatalf("ConvertRGBAToPremultARGB: %v", err)
	}
	convRef := CpuHdmiOverlayConvertArgs{
		Src:        uint64(uintptr(rgbaPtr)),
		Dst:        uint64(uintptr(argbRefPtr)),
		SrcStride:  CpuHdmiOutWidth * 4,
		DstStride:  CpuHdmiOutWidth * 4,
		RowMaskOut: uint64(uintptr(maskRefPtr)),
		SummaryOut: uint64(uintptr(sumRefPtr)),
		Width:      CpuHdmiOutWidth,
		Height:     CpuHdmiOutHeight,
	}
	registerCpuHdmiHostValue(unsafe.Pointer(&convRef), unsafe.Sizeof(convRef))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&convRef))
	ExecuteCpuHdmiOverlayConvertScalar(&convRef)
	if lSlot != (sumRef[0] != 0) || rSlot != (sumRef[1] != 0) || cSlot != (sumRef[2] != 0) || maskSlot != maskRef {
		t.Fatalf("slot overlay convert summary/mask mismatch")
	}
	if argbSlot[3*CpuHdmiOutWidth+12] != argbRef[3*CpuHdmiOutWidth+12] ||
		argbSlot[25*CpuHdmiOutWidth+500] != argbRef[25*CpuHdmiOutWidth+500] {
		t.Fatalf("slot overlay convert pixel mismatch")
	}

	game := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dstSlot := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dstRef := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	game[160] = 0x006060a0
	gamePtr := unsafe.Pointer(&game[0])
	dstSlotPtr := unsafe.Pointer(&dstSlot[0])
	dstRefPtr := unsafe.Pointer(&dstRef[0])
	RegisterCpuHdmiHostBuffer(gamePtr, uintptr(len(game))*4)
	RegisterCpuHdmiHostBuffer(dstSlotPtr, uintptr(len(dstSlot))*4)
	RegisterCpuHdmiHostBuffer(dstRefPtr, uintptr(len(dstRef))*4)
	defer func() {
		UnregisterCpuHdmiHostBuffer(gamePtr)
		UnregisterCpuHdmiHostBuffer(dstSlotPtr)
		UnregisterCpuHdmiHostBuffer(dstRefPtr)
	}()
	// Re-register maskSlotPtr because ConvertRGBAToPremultARGB unregisters rowMask on return.
	RegisterCpuHdmiHostBuffer(maskSlotPtr, uintptr(len(maskSlot)))
	compArgs := CpuHdmiCompositeBandArgs{
		Game:               uint64(uintptr(gamePtr)),
		Overlay:            uint64(uintptr(argbSlotPtr)),
		Dst:                uint64(uintptr(dstSlotPtr)),
		RowMask:            uint64(uintptr(maskSlotPtr)),
		GameStrideWords:    CpuHdmiOutWidth,
		OverlayStrideWords: CpuHdmiOutWidth,
		DstStrideWords:     CpuHdmiOutWidth,
		DstXOffset:         160,
		OyBegin:            0,
		OyEnd:              CpuHdmiOutHeight,
		Flags:              CpuHdmiCompositeDoPillarboxes | CpuHdmiCompositeLeftNonEmpty | CpuHdmiCompositeRightNonEmpty,
	}
	if err := sess.CompositeOverlayBand(&compArgs); err != nil {
		t.Fatalf("CompositeOverlayBand: %v", err)
	}
	compRef := compArgs
	compRef.Dst = uint64(uintptr(dstRefPtr))
	registerCpuHdmiHostValue(unsafe.Pointer(&compRef), unsafe.Sizeof(compRef))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&compRef))
	ExecuteCpuHdmiCompositeBandScalar(&compRef)
	if dstSlot[160] != dstRef[160] || dstSlot[3*CpuHdmiOutWidth+12] != dstRef[3*CpuHdmiOutWidth+12] {
		t.Fatalf("slot composite mismatch: slot=%#x ref=%#x", dstSlot[160], dstRef[160])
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

type fakeHostPresenterBackend struct {
	back uint8
	seq  uint32
}

func (b *fakeHostPresenterBackend) BackSlot() (uint8, error) { return b.back, nil }
func (b *fakeHostPresenterBackend) PublishScanoutSlot(slot uint8) (uint32, error) {
	b.back = slot ^ 1
	b.seq++
	return b.seq, nil
}
func (b *fakeHostPresenterBackend) SetScanoutCrop(bool) error { return nil }
func (b *fakeHostPresenterBackend) OrderStores()              {}

func TestCustomPresenterOverlayAndCapture(t *testing.T) {
	k := KernelCpuHdmiCompositeFullFrame()
	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(k.Entry): k,
	})
	pool, err := NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = pool.Shutdown()
		b.wg.Wait()
	}()
	if n, err := pool.Start(DE25NanoTargets(0)); err != nil || n != 3 {
		t.Fatalf("Start=(%d, %v)", n, err)
	}

	slot0 := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	slot1 := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	ovBuf := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	for i := range slot0 {
		slot0[i] = 0x00102030
	}
	ovBuf[0] = 0xFF0000FF // opaque blue at (0,0)
	ovBuf[CpuHdmiOutWidth+CpuHdmiPictureLeft+5] = 0x80800000
	pinSlice(t, slot0)
	pinSlice(t, slot1)
	pinSlice(t, ovBuf)

	pres := &fakeHostPresenterBackend{back: 1}
	sess := &SlotSession{
		pool:              pool,
		isPresenter:       true,
		presenterBackend:  pres,
		presenterSlots:    [2]uintptr{uintptr(unsafe.Pointer(&slot0[0])), uintptr(unsafe.Pointer(&slot1[0]))},
		presenterDispSlot: 0,
		presenterDispSeq:  1,
		presenterCropOK:   true,
	}
	appPresenterMB = AppPresenterMailbox{
		stagingAddr: uint64(uintptr(unsafe.Pointer(&appPresenterStagingSlice()[0]))),
	}
	appPresenterMB.backSlot.Store(1)

	ov := &AppPresenterOverlay{
		Pixels:         uintptr(unsafe.Pointer(&ovBuf[0])),
		StrideWords:    CpuHdmiOutWidth,
		LeftNonEmpty:   true,
		CenterNonEmpty: true,
		Focused:        true,
		PictureWidth:   CpuHdmiOutWidth,
		PictureHeight:  CpuHdmiOutHeight,
	}
	ov.RowCenterNonEmpty[1] = 1
	if err := sess.SetPresenterOverlay(ov); err != nil {
		t.Fatalf("SetPresenterOverlay: %v", err)
	}

	raw, err := sess.CapturePresenterFrame("raw")
	if err != nil {
		t.Fatalf("CapturePresenterFrame(raw): %v", err)
	}
	disp, err := sess.CapturePresenterFrame("display")
	if err != nil {
		t.Fatalf("CapturePresenterFrame(display): %v", err)
	}
	wantBlend := kernels.CompositeOverlayPixelScalar(0x00102030, 0x80800000)
	off165 := (CpuHdmiOutWidth + CpuHdmiPictureLeft + 5) * 3
	if raw.RGB24[0] != 0x10 || raw.RGB24[1] != 0x20 || raw.RGB24[2] != 0x30 ||
		raw.RGB24[off165+0] != 0x10 || raw.RGB24[off165+1] != 0x20 || raw.RGB24[off165+2] != 0x30 {
		t.Fatalf("raw leaked overlay: raw0=(%x,%x,%x) raw165=(%x,%x,%x)",
			raw.RGB24[0], raw.RGB24[1], raw.RGB24[2],
			raw.RGB24[off165+0], raw.RGB24[off165+1], raw.RGB24[off165+2])
	}
	if disp.RGB24[0] != 0x00 || disp.RGB24[1] != 0x00 || disp.RGB24[2] != 0xFF ||
		disp.RGB24[off165+0] != byte(wantBlend>>16) ||
		disp.RGB24[off165+1] != byte(wantBlend>>8) ||
		disp.RGB24[off165+2] != byte(wantBlend) {
		t.Fatalf("display composite mismatch: disp0=(%x,%x,%x) disp165=(%x,%x,%x) want=%#x",
			disp.RGB24[0], disp.RGB24[1], disp.RGB24[2],
			disp.RGB24[off165+0], disp.RGB24[off165+1], disp.RGB24[off165+2], wantBlend)
	}

	// Capture slot fallback takes priority for source="raw" when committed.
	capSlot := make([]byte, appCaptureSlotBytes)
	capWords := unsafe.Slice((*uint32)(unsafe.Pointer(&capSlot[0])), appCaptureSlotBytes/4)
	capWords[0] = 0x00AABBCC // BGRX -> RGB (0xAA,0xBB,0xCC)
	capWords[presenterCapTrailerOff/4+0] = 7
	capWords[presenterCapTrailerOff/4+1] = (1 << 16) | 1 // 1x1
	capWords[presenterCapTrailerOff/4+4] = presenterCapMagicBGRX
	pinSlice(t, capSlot)
	sess.presenterCaptures[0] = uintptr(unsafe.Pointer(&capSlot[0]))
	rawCap, err := sess.CapturePresenterFrame("raw")
	if err != nil {
		t.Fatalf("CapturePresenterFrame(raw cap): %v", err)
	}
	if rawCap.Width != 1 || rawCap.Height != 1 || rawCap.CaptureFormat != "fvc1" ||
		rawCap.Sequence != 7 || rawCap.RGB24[0] != 0xAA || rawCap.RGB24[1] != 0xBB || rawCap.RGB24[2] != 0xCC {
		t.Fatalf("unexpected raw capture slot frame: %+v", rawCap)
	}

	// Verify Stop() zeroes jitBacking and bumps JITTeardownCount().
	td0 := JITTeardownCount()
	jb := make([]byte, 4096)
	jb[0] = 0xAA
	sess.jitBacking = jb
	if err := sess.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if JITTeardownCount() != td0+1 || jb[0] != 0 {
		t.Fatalf("JIT teardown failed: count=%d want=%d jb[0]=%#x", JITTeardownCount(), td0+1, jb[0])
	}
}

func TestDecodePresenterTouchBottomRect(t *testing.T) {
	shared := make([]byte, 0x420)
	if _, _, _, _, ok := DecodePresenterTouchBottomRect(shared); ok {
		t.Fatal("expected zeroed shared arena to return ok=false")
	}
	rec := shared[presenterTouchRectOffset : presenterTouchRectOffset+presenterTouchRectBytes]
	// Valid seqlocked Top-Focus bottom LCD: {864, 216, 384, 288}
	binary.LittleEndian.PutUint32(rec[0:4], presenterTouchRectMagic)
	binary.LittleEndian.PutUint32(rec[4:8], 2)
	binary.LittleEndian.PutUint16(rec[8:10], 864)
	binary.LittleEndian.PutUint16(rec[10:12], 216)
	binary.LittleEndian.PutUint16(rec[12:14], 384)
	binary.LittleEndian.PutUint16(rec[14:16], 288)
	x, y, w, h, ok := DecodePresenterTouchBottomRect(shared)
	if !ok || x != 864 || y != 216 || w != 384 || h != 288 {
		t.Fatalf("valid rect got (%d,%d,%d,%d,%v)", x, y, w, h, ok)
	}
	// Odd seq (update in flight) must be rejected.
	binary.LittleEndian.PutUint32(rec[4:8], 3)
	if _, _, _, _, ok := DecodePresenterTouchBottomRect(shared); ok {
		t.Fatal("expected odd-seq rect rejected")
	}
	// Out-of-bounds rect (>1280x720) must be rejected.
	binary.LittleEndian.PutUint32(rec[4:8], 4)
	binary.LittleEndian.PutUint16(rec[12:14], 500)
	if _, _, _, _, ok := DecodePresenterTouchBottomRect(shared); ok {
		t.Fatal("expected out-of-bounds rect rejected")
	}
	// Default fallback on SlotSession when shared rect is absent/invalid.
	orig := appActiveSharedSlice
	appActiveSharedSlice = nil
	defer func() { appActiveSharedSlice = orig }()
	sess := &SlotSession{isPresenter: true}
	x, y, w, h, ok = sess.PresenterTouchBottomRect()
	if !ok || x != 400 || y != 360 || w != 480 || h != 360 {
		t.Fatalf("fallback rect got (%d,%d,%d,%d,%v), want (400,360,480,360,true)", x, y, w, h, ok)
	}
}
