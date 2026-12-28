@ SPDX-License-Identifier: GPL-3.0-or-later
@ Show the ARM7 key word on both backdrops. Bits 0..9 are KEYINPUT,
@ bits 10..11 are X and Y, bit 12 is pen contact. Bit 14 means live.
.syntax unified
.arm
.global _start
.ifdef ARM7
.cpu arm7tdmi
_start:
    ldr r4, =0x04000184
    mov r0, #0x8000
    strh r0, [r4]
    ldr r5, =0x04000130
    mov r6, #0
    ldr r7, =0x3ff
poll:
    ldrh r0, [r5]
    ldrh r1, [r5, #6]
    bic r0, r7, r0
    mvn r1, r1
    tst r1, #0x40
    orrne r0, #0x1000
    and r1, #3
    orr r0, r0, r1, lsl #10
    orr r0, #0x4000
    cmp r0, r6
    beq poll
    ldrh r2, [r4]
    tst r2, #2
    bne poll
    str r0, [r4, #4]
    mov r6, r0
    b poll
.else
.cpu arm946e-s
_start:
    ldr r4, =0x04000184
    mov r0, #0x8000
    strh r0, [r4]
    mov r1, #0x04000000
    mov r0, #0x10000
    str r0, [r1]
    add r1, #0x1000
    str r0, [r1]
    mov r5, #0x05000000
    ldr r6, =0x04100000
wait:
    ldrh r0, [r4]
    tst r0, #0x100
    bne wait
    ldr r0, [r6]
    str r0, [r5]
    str r0, [r5, #0x400]
    b wait
.endif
.ltorg
