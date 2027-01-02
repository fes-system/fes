//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

#include "textflag.h"

TEXT ·readCNTFRQ(SB),NOSPLIT|NOFRAME,$0-8
	WORD	$0xd53be000		// MRS X0, CNTFRQ_EL0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appSlotLoopEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appSlotLoop(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appStepHDMIScanoutEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appStepHDMIScanout(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appStepHDMIHelperEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appStepHDMIHelper(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appStepUSBInputEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appStepUSBInput(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appStepAudioFIFOEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appStepAudioFIFO(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appStepNoopEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appStepNoop(SB), R0
	MOVD	R0, ret+0(FP)
	RET

// appSlotLoop(ctrl *AppSlotControl) — runs directly on a leased secondary core
// with callee-saved registers only (no Go runtime g/m, no heap allocations).
// Offsets match AppSlotControl in appcore.go:
//   0x00 stopReq  0x08 mode  0x10 maxStepTick  0x18 numRoutines
//   0x20 ready    0x28 parked 0x30 loops
//   0x40 entries[8] (0x20 bytes each: init, step, quiesce, ctx)
//   0x140 stats[8]  (0x40 bytes each: calls, work, totalTicks, maxTicks, overruns)
TEXT ·appSlotLoop(SB),NOSPLIT|NOFRAME,$0
	SUB	$64, RSP
	MOVD	R19, 0(RSP)
	MOVD	R20, 8(RSP)
	MOVD	R21, 16(RSP)
	MOVD	R22, 24(RSP)
	MOVD	R23, 32(RSP)
	MOVD	R24, 40(RSP)
	MOVD	R25, 48(RSP)
	MOVD	R30, 56(RSP)

	MOVD	R0, R19			// R19 = ctrl
	MOVD	0x18(R19), R20		// R20 = numRoutines
	CMP	$8, R20
	BLS	init_check_custom
	MOVD	$8, R20

init_check_custom:
	MOVD	0x340(R19), R1		// ctrl.isCustom
	CBZ	R1, init_start

	// Initialize GICv3 CPU interface locally for SGI 1, PPI 30 (2 ms fuse), and direct SPIs.
	WORD	$0xd538cca1		// MRS X1, ICC_SRE_EL1
	ORR	$1, R1
	WORD	$0xd518cca1		// MSR ICC_SRE_EL1, X1
	ISB	$15
	MOVD	$0xf0, R1
	WORD	$0xd5184601		// MSR ICC_PMR_EL1, X1
	MOVD	$1, R1
	WORD	$0xd518cce1		// MSR ICC_IGRPEN1_EL1, X1
	ISB	$15

	// Allow EL0t to read CNTPCT_EL0/CNTVCT_EL0/CNTFRQ_EL0 + enable WFE event stream (EVNTI=15), trapping timer control to EL1.
	MOVD	$0xf7, R1
	WORD	$0xd518e101		// MSR CNTKCTL_EL1, X1
	// Enable SCTLR_EL1.{UCI (26), nTWE (18), UCT (15)} for EL0t userspace.
	WORD	$0xd5381001		// MRS X1, SCTLR_EL1
	MOVD	$0x04048000, R2
	ORR	R2, R1
	WORD	$0xd5181001		// MSR SCTLR_EL1, X1
	ISB	$15

	// Install private EL0t trap vectors and switch TTBR0_EL1 (never modifies Core 0 tables).
	MOVD	$·appSlotVectors(SB), R1
	WORD	$0xd518c001		// MSR VBAR_EL1, X1
	MOVD	0x348(R19), R1		// ctrl.slotTTBR0
	CBZ	R1, init_start
	WORD	$0xd5182001		// MSR TTBR0_EL1, X1
	DSB	$15
	ISB	$15
	WORD	$0xd508871f		// TLBI VMALLE1
	DSB	$15
	ISB	$15

init_start:
	MOVD	$0, R21
init_loop:
	CMP	R20, R21
	BHS	init_done
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2		// &entries[i]
	MOVD	0x00(R2), R4		// initFn
	CBZ	R4, init_next
	MOVD	0x18(R2), R1		// ctxAddr
	ADD	$0x408, R19, R3
	MOVD	(R3)(R21<<3), R5	// entryIsEL0[i]
	CBNZ	R5, init_el0
	MOVD	R1, R0
	WORD	$0xd63f0080		// BLR X4
	B	init_next
init_el0:
	MOVD	R19, R0
	MOVD	R4, R1
	MOVD	0x18(R2), R2		// ctxVA
	MOVD	$0, R3			// arm 2 ms fuse for init()
	MOVD	R21, R4
	BL	·appCallEL0(SB)
	CBZ	R0, init_next
	CMP	$3, R0			// el0StatusForcedPark
	BEQ	slot_quiesce
	B	init_next
init_next:
	ADD	$1, R21
	B	init_loop

init_done:
	ADD	$0x20, R19, R2		// &ctrl.ready
	MOVD	$1, R1
	WORD	$0xc89ffc41		// STLR X1, [X2]
	DSB	$11			// DSB ISH
	WORD	$0xd503209f		// SEV

	MOVD	0x10(R19), R25		// R25 = maxStepTick

slot_outer:
	WORD	$0xc8dffe76		// LDAR X22, [X19] (stopReq)
	CBNZ	R22, slot_quiesce
	MOVD	$0, R23			// didWork = 0
	MOVD	$0, R21			// i = 0

step_loop:
	CMP	R20, R21
	BHS	step_end
	ADD	$0x448, R19, R2
	MOVD	(R2)(R21<<3), R5	// entryRetired[i]
	CBNZ	R5, step_next
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2		// &entries[i]
	MOVD	0x08(R2), R4		// stepFn
	CBZ	R4, step_next
	ADD	$0x408, R19, R3
	MOVD	(R3)(R21<<3), R5	// entryIsEL0[i]
	WORD	$0xd53be038		// MRS X24, CNTPCT_EL0 (t0)
	CBNZ	R5, step_el0
	MOVD	0x18(R2), R0		// ctxAddr
	MOVD	R24, R1			// arg1 = now_cntpct
	WORD	$0xd63f0080		// BLR X4 -> R0 == 0 means didWork
	B	step_after_call
step_el0:
	MOVD	R19, R0			// ctrl
	MOVD	R4, R1			// entryFn
	MOVD	0x18(R2), R2		// ctxVA
	ADD	$0x488, R19, R3
	MOVD	(R3)(R21<<3), R3	// entryIsExclusive[i]
	MOVD	R21, R4			// routineIdx
	BL	·appCallEL0(SB)		// R0 = status (0=OK,1=fault,2=fuse,3=SGI park), R1 = el0RetVal
	CMP	$3, R0
	BEQ	slot_quiesce
	CBNZ	R0, step_el0_retired
	ADD	$0x488, R19, R3
	MOVD	(R3)(R21<<3), R3	// exclusive run() returned cleanly -> retire so it doesn't re-enter
	CBZ	R3, step_el0_ok
	ADD	$0x448, R19, R3
	MOVD	$1, R5
	MOVD	R5, (R3)(R21<<3)
step_el0_ok:
	MOVD	R1, R0			// treat el0RetVal == 0 as didWork
	B	step_after_call
step_el0_retired:
	MOVD	$1, R0			// retired routine did no work
