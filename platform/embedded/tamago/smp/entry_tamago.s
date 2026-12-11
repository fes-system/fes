//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

#include "textflag.h"

// secondaryEntry(slot *workerSlot) receives X0 = &workerSlot from PSCI_CPU_ON
// with MMU off and DAIF masked. Drops from EL2 to EL1h when entered at EL2
// (Agilex 5 BL31), installs CPU 0's translation tables, enables NEON/caches,
// and executes leaf jobs from the slot mailbox until PSCI_CPU_OFF shutdown.
TEXT ·secondaryEntry(SB),NOSPLIT|NOFRAME,$0
	MSR	$0xf, DAIFSet
	MOVD	$1, R20			// bootEL = 1 unless entered at EL2
	MRS	CurrentEL, R1
	CMP	$8, R1			// EL2 == (2 << 2)
	BEQ	sec_el2
	B	·secondaryEL1(SB)
sec_el2:

	MOVD	$2, R20
	WORD	$0xd53ce101		// MRS X1, CNTHCTL_EL2
	ORR	$3, R1			// EL1 physical timer/counter access
	WORD	$0xd51ce101		// MSR CNTHCTL_EL2, X1
	WORD	$0xd51ce07f		// MSR CNTVOFF_EL2, XZR
	WORD	$0xd5380001		// MRS X1, MIDR_EL1
	WORD	$0xd51c0001		// MSR VPIDR_EL2, X1
	MRS	MPIDR_EL1, R1
	WORD	$0xd51c00a1		// MSR VMPIDR_EL2, X1
	MOVD	$0x33ff, R1		// CPTR_EL2 RES1; no coprocessor traps
	WORD	$0xd51c1141		// MSR CPTR_EL2, X1
	WORD	$0xd51c117f		// MSR HSTR_EL2, XZR
	MOVD	$0x300000, R1		// CPACR_EL1.FPEN = 0b11
	WORD	$0xd5181041		// MSR CPACR_EL1, X1
	MOVD	$0x30d00800, R1		// SCTLR_EL1 RES1; MMU & caches off
	WORD	$0xd5181001		// MSR SCTLR_EL1, X1
	WORD	$0xd5380621		// MRS X1, ID_AA64ISAR1_EL1
	MOVD	$0xff000ff0, R2
	TST	R2, R1
	MOVD	$0xa0000000, R1		// HCR_EL2.RW | HCD
	BEQ	sec_no_pauth
	MOVD	$0x30000000000, R2	// API | APK
	ORR	R2, R1
sec_no_pauth:
	WORD	$0xd51c1101		// MSR HCR_EL2, X1
	WORD	$0xd5380401		// MRS X1, ID_AA64PFR0_EL1
	UBFX	$24, R1, $4, R1		// GIC system registers implemented?
	CBZ	R1, sec_no_gic
	WORD	$0xd53cc9a1		// MRS X1, ICC_SRE_EL2
	ORR	$0xf, R1
	WORD	$0xd51cc9a1		// MSR ICC_SRE_EL2, X1
	ISB	$15
	WORD	$0xd51ccb1f		// MSR ICH_HCR_EL2, XZR
sec_no_gic:
	MOVD	$0x3c5, R1		// EL1h, DAIF masked
	WORD	$0xd51c4001		// MSR SPSR_EL2, X1
	MOVD	$·secondaryEL1(SB), R1
	WORD	$0xd51c4021		// MSR ELR_EL2, X1
	DSB	$15
	ISB	$15
	ERET

