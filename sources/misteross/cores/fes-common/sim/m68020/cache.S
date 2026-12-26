| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the 68EC030's data cache, against the rules of section 6 of the
| MC68030 User's Manual. MOVES writes to user space, which has other tags, so it can change
| memory behind the back of an entry. A read then shows whether it came from the cache.
| A number at DONE names the test that failed; 1 is success.
    .cpu 68020
DONE = 0xFFFFF0
CDIS = 0xFFFFA0                         | the pin: 0 disables the caches
STEADY = 0xFFFFA4                        | not 0: every read is synchronous and every burst complete
INHIBITS = 0xFFFFA8                      | counts the operands that went out with CIOUT
EDC = 0x0100                            | bits of CACR: enable, freeze, clear entry, clear, burst, write allocate
FDC = 0x0200
CED = 0x0400
CDC = 0x0800
DBE = 0x1000
WAL = 0x2000
OLD = 0x01234567
NEW = 0x89ABCDEF

    .long   0x700000, start
    .org    8
    .rept   254
    .long   other
    .endr

    .macro  test n                  | caches empty, memory OLD, a0 = work
    move.w  #\n,%d7
    bsr     fresh
    .endm
    .macro  cacr v
    move.l  #\v,%d0
    movec   %d0,%cacr
    .endm
    .macro  behind at               | memory becomes NEW, the cache does not notice (without write allocation)
    move.l  #NEW,%d1
    moves.l %d1,\at
    .endm
    .macro  ac n, value             | PMOVE to an access control register
    move.l  #\value,-(%sp)
    .short  0xF017, 0x0800+0x400*\n
    addq.l  #4,%sp
    .endm
    .macro  want value, at
    cmp.l   #\value,\at
    bne     fail
    .endm

    .org    0x400
start:
    moveq   #1,%d0
    movec   %d0,%dfc
    movec   %d0,%sfc
    move.w  #1,CDIS
    moveq   #1,%d7
    moveq   #-1,%d0                 | the clears read as zero
    movec   %d0,%cacr
    movec   %cacr,%d1
    cmp.l   #0x3313,%d1
    bne     fail

    test    2                       | a hit; it outlives a time without the cache
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    want    OLD, (%a0)
    cacr    0
    want    NEW, (%a0)
    cacr    EDC
    want    OLD, (%a0)
    test    3                       | clear
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    cacr    EDC+CDC
    want    NEW, (%a0)
    test    4                       | clear one entry
    cacr    EDC
    want    OLD, (%a0)
    want    OLD, 4(%a0)
    behind  (%a0)
    behind  4(%a0)
    movec   %a0,%caar
    cacr    EDC+CED
    want    NEW, (%a0)
    want    OLD, 4(%a0)
    test    5                       | a write that hits changes the cache and the memory, whatever its size
    cacr    EDC
    want    OLD, (%a0)
    want    OLD, 4(%a0)
    move.b  #0x11,1(%a0)
    want    0x01114567, (%a0)
    move.w  #0x2222,1(%a0)
    want    0x01222267, (%a0)
    move.w  #0x3344,3(%a0)
    want    0x01222233, (%a0)
    want    0x44234567, 4(%a0)
    move.l  #0x55667788,1(%a0)
    want    0x01556677, (%a0)
    want    0x88234567, 4(%a0)
    move.l  #0x99AABBCC,2(%a0)
    want    0x015599AA, (%a0)
    want    0xBBCC4567, 4(%a0)
    move.l  #0xDDEEFF00,3(%a0)
    want    0x015599DD, (%a0)
    want    0xEEFF0067, 4(%a0)
    cacr    0
    want    0x015599DD, (%a0)
    want    0xEEFF0067, 4(%a0)
    test    6                       | without write allocation a write that misses leaves the cache alone
    cacr    EDC
    move.l  #0x12121212,(%a0)
    behind  (%a0)
    want    NEW, (%a0)
    test    7                       | with it, an aligned long word goes in
    cacr    EDC+WAL
    move.l  #0x12121212,(%a0)
    cacr    EDC
    behind  (%a0)
    behind  4(%a0)
    want    0x12121212, (%a0)
    want    NEW, 4(%a0)
    test    8                       | anything else that misses clears the entry
    cacr    EDC
    want    OLD, (%a0)
    want    OLD, 4(%a0)
    want    OLD, 8(%a0)
    want    OLD, 12(%a0)
    cacr    EDC+WAL
    moveq   #0x77,%d1
    moves.b %d1,1(%a0)
    move.l  #0x31323334,%d1
    moves.l %d1,6(%a0)
    want    0x01774567, (%a0)
    want    0x01233132, 4(%a0)
    want    0x33344567, 8(%a0)
    want    OLD, 12(%a0)
    test    9                       | frozen: hits go on, also for writes, and nothing new comes in
    cacr    EDC
    want    OLD, (%a0)
    cacr    EDC+FDC+WAL
    move.b  #0x99,(%a0)
    behind  (%a0)
    want    0x99234567, (%a0)
    want    OLD, 4(%a0)
    move.l  #0x12121212,8(%a0)
    behind  4(%a0)
    behind  8(%a0)
    want    NEW, 4(%a0)
    want    NEW, 8(%a0)
    test    10                      | a misaligned read fills two entries, and hits in both
    cacr    EDC
    want    0x45670123, 14(%a0)
    behind  12(%a0)
    behind  16(%a0)
    want    OLD, 12(%a0)
    want    OLD, 16(%a0)
    want    0x45670123, 14(%a0)
    behind  20(%a0)
    want    0x456789AB, 18(%a0)     | the second one misses
    test    11                      | another tag clears the rest of the line
    cacr    EDC
    want    OLD, (%a0)
    want    OLD, 4(%a0)
    behind  (%a0)
    behind  4(%a0)
    want    OLD, 256(%a0)
    want    NEW, (%a0)
    want    NEW, 4(%a0)
    test    12                      | the read of a locked pair comes from memory, and updates the entry
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    move.l  #NEW,%d1
    move.l  #0x21212121,%d2
    cas.l   %d1,%d2,(%a0)
    bne     fail
    want    0x21212121, (%a0)
    want    OLD, 4(%a0)
    behind  4(%a0)
    moveq   #0,%d1
    cas.l   %d1,%d2,4(%a0)
    beq     fail
    want    NEW, %d1
    want    NEW, 4(%a0)
    test    13                      | CIIN
    lea     0xF00000,%a1
    move.l  #OLD,(%a1)
    cacr    EDC+DBE
    want    OLD, (%a1)
    behind  (%a1)
    want    NEW, (%a1)
    test    14                      | CDIS
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    move.w  #0,CDIS
    nop
    nop
    want    NEW, (%a0)
    move.w  #1,CDIS
    nop
    nop
    want    OLD, (%a0)
    test    15                      | function codes: user data is not supervisor data, nor is it program
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    moves.l (%a0),%d1
    want    NEW, %d1
    test    16                      | a bus error leaves nothing in its line
    cacr    EDC
    want    OLD, (%a0)
    behind  (%a0)
    move.l  #fault,8
    move.l  %a0,%d1
    and.l   #0xFF,%d1
    add.l   #0xE00000,%d1
    move.l  %d1,%a1
    moveq   #0,%d3
    move.l  (%a1),%d1
    cmp.l   #1,%d3
    bne     fail
    want    NEW, (%a0)
    test    17                      | CMPM steps both pointers, also if a hit ends its wait for the bus
    cacr    EDC
    lea     8(%a0),%a1
    lea     16(%a0),%a2
    want    OLD, (%a1)
    want    OLD, (%a2)
    move.l  %d1,64(%a0)             | the bus is busy with these
    move.l  %d1,68(%a0)
    cmpm.l  (%a1)+,(%a2)+
    bne     fail
    lea     12(%a0),%a3
    cmp.l   %a1,%a3
    bne     fail
    lea     20(%a0),%a3
    cmp.l   %a2,%a3
    bne     fail

    test    18                      | the access control registers: which bits they have
    .short  0xF028, 0x0A00, 0x0040  | PMOVE AC0,64(A0): clear after a reset, at least the enable
    btst    #7,66(%a0)
    bne     fail
    ac      0, 0xFFFFFFFF
    ac      1, 0x12345678
    .short  0xF028, 0x0A00, 0x0040
    .short  0xF028, 0x0E00, 0x0044
    ac      0, 0
    ac      1, 0
    want    0xFFFF8777, 64(%a0)
    want    0x12340670, 68(%a0)
    test    19                      | a block that is not for the caches
    cacr    EDC
    ac      0, 0x00008550           | supervisor data
    move.w  INHIBITS,%d2
    want    OLD, (%a0)
    sub.w   INHIBITS,%d2
    beq     fail
    behind  (%a0)
    want    NEW, (%a0)
    ac      0, 0x00000550           | not enabled
    want    NEW, (%a0)
    move.l  #OLD,%d1
    moves.l %d1,(%a0)
    want    NEW, (%a0)              | a hit
    test    23                      | base and mask of the address, the other register
    cacr    EDC
    ac      1, 0x01008550
    want    OLD, (%a0)
    behind  (%a0)
    want    OLD, (%a0)
    cacr    EDC+CDC
    ac      1, 0x01018550
    want    NEW, (%a0)
    move.l  #OLD,%d1
    moves.l %d1,(%a0)
    want    OLD, (%a0)
    ac      1, 0
    test    24                      | base and mask of the function code
    cacr    EDC
    ac      0, 0x00008510
    want    OLD, (%a0)
    behind  (%a0)
    want    OLD, (%a0)
    cacr    EDC+CDC
    ac      0, 0x00008514
    want    NEW, (%a0)
    move.l  #OLD,%d1
    moves.l %d1,(%a0)
    want    OLD, (%a0)
    test    25                      | reads only, writes only
    cacr    EDC
    ac      0, 0x00008450           | writes
    want    OLD, (%a0)
    behind  (%a0)
    want    OLD, (%a0)
    cacr    EDC+CDC+WAL
    move.l  #OLD,(%a0)              | must not allocate
    cacr    EDC
    behind  (%a0)
    want    NEW, (%a0)
    cacr    EDC+CDC+WAL
    ac      0, 0x00008650           | reads
    move.l  #OLD,(%a0)              | allocates
    cacr    EDC
    ac      0, 0
    behind  (%a0)
    want    OLD, (%a0)
    test    26                      | a locked cycle needs both
    ac      0, 0x00008650
    move.w  INHIBITS,%d2
    tas     (%a0)
    cmp.w   INHIBITS,%d2
    bne     fail
    ac      0, 0x00008550
    move.w  INHIBITS,%d2
    tas     (%a0)
    addq.w  #1,%d2
    cmp.w   INHIBITS,%d2
    bcc     fail
    ac      0, 0
    test    27                      | PTEST
    ac      0, 0x00008150           | without cache inhibit
    .short  0xF010, 0x8215          | PTESTR #5,(A0)
    bsr     status
    cmp.w   #0x40,%d1
    bne     fail
    .short  0xF010, 0x8211          | PTESTR #1
    bsr     status
    bne     fail
    moveq   #5,%d1
    .short  0xF010, 0x8209          | PTESTR D1
    bsr     status
    beq     fail
    .short  0xF010, 0x8200          | PTESTR SFC, which is 1
    bsr     status
    bne     fail
    ac      1, 0x00008010           | user data, writes
    .short  0xF010, 0x8001          | PTESTW DFC
    bsr     status
    beq     fail
    moveq   #5,%d1
    movec   %d1,%sfc
    .short  0xF010, 0x8201          | PTESTR DFC
    moveq   #1,%d1
    movec   %d1,%sfc
    bsr     status
    bne     fail
    ac      0, 0
    ac      1, 0
    test    28                      | PFLUSHA, PFLUSH and PLOAD do nothing; the MMU's registers are not there
    move.l  #linef,0x2C
    moveq   #0,%d3
    .short  0xF000, 0x2400
    .short  0xF000, 0x30F5          | PFLUSH #5,#7
    .short  0xF010, 0x38F5          | PFLUSH #5,#7,(A0)
    .short  0xF010, 0x2215          | PLOADR #5,(A0)
    tst.l   %d3
    bne     fail
    .short  0xF010, 0x4000          | PMOVE (A0),TC
    .short  0xF010, 0x4C00          | PMOVE (A0),CRP
    .short  0xF000, 0x0800          | PMOVE D0,AC0
    .short  0xF018, 0x0800          | PMOVE (A0)+,AC0
    cmp.l   #4,%d3
    bne     fail
    test    29                      | privileged
    move.l  #privileged,0x20
    moveq   #0,%d3
    move.w  #0,%sr
    .short  0xF010, 0x0A00
    tst.l   %d3
    beq     fail
    test    30                      | program that must not be cached
    move.l  #0x70014E75,(%a0)       | MOVEQ #1,D0 and RTS
    bra     1f
    .balign 256                     | keeps this code out of the cache line of (A0)
    .skip   16
