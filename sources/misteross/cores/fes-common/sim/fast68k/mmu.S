| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the fast 680x0's MMU, against Motorola's description of the 68040: three levels of tables, what the
| search writes back, protection, PTEST, transparent translation, aliases, fetches, both page sizes. Ends with 1 at
| FFFFF0, or with the number of the first test that fails. The program lies in pages that map to themselves.
    .text
    .cpu 68040
DONE = 0xFFFFF0
CONFIG = 0xFFFFD0                       | the bench gives the CACR here
BAD = 0xE00000                          | a bus error
ROOT = 0x40000
PTRS = 0x40200
PAGES = 0x41000                         | for logical 0 to 3FFFF, or to 7FFFF with pages of 8 Kbytes
PAGES1 = 0x41100                        | the next 256 Kbytes
PAGES7 = 0x41200                        | up to FFFFFF
ROOTU = 0x42000                         | the user's, where they differ
V = 0x20000                             | logical addresses for the tests
P = 0x60000                             | physical ones
    .long   0x00058000, start
    .rept   254
    .long   handler
    .endr
| Notes the frame and goes on at `resume`, in supervisor state.
handler:
    addq.l  #1,count
    move.l  2(%sp),pc_at
    move.w  6(%sp),fv
    move.l  8(%sp),ea_at
    move.w  12(%sp),ssw
    move.l  20(%sp),fa
    move.l  resume,%a6
    move.w  6(%sp),%d6
    and.w   #0xF000,%d6
    lea     8(%sp),%sp
    beq     1f
    lea     52(%sp),%sp
1:  jmp     (%a6)

    .macro  test n
    move.w  #\n,number
    clr.l   count
    .endm
    .macro  want size, value, at
    cmp.\size #\value,\at
    bne     fail
    .endm
    .macro  page logical, desc          | gives a page its descriptor
    move.l  #\desc,PAGES+((\logical)>>12)*4
    pflusha
    .endm
    .macro  sees logical, desc          | what the descriptor has become
    move.l  PAGES+((\logical)>>12)*4,%d0
    want    l, \desc, %d0
    .endm
    .macro  ptest rw, fc, at, value
    moveq   #\fc,%d0
    movec   %d0,%dfc
    lea     \at,%a0
    ptest\rw (%a0)
    movec   %mmusr,%d0
    want    l, \value, %d0
    .endm
| The access must be refused: bits of the SSW (without those of a transfer type), and the address.
    .macro  refused status, at, code
    clr.l   count
    move.l  #9f,resume
    \code
    bra     fail
9:  want    l, 1, count
    want    w, 0x7008, fv
    want    w, \status, ssw
    want    l, \at, fa
    .endm

fail:
    moveq   #0,%d0
    movec   %d0,%tc
    move.w  number,%d0
    move.w  %d0,DONE
    bra     .

start:
    move.l  CONFIG,%d0
    movec   %d0,%cacr
    lea     number,%a0
    moveq   #20,%d0
1:  clr.l   (%a0)+
    dbra    %d0,1b
| Transparent translation alone: with TC off it protects and picks the cache mode.
    test    2
    ptest   r, 5, 0x123456, 0x00123001
    move.l  #0x0100E004,%d0             | 1000000 to 1FFFFFF, both spaces, protected
    movec   %d0,%dtt1
    refused 0x0405, 0x1000010, "move.l %d1,0x1000010"
    move.l  0x1000010,%d1
    moveq   #0,%d0
    movec   %d0,%dtt1
| Tables: root entry 0, pointers 0, 1 and 63, pages one to one
    lea     ROOT,%a0
    move.w  #0x7FF,%d0
2:  clr.l   (%a0)+
    clr.l   0x1FFC(%a0)
    dbra    %d0,2b
    move.l  #PTRS+2,ROOT
    move.l  #PAGES+2,PTRS
    move.l  #PAGES1+2,PTRS+4
    move.l  #PAGES7+2,PTRS+63*4
    move.l  #PAGES7+2,PTRS+56*4         | page 0 of it is BAD
    lea     PAGES,%a0
    moveq   #0,%d0
    moveq   #127,%d1
