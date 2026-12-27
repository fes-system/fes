| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the 68882 with the 68030: state frames, exceptions, traces and the edges of the dialogue.
| Random instructions are in gen.py. A number at DONE names the test that failed; 1 is success.
    .cpu 68030
DONE = 0xFFFFF0
SEEN = 0x9000                           | exceptions so far
FRAME = 0x9010                          | the last one's frame
CONT = 0x9040                           | where the handler goes on; 0 is RTE
CLEAR = 0x9044                          | the handler clears the FPU's exception if this is not 0
AREA = 0x9100

    .long   0x700000, start
    .rept   254
    .long   catch
    .endr

    .macro  test n
    move.w  #\n,%d7
    clr.l   SEEN
    clr.l   CONT
    move.l  #1,CLEAR
    .endm
    .macro  want value, at
    cmp.l   #\value,\at
    bne     fail
    .endm
    .macro  wantw value, at
    cmp.w   #\value,\at
    bne     fail
    .endm
    .macro  took count, format, vector, pc
    want    \count,SEEN
    wantw   (\format<<12)+4*\vector,FRAME+6
    want    \pc,FRAME+2
    .endm
    .macro  after at
    move.l  #\at,CONT
    .endm
    .macro  fresh                       | a reset FPU
    clr.l   AREA
    frestore AREA
    .endm

    .org    0x600                       | --cacr needs some of the memory below
start:
    moveq   #1,%d0
    movec   %d0,%cacr
    move.w  #0x2700,%sr
    moveq   #0,%d7

| State frames ------------------------------------------------------------------------
    test    1                           | after the reset
    fsave   AREA
    wantw   0,AREA
    test    2
    fnop
    fsave   -(%sp)
    wantw   0x1F38,(%sp)
    want    0x700000-60,%sp
    btst    #3,56(%sp)                  | no exception
    beq     fail
    frestore (%sp)+
    want    0x700000,%sp
    test    3                           | a null frame resets everything
    fmove.l #0xFFF0,%fpcr
    fmove.l #0x0F0000F8,%fpsr
    fmove.l #5,%fp6
    fresh
    fsave   AREA
    wantw   0,AREA
    fmovem.l %fpcr/%fpsr/%fpiar,AREA
    want    0,AREA
    want    0,AREA+4
    want    0,AREA+8
    fmovem.x %fp6,AREA
    want    0x7FFF0000,AREA
    want    0xFFFFFFFF,AREA+4
    want    0xFFFFFFFF,AREA+8
    test    4                           | an unknown format
    after   1f
    move.l  #0x4F380000,AREA
    move.l  #AREA,%a0
0:  frestore (%a0)
    bra     fail
1:  took    1, 0, 14, 0b
    fmove.l #7,%fp0                     | and the FPU goes on
    fmove.l %fp0,%d0
    want    7,%d0

| Exceptions of an earlier instruction ---------------------------------------------------
    test    5                           | division by zero
    fresh
    fmove.l #0x0400,%fpcr
    fmove.l #3,%fp1
0:  fdiv.w  #0,%fp1
    move.l  #0x1234,%d1                 | FMOVEM and the control registers report nothing
    fmovem.x %fp1,AREA
    fmove.l %fpsr,%d2
    want    0,SEEN
1:  fmove.l #9,%fp2
    took    1, 0, 50, 1b
    want    0x40000000,AREA             | the destination keeps its value
    want    0xC0000000,AREA+4
    and.l   #0xFFFF,%d2
    want    0x0410,%d2
    fmove.l %fpiar,%d0
    want    1b,%d0
    fmove.l %fp2,%d0
    want    9,%d0
    want    0x7FFFFFFF & ~0x08000000,BIU | it was pending in the frame
    test    6                           | without the handler's help it comes back
    clr.l   CLEAR
    fdiv.w  #0,%fp1
    after   2f
1:  fnop
    bra     fail
2:  took    1, 0, 50, 1b
    after   3f
2:  fnop
    bra     fail
3:  took    2, 0, 50, 2b
    fsave   AREA                        | FSAVE takes it away
    fnop
    want    2,SEEN
    frestore AREA                       | and FRESTORE brings it back
    after   3f
2:  fnop
    bra     fail
3:  took    3, 0, 50, 2b
    fsave   AREA
    test    7                           | the signalling NaN comes before the rest, and the frame has the operand
    fresh
    fmove.l #0xFF00,%fpcr
    lea     snan(%pc),%a0
    fmove.x (%a0),%fp3
