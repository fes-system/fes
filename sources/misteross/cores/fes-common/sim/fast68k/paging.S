| SPDX-License-Identifier: GPL-3.0-or-later
| Runs a random program in user mode behind translation tables of which nearly all pages are missing. The handler
| brings a page in, throws an old one out, does the write that a frame brings along, and asks PTEST before and after.
| Every second page lies 16 MiB higher in physical memory; the bench puts that back. The program must not notice.
|   MODE bit 0: pages of 8 Kbytes, bit 1: the supervisor has tables of its own, bits 31 and 15: CACR
| DONE is 97 for an access error without a reason, 96 for a wrong PTEST, 98 for an impossible address.
    .cpu 68040
DONE = 0xFFFFF0
OVER = 0xFFFFF8
MODE = 0xFFFFD0
UROOT = 0x0F000000
SROOT = 0x0F010000
STACK = 0x7F0000
    .ifndef HIGH
HIGH = 0x01000000                       | what is added to every second page
    .endif
RING = 11                               | pages that are there at the same time
    .org    0
start:                                  | the bench's image starts here
    lea     STACK,%sp
    move.l  MODE,%d7
    move.l  #0x8000,%d0                 | the tables take long without a cache
    movec   %d0,%cacr
    moveq   #12,%d6
    btst    #0,%d7
    beq     1f
    moveq   #13,%d6
1:  move.l  %d6,shift
    lea     UROOT,%a0
    moveq   #0,%d5                      | missing
    bsr     tables
    lea     UROOT,%a1
    btst    #1,%d7
    beq     1f
    lea     SROOT,%a0
    moveq   #1,%d5
    bsr     tables
    lea     SROOT,%a1
1:  move.l  #UROOT,%d0
    movec   %d0,%urp
    movec   %a1,%srp
    lea     UROOT,%a4                   | what is always there: page 0 to 6, the stack, the bench's registers
    sub.l   %a0,%a0
    moveq   #6,%d4
2:  bsr     present
    lea     0x1000(%a0),%a0
    dbra    %d4,2b
    lea     STACK-0x2000,%a0
    bsr     present
    lea     STACK-0x1000,%a0
    bsr     present
    lea     0xFFF000,%a0
    bsr     present
    move.l  #0x0F00A020,%d0             | the tables, for the handler alone
    movec   %d0,%dtt0
    move.l  #0x5A3C,seed
    clr.l   at
    lea     ring,%a0
    moveq   #RING-1,%d0
3:  clr.l   (%a0)+
    dbra    %d0,3b
    move.l  #fault,8
    move.l  #over,0x7C
    move.l  %d7,%d0
    and.l   #0x80008000,%d0
    movec   %d0,%cacr
    move.l  #0x8000,%d0
    btst    #0,%d7
    beq     4f
    move.l  #0xC000,%d0
4:  movec   %d0,%tc
    move.w  #0,%sr
    jmp     0x10000
over:
    cpusha  %bc
    move.w  #1,OVER
    bra     .

| Tables at a0 for the first 32 Mbytes, the last level valid if d5.
tables:
    lea     0x200(%a0),%a1
    move.l  %a1,%d0
    addq.l  #2,%d0
    move.l  %d0,(%a0)                   | the other entries are 0
    lea     0x1000(%a0),%a2
    moveq   #0,%d1                      | logical address
    moveq   #63,%d2
1:  move.l  %a2,%d0
    addq.l  #2,%d0
    move.l  %d0,(%a1)+
    move.l  %a2,%a3
2:  bsr     entry
    or.l    %d5,%d0
    move.l  %d0,(%a3)+
    moveq   #1,%d0
    lsl.l   %d6,%d0
    add.l   %d0,%d1
    move.l  %d1,%d0
    and.l   #0x3FFFF,%d0
    bne     2b
    lea     0x100(%a2),%a2
    dbra    %d2,1b
    rts
| d0: the descriptor for d1, not yet valid. Copyback, but some pages are not cached.
entry:
    move.l  %d1,%d0
    lsr.l   %d6,%d0
    move.l  %d0,-(%sp)
    btst    #0,%d0
    beq     1f
    cmp.l   #0x8000,%d1
    blo     1f
    cmp.l   #0xC00000,%d1
    bhs     1f
    move.l  %d1,%d0
    or.l    #HIGH,%d0
    bra     2f
1:  move.l  %d1,%d0
2:  bset    #5,%d0
    and.l   #0x1F,(%sp)
    cmp.l   #5,(%sp)+
    bne     3f
    eor.w   #0x60,%d0
3:  cmp.l   #0xFFE000,%d1
    blo     4f
    or.w    #0x60,%d0
    bclr    #5,%d0
