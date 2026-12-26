| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the 68030's MMU, against section 9 of the MC68030 User's Manual.
| Pages of 4 Kbytes; TIA and TIB take six bits each, the top byte of an address is ignored
| by the tables. Everything maps to itself but for the pages at T, where each test puts
| the descriptors that it needs.
| A number at DONE names the test that failed; 1 is success.
    .cpu 68030
DONE = 0xFFFFF0
TCV = 0x80C86600                        | E, 4 Kbytes, IS 8, TIA 6, TIB 6
ROOT = 0x20000                          | 64 short descriptors
SUB = 0x20100                           | 64 tables of 64
PAGES = 0x300000                        | logical: index 12 of the first table
TAB = SUB + 12*256                      | and the table for it
LTAB = 0x30000                          | long descriptors
X = 0x100000                            | physical pages, page n holds n
NONE = 0x5555AAAA

    .long   0x700000, start
    .long   buserr
    .rept   253
    .long   other
    .endr

    .macro  test n
    move.w  #\n,%d7
    bsr     fresh
    .endm
    .macro  want value, at
    cmp.l   #\value,\at
    bne     fail
    .endm
    .macro  wantw value, at
    cmp.w   #\value,\at
    bne     fail
    .endm
    .macro  desc n, value               | the descriptor of page n of T
    move.l  #\value,TAB+4*(\n)
    .endm
    .macro  status value, mask=0xEE47
    .short  0xF039, 0x6200              | PMOVE MMUSR,sr
    .long   sr
    move.w  sr,%d1
    and.w   #\mask,%d1
    cmp.w   #\value,%d1
    bne     fail
    .endm
    .macro  faults n                    | as many bus errors as this since the last time
    nop                             | waits for the last write
    cmp.l   #\n,%d6
    bne     fail
    moveq   #0,%d6
    .endm
    .macro  catch vector, at
    move.l  #\at,4*(\vector)
    .endm

    .org    0x400
start:
    moveq   #1,%d7                      | registers, with translation off
    lea     work,%a0
    move.l  #0x7FFFFFFF,(%a0)
    pmove   (%a0),%tc
    pmove   %tc,4(%a0)
    want    0x03FFFFFF,4(%a0)
    moveq   #-1,%d0
    move.l  %d0,(%a0)
    move.l  %d0,4(%a0)
    pmove   (%a0),%srp
    pmove   %srp,8(%a0)
    want    0xFFFF0003,8(%a0)
    want    0xFFFFFFFF,12(%a0)
    move.l  #0x12340002,(%a0)
    move.l  #0x56789AB0,4(%a0)
    pmove   (%a0),%crp
    pmove   %crp,8(%a0)
    want    0x12340002,8(%a0)
    want    0x56789AB0,12(%a0)
    pmove   %srp,8(%a0)
    want    0xFFFF0003,8(%a0)
    move.l  #0xFFFF7FFF,(%a0)
    pmove   (%a0),%tt0
    clr.l   (%a0)
    pmove   (%a0),%tt1
    pmove   %tt0,4(%a0)
    want    0xFFFF0777,4(%a0)
    pmove   %tt1,4(%a0)
    want    0,4(%a0)
    pmove   (%a0),%tt0
    move.w  #0xFFFF,(%a0)
    pmove   (%a0),%psr
    pmove   %psr,2(%a0)
    wantw   0xEE47,2(%a0)

    moveq   #2,%d7                      | configuration exceptions, vector 56, format 2
    catch   56,config
    moveq   #0,%d6
    lea     config_tab,%a1
    moveq   #5,%d5
1:  move.l  (%a1)+,(%a0)
    pmove   (%a0),%tc
c1: pmove   %tc,4(%a0)
    move.l  (%a0),%d0
    bclr    #31,%d0
    cmp.l   4(%a0),%d0
    bne     fail
    dbra    %d5,1b
    faults  6
    move.l  #0x7FFF0000,(%a0)
    move.l  #0x11223340,4(%a0)
    pmove   (%a0),%crp
c2: pmove   %crp,8(%a0)
    want    0x7FFF0000,8(%a0)
    want    0x11223340,12(%a0)
    faults  1
    ptestr  #1,(%a0),#7                 | but there is nothing to search
    status  0x0400
    move.l  #0x00C86000,(%a0)           | without E nothing is checked
    pmove   (%a0),%tc
    faults  0

    moveq   #3,%d7                      | what is no instruction, and privilege
    catch   11,fline
    lea     fline_tab,%a1
    moveq   #(fline_end-fline_tab)/4-1,%d5
2:  move.l  (%a1)+,flop
    move.l  %d0,%a2
    movec   %cacr,%d0
    or.w    #8,%d0
    movec   %d0,%cacr
    bra     3f
3:  nop
flop: .long 0
    dbra    %d5,2b
    faults  (fline_end-fline_tab)/4
    catch   8,priv
    move.w  #0,%sr
    pmove   (%a0),%tc
    pflusha
    trap    #0
back:
    faults  2

    test    4                           | a page in another place
    desc    0,X+0x3000+1
    want    3,PAGES
    desc    0,X+0x4000+1
    want    3,PAGES                     | from the translation cache
    pflusha
    want    4,PAGES
    faults  0

    test    5                           | U and M
    desc    0,X+0x3000+1
    move.l  #SUB+12*256+2,ROOT+12*4
    pflusha
    tst.l   PAGES
    want    X+0x3009,TAB
    want    SUB+12*256+0xA,ROOT+12*4
    move.l  #33,PAGES+4
    want    X+0x3019,TAB
    want    33,X+0x3004
    desc    1,X+0x5000+1
    tas     PAGES+0x1010                | a locked cycle counts as a write
    want    X+0x5019,TAB+4
    faults  0

    test    6                           | write protection
    desc    0,X+0x3000+5
    want    3,PAGES
    move.l  #44,PAGES
    faults  1
    want    3,X+0x3000
    want    3,PAGES
    tas     PAGES
    faults  1
    want    3,X+0x3000
    want    X+0x300D,TAB                | U but not M
    move.l  #SUB+12*256+6,ROOT+12*4     | on the way there
    desc    0,X+0x3000+1
    pflusha
    move.l  #44,PAGES
    faults  1
    want    X+0x3009,TAB
    lea     PAGES,%a0
    ptestw  #5,(%a0),#7,%a2
    status  0x0802
    cmp.l   #TAB,%a2
    bne     fail

    test    7                           | PTEST by levels
    desc    0,X+0x3000+0x11
    lea     PAGES,%a0
    move.l  %a0,%a2
    ptestr  #5,(%a0),#7,%a2
    status  0x0202
    cmp.l   #TAB,%a2
    bne     fail
    want    X+0x3011,TAB                | PTEST does not set U
    ptestr  #5,(%a0),#1,%a2
    status  1
    cmp.l   #ROOT+12*4,%a2
    bne     fail
    ptestr  #5,(%a0),#0
    status  0x0400,0x0447               | not in the translation cache
    tst.l   (%a0)
    ptestr  #5,(%a0),#0
    status  0x0200
    ptestr  #1,(%a0),#0
    status  0x0400,0x0447
    desc    1,0
    lea     PAGES+0x1000,%a0
    ptestr  #5,(%a0),#7
    status  0x0402
    tst.l   (%a0)
    faults  1
    ptestr  #5,(%a0),#0
    status  0x8400,0x8447
    desc    1,X+0x5001                  | the entry goes on to fail, until it is flushed
    tst.l   (%a0)
    faults  1
    pflush  #5,#7,(%a0)
    want    5,(%a0)
    faults  0

    test    8                           | long descriptors: limits, S, early termination, indirect
    move.l  #LTAB+3,ROOT+13*4          | short, so no limit from here
    move.l  #0x7FFF0001,LTAB            | page 0
    move.l  #X+0x6000,LTAB+4
    move.l  #0x7FFF0101,LTAB+8          | page 1, for supervisors
    move.l  #X+0x7000,LTAB+12
    move.l  #0x00000002,LTAB+16         | page 2: indirect to a short one
    move.l  #ind,LTAB+20
    move.l  #0x00000003,LTAB+24         | page 3: to a long one
    move.l  #ind+12,LTAB+28             | which need not be at a multiple of eight
    move.l  #0x00000002,LTAB+32         | page 4: to one that is not a page
    move.l  #ind+4,LTAB+36
    move.l  #X+0x8001,ind
    move.l  #X+0x8002,ind+4
    move.l  #1,ind+12
    move.l  #X+0x9000,ind+16
    pflusha
    lea     PAGES+0x40000,%a0
    want    6,(%a0)
    want    7,0x1000(%a0)
    want    8,0x2000(%a0)
    want    9,0x3000(%a0)
    want    X+0x8009,ind
    want    9,ind+12
    want    2,LTAB+16
    faults  0
    tst.l   0x4000(%a0)
    faults  1
    moves.l 0x1000(%a0),%d0             | SFC is user data
    faults  1
    lea     0x1000(%a0),%a1
    ptestr  #1,(%a1),#7
    status  0x2002,0xEC47
    lea     0x3000(%a0),%a1
    ptestr  #5,(%a1),#7,%a2
    status  0x0003
    cmp.l   #ind+12,%a2
    bne     fail
    move.l  #0x7FFF0001,LROOT+15*8      | early termination, with a base that is no multiple of its size
    move.l  #X+0x2000,LROOT+15*8+4
    move.l  #0x00010001,LROOT+16*8      | the limit is for the next index
    move.l  #X+0x2000,LROOT+16*8+4
    move.l  #0x80020001,LROOT+17*8
    move.l  #X,LROOT+17*8+4
    move.l  #0x7FFF0003,(work)
    move.l  #LROOT,(work+4)
    pmove   (work).l,%srp
    move.l  #TCV+0x2000000,(work)       | supervisor root pointer
    pmove   (work).l,%tc
    want    2,0x3C0000
    want    7,0x3C5000
    want    3,0x401000
    faults  0
    tst.l   0x402000
    faults  1
    tst.l   0x441000                    | the first use of this descriptor
    faults  1
    want    2,0x442000
    faults  0
    lea     0x441000,%a1
    ptestr  #5,(%a1),#7
    status  0x4401,0xEC47
    move.l  #0x003E0003,(work)          | the limit of a root
    pmove   (work).l,%srp
    want    2,0x3C0000
    faults  0
    tst.l   0xFC1000
    faults  1
    lea     0xFC1000,%a1
    ptestr  #5,(%a1),#7
    status  0x4400,0xEC47
    move.l  #0x7FFF0001,(work)          | a root that is a page: a fixed distance
    move.l  #0,(work+4)
    pmove   (work).l,%srp
    want    7,X+0x7000
    move.l  #TCV,(work)
    pmove   (work).l,%tc
    faults  0

    test    9                           | transparent translation
    desc    0,0
    lea     PAGES+0x55000000,%a0
    move.l  #0x55008507,(work)          | reads and writes, any function code
    pmove   (work).l,%tt1
    ptestr  #5,(%a0),#0
    status  0x0040,0x0040
    move.l  #55,PAGES+0x55000000
    faults  0
    want    55,PAGES+0x55000000
    clr.l   (work)
    pmove   (work).l,%tt1
    ptestr  #5,(%a0),#0
    status  0,0x0040
    tst.l   (%a0)
    faults  1

    test    10                          | what PFLUSH takes, and FD
    desc    0,X+0x3001
    desc    1,X+0x4001
    lea     PAGES,%a0
    bsr     load
    pflush  #1,#7
    want    3,(%a0)
    want    4,0x1000(%a0)
    pflush  #5,#7,(%a0)
    want    5,(%a0)
    want    4,0x1000(%a0)
    moves.l (%a0),%d0
    want    5,%d0                       | that one went with PFLUSH #1,#7, and came back from the new tables
    bsr     load
    pflush  #1,#3                       | FC2 does not count
    want    5,(%a0)
    want    6,0x1000(%a0)
    bsr     load
    pflush  #5,#7
    want    5,(%a0)
    moves.l (%a0),%d0
    want    3,%d0
    bsr     load
    move.l  #TCV,(work)
    .short  0xF039, 0x4100              | PMOVEFD to TC
    .long   work
    want    3,(%a0)
    pmove   (work).l,%tc
    want    5,(%a0)
    bsr     load
    clr.l   (work)
    .short  0xF039, 0x0900
    .long   work
    want    3,(%a0)
    pmove   (work).l,%tt0
    want    5,(%a0)

    test    11                          | PLOAD
    desc    0,X+0x3001
    desc    1,X+0x4001
    lea     PAGES,%a0
    ploadr  #5,(%a0)
    want    X+0x3009,TAB
    ploadw  #5,(%a0)
    want    X+0x3019,TAB
    desc    0,X+0x5001
    want    3,(%a0)
    ploadr  #5,(%a0)                    | in the place of the old entry
    want    5,(%a0)
    lea     0x1000(%a0),%a1
    ploadr  #1,(%a1)
    desc    1,X+0x6001
    want    6,(%a1)
    moves.l (%a1),%d0
    want    4,%d0

    test    12                          | twenty-two entries, of which two or three are for the program
    lea     PAGES,%a0
    lea     TAB,%a1
    moveq   #18,%d0