TEXT ·secondaryEL1(SB),NOSPLIT|NOFRAME,$0
	MOVD	R0, R19			// X19 = &workerSlot
	WORD	$0xd518d080		// MSR TPIDR_EL1, X0 (for fault handler)
	MOVD	0x28(R19), R1		// stackTop
	MOVD	R1, RSP
	MOVD	0x20(R19), R1		// vbar
	WORD	$0xd518c001		// MSR VBAR_EL1, X1
	MOVD	$0x300000, R1		// enable FP/SIMD
	WORD	$0xd5181041		// MSR CPACR_EL1, X1
	ISB	$15
	MOVD	0x10(R19), R1		// mair
	WORD	$0xd518a201		// MSR MAIR_EL1, X1
	MOVD	0x08(R19), R1		// tcr
	WORD	$0xd5182041		// MSR TCR_EL1, X1
	MOVD	0x00(R19), R1		// ttbr0
	WORD	$0xd5182001		// MSR TTBR0_EL1, X1
	DSB	$15
	ISB	$15
	WORD	$0xd508871f		// TLBI VMALLE1
	WORD	$0xd508751f		// IC IALLU
	DSB	$15
	ISB	$15
	MOVD	0x18(R19), R1		// sctlr
	WORD	$0xd5181001		// MSR SCTLR_EL1, X1
	ISB	$15

	WORD	$0xd5380001		// MRS X1, MIDR_EL1
	MOVD	R1, 0x48(R19)		// slot.midr
	MRS	MPIDR_EL1, R1
	MOVD	R1, 0x50(R19)		// slot.mpidr
	MOVD	R20, 0x58(R19)		// slot.bootEL
	MOVD	$0, R21			// handledSeq = 0

	ADD	$0x40, R19, R2		// &slot.state
	MOVD	$1, R1			// StateOnline
	WORD	$0xc89ffc41		// STLR X1, [X2]
	DSB	$11			// DSB ISH
	WORD	$0xd503209f		// SEV

worker_loop:
	ADD	$0x80, R19, R2		// &slot.jobSeq
	WORD	$0xc8dffc56		// LDAR X22, [X2]
	CMP	R21, R22
	BNE	have_job
	WFE
	B	worker_loop

have_job:
	MOVD	0x88(R19), R1		// cmd
	CMP	$2, R1			// cmdShutdown
	BEQ	do_shutdown
	CMP	$1, R1			// cmdRun
	BNE	ack_job
	MOVD	0x90(R19), R4		// fn
	CBZ	R4, ack_job
	MOVD	0x98(R19), R0		// arg0
	MOVD	0xa0(R19), R1		// arg1
	MOVD	0xa8(R19), R2		// arg2
	MOVD	0xb0(R19), R3		// arg3
	WORD	$0xd63f0080		// BLR X4
	MOVD	R0, 0xc8(R19)		// result
	DSB	$15			// DSB SY: drain Normal-NC scanout stores
	MOVD	0x60(R19), R1		// jobsCompleted
	ADD	$1, R1
	MOVD	R1, 0x60(R19)
ack_job:
	MOVD	R22, R21
	ADD	$0xc0, R19, R2		// &slot.doneSeq
	WORD	$0xc89ffc55		// STLR X21, [X2]
	DSB	$11			// DSB ISH
	WORD	$0xd503209f		// SEV
	B	worker_loop

do_shutdown:
	DSB	$15
	ADD	$0x40, R19, R2		// &slot.state
	WORD	$0xc89ffc5f		// STLR XZR, [X2] (StateOffline)
	DSB	$11			// DSB ISH
	WORD	$0xd503209f		// SEV
	MOVD	0x30(R19), R2		// conduit
	MOVD	$0x84000002, R0		// PSCI_CPU_OFF
	MOVD	ZR, R1
	MOVD	ZR, R3
	CMP	$1, R2			// conduitSMC
	BNE	try_hvc_off
	MOVD	ZR, R2
	DSB	$15
	WORD	$0xd4000003		// SMC #0
	B	shutdown_park
try_hvc_off:
	CMP	$2, R2			// conduitHVC
	BNE	shutdown_park
	MOVD	ZR, R2
	DSB	$15
	WORD	$0xd4000002		// HVC #0
shutdown_park:
	WFE
	B	shutdown_park

