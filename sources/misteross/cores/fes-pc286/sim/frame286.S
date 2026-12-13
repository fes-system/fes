/* SPDX-License-Identifier: MIT */
/* Real-mode DOS probe for stack frames, arithmetic and the BIOS timer. */
.code16
.arch i286
.global _start
_start:
    movw %sp, old_sp
    movw %bp, old_bp
    smsw %cx
    testw $1, %cx
    jnz fail
    enter $0, $0
    cmpw %bp, %sp
    jne fail
    leave
    /* Build two caller locals and a level-three display. */
    enter $8, $0
    movw $0x1234, -2(%bp)
    movw $0x5678, -4(%bp)
    movw %bp, %dx
    movw %sp, %bx
    subw $2, %bx
    enter $6, $3
    cmpw %bx, %bp
    jne fail
    cmpw %dx, (%bp)
    jne fail
    cmpw $0x1234, -2(%bp)
    jne fail
    cmpw $0x5678, -4(%bp)
    jne fail
    cmpw %bp, -6(%bp)
    jne fail
    movw %bp, %ax
    subw $12, %ax
    cmpw %ax, %sp
    jne fail
    leave
    cmpw %dx, %bp
    jne fail
    leave
    cmpw old_sp, %sp
    jne fail
    cmpw old_bp, %bp
    jne fail
    movb $'2', stage
    movw $lookup, %bx
    movw $2, %ax
    xlat
    cmpb $45, %al
    jne fail
    aam
    cmpw $0x0405, %ax
    jne fail
    pusha
    xorw %ax, %ax
    popa
    aad
    cmpw $45, %ax
    jne fail
    /* Decimal corrections borrow or carry into the next digit. */
    movw $0x0099, %ax
    addb $1, %al
    daa
    jnc fail
    cmpw $0, %ax
    jne fail
    subb $1, %al
    das
    jnc fail
    cmpw $0x0099, %ax
    jne fail
    movw $0x0409, %ax
    addb $1, %al
    aaa
    jnc fail
    cmpw $0x0500, %ax
    jne fail
    subb $1, %al
    aas
    jnc fail
    cmpw $0x0409, %ax
    jne fail
    movb $'3', stage
    .include "at_ticks.inc"
    movw $good, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c00, %ax
    int $0x21
fail:
    sti
    /* A failed comparison may have left either frame active. */
    movw old_sp, %sp
    movw old_bp, %bp
    movw $bad, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c01, %ax
    int $0x21
lookup: .byte 0, 1, 45
old_sp: .word 0
old_bp: .word 0
good: .ascii "FRAME286 PASS SMSW ENTER LEAVE XLAT AAM PUSHA POPA AAD DAA DAS AAA AAS TICKS\r\n$"
bad: .ascii "FRAME286 FAIL stage "
stage: .ascii "1\r\n$"