1:  fnop
    took    1, 0, 54, 1b
    want    0x7FFF0000,OPERAND
    want    0x80000000,OPERAND+4
    want    0x00000123,OPERAND+8
    fmovem.x %fp3,AREA
    want    0xFFFFFFFF,AREA+4
    test    8                           | a trap that is not enabled only shows in FPSR
    fmove.l #0,%fpcr
    fmove.x (%a0),%fp3
    fnop
    want    0,SEEN
    fmove.l %fpsr,%d0
    want    0x01004080,%d0
    fmovem.x %fp3,AREA
    want    0xC0000000,AREA+4

| Exceptions of a store: after it, with the long frame ------------------------------------
    test    9
    fresh
    fmove.l #0x2000,%fpcr
    fmove.l #70000,%fp0
    lea     AREA,%a1
    clr.l   (%a1)
0:  fmove.w %fp0,(%a1)
1:  took    1, 9, 52, 1b
    want    0b,FRAME+8
    want    0x7FFF0000,(%a1)
    test    10                          | the handler leaves it alone: again and again
    clr.l   CLEAR
    after   2f
    fmove.b %fp0,(%a1)
    bra     fail
2:  want    1,SEEN
    fsave   AREA
    fnop
    want    1,SEEN

| Conditions --------------------------------------------------------------------------
    test    11                          | BSUN: before the instruction, which runs again
    fresh
    fmove.l #0x8000,%fpcr
    fmove.l #0x01000000,%fpsr
    fbun    1f                          | an aware test
    bra     fail
1:  want    0,SEEN
    after   2f
1:  fbgt    fail
    bra     fail
2:  took    1, 0, 48, 1b
    fmove.l %fpsr,%d0
    want    0x01008080,%d0
    fmove.l %fpiar,%d0
    want    1b,%d0
    test    12                          | not enabled
    fmove.l #0,%fpcr
    fmove.l #0x01000000,%fpsr
    fbngt   1f
    bra     fail
1:  fmove.l %fpsr,%d0
    want    0x01008080,%d0
    want    0,SEEN
    test    13                          | FTRAPcc
    fmove.l #0x04000000,%fpsr
    ftrapne
    want    0,SEEN
0:  ftrapeq.w #0x4AFC
1:  took    1, 2, 7, 1b
    want    0b,FRAME+8
    test    14                          | a reserved condition
    after   1f
0:  .short  0xF240, 0x0020
    bra     fail
1:  took    1, 0, 11, 0b

| Instructions that do not exist, and addressing modes ---------------------------------------
    test    15
    after   1f
0:  .short  0xF200, 0x0045
    bra     fail
1:  took    1, 0, 11, 0b
    after   1f
0:  .short  0xF200, 0x2000
    bra     fail
1:  took    2, 0, 11, 0b
    after   1f
0:  .short  0xF200, 0x5480              | FMOVE.D D0,FP1
    bra     fail
1:  took    3, 0, 11, 0b
    after   1f
0:  .short  0xF201, 0x6800              | FMOVE.X FP0,D1
    bra     fail
1:  took    4, 0, 11, 0b
    fmove.l #-3,%fp0                    | and the FPU goes on
    fmove.w %fp0,%d0
    wantw   -3,%d0

| FMOVEM ------------------------------------------------------------------------------
    test    16                          | empty lists
    move.l  %sp,%a0
    moveq   #0,%d0
    .short  0xF220, 0xE000              | FMOVEM.X #0,-(A0)
    fmovem.x %d0,-(%a0)
    .short  0xF218, 0xD000
    fmovem.x (%a0)+,%d0
    cmp.l   %sp,%a0
    bne     fail
    fmove.l %fp0,%d0
    want    -3,%d0
    test    17                          | FPIAR and an address register
    move.l  #0x89ABCDEF,%a0
    fmove.l %a0,%fpiar
    fmove.l %fpiar,%a1
    want    0x89ABCDEF,%a1
    move.l  #0xFFFFFFFF,%d0             | bits that do not exist
    fmove.l %d0,%fpcr
    fmove.l %fpcr,%d1
    want    0x0000FFF0,%d1
    fmove.l #0,%fpcr
    fmove.l %d0,%fpsr
    fmove.l %fpsr,%d1
    want    0x0FFFFFF8,%d1