3:  move.l  %d0,%d2
    or.w    #0x0021,%d2
    move.l  %d2,(%a0)+
    add.l   #0x1000,%d0
    dbra    %d1,3b
    move.l  #0xFFF041,PAGES7+63*4
    lea     ROOT,%a0                    | the user's root is a copy, the rest shared
    lea     ROOTU,%a1
    moveq   #127,%d1
4:  move.l  (%a0)+,(%a1)+
    dbra    %d1,4b
    move.l  #ROOT,%d0
    movec   %d0,%srp
    move.l  #ROOTU,%d0
    movec   %d0,%urp
    move.l  #0x8000,%d0
    movec   %d0,%tc
    nop
    movec   %tc,%d0
    want    w, 0x8000, %d0

    test    3                       | a page elsewhere; U on all levels, M only after a write
    move.l  #0x11112222,P+0x123
    page    V, P+0x021
    move.l  V+0x123,%d1
    want    l, 0x11112222, %d1
    sees    V, P+0x029
    move.l  ROOT,%d0
    want    l, PTRS+0xA, %d0
    move.l  PTRS,%d0
    want    l, PAGES+0xA, %d0
    ptest   r, 5, V, P+0x021
    ptest   w, 5, V, P+0x031
    page    V, P+0x021
    move.l  #0x33334444,V+0x123
    sees    V, P+0x039
    move.l  P+0x123,%d1                 | the same bytes by another name
    want    l, 0x33334444, %d1

    test    4                       | aliases, written in turn
    page    V+0x1000, P+0x021
    move.l  #1,V+0x40
    addq.l  #2,V+0x1040
    addq.l  #4,P+0x40
    addq.l  #8,V+0x40
    move.l  V+0x1040,%d1
    want    l, 15, %d1

    test    5                       | write protected by the page
    page    V, P+0x025
    move.l  V+0x123,%d1
    want    l, 0x33334444, %d1
    refused 0x0405, V+0x123, "move.l %d1,V+0x123"
    sees    V, P+0x02D
    ptest   r, 5, V, P+0x025
    ptest   w, 5, V, P+0x025
    refused 0x0405, V+0x40, "addq.l #1,V+0x40"
    move.l  P+0x40,%d1
    want    l, 15, %d1

    test    6                       | by a pointer, by the root
    page    V, P+0x021
    move.l  #PAGES+6,PTRS
    pflusha
    ptest   r, 5, V, P+0x025
    move.l  #PTRS+6,ROOTU               | for the user alone
    move.l  #PAGES+2,PTRS
    pflusha
    ptest   r, 5, V, P+0x021
    ptest   r, 1, V, P+0x025
    moveq   #1,%d0
    movec   %d0,%dfc
    movec   %d0,%sfc
    refused 0x0401, V, "moves.l %d1,(V).l"
    moves.l (V+0x123).l,%d1
    want    l, 0x33334444, %d1
    move.l  #PTRS+2,ROOTU
    pflusha

    test    7                       | the supervisor's page
    page    V, P+0x0A1
    move.l  V+0x123,%d1
    want    l, 0x33334444, %d1
    ptest   r, 1, V, P+0x0A1
    refused 0x0501, V+0x123, "moves.l (V+0x123).l,%d1"
    refused 0x0521, V+0x7, "moves.b (V+0x7).l,%d1"
    refused 0x0541, V+0x8, "moves.w (V+0x8).l,%d1"

    test    8                       | missing, at each level
    page    V, P+0x020
    ptest   r, 5, V, 0
    refused 0x0505, V, "move.l V,%d1"
    ptest   r, 5, 0x80000, 0
    ptest   r, 5, 0x10000000, 0
    refused 0x0505, 0x80000, "tst.l 0x80000"
    refused 0x0505, 0x10000000, "tst.l 0x10000000"

    test    9                       | an operand on two pages, the second or the first missing
    page    V+0x1000, P+0x3021
    refused 0x0505, V+0xFFE, "move.l V+0xFFE,%d1"
    page    V, P+0x021
    page    V+0x1000, P+0x3020
    refused 0x0D05, V+0xFFE, "move.l V+0xFFE,%d1"
    refused 0x0C05, V+0xFFE, "move.l %d1,V+0xFFE"
    page    V+0x1000, P+0x3021
    move.l  #0x55667788,V+0xFFE
    move.w  P+0xFFE,%d1
    want    w, 0x5566, %d1
    move.w  P+0x3000,%d1
    want    w, 0x7788, %d1
    page    V+0x1000, P+0x3061       | the second one not cached
    move.l  V+0xFFE,%d1
    want    l, 0x55667788, %d1
    move.l  #0x99AABBCC,V+0xFFE
    move.w  P+0xFFE,%d1
    want    w, 0x99AA, %d1
    move.w  P+0x3000,%d1
    want    w, 0xBBCC, %d1

    test    10                      | indirect descriptors, once and not twice
    move.l  #P+0x4021,ROOTU+0x400
    page    V, ROOTU+0x402
    move.l  #0x01020304,P+0x4010
    move.l  V+0x10,%d1
    want    l, 0x01020304, %d1
    move.l  ROOTU+0x400,%d0
    want    l, P+0x4029, %d0
    sees    V, ROOTU+0x402
    move.l  #ROOTU+0x402,ROOTU+0x404
    page    V, ROOTU+0x406
    ptest   r, 5, V, 0

    test    11                      | a bus error in the search
    move.l  #BAD+2,PTRS+8
    pflusha
    ptest   r, 5, 0x80000, 0x800
    clr.l   PTRS+8

    test    12                      | transparent, before the tables
    page    V, P+0x021
    move.l  #0x0000C020,%d0
    movec   %d0,%dtt0
    ptest   r, 5, V, 3
    ptest   r, 6, V, P+0x021            | a program's function code asks for ITT0 and ITT1
    move.l  #0x0F0F0F0F,V+0x200
    move.l  V+0x200,%d1
    want    l, 0x0F0F0F0F, %d1
    moveq   #0,%d0
    movec   %d0,%dtt0
    move.l  #0x12121212,V+0x200         | now that is somewhere else
    move.l  V+0x200,%d1
    want    l, 0x12121212, %d1
    move.l  #0x0000A020,%d0             | for the supervisor alone
    movec   %d0,%dtt1
    move.l  V+0x200,%d1
    want    l, 0x0F0F0F0F, %d1
    moveq   #1,%d0
    movec   %d0,%sfc
    moves.l (V+0x200).l,%d1
    want    l, 0x12121212, %d1
    ptest   r, 5, V, 3
    ptest   r, 1, V, P+0x031
    moveq   #0,%d0
    movec   %d0,%dtt1

    test    13                      | fetches: through the tables, refused, transparent
    move.l  #0x70374E75,V+0x400         | moveq #55,d0; rts
    move.l  #0x70424E75,V+0x5400        | moveq #66,d0; rts, where the page will be moved
    cpusha  %bc
    page    V, V+0x5021
    jsr     V+0x400
    want    l, 66, %d0
    page    V, P+0x020
    moveq   #0,%d0
    clr.l   count
    move.l  #1f,resume
    jsr     V+0x400
    bra     fail
