//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
#include "go_asm.h"
#include "textflag.h"

// func hasGICv3() bool
TEXT ·hasGICv3(SB),NOSPLIT|NOFRAME,$0-1
	MRS	ID_AA64PFR0_EL1, R0
	LSR	$24, R0, R0
	AND	$0xf, R0, R0
	CMP	$0, R0
	CSET	NE, R0
	MOVB	R0, ret+0(FP)
	RET

// func readMPIDR() uint64
TEXT ·readMPIDR(SB),NOSPLIT|NOFRAME,$0-8
	ISB	$15
	MRS	MPIDR_EL1, R0
	MOVD	R0, ret+0(FP)
	RET

// func read32(addr uint64) uint32
TEXT ·read32(SB),NOSPLIT|NOFRAME,$0-12
	MOVD	addr+0(FP), R0
	MOVWU	(R0), R1
	DSB	$15
	MOVW	R1, ret+8(FP)
	RET

// func write32(addr uint64, val uint32)
TEXT ·write32(SB),NOSPLIT|NOFRAME,$0-12
	MOVD	addr+0(FP), R0
	MOVWU	val+8(FP), R1
	DSB	$15
	MOVW	R1, (R0)
	DSB	$15
	RET

// func read64(addr uint64) uint64
TEXT ·read64(SB),NOSPLIT|NOFRAME,$0-16
	MOVD	addr+0(FP), R0
	MOVD	(R0), R1
	DSB	$15
	MOVD	R1, ret+8(FP)
	RET

// func write64(addr uint64, val uint64)
TEXT ·write64(SB),NOSPLIT|NOFRAME,$0-16
	MOVD	addr+0(FP), R0
	MOVD	val+8(FP), R1
	DSB	$15
	MOVD	R1, (R0)
	DSB	$15
	RET

// func initCPUInterface(pmr uint8)
TEXT ·initCPUInterface(SB),NOSPLIT|NOFRAME,$0-1
	// Enable GICv3 system register interface at EL1.
	MOVD	$1, R0
	MSR	R0, ICC_SRE_EL1
	ISB	$15
	// Single-write EOI + deactivate (EOImode = 0).
	MRS	ICC_CTLR_EL1, R0
	BIC	$2, R0, R0
	MSR	R0, ICC_CTLR_EL1
	ISB	$15
	// Unmask priorities numerically below pmr; flat priority grouping.
	MOVBU	pmr+0(FP), R0
	MSR	R0, ICC_PMR_EL1
	MSR	ZR, ICC_BPR1_EL1
	ISB	$15
	// Enable Non-Secure Group 1 interrupts.
	MOVD	$1, R0
	MSR	R0, ICC_IGRPEN1_EL1
	ISB	$15
	RET

// func ackIRQ() uint32
TEXT ·ackIRQ(SB),NOSPLIT|NOFRAME,$0-4
	ISB	$15
	MRS	ICC_IAR1_EL1, R0
	DSB	$15
	MOVW	R0, ret+0(FP)
	RET

// func endIRQ(id uint32)
TEXT ·endIRQ(SB),NOSPLIT|NOFRAME,$0-4
	MOVWU	id+0(FP), R0
	MSR	R0, ICC_EOIR1_EL1
	ISB	$15
	RET