4:  move.l  %d1,-(%sp)                 | and some written through
    lsr.l   %d6,%d1
    and.w   #0x1F,%d1
    cmp.w   #10,%d1
    bne     5f
    bclr    #5,%d0
5:  move.l  (%sp)+,%d1
    rts
| a3: where the descriptor of a0 is in the user's tables. Changes d0.
where:
    lea     UROOT+0x1000,%a3
    move.l  %a0,%d0
    bfextu  %d0{8:6},%d0
    lsl.l   #8,%d0
    add.l   %d0,%a3
    move.l  %a0,%d0
    and.l   #0x3FFFF,%d0
    lsr.l   %d6,%d0
    lea     (%a3,%d0.l*4),%a3
    rts
present:
    bsr     where
    or.l    #1,(%a3)
    rts

fault:
    movem.l %d0-%d7/%a0-%a4,-(%sp)
    lea     52(%sp),%a4                 | the frame
    move.w  6(%a4),%d0
    cmp.w   #0x7008,%d0
    bne     impossible
    move.l  shift,%d6
    move.w  12(%a4),%d7                 | SSW
    btst    #10,%d7
    beq     impossible
    move.l  20(%a4),%a0
    btst    #11,%d7
    beq     1f
    moveq   #1,%d0                      | the operand's second page
    lsl.l   %d6,%d0
    add.l   %d0,%a0
    neg.l   %d0
    move.l  %a0,%d1
    and.l   %d0,%d1
    move.l  %d1,%a0
1:  cmp.l   #0x7000,%a0
    blo     impossible
    cmp.l   #0xFFF000,%a0
    bhs     impossible
    move.w  %d7,%d0
    and.l   #7,%d0
    movec   %d0,%dfc
    bsr     where
    move.l  (%a3),%d2
    btst    #8,%d7
    beq     2f
    ptestr  (%a0)
    bra     3f
2:  ptestw  (%a0)
3:  movec   %mmusr,%d1
    btst    #0,%d2
    bne     there
    tst.l   %d1
    bne     wrong
    bsr     random                      | bring it in, for a read perhaps without the right to write
    bset    #0,%d2
    bclr    #4,%d2
    bclr    #2,%d2
    btst    #8,%d7
    beq     4f
    and.w   #4,%d0
    or.w    %d0,%d2
4:  move.l  %d2,(%a3)
    move.l  %a0,%d5
    move.l  at,%d1                      | and an old one out
    lea     (ring,%pc,%d1.l*4),%a2
    move.l  (%a2),%d3
    beq     5f
    move.l  %a0,%a1
    move.l  %d3,%a0
    bsr     where
    btst    #0,3(%a3)
    beq     impossible
    and.b   #0xFE,3(%a3)
    pflush  (%a0)
    move.l  %a1,%a0
5:  move.l  %a0,(%a2)
    addq.l  #1,%d1
    cmp.l   #RING,%d1
    blo     6f
    moveq   #0,%d1
6:  move.l  %d1,at
    bra     mapped
there:                                  | then it must be a write to a page that cannot be written
    btst    #8,%d7
    bne     noreason
    btst    #2,%d2
    beq     noreason
    btst    #2,%d1
    beq     wrong
    bclr    #2,3(%a3)
mapped:
    bsr     random
    btst    #3,%d0
    beq     1f
    pflusha
    bra     2f
1:  pflush  (%a0)
2:  ptestr  (%a0)
    movec   %mmusr,%d1
    move.l  %a0,%d0
    bsr     where
    move.l  (%a3),%d2
    eor.l   %d2,%d1
    and.l   #0xFFFFE065,%d1
    bne     wrong
    move.w  16(%a4),%d0                 | a write that is left to us
    btst    #7,%d0
    beq     out
    move.l  32(%a4),%a0
    move.l  36(%a4),%d1
    bfextu  %d0{25:2},%d0
    beq     3f
    subq.w  #1,%d0
    beq     4f
    moves.w %d1,(%a0)
    bra     out
3:  moves.l %d1,(%a0)
    bra     out
4:  moves.b %d1,(%a0)
out:
    movem.l (%sp)+,%d0-%d7/%a0-%a4
    rte
random:
    move.l  seed,%d0
    lsr.l   #1,%d0
    bcc     1f
    eor.l   #0xA3000000,%d0
1:  move.l  %d0,seed
    rts
noreason:
    moveq   #97,%d0
    bra     report
wrong:
    moveq   #96,%d0
    bra     report
impossible:
    moveq   #98,%d0
report:                                 | PC, status and address for the bench to print
    move.l  2(%a4),0xFFFFEC
    move.w  12(%a4),0xFFFFE8
    move.l  20(%a4),0xFFFFE4
    move.w  %d0,DONE
    bra     .
    .balign 4
seed:   .long 0
shift:  .long 0
at:     .long 0
ring:   .skip 4*RING
