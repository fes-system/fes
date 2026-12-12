/* SPDX-License-Identifier: MIT */
/* Reset harness for the exact LUTE286 loops. The COM normally runs at
 * offset 100h. Preserve code and data alignment and skip DOS and IRQs. */
.code16
.arch i286
.word count
step: .word 0
loops: .word 0
ram: .byte 0

.org 0x100
.set LUTE286, 1
.include "warm286.S"

.org 0x8000
start:
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %ss
    movw $0x7000, %sp
    movb $0x62, %al
    outb %al, $0x22
    movb $0x18, %al
    outb %al, $0x23
    movb $0x6b, %al
    outb %al, $0x22
    movb ram, %al
    outb %al, $0x23
    movw $0, count
    movw step, %ax
    orw %ax, %ax
    jnz note
    jmp calibrate
note:
    movw $args, %bp
    movw %ax, 14(%bp)
    movw loops, %ax
    movw %ax, delay
    movw 10(%bp), %cx
    xorw %dx, %dx
    movw $20000, %bx
    jmp pass

.org 0xfff0
    ljmp $0, $start
