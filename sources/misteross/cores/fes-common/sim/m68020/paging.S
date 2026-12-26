| SPDX-License-Identifier: GPL-3.0-or-later
| Bus error handler of the `mmu` runs. It asks PTEST about the access, passes the answer to
| the bench, which repairs the tables, and flushes as the bench says: mmu_model.h.
    .cpu 68030
ADDRESS = 0xFFFF40
LAST = 0xFFFF44                         | address of the last descriptor
STATUS = 0xFFFF48
SSW = 0xFFFF4A                          | a write here is the question
ANSWER = 0xFFFF50
DONE = 0xFFFFF0
    .org    0
    movem.l %d0-%d2/%a0-%a2,-(%sp)
    lea     24(%sp),%a0
    move.w  6(%a0),%d0
    cmp.w   #0xB008,%d0
    bne     bad
    move.w  10(%a0),%d0
    move.l  16(%a0),%a1
    moveq   #7,%d2
    and.w   %d0,%d2                     | function code
    btst    #8,%d0
    bne     1f
    move.l  36(%a0),%a1                 | stage B: the word that never came
    bra     2f
1:  btst    #7,%d0
    bne     3f
    btst    #6,%d0
    beq     3f
2:  ptestr  %d2,(%a1),#7,%a2
    moveq   #0,%d1
    bra     4f
3:  ptestw  %d2,(%a1),#7,%a2
    moveq   #1,%d1
4:  pmove   %psr,STATUS
    move.l  %a1,ADDRESS
    move.l  %a2,LAST
    move.w  %d0,SSW
    move.w  ANSWER,%d0
    bne     5f
    pflusha
    bra     out
5:  subq.w  #1,%d0
    bne     6f
    pflush  %d2,#7,(%a1)
    bra     out
6:  tst.w   %d1
    bne     7f
    ploadr  %d2,(%a1)
    bra     out
7:  ploadw  %d2,(%a1)
out:
    movem.l (%sp)+,%d0-%d2/%a0-%a2
    rte
bad:
    move.w  #98,DONE
    bra     bad
