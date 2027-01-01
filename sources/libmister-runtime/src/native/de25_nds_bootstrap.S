@ SPDX-License-Identifier: GPL-3.0-or-later
@ Original, position independent entry stub. Runs from main RAM on both
@ cores. Each build reads its own entry point out of the loaded NTR header.
.syntax unified
.arm
.global _start
_start:
.ifdef TWL
    @ Move both PCs to the first 4 MiB before ARM9 changes the RAM mirrors.
    bic r0, pc, #0x00400000
    bx r0
    ldr r4, =0x023ffb00         @ MBK1..9 records from the cartridge header
    ldr r5, =0x04004040
    mov r2, #1
.ifdef ARM9
1:  ldr r1, [r4, #0x40]
    cmp r1, #1
    bne 1b
    mov r0, #0x8000
    str r0, [r5, #-0x38]       @ SCFG_EXT9 selects 16 MiB
    mov r3, #0
2:  ldr r1, [r4, r3]
    str r1, [r5, r3]
    add r3, r3, #4
    cmp r3, #32
    blo 2b
    ldr r0, =0x04000247
    ldrb r1, [r4, #47]
    strb r1, [r0]
    str r2, [r4, #0x44]
3:  ldr r1, [r4, #0x48]
    cmp r1, #1
    bne 3b
.else
    str r2, [r4, #0x40]
1:  ldr r1, [r4, #0x44]
    cmp r1, #1
    bne 1b
    add r3, r4, #32
    add r0, r5, #20
    ldmia r3, {r6-r9}
    stmia r0, {r6-r9}
    str r2, [r4, #0x48]
.endif
.endif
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
.ifdef TWL
    ldr r0, =0x02fffe24
.else
    ldr r0, =0x027ffe24
.endif
.else
    .cpu arm7tdmi
    ldr sp, =0x0380ffc0
    msr cpsr_c, #0xd2
    ldr sp, =0x0380ff80
    msr cpsr_c, #0x1f
    ldr sp, =0x0380fd80
.ifdef TWL
    ldr r0, =0x02fffe34
.else
    ldr r0, =0x027ffe34
.endif
.endif
    ldr lr, [r0]
.ifdef TWL
    mov r12, lr
.endif
    mov r0, #0
    bx lr
.ltorg
