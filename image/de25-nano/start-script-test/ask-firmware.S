/*
 * The program that the start script writes into memory and starts with "go":
 * asks the secure monitor which firmware the chip runs and leaves the version
 * in `answer`, or 0 if there was no answer in three tries. U-Boot has no command
 * for this question. Linux's FPGA manager asks the same at every start.
 *
 * The monitor gives up after about 0.4 s, so this ends within 2 s. The version
 * comes back in a register: no memory is shared with the monitor.
 * scripts/de25_boot_contract.py holds the words; run.py compares them.
 */
	.text
	stp	x19, x20, [sp, #-16]!	/* the monitor may change x0 to x17 */
	mov	w19, #3
ask:	mov	w0, #0x1f		/* INTEL_SIP_SMC_FIRMWARE_VERSION */
	movk	w0, #0xc200, lsl #16
	mov	x1, #0
	mov	x2, #0
	smc	#0
	cbz	x0, store
	subs	w19, w19, #1
	b.eq	end
	mrs	x0, cntfrq_el0		/* a quarter of a second */
	mrs	x20, cntpct_el0
	add	x20, x20, x0, lsr #2
wait:	isb
	mrs	x0, cntpct_el0
	cmp	x0, x20
	b.lo	wait
	b	ask
store:	adr	x0, answer
	str	w1, [x0]
end:	ldp	x19, x20, [sp], #16
	mov	w0, #0
	ret
	.balign	8
answer:	.quad	0
