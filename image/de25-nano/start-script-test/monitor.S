/*
 * Stands in for the board's secure monitor: starts U-Boot at EL2 and answers
 * the one question of the start script as the test asked, at SIM.
 */
#define SIM	0x90000000	/* +0 status, +4 firmware, +8 tries without answer */
#define UART	0x09000000
	.text
	.global	_start
_start:	adr	x0, vectors
	msr	vbar_el3, x0
	mov	x0, #0x531		/* EL2 is 64-bit and non-secure, HVC on */
	msr	scr_el3, x0
	msr	cptr_el3, xzr
	ldr	x0, =62500000
	msr	cntfrq_el0, x0
	mov	x0, #0x3c9		/* EL2h, no interrupts */
	msr	spsr_el3, x0
	ldr	x0, =0x60000000
	msr	elr_el3, x0
	mov	x0, #0
	mov	x1, #0
	eret

	.balign	2048
vectors:
	.org	vectors + 0x400
	ldr	w11, =0xc200001f
	cmp	x0, x11
	ccmp	x1, #0, #0, eq
	ccmp	x2, #0, #0, eq
	adr	x10, right
	adr	x11, wrong
	csel	x10, x10, x11, eq
	ldr	x9, =UART
1:	ldrb	w11, [x10], #1
	str	w11, [x9]
	cbnz	w11, 1b
	ldr	x9, =SIM
	ldr	w0, [x9]
	ldr	w1, [x9, #4]
	ldr	w10, [x9, #8]
	cbz	w10, done
	sub	w10, w10, #1
	str	w10, [x9, #8]
	mov	x0, #4			/* no answer this time */
done:	/* The calling rules let a monitor change these. */
	mov	x2, #-1
	mov	x3, #-1
	mov	x4, #-1
	mov	x5, #-1
	mov	x6, #-1
	mov	x7, #-1
	mov	x8, #-1
	mov	x9, #-1
	mov	x10, #-1
	mov	x11, #-1
	mov	x12, #-1
	mov	x13, #-1
	mov	x14, #-1
	mov	x15, #-1
	mov	x16, #-1
	mov	x17, #-1
	eret
right:	.asciz	"\nSIM question\n"
wrong:	.asciz	"\nSIM wrong question\n"
	.balign	8
	.ltorg
	.org	vectors + 0x800
