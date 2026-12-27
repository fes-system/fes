| SPDX-License-Identifier: GPL-3.0-or-later
| Bus error handler of the `faults` runs. The bench answers random bus cycles of
| the user program with BERR. This handler checks the frame, and then either lets
| RTE run the cycle again or does it itself, byte by byte. The program must not
| notice. It leaves its number at DONE if something is wrong.
    .cpu 68020
DONE = 0xFFFFF0
MODE = 0xFFFFB0                         | reads as a random word
CHECK = 0xFFFFB4                        | takes the fault address; the bench knows if it is one
LEAVE = 0xFFFFB8                        | from here to the end of RTE there may be bus errors again, but not in
                                        | the data input buffer: README.md, "Bus errors"
    .org    0
    movem.l %d0-%d7/%a0-%a3,-(%sp)
    lea     48(%sp),%a0
    move.w  6(%a0),%d0
    cmp.w   #0xB008,%d0
    bne     bad
    move.l  16(%a0),%d4                 | fault address
    move.w  10(%a0),%d0
    btst    #8,%d0
    bne     data
    move.l  36(%a0),%d1                 | stage B: the word that never came
    cmp.l   %d4,%d1
    bne     bad
    and.w   #0xFFFC,%d1
    bra     where
data:
    move.l  %d4,%d1
where:
    move.l  %d1,CHECK
    lea     scratch(%pc),%a1            | use all of the processor's inner registers
    move.l  #0x12345678,(%a1)
    move.l  #0x9ABCDEF0,4(%a1)
    moveq   #13,%d5
    bfins   %d0,(%a1){%d5:29}
    bfextu  ([%a1],%d5.w*4,-0x7000){3:7},%d6
    divu.l  #0x10001,%d7:%d6
    movep.l 0(%a1),%d6
    movem.w (%a1),%d5-%d6
    cmp.w   %d0,%d0
    move.w  MODE,%d2
    btst    #0,%d2
    beq     out                         | RTE does it
    btst    #8,%d0
    beq     out
    btst    #7,%d0
    bne     out                         | a locked instruction has to run again
    movec   %d0,%sfc
    movec   %d0,%dfc
    move.l  %d4,%a1
    bfextu  %d0{26:2},%d1               | SIZ
    bne     2f
    moveq   #4,%d1
2:  moveq   #4,%d3
    sub.l   %d1,%d3
    subq.w  #1,%d1
    btst    #6,%d0
    beq     write
    move.l  MODE,44(%a0)                | the bytes to the left do not count
    lea     44(%a0,%d3.l),%a2
3:  moves.b (%a1)+,%d6
    move.b  %d6,(%a2)+
    dbra    %d1,3b
    bra     4f
write:
    lea     24(%a0,%d3.l),%a2
5:  move.b  (%a2)+,%d6
    moves.b %d6,(%a1)+
    dbra    %d1,5b
4:  bclr    #0,10(%a0)
out:
    pea     44(%a0)
    move.l  (%sp)+,LEAVE
    movem.l (%sp)+,%d0-%d7/%a0-%a3
    rte
bad:
    move.w  #99,DONE
    bra     bad
    .balign 4
scratch: .skip 16
