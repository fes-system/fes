@ SPDX-License-Identifier: GPL-3.0-or-later
@ The original title uses the FPGA save bus to access its FAT12 public volume.
.syntax unified
.arm
.global _start
_start:
    ldr r4, =0x040001a0
    ldr r5, =0x02014000
wait9:
    ldr r0, [r5]
    cmp r0, #1
    bne wait9
    bl read_score
    cmp r7, #255
    beq new_game
    cmp r7, #2
    moveq r0, #2
    movne r0, #255
    b report
new_game:
    mov r0, #1
    str r0, [r5, #4]
wait_save:
    ldr r0, [r5]
    cmp r0, #2
    bne wait_save
    mov r0, #6
    bl last
    mov r0, #2
    bl send
    mov r0, #10                      @ SCORE.DAT starts at sector 5
    bl send
    mov r0, #0
    bl send
    mov r0, #2
    bl last
poll:
    mov r0, #5
    bl send
    mov r0, #0
    bl last
    tst r0, #1
    bne poll
    bl read_score
    cmp r7, #2
    moveq r0, #3
    movne r0, #255
report:
    str r0, [r5, #4]
halt:
    b halt
read_score:
    mov r8, lr
    mov r0, #3
    bl send
    mov r0, #10
    bl send
    mov r0, #0
    bl send
    mov r0, #0
    bl last
    mov r7, r0
    bx r8
send:
    ldr r1, =0xa040
    b xfer
last:
    ldr r1, =0xa000
xfer:
    strh r1, [r4]
    strb r0, [r4, #2]
busy:
    ldrh r1, [r4]
    tst r1, #128
    bne busy
    ldrb r0, [r4, #2]
    bx lr
