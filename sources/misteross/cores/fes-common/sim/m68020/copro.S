| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the coprocessor interface, against section 10 of the MC68030 User's
| Manual: exceptions, save and restore, trace, interrupts, bus errors. Random dialogues
| are in gen_cp.py. Each test gives the bench the coprocessor's side as a list, see
| image_main.cpp; the bench stops if the processor departs from it.
| A number at DONE names the test that failed; 1 is success.
    .cpu 68020
DONE = 0xFFFFF0
TAPE = 0xFFFF80
LEVEL = 0xFFFFE0
LATE = 0xFFFFC0
CP = 1                                  | the coprocessor's number
GEN = 0xF200
SCC = 0xF240
SAVE = 0xF300
REST = 0xF340
MORE = 0x8000                           | CA
PASS = 0x4000                           | PC
NULL = 0x0800
IA = 0x0100
PF = 0x0002

    .long   0x700000, start
    .rept   254
    .long   catch
    .endr

    .macro  test n                      | the list is at 9 behind it
    move.w  #\n,%d7
    clr.l   seen
    clr.l   cont
    move.l  #9f,TAPE
    .endm
    .macro  want value, at
    cmp.l   #\value,\at
    bne     fail
    .endm
    .macro  wantw value, at
    cmp.w   #\value,\at
    bne     fail
    .endm
    .macro  exceptions n
    want    \n,seen
    .endm
    .macro  frame format, vector, pc    | the last exception
    wantw   (\format<<12)+4*\vector,frm+6
    want    \pc,frm+2
    .endm
    .macro  after at                    | where the handler goes on; otherwise RTE
    move.l  #\at,cont
    .endm

    .macro  entry flags, reg, size, value
    .short  0x8000+\flags+(\size<<10)+(CP<<5)+\reg, 0
    .if     \size == 4
    .long   \value
    .elseif \size == 2
    .short  \value, 0
    .else
    .byte   \value, 0, 0, 0
    .endif
    .endm
    .macro  cw reg, size, value
    entry   0x4000, \reg, \size, \value
    .endm
    .macro  cr reg, size, value
    entry   0, \reg, \size, \value
    .endm
    .macro  says value                  | a response primitive
    entry   0, 0, 2, \value
    .endm
    .macro  over
    .long   0, 0
    .endm

    .org    0x1000                      | --cacr needs some of the memory below
start:
    moveq   #1,%d0
    movec   %d0,%cacr
    moveq   #0,%d7
    move.w  #0x2700,%sr

| No coprocessor there: line F, format 0 -----------------------------------------------
    test    2                           | general
    after   1f
0:  .short  GEN, 0x1234
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    bra     2f
9:  entry   0x6000, 0x0A, 2, 0x1234
    over
2:
    test    3                           | the write found one, so this is a bus error like others
    .short  GEN, 0x1234
    exceptions 1
    wantw   0xB008,frm+6
    bra     2f
9:  cw      0x0A, 2, 0x1234
    entry   0x2000, 0x00, 2, 0
    says    NULL
    over
2:
    test    4                           | conditional
    after   1f
0:  .short  SCC, 0x0007
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    bra     2f
9:  entry   0x6000, 0x0E, 2, 7
    over
2:
    test    5                           | save
    after   1f
    lea     work,%a0
0:  .short  SAVE+0x20                   | -(A0)
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    cmp.l   #work,%a0
    bne     fail
    bra     2f
9:  entry   0x2000, 0x04, 2, 0
    over
2:
    test    6                           | restore
    after   1f
    lea     work,%a0
    clr.l   (%a0)
0:  .short  REST+0x18                   | (A0)+
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    cmp.l   #work,%a0
    bne     fail
    bra     2f
9:  entry   0x6000, 0x06, 2, 0
    over
2:
| Words that are no instruction: line F without a cycle --------------------------------
    .macro  noline n, word
    test    \n
    after   1f