1:  move.l  #X+0x3001,(%a1)+
    dbra    %d0,1b
    lea     PAGES,%a1
    moveq   #18,%d0
2:  tst.l   (%a1)
    lea     0x1000(%a1),%a1
    dbra    %d0,2b
    lea     TAB,%a1
    moveq   #18,%d0
3:  move.l  #X+0x5001,(%a1)+
    dbra    %d0,3b
    moveq   #18,%d0
4:  want    3,(%a0)
    lea     0x1000(%a0),%a0
    dbra    %d0,4b
    faults  0

    test    13                          | function code lookup
    lea     FCT,%a1
    move.l  #0x7FFF0002,(work)
    move.l  #FCT,(work+4)
    move.l  #OTHER+2,4(%a1)             | user data
    move.l  #OTHER+2,8(%a1)
    move.l  #ROOT+2,20(%a1)
    move.l  #ROOT+2,24(%a1)
    move.l  #X+0xA001,OTHER+12*4        | an early page: 256 Kbytes from here
    desc    1,X+0x3001
    move.l  #0x00C86600,(work+8)
    pmove   (work+8).l,%tc
    pmove   (work).l,%crp
    move.l  #TCV+0x1000000,(work+8)
    pmove   (work+8).l,%tc
    want    3,PAGES+0x1000
    lea     PAGES+0x1000,%a0
    moves.l (%a0),%d0
    want    11,%d0
    ptestr  #1,(%a0),#7,%a2
    status  2,0xEC47
    cmp.l   #OTHER+12*4,%a2
    bne     fail
    faults  0

    test    14                          | a write over a page boundary, the second page protected; and the data cache
    move.l  #0x2101,%d0
    movec   %d0,%cacr
    desc    0,X+0x3001
    desc    1,X+0x4005
    lea     PAGES+0xFFC,%a0
    move.l  #0x11111111,X+0x3FFC
    want    0x11111111,(%a0)
    want    4,4(%a0)
    move.l  #0xAABBCCDD,2(%a0)
    faults  1
    want    0x1111AABB,(%a0)
    want    4,4(%a0)
    move.l  #99,4(%a0)
    faults  1
    want    4,4(%a0)
    want    0x1111AABB,(%a0)
    pflusha
    move.l  #77,(%a0)                   | an entry of the data cache notices a write that had to wait for a search
    want    77,(%a0)
    faults  0
    moveq   #8,%d0
    movec   %d0,%cacr

    move.w  #1,DONE
    bra     .