1:
    cacr    0x19
    jsr     (%a0)
    move.w  #0x7002,(%a0)
    jsr     (%a0)
    cmp.w   #1,%d0
    bne     fail
    ac      0, 0x00008560
    cacr    0x19
    jsr     (%a0)
    move.w  #0x7003,(%a0)
    jsr     (%a0)
    cmp.w   #3,%d0
    bne     fail
    ac      0, 0

    tst.w   STEADY
    beq     end
    test    20                      | a burst brings the whole line, wherever it starts
    cacr    EDC+DBE
    want    0x23456701, 9(%a0)      | 8(a0) first, and the rest of the operand waits for the burst
    behind  (%a0)
    behind  4(%a0)
    behind  8(%a0)
    behind  12(%a0)
    behind  16(%a0)
    want    OLD, (%a0)
    want    OLD, 4(%a0)
    want    OLD, 8(%a0)
    want    OLD, 12(%a0)
    want    NEW, 16(%a0)
    test    21                      | across two lines: the first entry alone, then a burst
    cacr    EDC+DBE
    want    0x45670123, 14(%a0)
    behind  8(%a0)
    behind  12(%a0)
    behind  16(%a0)
    behind  28(%a0)
    want    NEW, 8(%a0)
    want    OLD, 12(%a0)
    want    OLD, 16(%a0)
    want    OLD, 28(%a0)
    test    22                      | no burst if the line has something, if it is frozen or if DBE is clear
    cacr    EDC
    want    OLD, (%a0)
    behind  4(%a0)
    behind  8(%a0)
    want    NEW, 4(%a0)
    cacr    EDC
    want    OLD, 16(%a0)
    cacr    EDC+DBE
    want    OLD, 20(%a0)
    behind  24(%a0)
    want    NEW, 24(%a0)

end:
    moveq   #1,%d7
fail:
    move.w  %d7,DONE
    bra     .

fresh:
    move.w  #1,CDIS
    cacr    CDC
    lea     work,%a0
    move.l  %a0,%a1
    move.w  #127,%d0
1:  move.l  #OLD,(%a1)+
    dbra    %d0,1b
    rts
fault:                              | leave the read out: DF clear
    addq.l  #1,%d3
    bclr    #0,10(%sp)
    rte
linef:                              | goes on after the instruction, which is two words long
    addq.l  #1,%d3
    addq.l  #4,2(%sp)
    rte
privileged:                         | stays in supervisor mode
    addq.l  #1,%d3
    addq.l  #4,2(%sp)
    or.w    #0x2000,(%sp)
    rte
status:                             | D1 and Z: what the last PTEST found
    .short  0xF028, 0x6200, 0x0048  | PMOVE ACUSR,72(A0)
    move.w  72(%a0),%d1
    rts
other:
    moveq   #99,%d7
    bra     fail
work = 0x400100
