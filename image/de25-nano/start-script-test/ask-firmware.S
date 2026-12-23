/*
 * The program that the start script writes into memory and starts with "go":
 * returns 0 if the chip's firmware is the one in FES's flash contents, else 1.
 * U-Boot has no command for this question, but asks the secure monitor in the
 * same way for its own mailbox commands. scripts/de25_boot_contract.py holds the
 * words; run.py compares them with this file. It uses only registers that a
 * function may change.
 *
 * The secure monitor writes the answer past the caches and then cleans them. So
 * the zeros must leave the cache before the call, or they would overwrite the
 * answer, and the read after it must not come from the cache. The virtual
 * machine of run.py has no caches: only a board can test that.
 */
	.text
	adr	x5, answer
	stp	xzr, xzr, [x5]
	dc	civac, x5
	dsb	sy
	mov	w0, #0x3c		/* INTEL_SIP_SMC_MBOX_SEND_CMD */
	movk	w0, #0xc200, lsl #16
	mov	x1, #4			/* CONFIG_STATUS */
	mov	x2, #0			/* no arguments */
	mov	x3, #0
	mov	x4, #0			/* not urgent */
	mov	x6, #6			/* words of answer */
	mov	x7, #0
	smc	#0
	orr	x0, x0, x1		/* the call's and the mailbox's status */
	cbnz	x0, no
	adr	x5, answer
	dc	civac, x5
	dsb	sy
	ldr	w1, answer + 4		/* the firmware's version */
	and	w1, w1, #0xffffff
	mov	w2, #0x0300		/* 26.3.0 */
	movk	w2, #0x1a, lsl #16
	cmp	w1, w2
	cset	w0, ne
	ret
no:	mov	w0, #1
	ret
	.balign	64
answer:
