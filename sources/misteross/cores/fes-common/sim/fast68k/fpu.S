| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the fast 680x0's FPU: what it leaves to software and the state frames for that, exceptions, conditions
| and access errors. Random instructions are in gen_fpu.py. Ends with 1 at FFFFF0, or with the number of the first test
| that fails.
    .text
    .cpu 68040
DONE = 0xFFFFF0
CONFIG = 0xFFFFD0
BAD = 0xE00000
    .long   0x00700000, start
    .rept   254
    .long   handler
    .endr

| Every exception ends up here. It copies the frame and the FPU's state, forgets an FPU exception and goes on at `resume`,
| if that is set.
handler:
    movem.l %d0/%a0-%a1,-(%sp)
    addq.l  #1,count
    lea     12(%sp),%a0
    lea     frame,%a1
    moveq   #14,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    move.w  18(%sp),%d0
    and.w   #0xFFF,%d0
    cmp.w   #0x2C,%d0
    beq     2f
    cmp.w   #0xC0,%d0
    blo     4f
    cmp.w   #0xDC,%d0
    bhi     4f
2:  clr.l   again
    fsave   again
    lea     again,%a0
    lea     state,%a1
    moveq   #24,%d0
3:  move.l  (%a0)+,(%a1)+
    dbra    %d0,3b
    clr.l   again+24                    | E1 of the short frame
    cmp.b   #0x60,again+1
    bne     3f
    clr.l   again+72                    | and of the long one
3:  frestore again
4:  move.l  resume,%d0
    beq     5f
    clr.l   resume
    move.l  %d0,14(%sp)
    move.w  18(%sp),%d0                 | the PC of an access error's frame does not count: make it a short one
    and.w   #0xF000,%d0
    cmp.w   #0x7000,%d0
    bne     5f
    move.w  12(%sp),64(%sp)
    move.l  14(%sp),66(%sp)
    clr.w   70(%sp)
    movem.l (%sp)+,%d0/%a0-%a1
    lea     52(%sp),%sp
    rte
5:  movem.l (%sp)+,%d0/%a0-%a1
    rte

    .macro  test n
    move.w  #\n,number
    clr.l   count
    clr.l   resume
    .endm
    .macro  want size, value, at
    cmp.\size #\value,\at
    bne     fail
    .endm
    .macro  framed fv, pc               | one exception: format and vector, and the frame's PC
    want    l, 1, count
    want    w, \fv, frame+6
    want    l, \pc, frame+2
    .endm
    .macro  short cmd, stag, dtag       | the state frame of an instruction for software
    want    l, 0x41300000, state
    want    w, \cmd, state+16
    want    b, \stag, state+12
    want    b, \dtag, state+20
    .endm
    .macro  extended e, h, l, at
    want    l, \e<<16, \at
    want    l, \h, \at+4
    want    l, \l, \at+8
    .endm

fail:
    move.w  number,%d0
    move.w  %d0,DONE
    bra     .

start:
    move.l  CONFIG,%d0
    movec   %d0,%cacr
    move.w  #0x2700,%sr

| State frames ---------------------------------------------------------------------------
    test    2                           | after a reset
    move.l  #-1,area
    move.l  #-1,area+4
    fsave   area
    want    l, 0, area
    want    l, -1, area+4
    fmovem.x %fp0-%fp7,area
    extended 0x7FFF, -1, -1, area
    extended 0x7FFF, -1, -1, area+84
    fmovem.l %fpcr/%fpsr/%fpiar,area
    want    l, 0, area
    want    l, 0, area+4
    want    l, 0, area+8
    test    3                           | in use
    fnop
    move.l  %sp,%a1
    fsave   -(%sp)
    want    l, 0x41000000, (%sp)
    lea     4(%sp),%a0
    cmp.l   %a0,%a1
    bne     fail
    frestore (%sp)+
    cmp.l   %sp,%a1
    bne     fail
    test    4                           | a null frame resets, an idle one does not
    fmove.l #0x12345678,%fp3
    fmove.l #0xF0,%fpcr
    fsave   area
    frestore area
    fmove.l %fp3,%d0
    want    l, 0x12345678, %d0
    clr.l   area
    frestore area
    fmove.l %fpcr,%d0
    want    l, 0, %d0
    fmove.x %fp3,area
    extended 0x7FFF, -1, -1, area
    clr.l   area
    frestore area
    fsave   area
    want    l, 0, area