load:                                   | both pages, for users and supervisors, in the cache; then the tables change
    desc    0,X+0x3001
    desc    1,X+0x4001
    pflusha
    tst.l   (%a0)
    tst.l   0x1000(%a0)
    moves.l (%a0),%d0
    desc    0,X+0x5001
    desc    1,X+0x6001
    rts

fresh:                                  | tables and physical pages as they were
    movem.l %d0-%d1/%a0-%a1,-(%sp)
    lea     work,%a0
    clr.l   (%a0)
    pmove   (%a0),%tc
    pmove   (%a0),%tt0
    pmove   (%a0),%tt1
    lea     ROOT,%a0
    move.l  #SUB+2,%d0
    moveq   #63,%d1
1:  move.l  %d0,(%a0)+
    add.l   #256,%d0
    dbra    %d1,1b
    lea     SUB,%a0
    moveq   #0x11,%d0
    move.w  #4095,%d1
2:  move.l  %d0,(%a0)+
    add.l   #4096,%d0
    dbra    %d1,2b
    lea     LROOT,%a0                   | the same for the long root
    move.l  #SUB,%d0
    moveq   #63,%d1
3:  move.l  #0x7FFF0002,(%a0)+
    move.l  %d0,(%a0)+
    add.l   #256,%d0
    dbra    %d1,3b
    lea     X,%a0
    moveq   #0,%d0