step_after_call:
	WORD	$0xd53be023		// MRS X3, CNTPCT_EL0 (t1)
	SUB	R24, R3, R3		// dt = t1 - t0

	ADD	$0x140, R19, R2
	ADD	R21<<6, R2, R2		// &stats[i]
	MOVD	0x00(R2), R5		// calls++
	ADD	$1, R5
	MOVD	R5, 0x00(R2)
	CBNZ	R0, step_no_work
	MOVD	$1, R23			// didWork = 1
	MOVD	0x08(R2), R5		// workSteps++
	ADD	$1, R5
	MOVD	R5, 0x08(R2)
step_no_work:
	MOVD	0x10(R2), R5		// totalTicks += dt
	ADD	R3, R5
	MOVD	R5, 0x10(R2)
	MOVD	0x18(R2), R5		// maxStepTicks = max(max, dt)
	CMP	R5, R3
	BLS	check_overrun
	MOVD	R3, 0x18(R2)
check_overrun:
	CBZ	R25, step_next
	CMP	R25, R3
	BLS	step_next
	MOVD	0x20(R2), R5		// overruns++
	ADD	$1, R5
	MOVD	R5, 0x20(R2)
step_next:
	ADD	$1, R21
	B	step_loop

step_end:
	MOVD	0x30(R19), R5		// loops++
	ADD	$1, R5
	MOVD	R5, 0x30(R19)
	CBNZ	R23, slot_outer
	WORD	$0xc8dffe76		// LDAR X22, [X19] (stopReq)
	CBNZ	R22, slot_quiesce
	WFE
	B	slot_outer

slot_quiesce:
	// Disarm physical timer and restore Core 0 TTBR0_EL1 & vectors if this slot used EL0t.
	MOVD	0x340(R19), R1		// ctrl.isCustom
	CBZ	R1, quiesce_builtins
	MSR	$0xf, DAIFSet
	WORD	$0xd51be23f		// MSR CNTP_CTL_EL0, XZR (disarm)
	MOVD	0x3a0(R19), R1		// ctrl.forcedPark
	CBNZ	R1, quiesce_restore_mmu

quiesce_builtins:
	MOVD	R20, R21
quiesce_loop:
	CBZ	R21, quiesce_restore_mmu
	SUB	$1, R21
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2
	MOVD	0x10(R2), R4		// quiesceFn
	CBZ	R4, quiesce_loop
	ADD	$0x408, R19, R3
	MOVD	(R3)(R21<<3), R5	// skip EL0 quiesce if already retired
	CBNZ	R5, quiesce_el0
	MOVD	0x18(R2), R0
	WORD	$0xd63f0080		// BLR X4
	B	quiesce_loop
quiesce_el0:
	ADD	$0x448, R19, R3
	MOVD	(R3)(R21<<3), R5
	CBNZ	R5, quiesce_loop
	MOVD	R19, R0
	MOVD	R4, R1
	MOVD	0x18(R2), R2
	MOVD	$0, R3
	MOVD	R21, R4
	BL	·appCallEL0(SB)
	B	quiesce_loop

quiesce_restore_mmu:
	MOVD	0x340(R19), R1		// ctrl.isCustom
	CBZ	R1, quiesce_done
	MOVD	0x350(R19), R1		// ctrl.core0TTBR0
	CBZ	R1, quiesce_restore_vbar
	WORD	$0xd5182001		// MSR TTBR0_EL1, X1
	DSB	$15
	ISB	$15
	WORD	$0xd508871f		// TLBI VMALLE1
	DSB	$15
	ISB	$15
quiesce_restore_vbar:
	MOVD	0x358(R19), R1		// ctrl.core0VBAR
	CBZ	R1, quiesce_done
	WORD	$0xd518c001		// MSR VBAR_EL1, X1
	ISB	$15

quiesce_done:
	DSB	$15			// DSB SY: drain Normal-NC scanout stores
	ADD	$0x28, R19, R2		// &ctrl.parked
	MOVD	$1, R1
	WORD	$0xc89ffc41		// STLR X1, [X2]
	DSB	$11
	WORD	$0xd503209f		// SEV
	MOVD	0x30(R19), R0		// return loops

	MOVD	0(RSP), R19
	MOVD	8(RSP), R20
	MOVD	16(RSP), R21
	MOVD	24(RSP), R22
	MOVD	32(RSP), R23
	MOVD	40(RSP), R24
	MOVD	48(RSP), R25
	MOVD	56(RSP), R30
	ADD	$64, RSP
	RET

