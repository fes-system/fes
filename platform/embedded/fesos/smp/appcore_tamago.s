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
	BLS	init_start
	MOVD	$8, R20
init_start:
	MOVD	$0, R21
init_loop:
	CMP	R20, R21
	BHS	init_done
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2		// &entries[i]
	MOVD	0x00(R2), R4		// initFn
	CBZ	R4, init_next
	MOVD	0x18(R2), R0		// ctxAddr
	WORD	$0xd63f0080		// BLR X4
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
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2		// &entries[i]
	MOVD	0x08(R2), R4		// stepFn
	CBZ	R4, step_next
	MOVD	0x18(R2), R0		// ctxAddr
	WORD	$0xd53be038		// MRS X24, CNTPCT_EL0 (t0)
	MOVD	R24, R1			// arg1 = now_cntpct
	WORD	$0xd63f0080		// BLR X4 -> R0 == 0 means didWork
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
	MOVD	R20, R21
quiesce_loop:
	CBZ	R21, quiesce_done
	SUB	$1, R21
	ADD	$0x40, R19, R2
	ADD	R21<<5, R2, R2
	MOVD	0x10(R2), R4		// quiesceFn
	CBZ	R4, quiesce_loop
	MOVD	0x18(R2), R0
	WORD	$0xd63f0080		// BLR X4
	B	quiesce_loop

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
	MOVD	0x10(R19), R2		// opKind (0=scale, 1=composite)
	CMP	$1, R2
	BEQ	helper_composite
	BL	·kernelCpuHdmiScaleBand(SB)
	B	helper_store
helper_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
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
	MOVD	0x28(R19), R23		// opKind (0=scale, 1=composite, 2=overlay_convert)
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
	BL	·kernelCpuHdmiScaleBand(SB)
	B	pri_a_done
pri_a_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
	B	pri_a_done
pri_a_convert:
	BL	·kernelCpuHdmiOverlayConvert(SB)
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
	BL	·kernelCpuHdmiScaleBand(SB)
	B	pri_b_done
pri_b_composite:
	BL	·kernelCpuHdmiCompositeBand(SB)
	B	pri_b_done
pri_b_convert:
	BL	·kernelCpuHdmiOverlayConvert(SB)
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