// Exception vectors block (>= 4096 bytes of B ·secondaryFault so any 2 KiB
// aligned window returned by secondaryVectorsAddr covers all 16 vector entries).
#define B_FAULT_8 \
	B ·secondaryFault(SB); B ·secondaryFault(SB); B ·secondaryFault(SB); B ·secondaryFault(SB); \
	B ·secondaryFault(SB); B ·secondaryFault(SB); B ·secondaryFault(SB); B ·secondaryFault(SB)
#define B_FAULT_64 \
	B_FAULT_8; B_FAULT_8; B_FAULT_8; B_FAULT_8; B_FAULT_8; B_FAULT_8; B_FAULT_8; B_FAULT_8

TEXT ·secondaryVectors(SB),NOSPLIT|NOFRAME,$0
	B_FAULT_64; B_FAULT_64; B_FAULT_64; B_FAULT_64
	B_FAULT_64; B_FAULT_64; B_FAULT_64; B_FAULT_64
	B_FAULT_64; B_FAULT_64; B_FAULT_64; B_FAULT_64
	B_FAULT_64; B_FAULT_64; B_FAULT_64; B_FAULT_64

TEXT ·secondaryFault(SB),NOSPLIT|NOFRAME,$0
	WORD	$0xd538d080		// MRS X0, TPIDR_EL1
	CBZ	R0, fault_park
	WORD	$0xd5385201		// MRS X1, ESR_EL1
	MOVD	R1, 0x68(R0)
	WORD	$0xd5384022		// MRS X2, ELR_EL1
	MOVD	R2, 0x70(R0)
	WORD	$0xd5386003		// MRS X3, FAR_EL1
	MOVD	R3, 0x78(R0)
	ADD	$0x40, R0, R2		// &slot.state
	MOVD	$2, R1			// StateFaulted
	WORD	$0xc89ffc41		// STLR X1, [X2]
	DSB	$11
	WORD	$0xd503209f		// SEV
fault_park:
	WFE
	B	fault_park

TEXT ·secondaryEntryAddr(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·secondaryEntry(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·secondaryVectorsAddr(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·secondaryVectors(SB), R0
	ADD	$2047, R0
	AND	$~2047, R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·readMIDR(SB),NOSPLIT|NOFRAME,$0-8
	WORD	$0xd5380000		// MRS X0, MIDR_EL1
	MOVD	R0, ret+0(FP)
	RET

TEXT ·readMPIDR(SB),NOSPLIT|NOFRAME,$0-8
	MRS	MPIDR_EL1, R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·cleanCacheRange(SB),NOSPLIT|NOFRAME,$0-16
	MOVD	addr+0(FP), R0
	MOVD	size+8(FP), R1
	CBZ	R1, clean_done
	ADD	R0, R1, R2
	AND	$~63, R0
clean_loop:
	WORD	$0xd50b7a20		// DC CVAC, X0
	ADD	$64, R0
	CMP	R2, R0
	BLO	clean_loop
clean_done:
	DSB	$15
	RET

TEXT ·sendEvent(SB),NOSPLIT|NOFRAME,$0
	DSB	$11
	WORD	$0xd503209f		// SEV
	RET

TEXT ·waitEvent(SB),NOSPLIT|NOFRAME,$0
	WFE
	RET

TEXT ·windowWriteFence(SB),NOSPLIT|NOFRAME,$0
	DSB	$15
	RET

TEXT ·callKernel(SB),NOSPLIT|NOFRAME,$0-48
	MOVD	fn+0(FP), R4
	CBZ	R4, call_zero
	MOVD	arg0+8(FP), R0
	MOVD	arg1+16(FP), R1
	MOVD	arg2+24(FP), R2
	MOVD	arg3+32(FP), R3
	SUB	$16, RSP
	MOVD	R30, (RSP)
	WORD	$0xd63f0080		// BLR X4
	MOVD	(RSP), R30
	ADD	$16, RSP
	MOVD	R0, ret+40(FP)
	RET
call_zero:
	MOVD	ZR, ret+40(FP)
	RET