// func sendSGI(val uint64)
TEXT ·sendSGI(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	val+0(FP), R0
	DSB	$15
	MSR	R0, ICC_SGI1R_EL1
	ISB	$15
	RET

// func EnableCPUIRQ()
TEXT ·EnableCPUIRQ(SB),NOSPLIT|NOFRAME,$0
	MSR	$0b0010, DAIFClr
	ISB	$15
	RET

// func DisableCPUIRQ()
TEXT ·DisableCPUIRQ(SB),NOSPLIT|NOFRAME,$0
	MSR	$0b0010, DAIFSet
	ISB	$15
	RET

// func ArmPhysicalTimer(ticks uint32)
TEXT ·ArmPhysicalTimer(SB),NOSPLIT|NOFRAME,$0-4
	MOVWU	ticks+0(FP), R0
	MSR	R0, CNTP_TVAL_EL0
	MOVD	$1, R1
	MSR	R1, CNTP_CTL_EL0
	ISB	$15
	RET

// func DisarmPhysicalTimer()
TEXT ·DisarmPhysicalTimer(SB),NOSPLIT|NOFRAME,$0
	MOVD	$2, R1
	MSR	R1, CNTP_CTL_EL0
	DSB	$15
	ISB	$15
	RET

// func WaitForInterrupt()
TEXT ·WaitForInterrupt(SB),NOSPLIT|NOFRAME,$0
	DSB	$15
	WFI
	ISB	$15
	RET

// func counterFreq() uint64
TEXT ·counterFreq(SB),NOSPLIT|NOFRAME,$0-8
	MRS	CNTFRQ_EL0, R0
	MOVD	R0, ret+0(FP)
	RET

// func irqEnabled() bool
TEXT ·irqEnabled(SB),NOSPLIT|NOFRAME,$0-1
	MRS	DAIF, R0
	TST	$0x80, R0
	CSET	EQ, R0
	MOVB	R0, ret+0(FP)
	RET

// func maskIRQ() bool
TEXT ·maskIRQ(SB),NOSPLIT|NOFRAME,$0-1
	MRS	DAIF, R0
	MSR	$0b0010, DAIFSet
	ISB	$15
	TST	$0x80, R0
	CSET	EQ, R0
	MOVB	R0, ret+0(FP)
	RET

// func readVBAR() uint64
TEXT ·readVBAR(SB),NOSPLIT|NOFRAME,$0-8
	WORD	$0xd538c000		// MRS X0, VBAR_EL1
	MOVD	R0, ret+0(FP)
	RET

// func writeTPIDREL1(val uint64)
TEXT ·writeTPIDREL1(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	val+0(FP), R0
	WORD	$0xd518d080		// MSR TPIDR_EL1, X0
	ISB	$15
	RET

// func irqHandlerAddr() uint64
TEXT ·irqHandlerAddr(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·handleIRQ(SB), R0
	MOVD	R0, ret+0(FP)
	RET

// func syncVectorTable()
TEXT ·syncVectorTable(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd5033f9f		// DSB SY
	WORD	$0xd508751f		// IC IALLU
	WORD	$0xd5033f9f		// DSB SY
	WORD	$0xd5033fdf		// ISB
	RET

// handleIRQ switches SP to the dedicated static IRQ stack in TPIDR_EL1 before
// saving caller registers and calling os/signal.Relay, avoiding writes below the
// interrupted goroutine's SP during non-atomic Go stack-allocation prologues.
TEXT ·handleIRQ(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd538d092		// MRS X18, TPIDR_EL1 (dedicated 16B-aligned IRQ stack top)
	WORD	$0xa93f0640		// STP X0, X1, [X18, #-16]
	MOVD	RSP, R0
	WORD	$0x9100025f		// MOV SP, X18
	MOVD	R0, -248(RSP)		// save interrupted RSP (fits 9-bit signed STUR, no R27)
	STP	(R2, R3), -(2*16)(RSP)
	STP	(R4, R5), -(3*16)(RSP)
	STP	(R6, R7), -(4*16)(RSP)
	STP	(R8, R9), -(5*16)(RSP)
	STP	(R10, R11), -(6*16)(RSP)
	STP	(R12, R13), -(7*16)(RSP)
	STP	(R14, R15), -(8*16)(RSP)
	STP	(R16, R17), -(9*16)(RSP)
	STP	(R19, R20), -(10*16)(RSP)
	STP	(R21, R22), -(11*16)(RSP)
	STP	(R23, R24), -(12*16)(RSP)
	STP	(R25, R26), -(13*16)(RSP)
	STP	(R27, g), -(14*16)(RSP)
	STP	(R29, R30), -(15*16)(RSP)
	MOVD	NZCV, R0
	MOVD	R0, -(16*16)(RSP)

	SUB	$(17*16), RSP
	MOVD	$(const_irqSignal), R0
	MOVD	R0, 8(RSP)
	CALL	os∕signal·Relay(SB)
	ADD	$(17*16), RSP

	// Mask IF in SPSR_EL1 so gic.Serve unmasks after Dispatch.
	MRS	SPSR_EL1, R0
	ORR	$(1<<7|1<<6), R0
	MSR	R0, SPSR_EL1

	MOVD	-(16*16)(RSP), R0
	MOVD	R0, NZCV
	LDP	-(15*16)(RSP), (R29, R30)
	LDP	-(14*16)(RSP), (R27, g)
	LDP	-(13*16)(RSP), (R25, R26)
	LDP	-(12*16)(RSP), (R23, R24)
	LDP	-(11*16)(RSP), (R21, R22)
	LDP	-(10*16)(RSP), (R19, R20)
	LDP	-(9*16)(RSP), (R16, R17)
	LDP	-(8*16)(RSP), (R14, R15)
	LDP	-(7*16)(RSP), (R12, R13)
	LDP	-(6*16)(RSP), (R10, R11)
	LDP	-(5*16)(RSP), (R8, R9)
	LDP	-(4*16)(RSP), (R6, R7)
	LDP	-(3*16)(RSP), (R4, R5)
	LDP	-(2*16)(RSP), (R2, R3)

	WORD	$0x910003f2		// MOV X18, SP
	MOVD	-248(RSP), R0		// load interrupted RSP (fits 9-bit signed LDUR, no R27)
	MOVD	R0, RSP
	WORD	$0xa97f0640		// LDP X0, X1, [X18, #-16]
	ERET
