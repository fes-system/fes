//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/sources/software/appcore"
)

// AppCoreSelfTestResult reports the 6-case on-silicon EL0t verification summary.
type AppCoreSelfTestResult struct {
	CasesPassed int
	DurationUS  uint64
}

func selftestLoadImm64(rd uint32, val uint64) []uint32 {
	out := []uint32{0xd2800000 | (uint32(uint16(val)) << 5) | (rd & 31)}
	for hw := uint32(1); hw < 4; hw++ {
		if part := uint16(val >> (hw * 16)); part != 0 {
			out = append(out, 0xf2800000|(hw<<21)|(uint32(part)<<5)|(rd&31))
		}
	}
	return out
}

func selftestLDRX(rt, rn, off uint32) uint32 {
	return 0xf9400000 | ((off / 8) << 10) | ((rn & 31) << 5) | (rt & 31)
}

func selftestSTRX(rt, rn, off uint32) uint32 {
	return 0xf9000000 | ((off / 8) << 10) | ((rn & 31) << 5) | (rt & 31)
}

func selftestSTRW(rt, rn, off uint32) uint32 {
	return 0xb9000000 | ((off / 4) << 10) | ((rn & 31) << 5) | (rt & 31)
}

func selftestMRSCNTPCT(rd uint32) uint32 {
	return 0xd53be020 | (rd & 31)
}

