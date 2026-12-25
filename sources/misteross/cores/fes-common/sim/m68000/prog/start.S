| SPDX-License-Identifier: GPL-3.0-or-later
| Vectors and start-up of the test program. The program runs in user mode with
| interrupts on. Ports, all in the bench:
|   $F00000 emit (long)   $F00004 end   $F00006 interrupt served   $F00008 vector of an unexpected exception
        .text
        .globl  start
vectors:
        .long   0x40000, start
        .set    v, 2
        .rept   254
        .if     v >= 25 && v <= 31
        .long   interrupt
        .else
        .long   unexpected
        .endif
        .set    v, v+1
        .endr

start:  lea     __bss_start,%a0
        lea     __bss_end,%a1
1:      clr.l   (%a0)+
        cmp.l   %a1,%a0
        blo.s   1b
        move.l  #0x3C000,%a0
        move.l  %a0,%usp
        andi.w  #0xD8FF,%sr             | user mode, mask 0
        jsr     torture
        move.w  #1,0xF00004
2:      bra.s   2b

        .globl  emit
emit:   move.l  4(%sp),0xF00000
        rts

interrupt:
        movem.l %d0-%d1/%a0,-(%sp)
        move.l  %usp,%a0
        moveq   #7,%d0
1:      add.l   %d0,%d1
        dbra    %d0,1b
        move.w  %d1,0xF00006
        movem.l (%sp)+,%d0-%d1/%a0
        rte

unexpected:
        move.w  %sr,0xF00008
        stop    #0x2700
