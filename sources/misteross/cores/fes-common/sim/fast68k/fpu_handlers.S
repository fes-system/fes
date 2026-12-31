| SPDX-License-Identifier: GPL-3.0-or-later
| The supervisor's part of the FPU's random programs (gen_fpu.py). An interrupt sometimes saves the FPU, uses all of it and
| restores it, and the program must not notice. An FPU exception is written down, and its state frame is cleared.
    .cpu 68040
LOG = 0xD7FE00                          | where the next exception goes
COUNT = 0xD7FE04

    .org    0
irq:
    subq.b  #1,COUNT                    | not every time: interrupts come faster than this
    bne     2f
    move.b  #24,COUNT
    movem.l %a0,-(%sp)
    move.l  %sp,%a0
    lea     -512(%sp),%sp
    fsave   -(%a0)
    tst.b   (%a0)
    beq     1f
    fmovem.x %fp0-%fp7,-(%a0)
    fmovem.l %fpcr/%fpsr/%fpiar,-(%a0)
    clr.l   -(%a0)
    frestore (%a0)+
    fmove.l #0x000000B0,%fpcr
    fmove.l #-7,%fp5
    fmove.x %fp5,%fp3
    fmul.d  #0r1.1,%fp3
    fdiv.x  %fp3,%fp0
    fsub.x  %fp5,%fp7
    fmovem.l (%a0)+,%fpcr/%fpsr/%fpiar
    fmovem.x (%a0)+,%fp0-%fp7
1:  frestore (%a0)+
    lea     512(%sp),%sp
    movem.l (%sp)+,%a0
2:  rte

    .org    0x100
exception:                              | vector word and PC of the frame, and the state frame's first words
    movem.l %d0/%a0,-(%sp)
    move.l  LOG,%a0
    move.w  14(%sp),(%a0)+
    move.l  10(%sp),(%a0)+
    move.l  %a0,LOG
    fsave   -(%sp)
    clr.w   24(%sp)                     | E1 of an unimplemented frame
    frestore (%sp)+
    movem.l (%sp)+,%d0/%a0
    rte