0:  .short  \word, 0, 0
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    bra     2f
9:  over
2:
    .endm
    noline  7, GEN+0x180                | type 6
    noline  7, GEN+0x1C0                | type 7
    noline  7, SCC+0x3D                | cpScc, mode 7.5
    noline  7, SAVE+0x00                | cpSAVE D0
    noline  7, SAVE+0x18                | (A0)+
    noline  7, SAVE+0x3A                | d16(PC)
    noline  7, REST+0x08                | cpRESTORE A0
    noline  7, REST+0x20                | -(A0)
    noline  7, REST+0x3C                | #
    move.l  #0x100,%d0
    movec   %d0,%cacr                   | a data cache: the 68030, whose number 0 is the MMU
    movec   %cacr,%d0
    move.l  %d0,is030
    clr.l   %d0
    movec   %d0,%cacr
    tst.l   is030
    beq     mc68020
    noline  7, 0xF040                   | cpScc of number 0
    bra     both
mc68020:
CP = 0
    test    8                           | on a 68020 it is a coprocessor like others
    .short  0xF000, 0x5678
    exceptions 0
    bra     2f
9:  cw      0x0A, 2, 0x5678
    says    NULL
    over
2:
CP = 1
both:

| Exceptions that the coprocessor asks for ---------------------------------------------
    test    10                          | before the instruction
    after   1f
0:  .short  GEN, 0x1234
    bra     fail
1:  exceptions 1
    frame   0, 48, 0b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+PASS+0x1C00+48
    cw      0x18, 4, 0b
    cw      0x02, 2, 2
    over
2:
    test    11                          | in the middle, then it goes on: with the same address
    lea     work,%a0
    move.l  #0x11223344,(%a0)
    clr.l   4(%a0)
0:  .short  GEN+0x18, 0x1234            | (A0)+
1:  exceptions 1
    frame   9, 49, 1b
    want    0b,frm+8
    want    work,frm+16
    wantw   GEN+0x18,frm+14
    cmp.l   #work+2,%a0
    bne     fail
    want    0xAABB3344,work
    want    0x00000000,work+4
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x1100+2               | the word at (A0)+
    cw      0x10, 2, 0x1122
    says    MORE+0x1D00+49
    cw      0x02, 2, 2
    says    MORE+0x2000+2               | to the same address
    cr      0x10, 2, 0xAABB
    says    NULL
    over
2:
    test    12                          | after the instruction
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   2, 50, 1b
    want    0b,frm+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    0x1E00+50
    cw      0x02, 2, 2
    over
2:
    test    13                          | a conditional instruction: before, and after
    after   3f
0:  .short  SCC+0x07, 0x0003
    bra     fail
3:  frame   0, 48, 0b
    clr.l   cont
    moveq   #0,%d0
0:  .short  SCC, 0x0004
1:  exceptions 2
    frame   2, 51, 1b
    want    0b,frm+8
    bra     2f
9:  cw      0x0E, 2, 3
    says    0x1C00+48
    cw      0x02, 2, 2
    cw      0x0E, 2, 4
    says    0x1E00+51
    cw      0x02, 2, 2
    over
2:
    test    14                          | cpBcc.W: in the middle, then the branch
0:  .short  0xF283                      | condition 3
1:  .short  4f-1b
    bra     fail
4:  exceptions 1
    frame   9, 52, 1b
    want    0b,frm+8
    wantw   0xF283,frm+14
    bra     2f
9:  cw      0x0E, 2, 0xF283
    says    0x1D00+52
    cw      0x02, 2, 2
    says    NULL+1
    over
2:
    test    15                          | cpTRAPcc.W and .L that trap
0:  .short  0xF27A, 0x0005, 0x7777
1:  frame   2, 7, 1b
    want    0b,frm+8
0:  .short  0xF27B, 0x0006, 0x7777, 0x8888
1:  frame   2, 7, 1b
    want    0b,frm+8
0:  .short  0xF27C, 0x0007
1:  exceptions 3
    frame   2, 7, 1b
    want    0b,frm+8
    bra     2f
9:  cw      0x0E, 2, 5
    says    NULL+1
    cw      0x0E, 2, 6
    says    NULL+1
    cw      0x0E, 2, 7
    says    NULL+1
    over
2:
| Protocol violations: vector 13, a middle frame, nothing written to the coprocessor. RTE reads the
| response again.
    .macro  violation n, prim, word=GEN+0x10, reg=0x0A
    test    \n
    lea     work,%a0
0:  .short  \word, 0x1234
1:  exceptions 1
    frame   9, 13, 1b
    want    0b,frm+8
    bra     2f
9:  cw      \reg, 2, 0x1234
    says    \prim
    says    NULL
    over
2:
    .endm
    violation 20, MORE+0x0000
    violation 21, MORE+0x0B00
    violation 22, MORE+0x1800
    violation 23, MORE+0x1F00
    violation 24, MORE+0x3F00
    violation 25, MORE+0x2700           | the operation word goes one way only
    violation 26, MORE+0x2F02
    violation 27, MORE+0x2A00
    violation 28, MORE+0x0F03           | an odd length from the program
    violation 29, MORE+0x0E03           | the stack: 1, 2 and 4 bytes
    violation 30, MORE+0x2E08
    violation 31, MORE+0x0103           | odd coprocessor registers
    violation 32, MORE+0x1103, GEN      | D0: 1, 2 and 4 bytes
    violation 33, MORE+0x3108, GEN+1
    violation 34, MORE+0x1503, GEN+0x3C | #
    violation 35, MORE+0x3404, GEN+0x3A | a write to d16(PC)
    violation 36, MORE+0x3504, GEN+0x3C
    violation 40, 0x0C00, SCC, 0x0E     | conditional: only a null ends it
    violation 41, 0x0400, SCC, 0x0E
    violation 42, MORE+0x0A00, SCC+0x10, 0x0E
    violation 43, MORE+0x1504, SCC+0x10, 0x0E
    violation 44, MORE+0x2004, SCC+0x10, 0x0E
    violation 45, MORE+0x0104, SCC+0x10, 0x0E
    violation 46, MORE+0x0200, SCC+0x10, 0x0E
    violation 47, MORE+0x2300, SCC+0x10, 0x0E

    test    48                          | the PC goes out also for an unknown one
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   9, 13, 1b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+PASS+0x1F00
    cw      0x18, 4, 0b
    says    NULL
    over
2:
    test    49                          | a control register that is not there
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   9, 13, 1b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x0D00
    cr      0x14, 2, 0x0805
    says    NULL
    over
2:
| Effective addresses of the wrong kind: abort, then line F ----------------------------
    .macro  aborts n, prim, word
    test    \n
    after   1f
0:  .short  \word, 0x1234
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+\prim
    cw      0x02, 2, 1
    over
2:
    .endm
    aborts  50, 0x0A00, GEN+0x00        | control alterable
    aborts  50, 0x0A00, GEN+0x08
    aborts  50, 0x0A00, GEN+0x18
    aborts  50, 0x0A00, GEN+0x20
    aborts  50, 0x0A00, GEN+0x3A
    aborts  50, 0x0A00, GEN+0x3C
    aborts  51, 0x1004, GEN+0x00        | control alterable
    aborts  51, 0x1004, GEN+0x18
    aborts  51, 0x1004, GEN+0x3B
    aborts  52, 0x1104, GEN+0x08        | data alterable
    aborts  52, 0x1104, GEN+0x3A
    aborts  53, 0x1204, GEN+0x01        | memory alterable
    aborts  53, 0x1204, GEN+0x09
    aborts  53, 0x1204, GEN+0x3C
    aborts  54, 0x1304, GEN+0x3A        | alterable
    aborts  54, 0x1304, GEN+0x3D
    aborts  55, 0x1404, GEN+0x00        | control
    aborts  55, 0x1404, GEN+0x18
    aborts  55, 0x1404, GEN+0x20
    aborts  55, 0x1404, GEN+0x3C
    aborts  56, 0x1504, GEN+0x08        | data
    aborts  57, 0x1604, GEN+0x00        | memory
    aborts  57, 0x1604, GEN+0x08
    aborts  58, 0x1704, GEN+0x3D        | any
    aborts  59, 0x0104, GEN+0x00        | registers to the coprocessor
    aborts  59, 0x0104, GEN+0x20
    aborts  59, 0x0104, GEN+0x3C
    aborts  60, 0x2104, GEN+0x08        | and from it
    aborts  60, 0x2104, GEN+0x18
    aborts  60, 0x2104, GEN+0x3A

| The supervisor -------------------------------------------------------------------------
    test    62                          | in supervisor state the check changes nothing
    .short  GEN, 0x1234
    exceptions 0
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x0400
    says    0x0400
    says    NULL
    over
2:
    test    63                          | in user state it ends the instruction
    after   1f
    move.w  #0x0000,%sr
0:  .short  GEN, 0x1234
    illegal
1:  move.w  #0x2700,%sr
    exceptions 1
    frame   0, 8, 0b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x0400
    cw      0x02, 2, 1
    over
2:
    test    64                          | save and restore: no cycle at all
    after   1f
    move.w  #0x0000,%sr
0:  .short  SAVE+0x10
    illegal
1:  frame   0, 8, 0b
    after   1f
    move.w  #0x0000,%sr
0:  .short  REST+0x10
    illegal
1:  exceptions 2
    frame   0, 8, 0b
    move.w  #0x2700,%sr
    bra     2f
9:  over
2:
    test    65                          | the coprocessor writes SR: user state
    after   1f
    move.w  #0x2700,%sr
    .short  GEN, 0x1234
0:  move.w  %sr,%d0                     | needs the supervisor
    bra     fail
1:  exceptions 1
    frame   0, 8, 0b
    wantw   0x0015,frm
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    0x2200
    cr      0x10, 2, 0x0015
    over
2:
    test    66                          | reads SR with the scanPC, writes both
    move.w  #0x2708,%sr
    .short  GEN, 0x1234, 0x5555
0:  bra     fail
1:  move.w  %sr,%d0
    wantw   0x2611,%d0
    exceptions 0
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x0F02
    cw      0x10, 2, 0x5555
    says    MORE+0x0300
    cw      0x18, 4, 0b
    cw      0x10, 2, 0x2708
    says    MORE+0x2300
    cr      0x10, 2, 0x2611
    cr      0x18, 4, 1b
    says    NULL
    over
2:
    move.w  #0x2700,%sr

| Control registers ------------------------------------------------------------------------
    test    70
    move.l  %sp,%d6
    move.l  #0x123,%a0
    move.l  %a0,%usp
    .short  GEN, 0x1234
    movec   %sfc,%d0
    want    5,%d0
    movec   %dfc,%d0
    want    6,%d0
    movec   %cacr,%d0
    want    1,%d0
    movec   %caar,%d0
    want    0x89ABCDEF,%d0
    movec   %msp,%d0
    want    0x11223344,%d0
    movec   %vbr,%d0
    want    0x00010000,%d0
    move.l  %usp,%a0
    cmp.l   #0x55667788,%a0
    bne     fail
    cmp.l   #0x6FF000,%sp
    bne     fail
    move.l  %d6,%sp
    clr.l   %d0
    movec   %d0,%vbr
    exceptions 0
    bra     2f
9:  cw      0x0A, 2, 0x1234
    .macro  ctl code, value, rest=0
    says    MORE+0x2D00
    cr      0x14, 2, \code
    cr      0x10, 4, \value+\rest
    says    MORE+0x0D00
    cr      0x14, 2, \code
    cw      0x10, 4, \value
    .endm
    ctl     0x0000, 5, 0xFFF8
    ctl     0x0001, 6, 0x1230
    ctl     0x0002, 1, 8
    ctl     0x0800, 0x55667788
    ctl     0x0801, 0x00010000
    ctl     0x0802, 0x89ABCDEF
    ctl     0x0803, 0x11223344
    ctl     0x0804, 0x006FF000
    says    NULL
    over
2:
    test    71                          | all the bits that CACR has
    tst.l   is030
    beq     1f
    clr.l   TAPE
    move.l  #8f,TAPE
    bra     2f
1:  .short  GEN, 0x1234
    bra     3f
2:  .short  GEN, 0x1235
3:  moveq   #1,%d0
    movec   %d0,%cacr
    exceptions 0
    bra     2f
9:  cw      0x0A, 2, 0x1234
    ctl     0x0002, 3, 0xFFFFFFFC
    says    NULL
    over
8:  cw      0x0A, 2, 0x1235
    ctl     0x0002, 0x3313, 0xFFFFCCEC
    says    NULL
    over
2:
| cpSAVE and cpRESTORE -----------------------------------------------------------------------
    test    80                          | an empty one: only the format word
    lea     work+4,%a0
    move.l  #0xEEEEEEEE,work
    .short  SAVE+0x20                   | -(A0)
    cmp.l   #work,%a0
    bne     fail
    wantw   0x0018,work
    .short  REST+0x18                   | (A0)+
    cmp.l   #work+4,%a0
    bne     fail
    exceptions 0
    bra     2f
