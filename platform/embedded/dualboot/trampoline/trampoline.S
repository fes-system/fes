/* SPDX-License-Identifier: BSD-3-Clause */
#include "dualboot_abi.h"

.section .text.entry, "ax"
.global _start
.global trampoline_enter_el2
.global trampoline_branch_bl31
.global trampoline_park
.global dualboot_vectors

/* Entered in EL3 at 0x80000000 from vendor SPL with x0=bl31_params, x1=fdt_addr.
 * Code before `br x16` executes position-independently from 0x80000000 while
 * linked at FES_DUALBOOT_OCRAM_BASE (0x40000). */
_start:
	msr	daifset, #0xf
	isb
	mov	x20, x0
	mov	x21, x1
	mrs	x22, scr_el3
	mrs	x23, cptr_el3
	mrs	x24, vbar_el3
	mrs	x25, icc_sre_el3
	mrs	x26, mdcr_el3

	adr	x9, _start
	ldr	x10, =FES_DUALBOOT_OCRAM_BASE
	ldr	x11, =__image_copy_size
.Lcopy_ocram:
	cbz	x11, .Lcopy_done
	ldp	x12, x13, [x9], #16
	stp	x12, x13, [x10], #16
	sub	x11, x11, #16
	b	.Lcopy_ocram
.Lcopy_done:
	ldr	x10, =__bss_start
	ldr	x11, =__bss_end
.Lzero_bss:
	cmp	x10, x11
	b.hs	.Lbss_done
	stp	xzr, xzr, [x10], #16
	b	.Lzero_bss
.Lbss_done:
	dsb	sy
	ic	iallu
	dsb	sy
	isb

	ldr	x16, =.Ltrampoline_relocated
	br	x16

