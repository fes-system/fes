| SPDX-License-Identifier: GPL-3.0-or-later
| The supervisor's part of the random programs (gen.py). An interrupt saves the FPU, uses
| all of it and restores it, and the program must not notice. An FPU exception is written down.
    .cpu 68030
LOG = 0xFFFE00                          | where the next exception goes

COUNT = 0xFFFE04

| FSAVE, something else, FRESTORE. Not on the stack pointer itself: it moves before the processor reads, and the bus
| errors that also come here would put their frame over what it still has to read.
    .macro  wreck
    movem.l %a0,-(%sp)
    move.l  %sp,%a0
    lea     -256(%sp),%sp
    fsave   -(%a0)
    tst.b   (%a0)
    beq     1f
    fmovem.x %fp0-%fp7,-(%a0)
    fmovem.l %fpcr/%fpsr/%fpiar,-(%a0)
    clr.l   -(%a0)
    frestore (%a0)+
    fmove.l #0x000000B0,%fpcr
    fmovecr #0,%fp3
    fmove.l #-7,%fp5
    fmul.x  %fp5,%fp3
    fmove.l #0,%fpcr
    fmove.p %fp3,-(%a0){#5}
    lea     12(%a0),%a0
    fsin.x  %fp3,%fp0
    fmovem.l (%a0)+,%fpcr/%fpsr/%fpiar
    fmovem.x (%a0)+,%fp0-%fp7
1:  frestore (%a0)+
    lea     256(%sp),%sp
    movem.l (%sp)+,%a0
    .endm

    .globl  irq, exception, fault
    .org    0
irq:
    subq.b  #1,COUNT                    | not every time: interrupts come faster than this
    bne     2f
    move.b  #24,COUNT
    wreck
2:  rte

    .org    0x100
exception:                              | vector word and PC of the frame, then clear it as the MC68882 wants it
    movem.l %d0/%a0,-(%sp)
    move.l  LOG,%a0
    move.w  14(%sp),(%a0)+
    move.l  10(%sp),(%a0)+
    move.l  %a0,LOG
    fsave   -(%sp)
    moveq   #0,%d0
    move.b  1(%sp),%d0
    bset    #3,(%sp,%d0.l)
    frestore (%sp)+
    movem.l (%sp)+,%d0/%a0
    rte

    .org    0x200
unexpected:
    move.w  6(%sp),0xFFFFF0
    bra     .

    .org    0x300
fault:                                  | goes in front of the bus error handlers of ../m68020
    wreck
    bra     2f
    .org    0x380
2:
