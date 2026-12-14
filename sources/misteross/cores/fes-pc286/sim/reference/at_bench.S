/* SPDX-License-Identifier: MIT */
/* Small reset ROM for the optional TOPBENCH instruction streams. Leave
 * interrupts masked as in the timed code, but run refresh from PIT1. */
.code16
.arch i286

/* Unhooked timer callback and TOPBENCH's local interrupt test. */
.org 0x70
.word 0x300, 0
.org 0x300
    iret

.org 0x1000
.incbin "body.bin"
.org 0x2200
.word 0x3000, 0, 0x3102, 0

.org 0x8000
start:
    movb $0x62, %al
    outb %al, $0x22
    movb $0x18, %al
    outb %al, $0x23
    movb $0x6b, %al
    outb %al, $0x22
    movb $3 + 32*ram_wait, %al
    outb %al, $0x23
    movb $0x54, %al
    outb %al, $0x43
    movb $18, %al
    outb %al, $0x41
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %es
    movw %ax, %ss
    movw $0x9000, %sp
    ljmp $0, $0x1000

.org 0xfff0
    ljmp $0, $start
