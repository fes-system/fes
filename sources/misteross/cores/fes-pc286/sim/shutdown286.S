/* SPDX-License-Identifier: MIT */
/* Test RAM for the AT reset fixture. Start with a pending 09h return.
 * The guest builds the next frame itself, then forces shutdown twice. */
.code16
.arch i286
ram_start:
.org 0x467
    .word 0x400, 0x40
.org 0x800
    .word 0, 0                          /* DS, ES */
    .word 0, 0, 0, 0, 0, 0, 2, 0       /* POPA, CX = 2 */
    .word enter - ram_start, 0, 2       /* IRET */
.org 0x1000
enter:
    movw $0x1234, %bx
    pushf
    pushw %cs
    pushw $(resume - ram_start)
    pusha
    pushw $0x34
    pushw $0x12
    movw %sp, 0x467
    movw %ss, 0x469
    lidt empty_idt - ram_start
    movw $1, %ax
    lmsw %ax
    movb $0x8f, %al
    outb %al, $0x70
    movb $9, %al
    outb %al, $0x71
    int3
    hlt
resume:
    smsw %ax
    testb $1, %al
    jnz failed
    cmpw $0x1234, %bx
    jne failed
    movw %ds, %ax
    cmpw $0x12, %ax
    jne failed
    movw %es, %ax
    cmpw $0x34, %ax
    jne failed
    movw %ss, %ax
    cmpw $0x40, %ax
    jne failed
    cmpw $0x41a, %sp
    jne failed
    xorw %ax, %ax
    movw %ax, %ds
    loop enter
    movb $0x28, %al
    outb %al, $0x80
failed:
    hlt
empty_idt:
    .word 0, 0, 0