.section .text, "ax"
.Ltrampoline_relocated:
	ldr	x10, =FES_DUALBOOT_STACK_TOP
	mov	sp, x10

	/* Stash initial EL3 sysregs on OCRAM stack before calling C init. */
	sub	sp, sp, #48
	stp	x22, x23, [sp, #0]
	stp	x24, x25, [sp, #16]
	str	x26, [sp, #32]

	mov	x0, x20
	mov	x1, x21
	mov	x2, sp
	bl	trampoline_ocram_init
	add	sp, sp, #48

	/* x0 holds next EL2 entry (0x80200000). Never returns. */
	b	trampoline_enter_el2

/* void trampoline_enter_el2(uint64_t next_pc) __attribute__((noreturn)) */
trampoline_enter_el2:
	ldr	x8, =dualboot_vectors
	msr	vbar_el3, x8
	ldr	x8, =0x501		/* SCR_EL3: NS=1, HCE=1, RW=1 */
	msr	scr_el3, x8
	msr	cptr_el3, xzr
	msr	mdcr_el3, xzr
	mrs	x8, icc_sre_el3
	mov	x9, #0x9
	orr	x8, x8, x9		/* Enable | SRE so EL2 GICv3 access doesn't trap */
	msr	icc_sre_el3, x8

	mrs	x8, midr_el1
	msr	vpidr_el2, x8
	mrs	x8, mpidr_el1
	msr	vmpidr_el2, x8
	mov	x8, #0x33ff
	msr	cptr_el2, x8
	mov	x8, #3			/* CNTHCTL_EL2: EL1PCTEN | EL1PCEN */
	msr	cnthctl_el2, x8
	msr	cntvoff_el2, xzr
	msr	vttbr_el2, xzr
	mov	x8, #(1 << 31)		/* HCR_EL2.RW = 1 (AArch64 EL1) */
	msr	hcr_el2, x8
	ldr	x8, =0x30c50830
	msr	sctlr_el2, x8

	ldr	x8, =0x3c9		/* EL2h, DAIF masked */
	msr	spsr_el3, x8
	msr	elr_el3, x0
	isb
	mov	x0, #0
	mov	x1, #0
	mov	x2, #0
	mov	x3, #0
	eret

/* void trampoline_branch_bl31(uint64_t target, uint64_t g_x0, uint64_t g_x1,
 *                             uint64_t g_x2, uint64_t g_x3, uint64_t g_x4,
 *                             const uint64_t *sysregs) __attribute__((noreturn)) */
trampoline_branch_bl31:
	msr	daifset, #0xf
	mov	x19, x0
	mov	x20, x1
	mov	x21, x2
	mov	x22, x3
	mov	x23, x4
	mov	x24, x5
	mov	x25, x6

	/* Ensure SCTLR_EL3 has MMU, D-cache, I-cache, and endianness traps cleared. */
	mrs	x8, sctlr_el3
	ldr	x9, =((1 << 0) | (1 << 2) | (1 << 12) | (3 << 24))
	bic	x8, x8, x9
	msr	sctlr_el3, x8

	ldp	x8, x9, [x25, #0]
	msr	scr_el3, x8
	msr	cptr_el3, x9
	ldp	x8, x9, [x25, #16]
	msr	vbar_el3, x8
	msr	icc_sre_el3, x9
	ldr	x8, [x25, #32]
	msr	mdcr_el3, x8

	dsb	sy
	ic	iallu
	dsb	sy
	isb

	ldr	x8, =FES_DUALBOOT_HANDOFF_SP
	mov	sp, x8

	mov	x0, x20
	mov	x1, x21
	mov	x2, x22
	mov	x3, x23
	mov	x4, x24
	mov	x5, #0
	mov	x6, #0
	mov	x7, #0
	br	x19

trampoline_park:
	msr	daifset, #0xf
.Lpark_loop:
	wfe
	b	.Lpark_loop

	.balign 2048
dualboot_vectors:
	/* Current EL with SP0 */
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	/* Current EL with SPx */
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	/* Lower EL using AArch64 */
	b	.Llower_el_sync
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	/* Lower EL using AArch32 */
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128
	b	trampoline_park
	.balign 128

.Llower_el_sync:
	sub	sp, sp, #256
	stp	x0,  x1,  [sp, #(0 * 16)]
	stp	x2,  x3,  [sp, #(1 * 16)]
	stp	x4,  x5,  [sp, #(2 * 16)]
	stp	x6,  x7,  [sp, #(3 * 16)]
	stp	x8,  x9,  [sp, #(4 * 16)]
	stp	x10, x11, [sp, #(5 * 16)]
	stp	x12, x13, [sp, #(6 * 16)]
	stp	x14, x15, [sp, #(7 * 16)]
	stp	x16, x17, [sp, #(8 * 16)]
	stp	x18, x19, [sp, #(9 * 16)]
	stp	x20, x21, [sp, #(10 * 16)]
	stp	x22, x23, [sp, #(11 * 16)]
	stp	x24, x25, [sp, #(12 * 16)]
	stp	x26, x27, [sp, #(13 * 16)]
	stp	x28, x29, [sp, #(14 * 16)]
	stp	x30, xzr, [sp, #(15 * 16)]

	mrs	x9, esr_el3
	lsr	x10, x9, #26
	cmp	x10, #0x17		/* EC == SMC64 */
	b.ne	trampoline_park

	mov	x0, sp
	bl	trampoline_smc_handler

	ldp	x30, xzr, [sp, #(15 * 16)]
	ldp	x28, x29, [sp, #(14 * 16)]
	ldp	x26, x27, [sp, #(13 * 16)]
	ldp	x24, x25, [sp, #(12 * 16)]
	ldp	x22, x23, [sp, #(11 * 16)]
	ldp	x20, x21, [sp, #(10 * 16)]
	ldp	x18, x19, [sp, #(9 * 16)]
	ldp	x16, x17, [sp, #(8 * 16)]
	ldp	x14, x15, [sp, #(7 * 16)]
	ldp	x12, x13, [sp, #(6 * 16)]
	ldp	x10, x11, [sp, #(5 * 16)]
	ldp	x8,  x9,  [sp, #(4 * 16)]
	ldp	x6,  x7,  [sp, #(3 * 16)]
	ldp	x4,  x5,  [sp, #(2 * 16)]
	ldp	x2,  x3,  [sp, #(1 * 16)]
	ldp	x0,  x1,  [sp, #(0 * 16)]
	add	sp, sp, #256
	eret
