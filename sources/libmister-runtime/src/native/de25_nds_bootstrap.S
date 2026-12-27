@ SPDX-License-Identifier: GPL-3.0-or-later
@ Original, position independent entry stub. Runs from main RAM on both
@ cores. Each build reads its own entry point out of the loaded NTR header.
.syntax unified
.arm
.global _start
_start:
.ifdef ARM9
    .cpu arm946e-s
    @ Direct-start software expects LCDs to be powered before it enables layers.
    ldr r0, =0x04000304
    ldr r1, =0x820f
    strh r1, [r0]
    mov r1, #0
    ldr r0, =0x0300000a
    mcr p15, 0, r0, c9, c1, 0
    mov r0, #0x20
    mcr p15, 0, r0, c9, c1, 1
    ldr r0, =0x52078
    mcr p15, 0, r0, c1, c0, 0
    ldr sp, =0x03003fc0
    msr cpsr_c, #0xd2
    ldr sp, =0x03003f80
    msr cpsr_c, #0x1f
    ldr sp, =0x03002f7c
    ldr r0, =0x027ffe24
.else
    .cpu arm7tdmi
    ldr sp, =0x0380ffc0
    msr cpsr_c, #0xd2
    ldr sp, =0x0380ff80
    msr cpsr_c, #0x1f
    ldr sp, =0x0380fd80
    ldr r0, =0x027ffe34
.endif
    ldr lr, [r0]
    mov r0, #0
    bx lr
.ltorg
