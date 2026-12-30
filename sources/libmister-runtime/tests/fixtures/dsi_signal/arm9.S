@ SPDX-License-Identifier: GPL-3.0-or-later
@ Signal Match: press A on yellow, Right on cyan, then Start on purple.
.syntax unified
.arm
.global _start
_start:
    ldr r4, =0x02014000
    ldr r5, =0x04000130
    ldr r6, =0x04000204
    mov r0, #0x800
    strh r0, [r6]                    @ ARM7 owns the save bus
    mov r0, #1
    str r0, [r4]
    ldr r1, =0x04000000
    ldr r0, =0x8203
    str r0, [r1, #0x304]
    mov r0, #0x10000
    str r0, [r1]
    add r1, #0x1000
    str r0, [r1]
loaded:
    ldr r0, [r4, #4]
    cmp r0, #0
    beq loaded
    cmp r0, #2
    ldreq r0, =0x7c00
    beq finish
    cmp r0, #1
    bne fail
    ldr r0, =0x03ff
    bl paint
wait_a:
    ldrh r1, [r5]
    tst r1, #1
    bne wait_a
    ldr r0, =0x7fe0
    bl paint
wait_right:
    ldrh r1, [r5]
    tst r1, #16
    bne wait_right
    ldr r0, =0x7c1f
    bl paint
wait_start:
    ldrh r1, [r5]
    tst r1, #8
    bne wait_start
    mov r0, #2
    str r0, [r4]
saved:
    ldr r0, [r4, #4]
    cmp r0, #1
    beq saved
    cmp r0, #3
    bne fail
    mov r0, #0x3e0
    b finish
fail:
    mov r0, #31
finish:
    bl paint
halt:
    b halt
paint:
    mov r1, #0x05000000
    strh r0, [r1]
    add r1, #0x400
    strh r0, [r1]
    bx lr