| Instructions for software -------------------------------------------------------------
    test    10                          | FSIN between registers
    fmove.l #1,%fp1
    fmove.l #-6,%fp0
    move.l  #r10,resume
t10: fsin.x %fp1,%fp0
n10: move.l #r10,resume
    fnop
    bra     fail
r10: framed 0x202C, n10
    short   0x040E, 0x10, 0x00
    extended 0x3FFF, 0x80000000, 0, state+40
    extended 0xC001, 0xC0000000, 0, state+28
    fmove.l %fpiar,%d0
    want    l, t10, %d0
    fmove.x %fp0,area                   | and nothing has changed
    extended 0xC001, 0xC0000000, 0, area
    test    11                          | from memory, with (An)+
    lea     half,%a2
    move.l  #r11,resume
    fetox.d (%a2)+,%fp2
n11: bra    fail
r11: framed 0x202C, n11
    want    l, half, frame+8
    short   0x5510, 0x10, 0x60
    extended 0x3FFE, 0x80000000, 0, state+40
    cmp.l   #half+8,%a2
    bne     fail
    test    12                          | -(An) and an index
    lea     half+8,%a2
    move.l  #r12,resume
    flogn.d -(%a2),%fp0
n12: bra    fail
r12: framed 0x202C, n12
    want    l, half, frame+8
    cmp.l   #half,%a2
    bne     fail
    test    13
    moveq   #2,%d1
    lea     half,%a2
    move.l  #r13,resume
    fatan.x (4,%a2,%d1.l*2),%fp0
n13: bra    fail
r13: framed 0x202C, n13
    want    l, half+8, frame+8
    extended 0x4000, 0x80000000, 1, state+40
    test    14                          | an immediate and a data register
    move.l  #r14,resume
    fcosh.s #0x40400000,%fp0
n14: bra    fail
r14: framed 0x202C, n14
    extended 0x4000, 0xC0000000, 0, state+40
    move.w  #-3,%d3
    clr.l   count
    move.l  #r14b,resume
    fintrz.w %d3,%fp0
n14b: bra   fail
r14b: framed 0x202C, n14b
    extended 0xC000, 0xC0000000, 0, state+40
    test    15                          | FMOVECR
    move.l  #r15,resume
    fmovecr #0,%fp4
n15: bra    fail
r15: framed 0x202C, n15
    want    l, 0x41300000, state
    want    w, 0x5E00, state+16
    test    16                          | tags of the operands: zero, infinity, NaN, denormal
    fmove.l #0,%fp1
    fmove.s #0x7F800000,%fp2
    move.l  #r16,resume
    frem.x  %fp1,%fp2
n16: bra    fail
r16: framed 0x202C, n16
    short   0x0525, 0x30, 0x40
    fmove.x tiny,%fp1
    fmovem.x nan,%fp2
    clr.l   count
    move.l  #r16b,resume
    fscale.x %fp1,%fp2
n16b: bra   fail
r16b: framed 0x202C, n16b
    short   0x0526, 0x90, 0x60
    extended 0, 0x00001000, 1, state+40
    extended 0x7FFF, 0x12345678, 0x9ABCDEF0, state+28
    test    17                          | RTE goes on after it
    moveq   #0,%d0
    fsin.x  %fp1,%fp0
    addq.l  #1,%d0
    want    l, 1, count
    want    l, 1, %d0

    test    20                          | packed decimal in
    fmove.l #7,%fp0
    move.l  #r20,resume