// SelfTestAppCoreOnHardware verifies all 10 Phase-2 + Phase-3 EL0t sandbox guarantees on
// real secondary cores (QEMU virt and Agilex 5 DE25-Nano):
//  1. Negative ELF admission (W^X, PT_INTERP, DT_NEEDED, SHN_UNDEF, bad reloc, text write, missing export).
//  2. Valid perf0 (exclusive) + eff0 (pipeline with usb_input + custom step) checking
//     CNTPCT_EL0, shared_mem exchange, SVC #1 log_utf8, and MediaRing round-trip.
//  3. EL0t W^X write to .text trapped & retired cleanly.
//  4. EL0t wild-pointer read of Core 0 Go RAM trapped (AP[1]=0) & retired cleanly.
//  5. 2 ms CNTP_TVAL_EL0 fuse preempting a hung step() while usb_input still detects Ctrl+Alt+Esc.
//  6. 5 ms GIC SGI 1 force-park preempting a hung exclusive run() and returning worker online.
//  7. Dual-alias W^X JIT codegen/publish/execute on perf0, jit_rx==NULL on eff0, teardown zeroing + IC IALLUIS.
//  8. Negative W^X JIT traps: write jit_rx, exec jit_rw (UXN=1), exec jit_rx on non-exec slot eff0.
//  9. Custom perf1 presenter zero-copy flip + front-slot write revocation fault without corrupting display.
// 10. Custom perf1 presenter active OverlayView NEON compositing, crop_960 rejection, raw vs display isolation.
// 11. Tier B coherent arena (0x3900_0000, 256 KiB): cross-core LDAXR+WFE wakeup latency, UXN=1 fault, teardown zeroing.
func SelfTestAppCoreOnHardware(pool *Pool, g *gic.Controller) (AppCoreSelfTestResult, error) {
	if pool == nil || pool.OnlineCount() < 2 {
		return AppCoreSelfTestResult{}, errors.New("appcore selftest: requires >= 2 online workers")
	}
	if g == nil {
		return AppCoreSelfTestResult{}, errors.New("appcore selftest: nil GIC controller")
	}
	t0 := time.Now()
	passed := 0

	// Case 1: Negative ELF admission checks.
	neg := []appcore.FixtureOptions{
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, MakeWX: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, AddInterp: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, AddNeeded: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, AddUndef: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, BadReloc: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, TextWrite: true},
		{Routines: []appcore.FixtureRoutineSpec{{Name: "bad", Step: []uint32{appcore.InsnRet0, appcore.InsnRET}}}, DropExport: true},
	}
	for i, opt := range neg {
		if _, err := appcore.ValidateELF(appcore.BuildTestELF(opt)); err == nil {
			return AppCoreSelfTestResult{}, fmt.Errorf("case1[%d]: invalid ELF admitted", i)
		}
	}
	passed++

	// Case 2: Valid perf0 exclusive + eff0 pipeline (usb_input + custom step):
	// custom step writes CNTPCT_EL0 and magic 0x46455332 ("FES2") into shared_mem+0x400,
	// posts a MediaRing request, and calls host->log_utf8.
	sharedMagicOff := uint32(0x400)
	stepOK := []uint32{}
	// x0 = ctxVA. Save x19 = x0, x30 on stack.
	stepOK = append(stepOK,
		0xa9bf7bf3, // stp x19, x30, [sp, #-16]!
		0xaa0003f3, // mov x19, x0
		selftestMRSCNTPCT(9),
		selftestLDRX(10, 19, 0x28), // x10 = shared_mem (0x3300_0000)
		selftestSTRX(9, 10, sharedMagicOff+8),
	)
	stepOK = append(stepOK, selftestLoadImm64(11, 0x46455332)...)
	stepOK = append(stepOK, selftestSTRW(11, 10, sharedMagicOff))
	// Submit 1 MediaReq on stack if shared_mem[0x410] == 0 (one-shot).
	stepOK = append(stepOK,
		0xb944114c, // ldr w12, [x10, #0x410]
		0x3500036c, // cbnz w12, skip (+0x6c = 27 insns — computed below)
	)
	skipIdx := len(stepOK) - 1
	stepOK = append(stepOK,
		0x5280002c, // mov w12, #1
		0xb904114c, // str w12, [x10, #0x410]
		0xd10083ff, // sub sp, sp, #32
		0xa9007fff, // stp xzr, xzr, [sp]
		0xa9017fff, // stp xzr, xzr, [sp, #16]
		0x5280002c, // mov w12, #1 (op=READ)
		0xb90007ec, // str w12, [sp, #4]
		0xd2800f4c, // mov x12, #0x7a
		0xf9000fec, // str x12, [sp, #24] (tag = 0x7a)
		0x910003e0, // mov x0, sp
		selftestLDRX(12, 19, 0xc0), // x12 = ctx->host
		selftestLDRX(12, 12, 0x18), // x12 = host->media_try_submit
		0xd63f0180,                      // blr x12
		0x910083ff,                      // add sp, sp, #32
	)
	// Patch skip branch offset.
	skipDelta := len(stepOK) - skipIdx
	stepOK[skipIdx] = 0x35000000 | (uint32(skipDelta) << 5) | 12
	// Call host->log_utf8("OK", 2) only if shared_mem[0x414] == 0.
	stepOK = append(stepOK,
		0xb944154c, // ldr w12, [x10, #0x414]
		0x3500000c, // cbnz w12, log_skip
	)
	logSkipIdx := len(stepOK) - 1
	stepOK = append(stepOK,
		0x5280002c, // mov w12, #1
		0xb904154c, // str w12, [x10, #0x414]
		0xd10043ff, // sub sp, sp, #16
		0x528969ec, // mov w12, #0x4b4f ("OK")
		0xb90003ec, // str w12, [sp]
		0x910003e0, // mov x0, sp
		0x52800041, // mov w1, #2
		selftestLDRX(12, 19, 0xc0), // x12 = ctx->host
		selftestLDRX(12, 12, 0x28), // x12 = host->log_utf8
		0xd63f0180,                      // blr x12
		0x910043ff,                      // add sp, sp, #16
	)
	logSkipDelta := len(stepOK) - logSkipIdx
	stepOK[logSkipIdx] = 0x35000000 | (uint32(logSkipDelta) << 5) | 12
	stepOK = append(stepOK,
		0xa8c17bf3, // ldp x19, x30, [sp], #16
		0x52800020, // mov w0, #1 (idle after step)
		appcore.InsnRET,
	)

	// perf0 exclusive run(): write 0x50305255 ("P0RU") into shared_mem+0x420 and return cleanly.
	runP0 := []uint32{selftestLDRX(10, 0, 0x28)}
	runP0 = append(runP0, selftestLoadImm64(11, 0x50305255)...)
	runP0 = append(runP0, selftestSTRW(11, 10, 0x420), appcore.InsnRET)

	elf2 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{
			{Name: "p0_ok", Run: runP0},
			{Name: "e0_ok", Step: stepOK},
		},
	})
	_ = appLogRing.ReadAll()
	sess2, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:        SlotConfig{Mode: SlotModeOff},
		Perf0:        SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:p0_ok"}},
		Eff0:         SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput, "custom:e0_ok"}, MaxStepUS: 100},
		AppCoreELF:   elf2,
		ScratchBytes: 64 << 10,
		SharedBytes:  64 << 10,
		GIC:          g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case2 acquire: %w", err)
	}
	mediaSeen := false
	logStr := ""
	deadline := time.Now().Add(250 * time.Millisecond)
	shared := appSharedArenaSlice()
	for time.Now().Before(deadline) {
		sess2.PollMediaRing(func(req appcore.MediaReq, _ []byte) (int32, uint32) {
			if req.Tag == 0x7a {
				mediaSeen = true
			}
			return 0, 0
		})
		if chunk := sess2.DrainAppCoreLog(); chunk != "" {
			logStr += chunk
		}
		if binary.LittleEndian.Uint32(shared[0x400:0x404]) == 0x46455332 &&
			binary.LittleEndian.Uint32(shared[0x420:0x424]) == 0x50305255 &&
			binary.LittleEndian.Uint64(shared[0x408:0x410]) != 0 &&
			mediaSeen && logStr == "OK" {
			break
		}
		runtime.Gosched()
	}
	logStr += sess2.DrainAppCoreLog()
	_ = sess2.Stop()
	if binary.LittleEndian.Uint32(shared[0x400:0x404]) != 0x46455332 ||
		binary.LittleEndian.Uint32(shared[0x420:0x424]) != 0x50305255 ||
		!mediaSeen || logStr != "OK" {
		return AppCoreSelfTestResult{}, fmt.Errorf("case2 failed: e0=%#x p0=%#x media=%v log=%q",
			binary.LittleEndian.Uint32(shared[0x400:0x404]),
			binary.LittleEndian.Uint32(shared[0x420:0x424]), mediaSeen, logStr)
	}
	passed++

	// Case 3: W^X write to .text (0x3002_0000) must fault & retire cleanly without halting core.
	wxWrite := append(selftestLoadImm64(9, appVAELFBase), selftestSTRW(9, 9, 0), appcore.InsnRet0, appcore.InsnRET)
	elf3 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "wx_write", Step: wxWrite}},
	})
	sess3, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeOff},
		Perf0: SlotConfig{Mode: SlotModeOff},
		Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput, "custom:wx_write"}, MaxStepUS: 100},
		AppCoreELF: elf3, ScratchBytes: 64 << 10, SharedBytes: 64 << 10, GIC: g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case3 acquire: %w", err)
	}
	fault3 := waitSlotFaulted(sess3, SlotEff0, 200*time.Millisecond)
	_ = sess3.Stop()
	if !fault3 {
		return AppCoreSelfTestResult{}, errors.New("case3: EL0t W^X write to .text did not fault")
	}
	passed++

	// Case 4: Wild pointer read of Core 0 Go RAM (AP[1]=0) must fault & retire cleanly.
	var sentinel uint64 = 0xdeadbeefcafebabe
	goAddr := uint64(uintptr(unsafe.Pointer(&sentinel)))
	ramRead := append(selftestLoadImm64(9, goAddr), selftestLDRX(10, 9, 0), appcore.InsnRet0, appcore.InsnRET)
	elf4 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "ram_read", Step: ramRead}},
	})
	sess4, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeOff},
		Perf0: SlotConfig{Mode: SlotModeOff},
		Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput, "custom:ram_read"}, MaxStepUS: 100},
		AppCoreELF: elf4, ScratchBytes: 64 << 10, SharedBytes: 64 << 10, GIC: g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case4 acquire: %w", err)
	}
	fault4 := waitSlotFaulted(sess4, SlotEff0, 200*time.Millisecond)
	_ = sess4.Stop()
	runtime.KeepAlive(&sentinel)
	if !fault4 {
		return AppCoreSelfTestResult{}, errors.New("case4: EL0t read of Core 0 Go RAM did not fault")
	}
	passed++

	// Case 5: 2 ms CNTP_TVAL_EL0 fuse preempts hung step() while usb_input still catches Ctrl+Alt+Esc.
	elf5 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "hung_step", Step: []uint32{appcore.InsnLoop}}},
	})
	sess5, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeOff},
		Perf0: SlotConfig{Mode: SlotModeOff},
		Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{BuiltinUSBInput, "custom:hung_step"}, MaxStepUS: 100},
		AppCoreELF: elf5, ScratchBytes: 64 << 10, SharedBytes: 64 << 10, GIC: g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case5 acquire: %w", err)
	}
	tripped := waitSlotFuse(sess5, SlotEff0, 200*time.Millisecond)
	sess5.InputFeed().PushKeyboard([8]byte{0x05, 0x00, 0x29}) // Ctrl+Alt+Esc
	chordOK := false
	deadline = time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		sn := sess5.InputSnapshot()
		if sn.Armed == 0 && sn.ChordFlags&InputChordReturn != 0 {
			chordOK = true
			break
		}
		runtime.Gosched()
	}
	_ = sess5.Stop()
	if !tripped || !chordOK {
		return AppCoreSelfTestResult{}, fmt.Errorf("case5 failed: fuseTripped=%v chordOK=%v", tripped, chordOK)
	}
	passed++

	// Case 6: 5 ms GIC SGI 1 force-park preempts hung exclusive run() and returns worker cleanly.
	elf6 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "hung_run", Run: []uint32{appcore.InsnLoop}}},
	})
	sess6, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1: SlotConfig{Mode: SlotModeOff},
		Perf0: SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:hung_run"}},
		Eff0:  SlotConfig{Mode: SlotModeOff},
		AppCoreELF: elf6, ScratchBytes: 64 << 10, SharedBytes: 64 << 10, GIC: g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case6 acquire: %w", err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := sess6.Stop(); err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case6 Stop: %w", err)
	}
	forced := appSlotCtrls[SlotPerf0].forcedPark.Load() != 0
	if !forced {
		return AppCoreSelfTestResult{}, errors.New("case6: hung run() was not force-parked via SGI 1")
	}
	passed++

	// Case 7: Opt-in dual-alias W^X JIT execution on perf0, jit_rx==NULL on eff0,
	// and teardown zeroing + IC IALLUIS on Stop().
	var jitRun []uint32
	jitRun = append(jitRun,
		0xa9bf7bf3,                 // stp x19, x30, [sp, #-16]!
		0xaa0003f3,                 // mov x19, x0
		selftestLDRX(9, 19, 0x58),  // x9 = ctx->jit_rw
		selftestLDRX(10, 19, 0x60), // x10 = ctx->jit_rx
		selftestLDRX(11, 19, 0x28), // x11 = ctx->shared_mem
		selftestSTRX(10, 11, 0x438),
	)
	jitRun = append(jitRun, selftestLoadImm64(12, 0x11008c00)...) // ADD W0, W0, #35
	jitRun = append(jitRun, selftestSTRW(12, 9, 0))
	jitRun = append(jitRun, selftestLoadImm64(12, 0xd65f03c0)...) // RET
	jitRun = append(jitRun, selftestSTRW(12, 9, 4))
	jitRun = append(jitRun,
		0xd50b7b29, // DC CVAU, X9
		0xd5033b9f, // DSB ISH
		0xd50b752a, // IC IVAU, X10
		0xd5033b9f, // DSB ISH
		0xd5033fdf, // ISB
		0x528000e0, // mov w0, #7
		0xd63f0140, // blr x10 -> w0 = 42
		selftestLDRX(11, 19, 0x28),
		selftestSTRW(0, 11, 0x430),
		0xa8c17bf3, // ldp x19, x30, [sp], #16
		appcore.InsnRET,
	)
	effNoExec := []uint32{
		selftestLDRX(9, 0, 0x58),   // jit_rw
		selftestLDRX(10, 0, 0x60),  // jit_rx (must be NULL on eff0)
		selftestLDRX(11, 0, 0x28),  // shared_mem
		selftestSTRX(9, 11, 0x448), // save jit_rw
		selftestSTRX(10, 11, 0x450),
		0x5280002c, // mov w12, #1
		selftestSTRW(12, 11, 0x440),
		0x52800020, // idle
		appcore.InsnRET,
	}
	elf7 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{
			{Name: "jit_ok", Run: jitRun},
			{Name: "jit_noexec", Step: effNoExec},
		},
	})
	tdBefore := JITTeardownCount()
	sess7, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:        SlotConfig{Mode: SlotModeOff},
		Perf0:        SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:jit_ok"}},
		Eff0:         SlotConfig{Mode: SlotModePipeline, Routines: []string{"custom:jit_noexec"}, MaxStepUS: 100},
		AppCoreELF:   elf7,
		ScratchBytes: 64 << 10,
		SharedBytes:  64 << 10,
		JITBytes:     64 << 10,
		JITExecSlots: [SlotCount]bool{SlotPerf0: true},
		GIC:          g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case7 acquire: %w", err)
	}
	shared7 := appSharedArenaSlice()
	deadline = time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if binary.LittleEndian.Uint32(shared7[0x430:0x434]) == 42 &&
			binary.LittleEndian.Uint32(shared7[0x440:0x444]) == 1 {
			break
		}
		runtime.Gosched()
	}
	gotVal := binary.LittleEndian.Uint32(shared7[0x430:0x434])
	gotRX := binary.LittleEndian.Uint64(shared7[0x438:0x440])
	effRW := binary.LittleEndian.Uint64(shared7[0x448:0x450])
	effRX := binary.LittleEndian.Uint64(shared7[0x450:0x458])
	effDone := binary.LittleEndian.Uint32(shared7[0x440:0x444])
	jitCopy := sess7.jitBacking
	if err := sess7.Stop(); err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case7 Stop: %w", err)
	}
	jitZeroed := true
	for i := 0; i < 64 && i < len(jitCopy); i++ {
		if jitCopy[i] != 0 {
			jitZeroed = false
			break
		}
	}
	if gotVal != 42 || gotRX != appVAJITRX || effDone != 1 || effRW != appVAJITRW || effRX != 0 ||
		!jitZeroed || JITTeardownCount() <= tdBefore {
		return AppCoreSelfTestResult{}, fmt.Errorf(
			"case7 failed: val=%d p0rx=%#x effDone=%d effRW=%#x effRX=%#x zeroed=%v td=%d->%d",
			gotVal, gotRX, effDone, effRW, effRX, jitZeroed, tdBefore, JITTeardownCount())
	}
	passed++

	// Case 8: Strict W^X JIT negative traps:
	// (a) write jit_rx on perf0, (b) exec jit_rw (UXN=1) on perf0, (c) exec jit_rx on non-exec eff0.
	jitWriteRX := []uint32{
		selftestLDRX(9, 0, 0x60),
		selftestSTRW(9, 9, 0),
		appcore.InsnRET,
	}
	jitExecRW := []uint32{
		0xa9bf7bf3,
		selftestLDRX(9, 0, 0x58),
		0xd63f0120, // blr x9 (UXN=1 fault)
		0xa8c17bf3,
		appcore.InsnRET,
	}
	effExecRX := append([]uint32{0xa9bf7bf3}, selftestLoadImm64(9, appVAJITRX)...)
	effExecRX = append(effExecRX, 0xd63f0120, 0xa8c17bf3, appcore.InsnRet0, appcore.InsnRET)
	elf8 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{
			{Name: "w_rx", Run: jitWriteRX},
			{Name: "x_rw", Run: jitExecRW},
			{Name: "e_xrx", Step: effExecRX},
		},
	})
	for i, tc := range []struct {
		slot SlotID
		cfg  TopologyConfig
	}{
		{SlotPerf0, TopologyConfig{
			Perf1: SlotConfig{Mode: SlotModeOff},
			Perf0: SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:w_rx"}},
			Eff0:  SlotConfig{Mode: SlotModeOff},
			AppCoreELF: elf8, ScratchBytes: 64 << 10, SharedBytes: 64 << 10,
			JITBytes: 64 << 10, JITExecSlots: [SlotCount]bool{SlotPerf0: true}, GIC: g,
		}},
		{SlotPerf0, TopologyConfig{
			Perf1: SlotConfig{Mode: SlotModeOff},
			Perf0: SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:x_rw"}},
			Eff0:  SlotConfig{Mode: SlotModeOff},
			AppCoreELF: elf8, ScratchBytes: 64 << 10, SharedBytes: 64 << 10,
			JITBytes: 64 << 10, JITExecSlots: [SlotCount]bool{SlotPerf0: true}, GIC: g,
		}},
		{SlotEff0, TopologyConfig{
			Perf1: SlotConfig{Mode: SlotModeOff},
			Perf0: SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:w_rx"}},
			Eff0:  SlotConfig{Mode: SlotModePipeline, Routines: []string{"custom:e_xrx"}, MaxStepUS: 100},
			AppCoreELF: elf8, ScratchBytes: 64 << 10, SharedBytes: 64 << 10,
			JITBytes: 64 << 10, JITExecSlots: [SlotCount]bool{SlotPerf0: true}, GIC: g,
		}},
	} {
		sess8, err := pool.AcquireSlotSession(tc.cfg)
		if err != nil {
			return AppCoreSelfTestResult{}, fmt.Errorf("case8[%d] acquire: %w", i, err)
		}
		faulted := waitSlotFaulted(sess8, tc.slot, 200*time.Millisecond)
		_ = sess8.Stop()
		if !faulted {
			return AppCoreSelfTestResult{}, fmt.Errorf("case8[%d]: W^X JIT violation did not fault on %s", i, tc.slot)
		}
	}
	passed++

	// Allocate two temporary 4 KiB-aligned 4 MiB scanout buffers + overlay buffer for Cases 9 & 10.
	scanRaw0 := make([]byte, (4<<20)+appPageBytes)
	scanRaw1 := make([]byte, (4<<20)+appPageBytes)
	scanPA0 := alignPage(uintptr(unsafe.Pointer(&scanRaw0[0])))
	scanPA1 := alignPage(uintptr(unsafe.Pointer(&scanRaw1[0])))
	clear(unsafe.Slice((*byte)(unsafe.Pointer(scanPA0)), 4<<20))
	clear(unsafe.Slice((*byte)(unsafe.Pointer(scanPA1)), 4<<20))
	presBackend := &selftestPresenterBackend{back: 1}

	// Case 9: Custom perf1 presenter zero-copy flip + front-slot write revocation fault.
	var pres9 []uint32
	pres9 = append(pres9,
		0xa9bf7bf3,
		0xaa0003f3,                 // x19 = ctx
		selftestLDRX(12, 19, 0xc0), // host
		selftestLDRX(13, 12, 0x10), // host->viewport
		0xb94011ae,                 // ldr w14, [x13, #16] (viewport->back_slot)
		selftestLDRX(11, 19, 0x28), // shared_mem
		selftestSTRW(14, 11, 0x464),
		selftestLDRX(9, 19, 0x98),  // x9 = scanout_slots[1] (initial back=1)
	)
	pres9 = append(pres9, selftestLoadImm64(10, 0xFF224466)...)
	pres9 = append(pres9,
		selftestSTRW(10, 9, 0),     // pixel (0,0)
		selftestSTRW(10, 9, 4),     // pixel (1,0)
		0x52800020,                 // w0 = 1 (slot_index = 1)
		0x52800001,                 // w1 = 0 (crop_960 = 0)
		selftestLDRX(12, 19, 0xc0), // host
		selftestLDRX(12, 12, 0x30), // host->scanout_present
		0xd63f0180,                 // blr x12
		selftestLDRX(11, 19, 0x28), // shared_mem
		selftestSTRW(0, 11, 0x460), // save present return code
		// Now slot 1 is the presented front slot (revoked!). Writing it MUST fault!
		selftestLDRX(9, 19, 0x98),
	)
	pres9 = append(pres9, selftestLoadImm64(10, 0xDEADBEEF)...)
	pres9 = append(pres9,
		selftestSTRW(10, 9, 0), // must fault!
		0xa8c17bf3,
		appcore.InsnRET,
	)
	elf9 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "pres9", Run: pres9}},
	})
	sess9, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:                 SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:pres9"}},
		Perf0:                 SlotConfig{Mode: SlotModeOff},
		Eff0:                  SlotConfig{Mode: SlotModeOff},
		AppCoreELF:            elf9,
		ScratchBytes:          64 << 10,
		SharedBytes:           64 << 10,
		Perf1ScanoutPresenter: true,
		PresenterBackend:      presBackend,
		PresenterScanoutSlots: [2]uintptr{scanPA0, scanPA1},
		GIC:                   g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case9 acquire: %w", err)
	}
	fault9 := waitSlotFaulted(sess9, SlotPerf1, 300*time.Millisecond)
	rc9 := int32(binary.LittleEndian.Uint32(appSharedArenaSlice()[0x460:0x464]))
	vpBack9 := binary.LittleEndian.Uint32(appSharedArenaSlice()[0x464:0x468])
	disp9, errDisp9 := sess9.CapturePresenterFrame("display")
	raw9, errRaw9 := sess9.CapturePresenterFrame("raw")
	_ = sess9.Stop()
	if !fault9 || rc9 != 0 || vpBack9 != 1 || errDisp9 != nil || errRaw9 != nil ||
		disp9.RGB24[0] != 0x22 || disp9.RGB24[1] != 0x44 || disp9.RGB24[2] != 0x66 ||
		raw9.RGB24[0] != 0x22 || raw9.RGB24[1] != 0x44 || raw9.RGB24[2] != 0x66 {
		return AppCoreSelfTestResult{}, fmt.Errorf(
			"case9 failed: fault=%v rc=%d vpBack=%d errD=%v errR=%v dispRGB=(%x,%x,%x) rawRGB=(%x,%x,%x)",
			fault9, rc9, vpBack9, errDisp9, errRaw9,
			disp9.RGB24[0], disp9.RGB24[1], disp9.RGB24[2],
			raw9.RGB24[0], raw9.RGB24[1], raw9.RGB24[2])
	}
	passed++

	// Case 10: Custom perf1 presenter active OverlayView NEON compositing,
	// crop_960 rejection, and source=raw vs source=display isolation.
	ovBuf := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	ovBuf[0] = 0xFF0000FF // opaque blue at (0,0)
	ovBuf[1*CpuHdmiOutWidth+CpuHdmiPictureLeft+5] = 0x80800000
	ovView := AppPresenterOverlay{
		Pixels:        uintptr(unsafe.Pointer(&ovBuf[0])),
		StrideWords:   CpuHdmiOutWidth,
		LeftNonEmpty:  true,
		CenterNonEmpty: true,
		Focused:       true,
		PictureWidth:  CpuHdmiOutWidth,
		PictureHeight: CpuHdmiOutHeight,
	}
	ovView.RowCenterNonEmpty[1] = 1
	clear(unsafe.Slice((*byte)(unsafe.Pointer(scanPA0)), 4<<20))
	clear(unsafe.Slice((*byte)(unsafe.Pointer(scanPA1)), 4<<20))
	presBackend10 := &selftestPresenterBackend{back: 1}

	var pres10 []uint32
	pres10 = append(pres10,
		0xa9bf7bf3,
		0xaa0003f3,                 // x19 = ctx
		selftestLDRX(11, 19, 0x28), // shared_mem
		// Wait until overlay_focused == 1 (host calls SetPresenterOverlay right after ready).
		selftestLDRX(12, 19, 0xc0), // host
		selftestLDRX(13, 12, 0x10), // host->viewport
	)
	// loop:
	pres10 = append(pres10,
		0xb94009ae, // ldr w14, [x13, #8] (overlay_focused)
		0x34ffffce, // cbz w14, -4 (wait loop)
		0xb9400dae, // ldr w14, [x13, #12] (crop_960_allowed)
		selftestSTRW(14, 11, 0x470),
		// Attempt scanout_present(1, crop=1) -> must return -22 (-EINVAL)
		0x52800020,                 // w0 = 1
		0x52800021,                 // w1 = 1
		selftestLDRX(12, 19, 0xc0), // host
		selftestLDRX(12, 12, 0x30), // scanout_present
		0xd63f0180,                 // blr x12
		selftestLDRX(11, 19, 0x28),
		selftestSTRW(0, 11, 0x474), // crop_reject_rc
		// Write uncomposited guest pixels 0x00102030 to (0,0) and (165,1) in staging back slot.
		selftestLDRX(9, 19, 0x98),
	)
	pres10 = append(pres10, selftestLoadImm64(10, 0x00102030)...)
	pres10 = append(pres10,
		selftestSTRW(10, 9, 0),                      // (0,0)
		selftestSTRW(10, 9, (CpuHdmiOutWidth+165)*4), // (165,1)
		0x52800020,                                   // w0 = 1
		0x52800001,                                   // w1 = 0
		selftestLDRX(12, 19, 0xc0),
		selftestLDRX(12, 12, 0x30),
		0xd63f0180,
		selftestLDRX(11, 19, 0x28),
		selftestSTRW(0, 11, 0x478), // ok_rc
		selftestLDRX(12, 19, 0xc0),
		selftestLDRX(13, 12, 0x10),
		0xb94011ae,                 // ldr w14, [x13, #16] (viewport->back_slot after flip -> 0)
		selftestSTRW(14, 11, 0x480),
		0x5280002e,
		selftestSTRW(14, 11, 0x47c), // done flag
		0xa8c17bf3,
		appcore.InsnRET,
	)
	elf10 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{{Name: "pres10", Run: pres10}},
	})
	sess10, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:                 SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:pres10"}},
		Perf0:                 SlotConfig{Mode: SlotModeOff},
		Eff0:                  SlotConfig{Mode: SlotModeOff},
		AppCoreELF:            elf10,
		ScratchBytes:          64 << 10,
		SharedBytes:           64 << 10,
		Perf1ScanoutPresenter: true,
		PresenterBackend:      presBackend10,
		PresenterScanoutSlots: [2]uintptr{scanPA0, scanPA1},
		GIC:                   g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case10 acquire: %w", err)
	}
	if err := sess10.SetPresenterOverlay(&ovView); err != nil {
		_ = sess10.Stop()
		return AppCoreSelfTestResult{}, fmt.Errorf("case10 SetPresenterOverlay: %w", err)
	}
	shared10 := appSharedArenaSlice()
	deadline = time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if binary.LittleEndian.Uint32(shared10[0x47c:0x480]) == 1 {
			break
		}
		runtime.Gosched()
	}
	cropAllowed := binary.LittleEndian.Uint32(shared10[0x470:0x474])
	cropRejectRC := int32(binary.LittleEndian.Uint32(shared10[0x474:0x478]))
	okRC := int32(binary.LittleEndian.Uint32(shared10[0x478:0x47c]))
	vpAfter10 := binary.LittleEndian.Uint32(shared10[0x480:0x484])
	raw10, errRaw10 := sess10.CapturePresenterFrame("raw")
	disp10, errDisp10 := sess10.CapturePresenterFrame("display")
	_ = sess10.Stop()
	runtime.KeepAlive(scanRaw0)
	runtime.KeepAlive(scanRaw1)
	runtime.KeepAlive(ovBuf)
	wantBlend := kernels.CompositeOverlayPixelScalar(0x00102030, 0x80800000)
	off165 := (CpuHdmiOutWidth + CpuHdmiPictureLeft + 5) * 3
	if cropAllowed != 0 || cropRejectRC != -22 || okRC != 0 || vpAfter10 != 0 || errRaw10 != nil || errDisp10 != nil ||
		raw10.RGB24[0] != 0x10 || raw10.RGB24[1] != 0x20 || raw10.RGB24[2] != 0x30 ||
		raw10.RGB24[off165+0] != 0x10 || raw10.RGB24[off165+1] != 0x20 || raw10.RGB24[off165+2] != 0x30 ||
		disp10.RGB24[0] != 0x00 || disp10.RGB24[1] != 0x00 || disp10.RGB24[2] != 0xFF ||
		disp10.RGB24[off165+0] != byte(wantBlend>>16) ||
		disp10.RGB24[off165+1] != byte(wantBlend>>8) ||
		disp10.RGB24[off165+2] != byte(wantBlend) {
		return AppCoreSelfTestResult{}, fmt.Errorf(
			"case10 failed: cropAllowed=%d rejectRC=%d okRC=%d vpAfter=%d raw0=(%x,%x,%x) disp0=(%x,%x,%x) disp165=(%x,%x,%x) want=%#x",
			cropAllowed, cropRejectRC, okRC, vpAfter10,
			raw10.RGB24[0], raw10.RGB24[1], raw10.RGB24[2],
			disp10.RGB24[0], disp10.RGB24[1], disp10.RGB24[2],
			disp10.RGB24[off165+0], disp10.RGB24[off165+1], disp10.RGB24[off165+2], wantBlend)
	}
	passed++

	// Case 11: Tier B coherent arena (0x3900_0000, 256 KiB):
	// (a) perf0 sees ctx->coherent_mem == 0x3900_0000 and coherent_bytes == 262144,
	//     arms exclusive monitor with LDAXR+WFE on [coherent_mem+0], waits for Core 0
	//     to publish 0xC04E0001 with Release store + SEV, records CNTPCT_EL0 delta.
	// (b) UXN=1: attempting to branch into coherent_mem faults cleanly.
	// (c) Stop() unmaps and zeroes coherent backing RAM.
	var cohWait []uint32
	cohWait = append(cohWait,
		0xa9bf7bf3,                 // stp x19, x30, [sp, #-16]!
		0xaa0003f3,                 // x19 = ctx
		selftestLDRX(9, 19, 0x48),  // x9 = ctx->coherent_mem
		selftestLDRX(10, 19, 0x50), // x10 = ctx->coherent_bytes
		selftestLDRX(11, 19, 0x28), // x11 = ctx->shared_mem
		selftestSTRX(9, 11, 0x480),
		selftestSTRX(10, 11, 0x488),
		0xd50320bf, // sevl
		// wait_loop (offset 8):
		0xd503205f, // wfe
		0x885ffc2c, // ldaxr w12, [x9] (bug-check: x9 is rn=9 -> 0x885ffd2c)
	)
	cohWait[len(cohWait)-1] = 0x885ffd2c // ldaxr w12, [x9]
	cohWait = append(cohWait,
		0x34ffffcc, // cbz w12, -2 (wait_loop)
		0xd5033f5f, // clrex
		selftestMRSCNTPCT(13),
		selftestSTRX(13, 11, 0x490),
		selftestSTRW(12, 11, 0x498),
		0x5280002e,
		selftestSTRW(14, 11, 0x49c), // done = 1
		0xa8c17bf3,
		appcore.InsnRET,
	)
	cohExecFault := []uint32{
		0xa9bf7bf3,
		selftestLDRX(9, 0, 0x48),
		0xd63f0120, // blr x9 -> UXN=1 fault
		0xa8c17bf3,
		appcore.InsnRET,
	}
	elf11 := appcore.BuildTestELF(appcore.FixtureOptions{
		Routines: []appcore.FixtureRoutineSpec{
			{Name: "coh_wait", Run: cohWait},
			{Name: "coh_exec", Run: cohExecFault},
		},
	})
	cohTD0 := appCoherentTeardownCount.Load()
	sess11, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:         SlotConfig{Mode: SlotModeOff},
		Perf0:         SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:coh_wait"}},
		Eff0:          SlotConfig{Mode: SlotModeOff},
		AppCoreELF:    elf11,
		ScratchBytes:  64 << 10,
		SharedBytes:   64 << 10,
		CoherentBytes: 256 << 10,
		GIC:           g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case11 acquire: %w", err)
	}
	cohBack := sess11.coherentBacking
	time.Sleep(1 * time.Millisecond)
	atomic.StoreUint32((*uint32)(unsafe.Pointer(&cohBack[0])), 0xC04E0001)
	pool.backend.SendEvent()
	shared11 := appSharedArenaSlice()
	deadline = time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if binary.LittleEndian.Uint32(shared11[0x49c:0x4a0]) == 1 {
			break
		}
		runtime.Gosched()
	}
	gotCohVA := binary.LittleEndian.Uint64(shared11[0x480:0x488])
	gotCohBytes := binary.LittleEndian.Uint64(shared11[0x488:0x490])
	gotCohTick := binary.LittleEndian.Uint64(shared11[0x490:0x498])
	gotCohVal := binary.LittleEndian.Uint32(shared11[0x498:0x49c])
	gotCohDone := binary.LittleEndian.Uint32(shared11[0x49c:0x4a0])
	if err := sess11.Stop(); err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case11 Stop: %w", err)
	}
	cohZeroed := binary.LittleEndian.Uint32(cohBack[0:4]) == 0
	if gotCohDone != 1 || gotCohVA != appVACoherent || gotCohBytes != 256<<10 ||
		gotCohVal != 0xC04E0001 || gotCohTick == 0 || !cohZeroed || appCoherentTeardownCount.Load() <= cohTD0 {
		return AppCoreSelfTestResult{}, fmt.Errorf(
			"case11 failed: done=%d va=%#x bytes=%d val=%#x tick=%d zeroed=%v td=%d->%d",
			gotCohDone, gotCohVA, gotCohBytes, gotCohVal, gotCohTick, cohZeroed, cohTD0, appCoherentTeardownCount.Load())
	}

	// Negative check: executing from coherent_mem must trap (UXN=1).
	sess11x, err := pool.AcquireSlotSession(TopologyConfig{
		Perf1:         SlotConfig{Mode: SlotModeOff},
		Perf0:         SlotConfig{Mode: SlotModeExclusive, Routines: []string{"custom:coh_exec"}},
		Eff0:          SlotConfig{Mode: SlotModeOff},
		AppCoreELF:    elf11,
		ScratchBytes:  64 << 10,
		SharedBytes:   64 << 10,
		CoherentBytes: 256 << 10,
		GIC:           g,
	})
	if err != nil {
		return AppCoreSelfTestResult{}, fmt.Errorf("case11x acquire: %w", err)
	}
	cohFaulted := waitSlotFaulted(sess11x, SlotPerf0, 200*time.Millisecond)
	_ = sess11x.Stop()
	if !cohFaulted {
		return AppCoreSelfTestResult{}, errors.New("case11x: executing from coherent_mem did not fault (UXN=1)")
	}
	passed++

	return AppCoreSelfTestResult{
		CasesPassed: passed,
		DurationUS:  uint64(time.Since(t0).Microseconds()),
	}, nil
}

type selftestPresenterBackend struct {
	back uint8
	seq  uint32
}

func (b *selftestPresenterBackend) BackSlot() (uint8, error) { return b.back, nil }
func (b *selftestPresenterBackend) PublishScanoutSlot(slot uint8) (uint32, error) {
	b.back = slot ^ 1
	b.seq++
	return b.seq, nil
}
func (b *selftestPresenterBackend) SetScanoutCrop(bool) error { return nil }
func (b *selftestPresenterBackend) OrderStores()              {}

func waitSlotFaulted(s *SlotSession, sid SlotID, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if appSlotCtrls[sid].faulted.Load() != 0 {
			return true
		}
		runtime.Gosched()
	}
	return false
}

func waitSlotFuse(s *SlotSession, sid SlotID, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if appSlotCtrls[sid].fuseTrips.Load() != 0 {
			return true
		}
		runtime.Gosched()
	}
	return false
}