1:  want    l, 1, count
    want    w, 0x7008, fv
    want    l, V+0x400, pc_at
    want    l, V+0x400, fa
    move.w  ssw,%d0
    and.w   #0x0507,%d0
    want    w, 0x0506, %d0
    addq.l  #4,%sp                      | the return address
    page    V, P+0x021
    move.l  #0x70374E75,V+0x400
    cpusha  %bc
    jsr     V+0x400
    want    l, 55, %d0

    test    14                      | user state, and back by a trap
    page    V+0x2000, V+0x20A1          | the supervisor's code page
    move.l  #0x4E714E40,V+0x2400        | nop; trap #0
    move.l  #0x4E714E40,V+0x400
    cpusha  %bc
    clr.l   count
    move.l  #1f,resume
    clr.w   -(%sp)
    move.l  #V+0x400,-(%sp)
    move.w  #0,-(%sp)
    rte
1:  want    l, 1, count
    want    w, 0x0080, fv
    clr.l   count
    move.l  #1f,resume
    clr.w   -(%sp)
    move.l  #V+0x2400,-(%sp)
    move.w  #0,-(%sp)
    rte
1:  want    l, 1, count
    want    w, 0x7008, fv
    want    l, V+0x2400, fa
    move.w  ssw,%d0
    and.w   #0x0507,%d0
    want    w, 0x0502, %d0

    test    15                      | MOVE16 and its lines, MOVEM over a page that is missing
    page    V, P+0x021
    page    V+0x1000, P+0x3020
    lea     V+0xFF8,%a1
    move.l  #0x13572468,%d2
    moveq   #0,%d3
    moveq   #0,%d4
    move.l  %d2,(%a1)
    clr.l   count
    move.l  #1f,resume
    movem.l (%a1)+,%d2-%d4
    bra     fail