// appStepHDMIHelper(mb *CpuHdmiHelperMailbox) -> 0 if ran band, 1 if idle.
TEXT ·appStepHDMIHelper(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	MOVD	R19, 0(RSP)
	MOVD	R20, 8(RSP)
	MOVD	R30, 16(RSP)

	MOVD	R0, R19			// R19 = &helperMB
	WORD	$0xc8dffe74		// LDAR X20, [X19] (reqSeq)
	MOVD	0x40(R19), R1		// doneSeq
	CMP	R1, R20
	BEQ	helper_idle
	MOVD	0x08(R19), R0		// argsAddr
	CBZ	R0, helper_ack
	MOVD	0x10(R19), R2		// opKind (0=scale, 1=composite, 3=full_frame, 4=copy)
	CMP	$1, R2
	BEQ	helper_composite
	CMP	$3, R2
	BEQ	helper_full_frame
	CMP	$4, R2
	BEQ	helper_copy
	BL	·kernelCpuHdmiScaleBand(SB)
	B	helper_store
helper_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
	B	helper_store
helper_full_frame:
	BL	·kernelCpuHdmiCompositeFullFrame(SB)
	B	helper_store
helper_copy:
	BL	·kernelCpuHdmiCopy(SB)
helper_store:
	MOVD	R0, 0x48(R19)		// result
helper_ack:
	DSB	$15			// DSB SY: drain Normal-NC scanout writes
	ADD	$0x40, R19, R2		// &doneSeq
	WORD	$0xc89ffc54		// STLR X20, [X2]
	DSB	$11
	WORD	$0xd503209f		// SEV
	MOVD	$0, R0			// didWork
	B	helper_ret
helper_idle:
	MOVD	$1, R0			// idle
helper_ret:
	MOVD	0(RSP), R19
	MOVD	8(RSP), R20
	MOVD	16(RSP), R30
	ADD	$32, RSP
	RET

// appStepHDMIScanout(mb *CpuHdmiPrimaryMailbox) -> 0 if ran band(s), 1 if idle.
TEXT ·appStepHDMIScanout(SB),NOSPLIT|NOFRAME,$0
	SUB	$64, RSP
	MOVD	R19, 0(RSP)
	MOVD	R20, 8(RSP)
	MOVD	R21, 16(RSP)
	MOVD	R22, 24(RSP)
	MOVD	R23, 32(RSP)
	MOVD	R30, 40(RSP)

	MOVD	R0, R19			// R19 = &primaryMB
	WORD	$0xc8dffe74		// LDAR X20, [X19] (reqSeq)
	MOVD	0x40(R19), R1		// doneSeq
	CMP	R1, R20
	BEQ	pri_idle

	MOVD	0x08(R19), R5		// bandAAddr
	MOVD	0x10(R19), R6		// bandBAddr
	MOVD	0x18(R19), R7		// helperActive
	MOVD	0x20(R19), R21		// helperMBAddr
	MOVD	0x28(R19), R23		// opKind (0=scale, 1=composite, 2=overlay_convert, 3=full_frame, 4=copy)
	MOVD	$0, R22			// helperSeq = 0 (0 == not dispatched)

	CBZ	R7, pri_run_a
	CBZ	R6, pri_run_a
	CBZ	R21, pri_run_a
	MOVD	0x00(R21), R22		// helperMB.reqSeq
	ADD	$1, R22
	MOVD	R6, 0x08(R21)		// helperMB.argsAddr = bandBAddr
	MOVD	R23, 0x10(R21)		// helperMB.opKind = opKind
	DSB	$11
	WORD	$0xc89ffeb6		// STLR X22, [X21] (helperMB.reqSeq)
	DSB	$11
	WORD	$0xd503209f		// SEV

pri_run_a:
	CBZ	R5, pri_after_a
	MOVD	R5, R0
	CMP	$1, R23
	BEQ	pri_a_composite
	CMP	$2, R23
	BEQ	pri_a_convert
	CMP	$3, R23
	BEQ	pri_a_full_frame
	CMP	$4, R23
	BEQ	pri_a_copy
	BL	·kernelCpuHdmiScaleBand(SB)
	B	pri_a_done
pri_a_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
	B	pri_a_done
pri_a_convert:
	BL	·kernelCpuHdmiOverlayConvert(SB)
	B	pri_a_done
pri_a_full_frame:
	BL	·kernelCpuHdmiCompositeFullFrame(SB)
	B	pri_a_done
pri_a_copy:
	BL	·kernelCpuHdmiCopy(SB)
pri_a_done:
	MOVD	R0, 0x48(R19)
pri_after_a:
	CBNZ	R22, pri_wait_helper
	MOVD	0x10(R19), R0		// bandBAddr (sequential when no helper)
	CBZ	R0, pri_ack
	CMP	$1, R23
	BEQ	pri_b_composite
	CMP	$2, R23
	BEQ	pri_b_convert
	CMP	$3, R23
	BEQ	pri_b_full_frame
	CMP	$4, R23
	BEQ	pri_b_copy
	BL	·kernelCpuHdmiScaleBand(SB)
	B	pri_b_done
pri_b_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
	B	pri_b_done
pri_b_convert:
	BL	·kernelCpuHdmiOverlayConvert(SB)
	B	pri_b_done
pri_b_full_frame:
	BL	·kernelCpuHdmiCompositeFullFrame(SB)
	B	pri_b_done
pri_b_copy:
	BL	·kernelCpuHdmiCopy(SB)
pri_b_done:
	MOVD	0x48(R19), R1
	ADD	R0, R1
	MOVD	R1, 0x48(R19)
	B	pri_ack

pri_wait_helper:
	ADD	$0x40, R21, R2		// &helperMB.doneSeq
pri_wait_loop:
	WORD	$0xc8dffc41		// LDAR X1, [X2]
	CMP	R22, R1
	BEQ	pri_ack
	WFE
	B	pri_wait_loop

pri_ack:
	DSB	$15
	ADD	$0x40, R19, R2		// &primaryMB.doneSeq
	WORD	$0xc89ffc54		// STLR X20, [X2]
	DSB	$11
	WORD	$0xd503209f		// SEV
	MOVD	$0, R0
	B	pri_ret
pri_idle:
	MOVD	$1, R0
pri_ret:
	MOVD	0(RSP), R19
	MOVD	8(RSP), R20
	MOVD	16(RSP), R21
	MOVD	24(RSP), R22
	MOVD	32(RSP), R23
	MOVD	40(RSP), R30
	ADD	$64, RSP
	RET

// appStepUSBInput(ctx *[2]uint64) drains InputFeedRing into seqlocked InputSnapshot.
// ctx[0] = &appInputFeed, ctx[1] = &appInputSnap.
TEXT ·appStepUSBInput(SB),NOSPLIT|NOFRAME,$0
	MOVD	0(R0), R2		// R2 = &feed
	MOVD	8(R0), R3		// R3 = &snap
	WORD	$0xc8dffc44		// LDAR X4, [X2] (head)
	MOVD	0x40(R2), R5		// R5 = tail
	CMP	R4, R5
	BEQ	usb_idle

	MOVD	0x00(R3), R6		// snap.Seq (even)
	ADD	$1, R6
	WORD	$0xc89ffc66		// STLR X6, [X3] (odd = updating)

usb_drain:
	CMP	R4, R5
	BEQ	usb_done
	AND	$63, R5, R7		// tail % 64
	MOVD	$24, R8			// sizeof(InputFeedEvent) = 24
	MUL	R8, R7, R7
	ADD	$0x80, R2, R8
	ADD	R7, R8, R8		// &feed.events[idx]
	MOVWU	0x00(R8), R9		// kind

	CMP	$1, R9			// inputEventKeyboard
	BEQ	usb_kbd
	CMP	$2, R9			// inputEventPad
	BEQ	usb_pad
	CMP	$3, R9			// inputEventArm
	BEQ	usb_arm
	B	usb_next

usb_kbd:
	MOVD	0x10(R8), R10		// 8-byte boot keyboard report
	MOVD	R10, 0x58(R3)		// snap.KbdHID
	AND	$0xff, R10, R11		// modifiers byte 0
	TST	$0x11, R11		// Ctrl held?
	BEQ	usb_kbd_check_f12
	TST	$0x44, R11		// Alt held?
	BEQ	usb_kbd_check_f12
	MOVD	$2, R12
usb_kbd_esc_loop:
	LSL	$3, R12, R13		// bit shift = idx * 8
	LSR	R13, R10, R14
	AND	$0xff, R14
	CMP	$0x29, R14		// Escape usage
	BEQ	usb_kbd_return
	ADD	$1, R12
	CMP	$8, R12
	BLO	usb_kbd_esc_loop
usb_kbd_check_f12:
	MOVD	$2, R12
usb_kbd_f12_loop:
	LSL	$3, R12, R13		// bit shift = idx * 8
	LSR	R13, R10, R14
	AND	$0xff, R14
	CMP	$0x45, R14		// F12 usage
	BEQ	usb_kbd_overlay
	ADD	$1, R12
	CMP	$8, R12
	BLO	usb_kbd_f12_loop
	B	usb_next

usb_kbd_return:
	MOVW	ZR, 0x08(R3)		// snap.Armed = 0
	MOVWU	0x0c(R3), R11
	ORR	$1, R11			// InputChordReturn
	MOVW	R11, 0x0c(R3)
	B	usb_kbd_check_f12

usb_kbd_overlay:
	MOVW	ZR, 0x08(R3)		// snap.Armed = 0
	MOVWU	0x0c(R3), R11
	ORR	$2, R11			// InputChordOverlay
	MOVW	R11, 0x0c(R3)
	B	usb_next

usb_pad:
	MOVWU	0x04(R8), R10		// padIdx
	CMP	$4, R10
	BHS	usb_next
	MOVWU	0x08(R8), R11		// buttons
	ADD	$0x18, R3, R12
	MOVW	R11, (R12)(R10<<2)	// snap.PadButtons[padIdx]
	ADD	$1, R10
	MOVWU	0x10(R3), R11		// snap.PadCount
	CMP	R11, R10
	BLS	usb_next
	MOVW	R10, 0x10(R3)
	B	usb_next

usb_arm:
	MOVWU	0x08(R8), R10
	MOVW	R10, 0x08(R3)		// snap.Armed
	CBZ	R10, usb_next
	MOVW	ZR, 0x0c(R3)		// clear chord flags on re-arm

usb_next:
	ADD	$1, R5
	B	usb_drain

usb_done:
	ADD	$0x40, R2, R7
	WORD	$0xc89ffce5		// STLR X5, [X7] (tail)
	ADD	$1, R6
	DSB	$11
	WORD	$0xc89ffc66		// STLR X6, [X3] (even = stable)
	MOVD	$0, R0			// didWork
	RET
usb_idle:
	MOVD	$1, R0
	RET

TEXT ·appStepAudioFIFO(SB),NOSPLIT|NOFRAME,$0
	MOVD	$1, R0			// idle until PCM1 source attached
	RET

TEXT ·appStepNoop(SB),NOSPLIT|NOFRAME,$0
	MOVD	$1, R0
	RET

// --- Phase 2 EL0t sandbox helpers & 2 KiB-aligned trap vector table ---

TEXT ·readTTBR0(SB),NOSPLIT|NOFRAME,$0-8
	WORD	$0xd5382000		// MRS X0, TTBR0_EL1
	MOVD	R0, ret+0(FP)
	RET

TEXT ·syncICacheRange(SB),NOSPLIT|NOFRAME,$0-16
	MOVD	addr+0(FP), R0
	MOVD	size+8(FP), R1
	CBZ	R1, ic_done
	ADD	R0, R1, R2
	AND	$~63, R0
ic_clean:
	WORD	$0xd50b7b20		// DC CVAU, X0
	ADD	$64, R0
	CMP	R2, R0
	BLO	ic_clean
	DSB	$11			// DSB ISH
	MOVD	addr+0(FP), R0
	AND	$~63, R0
ic_inv:
	WORD	$0xd50b7520		// IC IVAU, X0
	ADD	$64, R0
	CMP	R2, R0
	BLO	ic_inv
	DSB	$11			// DSB ISH
	ISB	$15
ic_done:
	RET

TEXT ·flushICacheAllIS(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd508711f		// IC IALLUIS
	DSB	$11			// DSB ISH
	ISB	$15
	RET

TEXT ·tlbiVMALLE1IS(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd508831f		// TLBI VMALLE1IS
	DSB	$11			// DSB ISH
	ISB	$15
	RET

TEXT ·appSlotVectorsAddr(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appSlotVectors(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·appCallEL0Entry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·appCallEL0(SB), R0
	MOVD	R0, ret+0(FP)
	RET

// appCallEL0(R0=ctrl, R1=entryFn, R2=ctxVA, R3=isExclusive, R4=routineIdx)
// Returns R0 = status (0=OK, 1=fault, 2=fuse trip, 3=SGI 1 force-park), R1 = el0RetVal.
TEXT ·appCallEL0(SB),NOSPLIT|NOFRAME,$0
	// Save callee-saved X19..X30 into ctrl.el1Callee (0x508..0x567).
	ADD	$0x508, R0, R9
	MOVD	R19, 0x00(R9)
	MOVD	R20, 0x08(R9)
	MOVD	R21, 0x10(R9)
	MOVD	R22, 0x18(R9)
	MOVD	R23, 0x20(R9)
	MOVD	R24, 0x28(R9)
	MOVD	R25, 0x30(R9)
	MOVD	R26, 0x38(R9)
	MOVD	R27, 0x40(R9)
	WORD	$0xf900253c		// STR X28, [X9, #0x48]
	MOVD	R29, 0x50(R9)
	MOVD	R30, 0x58(R9)

	// Record SP_EL1 and stash &ctrl at 0(SP_EL1) so lower-EL traps recover ctrl in 1 load.
	SUB	$16, RSP
	MOVD	R0, 0(RSP)
	MOVD	RSP, R9
	MOVD	R9, 0x3b8(R0)		// ctrl.el1SP
	MOVD	$0, R9
	MOVD	R9, 0x3c8(R0)		// ctrl.el1ReturnStatus = 0
	MOVD	R9, 0x3d0(R0)		// ctrl.el0RetVal = 0
	MOVD	R4, 0x3e8(R0)		// ctrl.activeRoutineIdx
	MOVD	R3, 0x3f0(R0)		// ctrl.activeIsExclusive
	MOVD	$1, R9
	MOVD	R9, 0x3d8(R0)		// ctrl.inEL0 = 1

	// Arm 2 ms physical timer fuse for cooperative step() / init() / quiesce().
	CBNZ	R3, el0_no_fuse
	MOVD	0x360(R0), R9		// ctrl.fuseTicks
	CBZ	R9, el0_no_fuse
	WORD	$0xd51be209		// MSR CNTP_TVAL_EL0, X9
	MOVD	$1, R9
	WORD	$0xd51be229		// MSR CNTP_CTL_EL0, X9
	ISB	$15
el0_no_fuse:
	// Set SP_EL0, LR = trampoline SVC #0 stub, ELR_EL1 = entryFn, SPSR_EL1 = EL0t (IRQs on).
	MOVD	0x368(R0), R9		// ctrl.userStackTop
	WORD	$0xd5184109		// MSR SP_EL0, X9
	MOVD	0x370(R0), R30		// ctrl.userTrampRet
	WORD	$0xd5184021		// MSR ELR_EL1, X1
	WORD	$0xd518401f		// MSR SPSR_EL1, XZR
	MOVD	R2, R0			// arg0 = ctxVA
	WORD	$0xd53be021		// arg1 = CNTPCT_EL0
	MOVD	ZR, R2
	MOVD	ZR, R3
	MOVD	ZR, R4
	DSB	$15
	ISB	$15
	WORD	$0xd69f03e0		// ERET

// appEL0Unwind expects R19 = ctrl, with ctrl.el1ReturnStatus & ctrl.el0RetVal populated.
TEXT ·appEL0Unwind(SB),NOSPLIT|NOFRAME,$0
	MSR	$0xf, DAIFSet
	WORD	$0xd51be23f		// MSR CNTP_CTL_EL0, XZR (disarm timer fuse)
	// If unwinding out of an active EL0t on_irq dispatch, complete the pending GIC EOI first.
	MOVD	0x3f8(R19), R9		// ctrl.curOnIRQ
	CBZ	R9, el0_unwind_no_irq
	MOVD	ZR, 0x3f8(R19)
	WORD	$0xd518cc29		// MSR ICC_EOIR1_EL1, X9
el0_unwind_no_irq:
	MOVD	$0, R9
	MOVD	R9, 0x3d8(R19)		// ctrl.inEL0 = 0
	MOVD	0x3b8(R19), R9		// ctrl.el1SP
	MOVD	R9, RSP
	ADD	$16, RSP
	MOVD	0x3c8(R19), R0		// return status
	MOVD	0x3d0(R19), R1		// return el0RetVal
	ADD	$0x508, R19, R9
	MOVD	0x00(R9), R19
	MOVD	0x08(R9), R20
	MOVD	0x10(R9), R21
	MOVD	0x18(R9), R22
	MOVD	0x20(R9), R23
	MOVD	0x28(R9), R24
	MOVD	0x30(R9), R25
	MOVD	0x38(R9), R26
	MOVD	0x40(R9), R27
	WORD	$0xf940253c		// LDR X28, [X9, #0x48]
	MOVD	0x50(R9), R29
	MOVD	0x58(R9), R30
	RET

// Lower-EL AArch64 synchronous trap handler.
TEXT ·appSlotEL0Sync(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	MOVD	R19, 0(RSP)
	MOVD	R9, 8(RSP)
	MOVD	R10, 16(RSP)
	MOVD	R11, 24(RSP)

	MOVD	32(RSP), R19		// ctrl stashed at SP_EL1
	WORD	$0xd5385209		// MRS X9, ESR_EL1
	LSR	$26, R9, R10		// EC
	CMP	$0x15, R10		// SVC64?
	BEQ	el0_is_svc
	B	·appSlotEL0SyncFault(SB)
el0_is_svc:
	AND	$0xffff, R9, R10	// imm16
	CBZ	R10, el0_svc_return
	CMP	$1, R10			// log_utf8(ptr=X0, len=X1)
	BEQ	el0_svc_log
	CMP	$2, R10			// scanout_present -> -ENOSYS
	BEQ	el0_svc_present
	CMP	$3, R10			// jit_flush_all
	BEQ	el0_svc_jit_flush
	B	·appSlotEL0SyncFault(SB)

el0_svc_return:
	// If returning from a nested EL0t on_irq callback (ctrl.curOnIRQ != 0), EOI the SPI
	// and resume the interrupted EL0t code instead of unwinding appCallEL0.
	MOVD	0x3f8(R19), R9		// ctrl.curOnIRQ
	CBZ	R9, el0_svc_return_outer
	MOVD	ZR, 0x3f8(R19)
	WORD	$0xd518cc29		// MSR ICC_EOIR1_EL1, X9
	ADD	$32, RSP		// drop appSlotEL0Sync scratch save (RSP = nested 752-byte frame)
	// Restore full SIMD/FP state (FPCR, FPSR, Q0..Q31) before clobbering X11 is undone.
	MOVD	0xe0(RSP), R11
	WORD	$0xd51b440b		// MSR FPCR, X11
	MOVD	0xe8(RSP), R11
	WORD	$0xd51b442b		// MSR FPSR, X11
	ADD	$0xf0, RSP, R11
	WORD	$0xacc10560		// LDP Q0, Q1, [X11], #32
	WORD	$0xacc10d62		// LDP Q2, Q3, [X11], #32
	WORD	$0xacc11564		// LDP Q4, Q5, [X11], #32
	WORD	$0xacc11d66		// LDP Q6, Q7, [X11], #32
	WORD	$0xacc12568		// LDP Q8, Q9, [X11], #32
	WORD	$0xacc12d6a		// LDP Q10, Q11, [X11], #32
	WORD	$0xacc1356c		// LDP Q12, Q13, [X11], #32
	WORD	$0xacc13d6e		// LDP Q14, Q15, [X11], #32
	WORD	$0xacc14570		// LDP Q16, Q17, [X11], #32
	WORD	$0xacc14d72		// LDP Q18, Q19, [X11], #32
	WORD	$0xacc15574		// LDP Q20, Q21, [X11], #32
	WORD	$0xacc15d76		// LDP Q22, Q23, [X11], #32
	WORD	$0xacc16578		// LDP Q24, Q25, [X11], #32
	WORD	$0xacc16d7a		// LDP Q26, Q27, [X11], #32
	WORD	$0xacc1757c		// LDP Q28, Q29, [X11], #32
	WORD	$0xacc17d7e		// LDP Q30, Q31, [X11], #32
	MOVD	0xd0(RSP), R9
	WORD	$0xd5184109		// MSR SP_EL0, X9
	MOVD	0xc8(RSP), R9
	WORD	$0xd5184009		// MSR SPSR_EL1, X9
	MOVD	0xc0(RSP), R9
	WORD	$0xd5184029		// MSR ELR_EL1, X9
	MOVD	0xb8(RSP), R30
	MOVD	0xb0(RSP), R29
	MOVD	0xa8(RSP), R19
	WORD	$0xf94053f2		// LDR X18, [SP, #0xa0]
	MOVD	0x98(RSP), R17
	MOVD	0x90(RSP), R16
	MOVD	0x88(RSP), R15
	MOVD	0x80(RSP), R14
	MOVD	0x78(RSP), R13
	MOVD	0x70(RSP), R12
	MOVD	0x68(RSP), R11
	MOVD	0x60(RSP), R10
	MOVD	0x58(RSP), R9
	MOVD	0x50(RSP), R8
	MOVD	0x48(RSP), R7
	MOVD	0x40(RSP), R6
	MOVD	0x38(RSP), R5
	MOVD	0x30(RSP), R4
	MOVD	0x28(RSP), R3
	MOVD	0x20(RSP), R2
	MOVD	0x18(RSP), R1
	MOVD	0x10(RSP), R0
	ADD	$752, RSP		// back to outer appCallEL0 SP_EL1 frame ([RSP] = ctrl)
	DSB	$15
	ISB	$15
	WORD	$0xd69f03e0		// ERET
el0_svc_return_outer:
	MOVD	R0, 0x3d0(R19)		// ctrl.el0RetVal = X0
	MOVD	$0, R9
	MOVD	R9, 0x3c8(R19)		// status = OK
	B	·appEL0Unwind(SB)

el0_svc_log:
	// Hardware AT S1E0R probe validates any EL0t-readable VA (ELF, stack, scratch, shared, jit_rw, hps_window).
	MOVD	0x3e0(R19), R11		// logRingAddr
	CBZ	R11, el0_svc_log_done
	CBZ	R1, el0_svc_log_done
	CMP	$256, R1
	BLS	el0_log_len_ok
	MOVD	$256, R1
el0_log_len_ok:
	ADD	R0, R1, R10
	SUB	$1, R10			// last byte VA = ptr + len - 1
	CMP	R0, R10
	BLO	el0_svc_log_done
	WORD	$0xd5087840		// AT S1E0R, X0
	ISB	$15
	WORD	$0xd5387409		// MRS X9, PAR_EL1
	TBNZ	$0, R9, el0_svc_log_done
	WORD	$0xd508784a		// AT S1E0R, X10
	ISB	$15
	WORD	$0xd5387409		// MRS X9, PAR_EL1
	TBNZ	$0, R9, el0_svc_log_done
el0_log_range_ok:
	// Save X2..X5 briefly on stack while copying into AppLogRing.
	SUB	$32, RSP
	MOVD	R2, 0(RSP)
	MOVD	R3, 8(RSP)
	MOVD	R4, 16(RSP)
	MOVD	R5, 24(RSP)
	MOVD	0x00(R11), R2		// ring.head
	MOVD	$0, R3			// idx
el0_log_copy:
	CMP	R1, R3
	BHS	el0_log_commit
	MOVBU	(R0)(R3), R4
	AND	$4095, R2, R5		// AppLogRingBytes - 1
	ADD	$0x80, R11, R9
	MOVB	R4, (R9)(R5)
	ADD	$1, R2
	ADD	$1, R3
	B	el0_log_copy
el0_log_commit:
	DSB	$11
	WORD	$0xc89ffd62		// STLR X2, [X11] (ring.head)
	MOVD	0x3a8(R19), R2		// ctrl.svcLogs++
	ADD	$1, R2
	MOVD	R2, 0x3a8(R19)
	MOVD	0(RSP), R2
	MOVD	8(RSP), R3
	MOVD	16(RSP), R4
	MOVD	24(RSP), R5
	ADD	$32, RSP
el0_svc_log_done:
	MOVD	0(RSP), R19
	MOVD	8(RSP), R9
	MOVD	16(RSP), R10
	MOVD	24(RSP), R11
	ADD	$32, RSP
	WORD	$0xd69f03e0		// ERET

el0_svc_present:
	// scanout_present(slot_index=X0, crop_960=X1) on perf1 presenter only.
	MOVD	0x570(R19), R9		// ctrl.isPresenter
	CBZ	R9, el0_present_eperm
	MOVD	0x580(R19), R11		// R11 = &appPresenterMB
	CBZ	R11, el0_present_eperm
	CMP	$2, R0
	BHS	el0_present_einval
	CMP	$2, R1
	BHS	el0_present_einval
	ADD	$0x20, R11, R9
	WORD	$0xc8dffd2a		// LDAR X10, [X9] (mb.backSlot)
	CMP	R10, R0
	BNE	el0_present_einval
	CBZ	R1, el0_present_crop_ok
	ADD	$0x28, R11, R9
	WORD	$0xc8dffd2a		// LDAR X10, [X9] (mb.cropAllowed)
	CBZ	R10, el0_present_einval
el0_present_crop_ok:
	DSB	$15			// DSB SY: drain EL0t stores to back/staging slot

	// Immediately revoke EL0t access to submitted slot_index (zero both 2 MiB L2 entries).
	MOVD	0x40(R11), R9		// mb.l2TableAddr (&t.l2Zero[0x1c0])
	CBZ	R9, el0_present_revoked
	LSL	$4, R0, R10		// slot_index * 16 bytes (2 entries)
	ADD	R10, R9, R10
	MOVD	ZR, 0x00(R10)
	MOVD	ZR, 0x08(R10)
	WORD	$0xd50b7a29		// DC CVAC, X9
	DSB	$11			// DSB ISH
	WORD	$0xd508871f		// TLBI VMALLE1
	DSB	$11			// DSB ISH
	ISB	$15
el0_present_revoked:
	MOVD	R0, 0x10(R11)		// mb.slotIndex = slot_index
	MOVD	R1, 0x18(R11)		// mb.crop960 = crop_960
	MOVD	ZR, 0xc8(R11)		// mb.didComposite = 0

	// If overlay is active, composite presenter_staging + OverlayView into hwBack on perf1 EL1.
	ADD	$0x30, R11, R9
	WORD	$0xc8dffd2a		// LDAR X10, [X9] (mb.overlayActive)
	CBZ	R10, el0_present_signal
	MOVD	$1, R10
	MOVD	R10, 0xc8(R11)		// mb.didComposite = 1
	// Save GP (X1..X28, X29, X30) + FPCR/FPSR + Q0..Q31 (800 bytes) before calling NEON compositor.
	SUB	$800, RSP
	MOVD	R1, 0x00(RSP)
	MOVD	R2, 0x08(RSP)
	MOVD	R3, 0x10(RSP)
	MOVD	R4, 0x18(RSP)
	MOVD	R5, 0x20(RSP)
	MOVD	R6, 0x28(RSP)
	MOVD	R7, 0x30(RSP)
	MOVD	R8, 0x38(RSP)
	MOVD	R9, 0x40(RSP)
	MOVD	R10, 0x48(RSP)
	MOVD	R11, 0x50(RSP)
	MOVD	R12, 0x58(RSP)
	MOVD	R13, 0x60(RSP)
	MOVD	R14, 0x68(RSP)
	MOVD	R15, 0x70(RSP)
	MOVD	R16, 0x78(RSP)
	MOVD	R17, 0x80(RSP)
	WORD	$0xf90047f2		// STR X18, [SP, #0x88]
	MOVD	R19, 0x90(RSP)
	MOVD	R29, 0x98(RSP)
	MOVD	R30, 0xa0(RSP)
	MOVD	R20, 0x2c0(RSP)
	MOVD	R21, 0x2c8(RSP)
	MOVD	R22, 0x2d0(RSP)
	MOVD	R23, 0x2d8(RSP)
	MOVD	R24, 0x2e0(RSP)
	MOVD	R25, 0x2e8(RSP)
	MOVD	R26, 0x2f0(RSP)
	WORD	$0xf9017ffb		// STR X27, [SP, #0x2f8]
	WORD	$0xf90183fc		// STR X28, [SP, #0x300]
	WORD	$0xd53b440a		// MRS X10, FPCR
	MOVD	R10, 0xa8(RSP)
	WORD	$0xd53b442a		// MRS X10, FPSR
	MOVD	R10, 0xb0(RSP)
	ADD	$0xc0, RSP, R10
	WORD	$0xac810540		// STP Q0, Q1, [X10], #32
	WORD	$0xac810d42		// STP Q2, Q3, [X10], #32
	WORD	$0xac811544		// STP Q4, Q5, [X10], #32
	WORD	$0xac811d46		// STP Q6, Q7, [X10], #32
	WORD	$0xac812548		// STP Q8, Q9, [X10], #32
	WORD	$0xac812d4a		// STP Q10, Q11, [X10], #32
	WORD	$0xac81354c		// STP Q12, Q13, [X10], #32
	WORD	$0xac813d4e		// STP Q14, Q15, [X10], #32
	WORD	$0xac814550		// STP Q16, Q17, [X10], #32
	WORD	$0xac814d52		// STP Q18, Q19, [X10], #32
	WORD	$0xac815554		// STP Q20, Q21, [X10], #32
	WORD	$0xac815d56		// STP Q22, Q23, [X10], #32
	WORD	$0xac816558		// STP Q24, Q25, [X10], #32
	WORD	$0xac816d5a		// STP Q26, Q27, [X10], #32
	WORD	$0xac81755c		// STP Q28, Q29, [X10], #32
	WORD	$0xac817d5e		// STP Q30, Q31, [X10], #32
	ADD	$0x80, R11, R0		// arg0 = &mb.compArgs
	BL	·kernelCpuHdmiCompositeFullFrame(SB)
	DSB	$15			// DSB SY: drain Normal-NC/WB composited writes
	ADD	$0xc0, RSP, R10
	WORD	$0xacc10540		// LDP Q0, Q1, [X10], #32
	WORD	$0xacc10d42		// LDP Q2, Q3, [X10], #32
	WORD	$0xacc11544		// LDP Q4, Q5, [X10], #32
	WORD	$0xacc11d46		// LDP Q6, Q7, [X10], #32
	WORD	$0xacc12548		// LDP Q8, Q9, [X10], #32
	WORD	$0xacc12d4a		// LDP Q10, Q11, [X10], #32
	WORD	$0xacc1354c		// LDP Q12, Q13, [X10], #32
	WORD	$0xacc13d4e		// LDP Q14, Q15, [X10], #32
	WORD	$0xacc14550		// LDP Q16, Q17, [X10], #32
	WORD	$0xacc14d52		// LDP Q18, Q19, [X10], #32
	WORD	$0xacc15554		// LDP Q20, Q21, [X10], #32
	WORD	$0xacc15d56		// LDP Q22, Q23, [X10], #32
	WORD	$0xacc16558		// LDP Q24, Q25, [X10], #32
	WORD	$0xacc16d5a		// LDP Q26, Q27, [X10], #32
	WORD	$0xacc1755c		// LDP Q28, Q29, [X10], #32
	WORD	$0xacc17d5e		// LDP Q30, Q31, [X10], #32
	WORD	$0xf94183fc		// LDR X28, [SP, #0x300]
	WORD	$0xf9417ffb		// LDR X27, [SP, #0x2f8]
	MOVD	0x2f0(RSP), R26
	MOVD	0x2e8(RSP), R25
	MOVD	0x2e0(RSP), R24
	MOVD	0x2d8(RSP), R23
	MOVD	0x2d0(RSP), R22
	MOVD	0x2c8(RSP), R21
	MOVD	0x2c0(RSP), R20
	MOVD	0xb0(RSP), R10
	WORD	$0xd51b442a		// MSR FPSR, X10
	MOVD	0xa8(RSP), R10
	WORD	$0xd51b440a		// MSR FPCR, X10
	MOVD	0xa0(RSP), R30
	MOVD	0x98(RSP), R29
	MOVD	0x90(RSP), R19
	WORD	$0xf94047f2		// LDR X18, [SP, #0x88]
	MOVD	0x80(RSP), R17
	MOVD	0x78(RSP), R16
	MOVD	0x70(RSP), R15
	MOVD	0x68(RSP), R14
	MOVD	0x60(RSP), R13
	MOVD	0x58(RSP), R12
	MOVD	0x50(RSP), R11
	MOVD	0x48(RSP), R10
	MOVD	0x40(RSP), R9
	MOVD	0x38(RSP), R8
	MOVD	0x30(RSP), R7
	MOVD	0x28(RSP), R6
	MOVD	0x20(RSP), R5
	MOVD	0x18(RSP), R4
	MOVD	0x10(RSP), R3
	MOVD	0x08(RSP), R2
	MOVD	0x00(RSP), R1
	ADD	$800, RSP

el0_present_signal:
	// Signal Core 0 presenter service via reqSeq++.
	MOVD	0x00(R11), R9
	ADD	$1, R9
	DSB	$11			// DSB ISH
	WORD	$0xc89ffd69		// STLR X9, [X11] (mb.reqSeq = req)
	DSB	$11
	WORD	$0xd503209f		// SEV

	// Wait for Core 0 scanout flip & slot retirement (abort if stopReq != 0).
el0_present_wait:
	ADD	$0x08, R11, R10
	WORD	$0xc8dffd4a		// LDAR X10, [X10] (mb.doneSeq)
	CMP	R9, R10
	BEQ	el0_present_apply
	WORD	$0xc8dffe6a		// LDAR X10, [X19] (ctrl.stopReq)
	CBNZ	R10, el0_present_canceled
	WFE
	B	el0_present_wait

el0_present_apply:
	// Apply updated slot L2 descriptors from Core 0 (next back mapped, front unmapped).
	MOVD	0x40(R11), R9		// mb.l2TableAddr
	CBZ	R9, el0_present_done
	MOVD	0x48(R11), R10
	MOVD	R10, 0x00(R9)
	MOVD	0x50(R11), R10
	MOVD	R10, 0x08(R9)
	MOVD	0x58(R11), R10
	MOVD	R10, 0x10(R9)
	MOVD	0x60(R11), R10
	MOVD	R10, 0x18(R9)
	WORD	$0xd50b7a29		// DC CVAC, X9
	DSB	$11
	WORD	$0xd508871f		// TLBI VMALLE1
	DSB	$11
	ISB	$15
el0_present_done:
	ADD	$0x578, R19, R9
	MOVD	0(R9), R10
	ADD	$1, R10
	WORD	$0xc89ffd2a		// STLR X10, [X9] (ctrl.svcPresents++)
	MOVD	0x38(R11), R0		// return mb.result
	B	el0_present_ret
el0_present_canceled:
	MOVD	$-125, R0		// -ECANCELED
	B	el0_present_ret
el0_present_eperm:
	MOVD	$-1, R0			// -EPERM
	B	el0_present_ret
el0_present_einval:
	MOVD	$-22, R0		// -EINVAL
el0_present_ret:
	MOVD	0(RSP), R19
	MOVD	8(RSP), R9
	MOVD	16(RSP), R10
	MOVD	24(RSP), R11
	ADD	$32, RSP
	WORD	$0xd69f03e0		// ERET

el0_svc_jit_flush:
	WORD	$0xd508711f		// IC IALLUIS
	DSB	$11
	ISB	$15
	MOVD	0(RSP), R19
	MOVD	8(RSP), R9
	MOVD	16(RSP), R10
	MOVD	24(RSP), R11
	ADD	$32, RSP
	WORD	$0xd69f03e0		// ERET

TEXT ·appSlotEL0SyncFault(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd5385209		// MRS X9, ESR_EL1
	MOVD	R9, 0x380(R19)		// ctrl.faultESR
	WORD	$0xd5384029		// MRS X9, ELR_EL1
	MOVD	R9, 0x388(R19)		// ctrl.faultELR
	WORD	$0xd5386009		// MRS X9, FAR_EL1
	MOVD	R9, 0x390(R19)		// ctrl.faultFAR
	ADD	$0x378, R19, R9
	MOVD	$1, R10
	WORD	$0xc89ffd2a		// STLR X10, [X9] (ctrl.faulted = 1)
	MOVD	0x3e8(R19), R9		// activeRoutineIdx
	ADD	$0x448, R19, R11
	MOVD	R10, (R11)(R9<<3)	// entryRetired[idx] = 1
	MOVD	$1, R10
	MOVD	R10, 0x3c8(R19)		// status = el0StatusFault
	B	·appEL0Unwind(SB)

// Lower-EL AArch64 IRQ handler (2 ms fuse PPI 30, SGI 1 force-park, direct FPGA SPI 48..111).
TEXT ·appSlotEL0IRQ(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	MOVD	R19, 0(RSP)
	MOVD	R9, 8(RSP)
	MOVD	R10, 16(RSP)
	MOVD	R11, 24(RSP)

	MOVD	32(RSP), R19		// ctrl
	WORD	$0xd538cc09		// MRS X9, ICC_IAR1_EL1
	AND	$0xffffff, R9, R9
	CMP	$1020, R9
	BHS	el0_irq_ret

	CMP	$30, R9			// PPI 30: 2 ms physical timer fuse
	BEQ	el0_irq_fuse
	CMP	$1, R9			// SGI 1: 5 ms force-park
	BEQ	el0_irq_force_park
	CMP	$48, R9
	BLO	el0_irq_eoi
	CMP	$112, R9
	BHS	el0_irq_eoi
	MOVD	0x3b0(R19), R10		// ctrl.irqCount++
	ADD	$1, R10
	MOVD	R10, 0x3b0(R19)
	// Dispatch vector interrupt to exported on_irq(ctxVA, irqID) if configured and not nested.
	MOVD	0x3f8(R19), R10		// ctrl.curOnIRQ
	CBNZ	R10, el0_irq_eoi
	MOVD	0x400(R19), R10		// ctrl.curCtxVA
	CBZ	R10, el0_irq_eoi
	MOVD	0x3e8(R19), R10		// ctrl.activeRoutineIdx
	ADD	$0x448, R19, R11
	MOVD	(R11)(R10<<3), R11	// entryRetired[idx]
	CBNZ	R11, el0_irq_eoi
	ADD	$0x4c8, R19, R11
	MOVD	(R11)(R10<<3), R10	// entryOnIRQ[idx]
	CBZ	R10, el0_irq_eoi
	// Save interrupted EL0t context into a 752-byte frame (GP/sysregs + FPCR/FPSR + Q0..Q31) with ctrl kept at 0(RSP).
	// Note: R9=irqID, R10=entryOnIRQ, R19=ctrl; original X9/X10/X11/X19 are in [RSP+0..24].
	MOVD	R9, 0x3f8(R19)		// ctrl.curOnIRQ = irqID (cleared on SVC #0 return or unwind)
	SUB	$720, RSP		// total frame = 752 bytes (0x2f0) below outer [S0]
	MOVD	R0, 0x10(RSP)
	MOVD	R1, 0x18(RSP)
	MOVD	R2, 0x20(RSP)
	MOVD	R3, 0x28(RSP)
	MOVD	R4, 0x30(RSP)
	MOVD	R5, 0x38(RSP)
	MOVD	R6, 0x40(RSP)
	MOVD	R7, 0x48(RSP)
	MOVD	R8, 0x50(RSP)
	// Read entry-saved R19/R9/R10/R11 (720..744 = 0x2d0..0x2e8) BEFORE writing Q30..Q31.
	MOVD	728(RSP), R11		// original R9
	MOVD	R11, 0x58(RSP)
	MOVD	736(RSP), R11		// original R10
	MOVD	R11, 0x60(RSP)
	MOVD	744(RSP), R11		// original R11
	MOVD	R11, 0x68(RSP)
	MOVD	R12, 0x70(RSP)
	MOVD	R13, 0x78(RSP)
	MOVD	R14, 0x80(RSP)
	MOVD	R15, 0x88(RSP)
	MOVD	R16, 0x90(RSP)
	MOVD	R17, 0x98(RSP)
	WORD	$0xf90053f2		// STR X18, [SP, #0xa0]
	MOVD	720(RSP), R11		// original R19
	MOVD	R11, 0xa8(RSP)
	MOVD	R29, 0xb0(RSP)
	MOVD	R30, 0xb8(RSP)
	WORD	$0xd538402b		// MRS X11, ELR_EL1
	MOVD	R11, 0xc0(RSP)
	WORD	$0xd538400b		// MRS X11, SPSR_EL1
	MOVD	R11, 0xc8(RSP)
	WORD	$0xd538410b		// MRS X11, SP_EL0
	MOVD	R11, 0xd0(RSP)
	// Save full SIMD/FP state (FPCR, FPSR, Q0..Q31) at 0xe0..0x2ef.
	WORD	$0xd53b440b		// MRS X11, FPCR
	MOVD	R11, 0xe0(RSP)
	WORD	$0xd53b442b		// MRS X11, FPSR
	MOVD	R11, 0xe8(RSP)
	ADD	$0xf0, RSP, R11
	WORD	$0xac810560		// STP Q0, Q1, [X11], #32
	WORD	$0xac810d62		// STP Q2, Q3, [X11], #32
	WORD	$0xac811564		// STP Q4, Q5, [X11], #32
	WORD	$0xac811d66		// STP Q6, Q7, [X11], #32
	WORD	$0xac812568		// STP Q8, Q9, [X11], #32
	WORD	$0xac812d6a		// STP Q10, Q11, [X11], #32
	WORD	$0xac81356c		// STP Q12, Q13, [X11], #32
	WORD	$0xac813d6e		// STP Q14, Q15, [X11], #32
	WORD	$0xac814570		// STP Q16, Q17, [X11], #32
	WORD	$0xac814d72		// STP Q18, Q19, [X11], #32
	WORD	$0xac815574		// STP Q20, Q21, [X11], #32
	WORD	$0xac815d76		// STP Q22, Q23, [X11], #32
	WORD	$0xac816578		// STP Q24, Q25, [X11], #32
	WORD	$0xac816d7a		// STP Q26, Q27, [X11], #32
	WORD	$0xac81757c		// STP Q28, Q29, [X11], #32
	WORD	$0xac817d7e		// STP Q30, Q31, [X11], #32
	MOVD	R19, 0x00(RSP)		// keep ctrl at [RSP+0] for nested traps / SVC #0 return
	// Prepare EL0t invocation: on_irq(ctxVA, irqID), LR = trampoline SVC #0.
	WORD	$0xd518402a		// MSR ELR_EL1, X10 (entryOnIRQ)
	WORD	$0xd518401f		// MSR SPSR_EL1, XZR (EL0t, IRQs enabled)
	MOVD	0x370(R19), R30		// ctrl.userTrampRet
	MOVD	0x400(R19), R0		// arg0 = ctxVA
	MOVD	R9, R1			// arg1 = irqID
	DSB	$15
	ISB	$15
	WORD	$0xd69f03e0		// ERET
el0_irq_eoi:
	WORD	$0xd518cc29		// MSR ICC_EOIR1_EL1, X9
el0_irq_ret:
	MOVD	0(RSP), R19
	MOVD	8(RSP), R9
	MOVD	16(RSP), R10
	MOVD	24(RSP), R11
	ADD	$32, RSP
	WORD	$0xd69f03e0		// ERET

el0_irq_fuse:
	WORD	$0xd51be23f		// MSR CNTP_CTL_EL0, XZR
	WORD	$0xd518cc29		// MSR ICC_EOIR1_EL1, X9
	ADD	$0x398, R19, R10
	MOVD	0(R10), R11
	ADD	$1, R11
	WORD	$0xc89ffd4b		// STLR X11, [X10] (ctrl.fuseTrips++)
	ADD	$0x378, R19, R10
	MOVD	$1, R11
	WORD	$0xc89ffd4b		// ctrl.faulted = 1
	MOVD	0x3e8(R19), R10		// activeRoutineIdx
	ADD	$0x448, R19, R9
	MOVD	R11, (R9)(R10<<3)	// entryRetired[idx] = 1
	ADD	$0x140, R19, R9
	ADD	R10<<6, R9, R9
	MOVD	0x20(R9), R10		// stats[idx].Overruns++
	ADD	$1, R10
	MOVD	R10, 0x20(R9)
	MOVD	$2, R10
	MOVD	R10, 0x3c8(R19)		// status = el0StatusFuseTrip
	B	·appEL0Unwind(SB)

el0_irq_force_park:
	WORD	$0xd51be23f		// MSR CNTP_CTL_EL0, XZR
	WORD	$0xd518cc29		// MSR ICC_EOIR1_EL1, X9
	ADD	$0x3a0, R19, R10
	MOVD	$1, R11
	WORD	$0xc89ffd4b		// ctrl.forcedPark = 1
	MOVD	$3, R10
	MOVD	R10, 0x3c8(R19)		// status = el0StatusForcedPark
	B	·appEL0Unwind(SB)

TEXT ·appSlotEL0Fault(SB),NOSPLIT|NOFRAME,$0
	MOVD	0(RSP), R19
	B	·appSlotEL0SyncFault(SB)

// 2 KiB-aligned 16-entry ARMv8-A EL1 exception vector table.
#define VEC_SLOT(target) \
	B target; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; \
	WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f; WORD $0xd503201f

TEXT ·appSlotVectors(SB),NOSPLIT|NOFRAME,$0
	PCALIGN $2048
	VEC_SLOT(·secondaryFault(SB))	// 0x000 Current EL SP0 Sync
	VEC_SLOT(·secondaryFault(SB))	// 0x080 Current EL SP0 IRQ
	VEC_SLOT(·secondaryFault(SB))	// 0x100 Current EL SP0 FIQ
	VEC_SLOT(·secondaryFault(SB))	// 0x180 Current EL SP0 SError
	VEC_SLOT(·secondaryFault(SB))	// 0x200 Current EL SPx Sync
	VEC_SLOT(·secondaryFault(SB))	// 0x280 Current EL SPx IRQ
	VEC_SLOT(·secondaryFault(SB))	// 0x300 Current EL SPx FIQ
	VEC_SLOT(·secondaryFault(SB))	// 0x380 Current EL SPx SError
	VEC_SLOT(·appSlotEL0Sync(SB))	// 0x400 Lower EL AArch64 Sync
	VEC_SLOT(·appSlotEL0IRQ(SB))	// 0x480 Lower EL AArch64 IRQ
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x500 Lower EL AArch64 FIQ
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x580 Lower EL AArch64 SError
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x600 Lower EL AArch32 Sync
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x680 Lower EL AArch32 IRQ
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x700 Lower EL AArch32 FIQ
	VEC_SLOT(·appSlotEL0Fault(SB))	// 0x780 Lower EL AArch32 SError
