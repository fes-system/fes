/*
 * Stands in for Linux: says that it was started, writes the device tree that
 * it got to the serial port in hex, and ends the virtual machine.
 */
	.text
	b	start
	.long	0
	.quad	0, 0x10000, 0xa, 0, 0, 0
	.ascii	"ARM\x64"
	.long	0
start:	mov	x20, x0
	ldr	x21, =0x09000000	/* UART */
	adr	x1, hello
1:	ldrb	w0, [x1], #1
	cbz	w0, 2f
	str	w0, [x21]
	b	1b
2:	ldr	w22, [x20, #4]		/* total size */
	rev	w22, w22
	adr	x3, digits
3:	ldrb	w0, [x20], #1
	lsr	w1, w0, #4
	and	w0, w0, #15
	ldrb	w1, [x3, x1]
	ldrb	w0, [x3, x0]
	str	w1, [x21]
	str	w0, [x21]
	subs	w22, w22, #1
	b.ne	3b
	mov	w0, #10
	str	w0, [x21]
	mov	x0, #0x18		/* semihosting: end */
	adr	x1, ended
	hlt	#0xf000
4:	wfi
	b	4b
	.balign	8
ended:	.quad	0x20026, 0
hello:	.asciz	"\nLINUX "
digits:	.ascii	"0123456789abcdef"
	.balign	8
	.ltorg