1:  want    l, 1, count
    cmp.l   #V+0xFF8,%a1
    bne     fail
    page    V+0x1000, P+0x3021
    move.l  #0xCAFE0001,P+0x3000
    movem.l (%a1)+,%d2-%d4
    want    l, 0x13572468, %d2
    want    l, 0xCAFE0001, %d4
    lea     V+0xFF0,%a0
    lea     V+0x1010,%a1
    move16  (%a0)+,(%a1)+
    move.l  P+0x3018,%d1
    want    l, 0x13572468, %d1

    test    17                      | copyback and write-through, seen by a page that is not cached
    page    V, P+0x021
    page    V+0x1000, P+0x061
    lea     P,%a1
    move.l  #0x10101010,V+0x800
    cpusha  %dc
    move.l  V+0x800,%d1
    addq.l  #1,V+0x800
    btst    #7,CONFIG
    beq     1f
    want    l, 0x10101010, V+0x1800     | still in the cache
1:  cpusha  %dc
    want    l, 0x10101011, V+0x1800
    page    V, P+0x001
    ptest   w, 5, V, P+0x011
    move.l  V+0x800,%d1
    addq.l  #1,V+0x800
    want    l, 0x10101012, V+0x1800
    move.b  #0x77,V+0x801
    move.w  #0x5566,V+0x81F             | in two lines
    want    l, 0x10771012, V+0x1800
    want    w, 0x5566, V+0x181F
    want    l, 0x10771012, V+0x800
    cinvp   %dc,(%a1)                   | loses nothing
    want    l, 0x10771012, V+0x800
    want    w, 0x5566, V+0x81F
    ptest   r, 5, V, P+0x011
    page    V+0x1000, P+0x3001          | over the end of the page
    page    V+0x2000, P+0x3061
    page    V+0x3000, P+0x061
    move.l  #0x89ABCDEF,V+0xFFD
    want    b, 0xEF, V+0x2000
    want    b, 0x89, V+0x3FFD
    want    l, 0x89ABCDEF, V+0xFFD
    page    V+0x1000, P+0x3021          | half of it copyback
    move.l  #0x13243546,V+0xFFD
    want    l, 0x13243546, V+0xFFD
    want    b, 0x13, V+0x3FFD
    cpusha  %dc
    want    b, 0x46, V+0x2000
    move.l  #0x0000C000,%d0             | write-through by a transparent register
    movec   %d0,%dtt0
    move.l  P+0x900,%d1
    move.l  #0x24682468,P+0x900
    want    l, 0x24682468, P+0x900
    move.l  #0x0000C060,%d0
    movec   %d0,%dtt0
    want    l, 0x24682468, P+0x900
    moveq   #0,%d0
    movec   %d0,%dtt0

    test    19                      | one set of tables for both, but a transparent register for the supervisor alone
    move.l  #ROOT,%d0
    movec   %d0,%urp
    page    V, V+0x021
    move.l  #0x0A0A0A0A,V+0x200
    move.l  #0x70374E75,V+0x600         | moveq #55,d0; rts
    page    V, P+0x021
    move.l  #0x0B0B0B0B,V+0x200
    move.l  #0x4E714E40,V+0x600         | nop; trap #0
    cpusha  %bc
    move.l  #0x0000A020,%d0
    movec   %d0,%dtt1
    movec   %d0,%itt1
    moveq   #1,%d0
    movec   %d0,%sfc
    moves.l (V+0x200).l,%d1             | the user's first, so that its line is there under the same address
    want    l, 0x0B0B0B0B, %d1
    move.l  V+0x200,%d1
    want    l, 0x0A0A0A0A, %d1
    moves.l (V+0x200).l,%d1
    want    l, 0x0B0B0B0B, %d1
    clr.l   count
    move.l  #1f,resume
    clr.w   -(%sp)
    move.l  #V+0x600,-(%sp)
    move.w  #0,-(%sp)
    rte
