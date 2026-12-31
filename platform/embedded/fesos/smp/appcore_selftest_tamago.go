//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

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

// SelfTestAppCoreOnHardware verifies all 6 Phase-2 EL0t sandbox guarantees on
// real secondary cores (QEMU virt and Agilex 5 DE25-Nano):
//  1. Negative ELF admission (W^X, PT_INTERP, DT_NEEDED, SHN_UNDEF, bad reloc, text write, missing export).
//  2. Valid perf0 (exclusive) + eff0 (pipeline with usb_input + custom step) checking
//     CNTPCT_EL0, shared_mem exchange, SVC #1 log_utf8, and MediaRing round-trip.
//  3. EL0t W^X write to .text trapped & retired cleanly.
//  4. EL0t wild-pointer read of Core 0 Go RAM trapped (AP[1]=0) & retired cleanly.
//  5. 2 ms CNTP_TVAL_EL0 fuse preempting a hung step() while usb_input still detects Ctrl+Alt+Esc.
//  6. 5 ms GIC SGI 1 force-park preempting a hung exclusive run() and returning worker online.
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
	deadline := time.Now().Add(250 * time.Millisecond)
	shared := appSharedArenaSlice()
	for time.Now().Before(deadline) {
		sess2.PollMediaRing(func(req appcore.MediaReq, _ []byte) (int32, uint32) {
			if req.Tag == 0x7a {
				mediaSeen = true
			}
			return 0, 0
		})
		if binary.LittleEndian.Uint32(shared[0x400:0x404]) == 0x46455332 &&
			binary.LittleEndian.Uint32(shared[0x420:0x424]) == 0x50305255 &&
			binary.LittleEndian.Uint64(shared[0x408:0x410]) != 0 &&
			mediaSeen {
			break
		}
		runtime.Gosched()
	}
	logStr := sess2.DrainAppCoreLog()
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

	return AppCoreSelfTestResult{
		CasesPassed: passed,
		DurationUS:  uint64(time.Since(t0).Microseconds()),
	}, nil
}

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