9:  cr      0x04, 2, 0x0018
    cw      0x06, 2, 0x0018
    cr      0x06, 2, 0x0018
    over
2:
    test    81                          | twelve bytes, down and up again
    lea     work+16,%a0
    .short  SAVE+0x20                   | -(A0)
    cmp.l   #work,%a0
    bne     fail
    wantw   0x1F0C,work
    want    0x01020304,work+4
    want    0x05060708,work+8
    want    0x090A0B0C,work+12
    .short  REST+0x18                   | (A0)+
    cmp.l   #work+16,%a0
    bne     fail
    exceptions 0
    bra     2f
9:  cr      0x04, 2, 0x1F0C
    cr      0x10, 4, 0x090A0B0C
    cr      0x10, 4, 0x05060708
    cr      0x10, 4, 0x01020304
    cw      0x06, 2, 0x1F0C
    cr      0x06, 2, 0x1F0C
    cw      0x10, 4, 0x01020304
    cw      0x10, 4, 0x05060708
    cw      0x10, 4, 0x090A0B0C
    over
2:
    test    82                          | other addresses, and some that are not ready
    lea     work,%a0
    .short  SAVE+0x28, 0x20             | 0x20(A0)
    want    0xCAFE0001,work+0x24
    .short  SAVE+0x39                   | work+0x30
    .long   work+0x30
    .short  REST+0x28, 0x20
    .short  REST+0x3A                   | d16(PC)
0:  .short  3f-0b
    exceptions 0
    bra     2f
3:  .long   0x20040000, 0x12121212
9:  cr      0x04, 2, 0x0100
    cr      0x04, 2, 0x0118
    cr      0x04, 2, 0x4104
    cr      0x10, 4, 0xCAFE0001
    cr      0x04, 2, 0x0000
    cw      0x06, 2, 0x4104
    cr      0x06, 2, 0x0104
    cr      0x06, 2, 0x0104
    cr      0x06, 2, 0x4104
    cw      0x10, 4, 0xCAFE0001
    cw      0x06, 2, 0x2004
    cr      0x06, 2, 0x2004
    cw      0x10, 4, 0x12121212
    over
2:
    test    83                          | the longest: 252 bytes
    lea     work,%a0
    .short  SAVE+0x10
    .short  REST+0x18
    cmp.l   #work+256,%a0
    bne     fail
    exceptions 0
    bra     2f
9:  cr      0x04, 2, 0x80FC
    .set    i, 63
    .rept   63
    cr      0x10, 4, 0x01010101*i
    .set    i, i-1
    .endr
    cw      0x06, 2, 0x80FC
    cr      0x06, 2, 0x80FC
    .set    i, 1
    .rept   63
    cw      0x10, 4, 0x01010101*i
    .set    i, i+1
    .endr
    over
2:
    .macro  badsave n, format           | vector 14
    test    \n
    after   1f
    lea     work+16,%a0
    move.l  #0xEEEEEEEE,work
0:  .short  SAVE+0x20
    bra     fail
1:  exceptions 1
    frame   0, 14, 0b
    want    0xEEEEEEEE,work
    cmp.l   #work+16,%a0
    bne     fail
    bra     2f
9:  cr      0x04, 2, \format
    cw      0x02, 2, 1
    over
2:
    .endm
    badsave 84, 0x0200
    badsave 85, 0x0F04
    badsave 86, 0x1005
    badsave 87, 0x1F02
    .macro  badrest n, format, back
    test    \n
    after   1f
    lea     work,%a0
    move.w  #\format,(%a0)
0:  .short  REST+0x18
    bra     fail
1:  exceptions 1
    frame   0, 14, 0b
    cmp.l   #work,%a0
    bne     fail
    bra     2f
9:  cw      0x06, 2, \format
    cr      0x06, 2, \back
    cw      0x02, 2, 1
    over
2:
    .endm
    badrest 88, 0x1F04, 0x0200          | the coprocessor does not know it
    badrest 89, 0x1F06, 0x1F06
    badrest 90, 0x0300, 0x0300

| Trace -----------------------------------------------------------------------------------------
    test    100                         | waits for a null with PF
    move.l  #0x33333333,%d3
    after   1f
    move.w  #0xA700,%sr