1:  want    l, 1, count
    want    w, 0x0080, fv
    jsr     V+0x600
    want    l, 55, %d0
    moveq   #0,%d0
    movec   %d0,%dtt1
    movec   %d0,%itt1
    move.l  #ROOTU,%d0
    movec   %d0,%urp

    test    20                      | a stale branch inside an instruction, to a page that is missing
    move.l  #PAGES+2,PTRS+16            | from 100000 the same pages, which the branch cache can't tell apart
    page    V, P+0x021
    page    V+0x1000, P+0x3021
    move.l  #0x60000BFE,P+0x400         | bra.w to 1000
    move.w  #0x601E,P+0xFF0             | bra.s to 1010
    move.w  #0x4E75,P+0x3000
    move.w  #0x4E75,P+0x3010
    cpusha  %bc
    jsr     V+0x100400
    jsr     V+0x100400
    jsr     V+0x100FF0
    jsr     V+0x100FF0
    move.l  #0x41F91234,P+0x400         | lea 12345678,a0; rts
    move.l  #0x56784E75,P+0x404
    move.l  #0x43F98765,P+0xFF0         | lea 87654321,a1; rts
    move.l  #0x43214E75,P+0xFF4
    page    V+0x1000, P+0x3020
    cpusha  %bc
    move.l  #fail,resume
    jsr     V+0x400
    jsr     V+0xFF0
    want    l, 0, count
    cmp.l   #0x12345678,%a0
    bne     fail
    cmp.l   #0x87654321,%a1
    bne     fail
    page    V+0x1000, P+0x3021

    test    16                      | pages of 8 Kbytes
    lea     PAGES,%a0
    moveq   #0,%d0
    moveq   #31,%d1
2:  move.l  %d0,%d2
    or.w    #0x1021,%d2                 | bit 12 of the descriptor does not count
    move.l  %d2,(%a0)+
    add.l   #0x2000,%d0
    dbra    %d1,2b
    lea     PAGES1,%a0
    moveq   #31,%d1
2:  move.l  %d0,%d2
    or.w    #0x0021,%d2
    move.l  %d2,(%a0)+
    add.l   #0x2000,%d0
    dbra    %d1,2b
    move.l  #0xFFE041,PAGES7+31*4
    move.l  #P+0x021,PAGES+(V>>13)*4
    cpusha  %bc
    move.l  #0xC000,%d0
    movec   %d0,%tc
    move.l  #0x31415926,V+0x1234
    move.l  P+0x1234,%d1
    want    l, 0x31415926, %d1
    move.l  V+0x2234,%d2                | the next page is one to one
    move.l  #0x27182818,V+0x2234
    move.l  V+0x1234,%d1
    want    l, 0x31415926, %d1
    ptest   r, 5, V+0x1234, P+0x1031
    move.l  %d2,V+0x2234

    moveq   #0,%d0
    movec   %d0,%tc
    test    18                      | no translation: write-through
    cpusha  %bc
    lea     P,%a1
    move.l  P+0xFFC,%d1
    move.l  P+0x1000,%d1
    move.l  #0xFEDCBA98,P+0xFFD
    addq.w  #1,P+0xFFE
    cinvp   %dc,(%a1)
    lea     P+0x1000,%a1
    cinvp   %dc,(%a1)
    want    l, 0xFEDCBB98, P+0xFFD
    move.w  #1,DONE
    bra     .

    .bss
    .org    0
number: .skip 4
count:  .skip 4
resume: .skip 4
pc_at:  .skip 4
ea_at:  .skip 4
fa:     .skip 4
fv:     .skip 2
ssw:    .skip 2
    .skip 64