4:  move.l  %d0,(%a0)
    lea     4096(%a0),%a0
    addq.l  #1,%d0
    cmp.w   #32,%d0
    bne     4b
    move.l  #0x7FFF0002,(work)
    move.l  #ROOT,(work+4)
    pmove   (work).l,%crp
    move.l  #TCV,(work)
    pmove   (work).l,%tc
    moveq   #1,%d0
    movec   %d0,%sfc
    movec   %d0,%dfc
    moveq   #0,%d6
    movem.l (%sp)+,%d0-%d1/%a0-%a1
    rts

config:                                 | the next instruction, and that of the PMOVE
    addq.l  #1,%d6
    cmp.w   #0x20E0,6(%sp)
    bne     fail
    cmp.l   #c1,2(%sp)
    beq     1f
    cmp.l   #c2,2(%sp)
    bne     fail
1:  rte
fline:
    addq.l  #1,%d6
    cmp.w   #0x002C,6(%sp)
    bne     fail
    addq.l  #4,2(%sp)
    rte
priv:
    addq.l  #1,%d6
    addq.l  #4,2(%sp)
    rte
other:
    cmp.w   #0x80,6(%sp)                | TRAP #0
    bne     fail
    or.w    #0x2000,(%sp)
    move.l  #back,2(%sp)
    rte
buserr:                                 | counts it, and leaves the access out
    addq.l  #1,%d6
    bclr    #0,10(%sp)
    rte
fail:
    move.w  %d7,DONE
    bra     .

    .balign 4
config_tab:
    .long   0x80C86610, 0x80C86500, 0x807D6600, 0x81D86600, 0x80C80660, 0x83C06600
fline_tab:                              | of (A0) or without an address
    .long   0xF0104400, 0xF0106400, 0xF010A000, 0xF0108115, 0xF0002000, 0xF0000800, 0xF0102C00, 0xF010C000
fline_end:
sr: .long   0
    .balign 16
work: .skip 32
ind: .skip  32
LROOT: .skip 512
FCT: .skip  32
OTHER: .skip 256