0:  .short  GEN, 0x1234
4:  bra     fail
1:  exceptions 1
    frame   2, 9, 4b
    want    0b,frm+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    NULL
    says    0x0C03                      | D3, and nothing more
    cw      0x10, 4, 0x33333333
    says    NULL+IA
    says    NULL+PF
    over
2:
    test    101                         | in the middle of a traced instruction
    move.w  #0xA700,%sr
0:  .short  GEN, 0x1234
4:  move.w  #0x2700,%sr                 | is traced as well
1:  exceptions 3
    frame   2, 9, 1b
    want    4b,frm+8
    want    0b,frame1+8
    want    4b,frame1+2
    wantw   0x2000+9*4,frame1+6
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x1D00+49
    cw      0x02, 2, 2
    says    NULL
    says    NULL+PF
    over
2:
    test    102                         | a conditional instruction does not wait
    after   1f
    move.w  #0xA700,%sr
0:  .short  SCC+2, 0x0001
4:  bra     fail
1:  exceptions 1
    frame   2, 9, 4b
    want    0b,frm+8
    cmp.b   #0xFF,%d2
    bne     fail
    bra     2f
9:  cw      0x0E, 2, 1
    says    NULL+1
    over
2:
    test    103                         | T0: a branch that goes, not one that stays
    after   1f
    move.w  #0x6700,%sr
    .short  0xF281, 0x7F00
0:  .short  0xF282, 4f-0b-2
    bra     fail
4:  bra     fail
1:  exceptions 1
    frame   2, 9, 4b
    want    0b,frm+8
    bra     2f
9:  cw      0x0E, 2, 0xF281
    says    NULL
    cw      0x0E, 2, 0xF282
    says    NULL+1
    over
2:
    test    104                         | T0: a new status register is a change of flow
    after   1f
    move.w  #0x6700,%sr
0:  .short  GEN, 0x1234
4:  bra     fail
1:  exceptions 1
    frame   2, 9, 4b
    want    0b,frm+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    0x2200
    cr      0x10, 2, 0x2700
    says    NULL
    says    NULL+PF
    over
2:
    test    105                         | T1 from the coprocessor is for the next instruction
    after   1f
    .short  GEN, 0x1234
0:  nop
4:  bra     fail
1:  exceptions 1
    frame   2, 9, 4b
    want    0b,frm+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    0x2200
    cr      0x10, 2, 0xA700
    over
2:
    test    106                         | the pending trace of T0 outlives an exception in the middle
    move.w  #0x6700,%sr
0:  .short  GEN, 0x1234
4:  nop                                 | no change of flow
1:  move.w  #0x2700,%sr                 | but this is one, and is traced as well
    exceptions 3
    wantw   0x9000+49*4,first+6
    wantw   0x2000+9*4,frame1+6
    want    4b,frame1+2
    want    0b,frame1+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x2200
    cr      0x10, 2, 0x6700
    says    MORE+0x1D00+49
    cw      0x02, 2, 2
    says    NULL
    says    NULL+PF
    over
2:
    test    107                         | the pending trace of T1, and a protocol violation
    move.w  #0xA700,%sr
0:  .short  GEN, 0x1234
4:  move.w  #0x2700,%sr
1:  exceptions 3
    wantw   0x9000+13*4,first+6
    wantw   0x2000+9*4,frame1+6
    want    0b,frame1+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x1F00
    says    NULL
    says    NULL+PF
    over
2:
    .macro  notrace n, prim, answer, vector
    test    \n
    after   1f
    move.w  #0xA700,%sr
0:  .short  GEN+0x3D, 0x1234
    bra     fail
1:  exceptions 1
    frame   0, \vector, 0b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    \prim
    cw      0x02, 2, \answer
    over
2:
    .endm
    notrace 108, MORE+0x1C00+48, 2, 48  | an instruction that did not happen has no trace
    notrace 109, MORE+0x1504, 1, 11
    test    115                         | nor has one without its coprocessor
    after   1f
    move.w  #0xA700,%sr
0:  .short  GEN, 0x1234
    bra     fail
1:  exceptions 1
    frame   0, 11, 0b
    bra     2f
9:  entry   0x6000, 0x0A, 2, 0x1234
    over