| Traces and privileges ------------------------------------------------------------------
    test    18                          | the trace waits for the end of the instruction
    fresh
    fmovecr #0,%fp0
    move.w  #0xA700,%sr
    fsin.x  %fp0,%fp1
1:  move.w  #0x2700,%sr                 | traced, too
2:  took    2, 2, 9, 2b
    fmovem.x %fp1,AREA
    want    0xBFBE0000,AREA             | sin of what is behind the 64 bits of pi
    test    19                          | a trace and an exception of the same store
    fmove.l #0x2000,%fpcr
    fmove.l #300,%fp0
    move.w  #0xA700,%sr
    fmove.b %fp0,AREA
1:  move.w  #0x2700,%sr
    want    3,SEEN
    fmove.l #0,%fpcr
    test    20                          | FSAVE and FRESTORE belong to the supervisor
    after   1f
    move.w  #0,%sr
0:  fsave   AREA
    bra     fail
1:  took    1, 0, 8, 0b
    after   1f
    move.w  #0,%sr
0:  frestore AREA
    bra     fail
1:  took    2, 0, 8, 0b
    test    21                          | RESET reaches the FPU
    fmove.l #0x30,%fpcr
    reset
    fsave   AREA
    wantw   0,AREA
    fmove.l %fpcr,%d0
    want    0,%d0

| A bus error in the middle of FSAVE or FRESTORE, whose handler saves the FPU, too. The dialogue is done by hand here ---
    .macro  handler                     | saves the FPU, resets it and restores it
    fsave   -(%sp)
    fmovem.l %fpcr/%fpsr/%fpiar,-(%sp)
    clr.l   -(%sp)
    frestore (%sp)+
    fmovem.l (%sp)+,%fpcr/%fpsr/%fpiar
    frestore (%sp)+
    .endm
    test    22
    fresh
    moveq   #7,%d0
    movec   %d0,%sfc
    movec   %d0,%dfc
    lea     0x22000,%a2                 | the FPU's registers
    fmove.l #0x0400,%fpcr
    fmove.l #3,%fp1
    fdiv.w  #0,%fp1
    moves.w 4(%a2),%d1
    wantw   0x1F38,%d1
    handler
    lea     AREA+56,%a1
    moveq   #13,%d3
1:  moves.l 0x10(%a2),%d1
    move.l  %d1,-(%a1)
    handler
    dbra    %d3,1b
    fnop                                | nothing pending now
    want    0,SEEN
    want    0x77FFFFFF,AREA+52          | nor does the frame name its own FSAVE
    move.w  #0x1F38,%d1
    moves.w %d1,6(%a2)
    moves.w 6(%a2),%d1
    wantw   0x1F38,%d1
    handler
    moveq   #13,%d3
1:  move.l  (%a1)+,%d1
    moves.l %d1,0x10(%a2)
    handler
    dbra    %d3,1b
1:  fnop
    took    1, 0, 50, 1b
    want    0x77FFFFFF,BIU
    want    0,OPERAND+4

    move.w  #1,DONE
    bra     .
fail:
    move.w  %d7,DONE
    tst.w   %d7
    bne     .
    move.w  #0xFFFF,DONE
    bra     .

BIU = 0x9080
OPERAND = 0x9084
catch:                                  | every exception: copies the frame, then as CONT and CLEAR say
    addq.l  #1,SEEN
    movem.l %d0-%d1/%a0-%a1,-(%sp)
    lea     16(%sp),%a0
    lea     FRAME,%a1
    moveq   #4,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    move.w  FRAME+6,%d0
    and.w   #0xFFF,%d0
    cmp.w   #4*48,%d0
    blo     3f
    cmp.w   #4*54,%d0
    bhi     3f
    tst.l   CLEAR
    beq     3f
    fsave   -(%sp)
    move.l  0x38(%sp),BIU
    move.l  0x28(%sp),OPERAND
    move.l  0x2C(%sp),OPERAND+4
    move.l  0x30(%sp),OPERAND+8
    moveq   #0,%d0
    move.b  1(%sp),%d0
    bset    #3,(%sp,%d0.l)
    frestore (%sp)+
3:  movem.l (%sp)+,%d0-%d1/%a0-%a1
    tst.l   CONT
    beq     4f
    move.l  #0x700000,%sp
    move.w  #0x2700,%sr
    jmp     ([CONT])
4:  rte

    .balign 4
snan:
    .long   0x7FFF0000, 0x80000000, 0x00000123