t20: fadd.p decimal,%fp0
n20: bra    fail
r20: framed 0x00DC, n20
    want    l, 0x41600000, state
    want    w, 0x4C22, state+64
    want    l, 0x04000000, state+72
    want    l, 0x00010002, state+84     | word 0 in FPTEMP_LO, the others in ETEMP
    want    l, 0x34567890, state+92
    want    l, 0x12345678, state+96
    fmove.l %fpiar,%d0
    want    l, t20, %d0
    fmove.l %fp0,%d0
    want    l, 7, %d0
    test    21                          | packed decimal out
    lea     area,%a2
    move.l  #-1,area
    fmove.l #7,%fp5
    move.l  #r21,resume
    fmove.p %fp5,(%a2)+{#17}
n21: bra    fail
r21: framed 0x30DC, n21
    want    l, area, frame+8
    want    l, 0x41600000, state
    want    w, 0x6E91, state+64
    extended 0x4001, 0xE0000000, 0, state+88
    want    l, -1, area
    cmp.l   #area+12,%a2
    bne     fail
    test    22                          | with the factor in a data register
    moveq   #3,%d2
    move.l  #r22,resume
    fmove.p %fp5,area{%d2}
n22: bra    fail
r22: framed 0x30DC, n22
    want    w, 0x7EA0, state+64

| Software hands the converted operand back, as Commodore's library does: FE and the captured instruction runs
    test    25
    fmove.l #7,%fp0
    move.l  #r25,resume
    fadd.p  decimal,%fp0
    bra     fail
r25: move.w #0x4822,state+64
    move.b  #0xFE,state+8
    clr.b   state+60
    move.l  #0x40000000,state+88
    move.l  #0xA0000000,state+92
    clr.l   state+96
    clr.l   state+72
    frestore state
    fmove.d %fp0,area                   | 7 + 2.5
    want    l, 0x40230000, area
    want    l, 0, area+4

| Line F -------------------------------------------------------------------------------
    test    30                          | an operation that does not exist
    move.l  #r30,resume
t30: .short 0xF200, 0x007F
    bra     fail
r30: framed 0x002C, t30
    test    31                          | impossible addresses: FMOVE.D D0, FMOVE.X to a register, FMOVE.L FP0,#
    move.l  #r31,resume
t31: .short 0xF200, 0x5400
    bra     fail
r31: framed 0x002C, t31
    clr.l   count
    move.l  #r31b,resume
t31b: .short 0xF200, 0x6800
    bra     fail
r31b: framed 0x002C, t31b
    clr.l   count
    move.l  #r31c,resume
t31c: .short 0xF23C, 0x6000
    bra     fail
r31c: framed 0x002C, t31c
    test    32                          | in user mode
    move.w  #0,%sr
    lea     0x6F0000,%sp
    fmove.l #3,%fp0
    move.l  #r32,resume
t32: frestore area
    bra     fail
r32: framed 0x0020, t32
    clr.l   count
    move.l  #r32b,resume
t32b: fsave -(%sp)
    bra     fail
r32b: framed 0x0020, t32b
    fmove.l %fp0,%d0
    want    l, 3, %d0
    lea     r32c,%a0
    move.l  #r32c,resume
    or.w    #0x2700,%sr                 | the handler returns to user mode: leave it for good through a trap
r32c: move.l #r32d,0x80
    trap    #0
r32d: move.w #0x2700,%sr
    lea     0x700000,%sp
    move.l  #handler,0x80

| Conditions ---------------------------------------------------------------------------
    test    40                          | FTRAPcc
    fmove.l #0,%fp0
    move.l  #r40,resume
t40: ftrapeq
n40: bra    fail
r40: framed 0x201C, n40
    want    l, t40, frame+8
    ftrapne.w #1
    ftrapne.l #1
    want    l, 1, count
    clr.l   count
    move.l  #r40b,resume
t40b: ftrapeq.l #0x4E714E71
n40b: bra   fail
r40b: framed 0x201C, n40b
    test    41                          | a NaN in a condition that signals
    fmove.l #0,%fpsr
    fmovem.x nan,%fp1
    ftst.x  %fp1
    fsgt    %d0
    want    b, 0, %d0
    fmove.l %fpsr,%d0
    want    l, 0x0100C080, %d0          | the NaN is a signalling one, too
    want    l, 0, count
    fmove.l #0x8000,%fpcr               | and with the exception enabled
    fmove.l #0x01000000,%fpsr
    moveq   #0x55,%d0
    move.l  #r41,resume
t41: fsgt   %d0
    bra     fail
r41: framed 0x00C0, t41
    want    b, 0x55, %d0
    clr.l   count
    fmove.l #0x01000000,%fpsr
    move.l  #r41b,resume
t41b: fbgt  fail
    bra     fail
r41b: framed 0x00C0, t41b
    clr.l   count
    fmove.l #0x01000000,%fpsr
    lea     area,%a2
    move.b  #0x55,area
    move.l  #r41c,resume
t41c: fsge  (%a2)+
    bra     fail
r41c: framed 0x00C0, t41c
    want    b, 0x55, area
    cmp.l   #area,%a2
    bne     fail
    clr.l   count
    fmove.l #0x01000000,%fpsr
    moveq   #5,%d3
    move.l  #r41d,resume
t41d: fdbgt %d3,fail
    bra     fail
r41d: framed 0x00C0, t41d
    want    l, 5, %d3
    fseq    %d0                         | not one of those
    want    b, 0, %d0
    want    l, 1, count
    fmove.l #0,%fpcr

| Exceptions ---------------------------------------------------------------------------
    test    50                          | the next FPU instruction brings it, and has done nothing
    fmove.l #0x0400,%fpcr
    fmove.l #1,%fp0
    fmove.l #0,%fp1
    fmove.l #5,%fp2
    move.l  #r50,resume
t50: fdiv.x %fp1,%fp0
    nop
    moveq   #1,%d5
    lea     area,%a2
n50: fmove.l %fp2,(%a2)+
    bra     fail
r50: framed 0x00C8, n50
    want    l, 1, %d5
    cmp.l   #area,%a2
    bne     fail
    want    l, 0x41300000, state
    want    l, 0x04000000, state+24
    fmove.l %fpiar,%d0
    want    l, t50, %d0
    fmove.l #0,%fpcr
    fmove.l %fp0,%d0
    want    l, 1, %d0                   | the destination is as it was
    want    l, 1, count
    test    51                          | FSAVE does not bring it but takes it along, FRESTORE brings it back
    fmove.l #0x0400,%fpcr
    fdiv.x  %fp1,%fp0
    fsave   -(%sp)
    want    l, 0x41300000, (%sp)
    fnop
    want    l, 0, count
    frestore (%sp)+
    want    l, 0, count
    move.l  #r51,resume
t51: fnop
    bra     fail
r51: framed 0x00C8, t51
    fmove.l #0,%fpcr

| Access errors on reads; missing pages are in the random programs -----------------------
    test    60                          | nothing may have changed
    fmove.l #9,%fp0
    lea     BAD-4,%a2
    move.l  #r60,resume
t60: fmove.d (%a2)+,%fp0
    bra     fail
r60: want   l, 1, count
    cmp.l   #BAD-4,%a2
    bne     fail
    fmove.l %fp0,%d0
    want    l, 9, %d0
    clr.l   count
    lea     BAD+8,%a2
    move.l  #r60b,resume
    fadd.x  -(%a2),%fp0
    bra     fail
r60b: want  l, 1, count
    cmp.l   #BAD+8,%a2
    bne     fail
    fmove.l %fp0,%d0
    want    l, 9, %d0
    test    61
    lea     BAD-20,%a2
    fmove.l #11,%fp1
    move.l  #r61,resume
    fmovem.x (%a2)+,%fp0-%fp1
    bra     fail
r61: want   l, 1, count
    cmp.l   #BAD-20,%a2
    bne     fail
    test    63                          | the FPU goes on working
    fmove.l #20,%fp0
    fmul.l  #3,%fp0
    fmove.l %fp0,%d0
    want    l, 60, %d0

| FPU and integer registers -------------------------------------------------------------
    test    70                          | An from FPIAR and to it; a list in Dn
    move.l  #0x12345678,%a3
    fmove.l %a3,%fpiar
    fmove.l %fpiar,%a4
    cmp.l   #0x12345678,%a4
    bne     fail
    fmove.l #1,%fp0
    fmove.l #2,%fp1
    fmove.l #3,%fp7
    move.w  #0xC1,%d0
    lea     area,%a2
    fmovem.x %d0,(%a2)
    extended 0x3FFF, 0x80000000, 0, area
    extended 0x4000, 0x80000000, 0, area+12
    extended 0x4000, 0xC0000000, 0, area+24
    move.w  #0x83,%d0
    lea     area+36,%a2
    fmovem.x %d0,-(%a2)
    cmp.l   #area,%a2
    bne     fail
    extended 0x3FFF, 0x80000000, 0, area
    moveq   #0,%d0
    fmovem.x (%a2)+,%d0
    cmp.l   #area,%a2
    bne     fail
    test    71                          | FMOVE does not touch the integer flags, FDBcc neither
    move.w  #0x1F,%ccr
    fmove.l %fp7,%d0
    fdbne   %d0,1f
1:  move.w  %ccr,%d1
    want    w, 0x1F, %d1
    want    l, 0, count

    move.w  #1,DONE
    bra     .

    .balign 4
half: .long 0x3FE00000, 0
    .long   0x40000000, 0x80000000, 1
tiny: .long 0x00000000, 0x00001000, 1
nan: .long  0x7FFF0000, 0x12345678, 0x9ABCDEF0
decimal: .long 0x00010002, 0x34567890, 0x12345678
    .bss
number: .space 2
    .balign 4
count: .space 4
resume: .space 4
frame: .space 64
state: .space 100
again: .space 100
area: .space 256