2:
    test    116                         | T0: RTE into the middle is no change of flow
    move.w  #0x6700,%sr
0:  .short  GEN, 0x1234
1:  nop
4:  move.w  #0x2700,%sr
5:  exceptions 2
    frame   2, 9, 5b
    want    4b,frm+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x1D00+49
    cw      0x02, 2, 2
    says    NULL
    over
2:
| Interrupts -------------------------------------------------------------------------------------
    test    110                         | only a null with IA lets them in, while the instruction runs
    move.w  #0x2700,%sr
    move.w  #4,LEVEL
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   9, 28, 1b
    want    0b,frm+8
    wantw   0x2015,frm
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x2200
    cr      0x10, 2, 0x2015
    .rept   4
    says    MORE+NULL
    .endr
    says    MORE+0x0C07
    cw      0x10, 4, 110
    .rept   8
    says    MORE+NULL+IA
    .endr
    says    NULL
    over
2:
    test    111                         | without IA only after it
    move.w  #0x2700,%sr
    move.w  #3,LEVEL
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   0, 27, 1b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x2200
    cr      0x10, 2, 0x2000
    .rept   8
    says    MORE+NULL
    .endr
    says    NULL+IA
    over
2:
    test    112                         | busy: before it, and then from the start
    move.w  #0x2700,%sr
    move.w  #5,LEVEL
0:  .short  GEN, 0x1234
1:  exceptions 1
    frame   0, 29, 0b
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x2200
    cr      0x10, 2, 0x2000
    .rept   4
    says    MORE+PASS+0x2400
    cw      0x18, 4, 0b
    cw      0x0A, 2, 0x1234
    .endr
    says    NULL
    over
2:
    test    113                         | a save that is not ready
    move.w  #0x2000,%sr
    lea     work,%a0
    move.w  #6,LATE
0:  .short  SAVE+0x10
    exceptions 1
    frame   0, 30, 0b
    wantw   0x0077,work
    bra     2f
9:  .rept   100
    cr      0x04, 2, 0x0100
    .endr
    cr      0x04, 2, 0x0077
    over
2:
    test    114                         | with a trace pending, also a null that ends the instruction
    move.w  #0x2700,%sr
    move.w  #2,LEVEL
    move.w  #0xA700,%sr
0:  .short  GEN, 0x1234
4:  move.w  #0x2700,%sr
1:  exceptions 3
    wantw   0x9000+26*4,first+6
    want    4b,first+2
    want    0b,first+8
    wantw   0x2000+9*4,frame1+6
    want    0b,frame1+8
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+0x2200
    cr      0x10, 2, 0xA000
    .rept   8
    says    NULL+IA
    .endr
    says    NULL+PF
    over
2:
| Bus errors in the middle: the handler returns and the cycle comes again ---------------------------
    test    120
    move.w  #0x2700,%sr
    .short  GEN, 0x1234
    want    0x01020304,%d1
    exceptions 3
    bra     2f
9:  cw      0x0A, 2, 0x1234
    says    MORE+NULL
    entry   0x2000, 0x00, 2, 0
    says    MORE+0x2C01
    entry   0x2000, 0x10, 4, 0
    cr      0x10, 4, 0x01020304
    says    MORE+0x0C01
    entry   0x6000, 0x10, 4, 0x01020304
    cw      0x10, 4, 0x01020304
    says    NULL
    over
2:
    moveq   #1,%d7
fail:
    move.w  %d7,DONE
    bra     .

| Keeps the frame, the one before it, and the first of a test.
catch:
    movem.l %d0/%a0-%a1,-(%sp)
    addq.l  #1,seen
    lea     frm,%a0
    lea     frame1,%a1
    moveq   #4,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    lea     12(%sp),%a0
    lea     frm,%a1
    moveq   #4,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    cmp.l   #1,seen
    bne     1f
    move.l  frm,first
    move.l  frm+4,first+4
    move.l  frm+8,first+8
1:  movem.l (%sp)+,%d0/%a0-%a1
    tst.l   cont
    bne     1f
    rte
1:  lea     0x700000,%sp
    move.l  cont,-(%sp)
    rts

    .balign 4
is030:  .long 0
seen:   .long 0
cont:   .long 0
frm:    .space 20
frame1: .space 20
first:  .space 12
    .balign 16
    .space  16
work:   .space 512
