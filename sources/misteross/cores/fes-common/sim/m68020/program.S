| SPDX-License-Identifier: GPL-3.0-or-later
| Directed tests of the 68EC020: exceptions and their frames, supervisor
| registers, stacks, trace, bus errors, the instruction cache, and the few
| instructions that the random tests leave out. Ends with 1 at FFFFF0, or with
| the number of the first test that fails.
    .text
    .cpu 68020
DONE = 0xFFFFF0
LEVEL = 0xFFFFE0
LATE = 0xFFFFC0
BAD = 0xE00000
    .long   0x00700000, start
    .rept   254
    .long   handler
    .endr

| Every exception ends up here. It copies its frame and goes on at `resume`, if
| that is set.
handler:
    movem.l %d0/%a0-%a1,-(%sp)
    addq.l  #1,count
    lea     12(%sp),%a0
    move.l  %a0,frame_at
    lea     frame,%a1
    moveq   #22,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    move.l  resume,%d0
    beq     2f
    move.l  %d0,14(%sp)
    clr.l   resume
2:  tst.w   clear_t
    beq     3f
    and.w   #0x3FFF,12(%sp)
3:  tst.w   keep_df
    bne     4f
    move.w  18(%sp),%d0
    and.w   #0xF000,%d0
    cmp.w   #0xB000,%d0
    bne     4f
    bclr    #0,22(%sp)              | the handler has done the data cycle itself
4:  movem.l (%sp)+,%d0/%a0-%a1
    rte

    .macro  test n
    move.w  #\n,number
    clr.l   count
    .endm
    .macro  want size, value, at
    cmp.\size #\value,\at
    bne     fail
    .endm
    .macro  wantr reg, at
    cmp.l   \at,\reg
    bne     fail
    .endm
| Frame of an exception: format and vector, address of the instruction after or at.
    .macro  framed fv, pc
    want    l, 1, count
    want    w, \fv, frame+6
    want    l, \pc, frame+2
    .endm

    .macro  wait                    | long enough for an interrupt to be seen
    moveq   #20,%d7
9:  dbra    %d7,9b
    .endm

fail:
    move.w  number,%d0
    move.w  %d0,DONE
    bra     .

start:
    lea     bss,%a0
    move.w  #255,%d0
1:  clr.l   (%a0)+
    dbra    %d0,1b
    move.w  %sr,%d0
    and.w   #0xFF00,%d0
    test    2
    want    w, 0x2700, %d0

    test    3                       | TRAP: format 0, next address
    move.l  %sp,%a6
    trap    #5
t3: framed  0x0094, t3
    wantr   %a6, %sp
    lea     -8(%sp),%a5
    wantr   %a5, frame_at
    test    4                       | illegal: address of the instruction
    move.l  #r4,resume
t4: illegal
r4: framed  0x0010, t4
    test    5
    move.l  #r5,resume
t5: .word   0xA123
r5: framed  0x0028, t5
    test    6
    move.l  #r6,resume
t6: .word   0xF200, 0
r6: framed  0x002C, t6
    test    7                       | BKPT without an answer
    move.l  #r7,resume
t7: bkpt    #3
r7: framed  0x0010, t7
    test    8                       | divide by zero: format 2
    moveq   #0,%d1
t8: divu.w  %d1,%d0
r8: framed  0x2014, r8
    want    l, t8, frame+8
    test    9
    moveq   #7,%d2
t9: divsl.l %d1,%d3:%d2
r9: framed  0x2014, r9
    want    l, t9, frame+8
    want    l, 7, %d2
    test    10                      | CHK
    moveq   #-1,%d0
    move.w  #100,%d1
t10: chk.w  %d1,%d0
r10: framed 0x2018, r10
    move.w  frame,%d2
    and.w   #8,%d2
    want    w, 8, %d2
    clr.l   count
    moveq   #101,%d0
    chk.w   %d1,%d0
    want    l, 1, count
    clr.l   count
    moveq   #100,%d0
    chk.w   %d1,%d0
    want    l, 0, count
    test    11                      | CHK2, bounds signed and unsigned
    moveq   #5,%d0
    chk2.b  bounds,%d0
    want    l, 0, count
    move.b  #-6,%d0
t11: chk2.b bounds,%d0
r11: framed 0x2018, r11
    want    l, t11, frame+8
    test    12
    ori     #2,%ccr
t12: trapv
r12: framed 0x201C, r12
    test    13
    moveq   #0,%d0
t13: trapeq.w #0x1234
r13: framed 0x201C, r13
    trapne.l #0x12345678
    want    l, 1, count

    test    14                      | user mode: stacks and privilege
    lea     0x600000,%a0
    move.l  %a0,%usp
    move.l  %sp,%a6
    move.w  #0x0000,%sr
    wantr   %a0, %sp
    move.l  #r14,resume
t14: move.w #0x2700,%sr
r14: framed 0x0020, t14
    test    15
    move.l  #r15,resume
t15: movec  %vbr,%d0
r15: framed 0x0020, t15
    test    16
    move.w  %ccr,%d0
    want    l, 0, count
    test    58                      | FSAVE is privileged even without an FPU, FMOVE is only line F
    move.l  #r58,resume
t58: .short 0xF310
r58: framed 0x0020, t58
    clr.l   count
    move.l  #r58b,resume
t58b: .short 0xF200, 0x0000
r58b: framed 0x002C, t58b
    test    17                      | back to supervisor through a trap's frame
    lea     super,%a0
    move.l  %a0,0xBC
    trap    #15
    move.l  #handler,0xBC
    wantr   %a6, %sp

    test    18                      | control registers
    move.l  #0x12345678,%d1
    movec   %d1,%usp
    move.l  %usp,%a0
    wantr   %d1, %a0
    movec   %d1,%caar
    movec   %caar,%d2
    wantr   %d1, %d2
    movec   %d1,%sfc
    movec   %sfc,%d2
    want    l, 0, %d2
    moveq   #13,%d1
    movec   %d1,%dfc
    movec   %dfc,%d2
    want    l, 5, %d2
    movec   %d1,%cacr
    movec   %cacr,%d2
    want    l, 1, %d2
    moveq   #0,%d1
    movec   %d1,%cacr
    move.l  #0x5A5A0000,%d1
    movec   %d1,%msp
    movec   %msp,%d2
    wantr   %d1, %d2
    movec   %isp,%d2
    wantr   %sp, %d2
    test    19
    move.l  #r19,resume
t19: .word  0x4E7A, 0x0003          | no such control register
r19: framed 0x0010, t19

    test    20                      | another vector table
    sub.l   %a0,%a0
    lea     0x500000,%a1
    move.w  #255,%d0
1:  move.l  (%a0)+,(%a1)+
    dbra    %d0,1b
    move.l  #other,0x500080
    move.l  #0x500000,%d0
    movec   %d0,%vbr
    trap    #0
    want    l, 77, %d0
    moveq   #0,%d0
    movec   %d0,%vbr

    test    21                      | trace every instruction
    move.w  #1,clear_t
    move.w  #0xA700,%sr
    nop
r21: framed 0x2024, r21
    want    l, r21-2, frame+8
    want    b, 0xA7, frame
    test    23                      | trace a change of flow, and nothing else
    clr.w   -(%sp)
    pea     1f
    move.w  #0x6700,-(%sp)
    rte
1:  nop
    moveq   #0,%d0
t23: bra    1f
    nop
1:  framed  0x2024, 1b
    want    l, t23, frame+8
    test    24                      | a traced TRAP runs its handler first
    move.w  #0xA700,%sr
    trap    #1
r24: want   l, 2, count
    clr.w   clear_t
    move.w  #0x2700,%sr

    test    25                      | RTE with a bad format
    move.w  #0x4000,-(%sp)
    move.l  #0,-(%sp)
    move.w  #0x2700,-(%sp)
    move.l  #r25,resume
t25: rte
r25: framed 0x0038, t25
    addq.l  #8,%sp

    test    26                      | interrupt on the interrupt stack
    move.w  #0x2300,%sr
    move.l  %sp,%a6
    move.w  #3,LEVEL
    nop
    nop
    nop
    nop
    want    l, 0, count
    move.w  #5,LEVEL
    wait
    want    l, 1, count
    want    w, 0x0074, frame+6
    want    b, 0x23, frame
    wantr   %a6, %sp
    test    27                      | STOP
    move.w  #0x2700,%sr
    move.w  #4,LEVEL
t27: stop   #0x2300
r27: wait
    want    l, 1, count
    want    w, 0x0070, frame+6
    test    62                      | STOP with an interrupt 400 clocks later, which must not wait any longer
    move.w  #4,LATE
    stop    #0x2300
    wait
    want    l, 1, count
    want    w, 0x0070, frame+6
    test    28                      | from the master stack: two frames
    lea     0x580000,%a0
    movec   %a0,%msp
    move.l  %sp,%a6
    move.w  #0x3300,%sr
    wantr   %a0, %sp
    move.w  #6,LEVEL
    wait
    want    l, 1, count
    want    w, 0x1078, frame+6      | throwaway frame
    want    b, 0x36, frame
    want    w, 0x0078, 0x580000-2
    want    b, 0x33, 0x580000-8
    lea     -8(%a6),%a5
    wantr   %a5, frame_at
    wantr   %a0, %sp
    move.w  %sr,%d0
    and.w   #0xFF00,%d0
    want    w, 0x3300, %d0
    move.w  #0x2700,%sr
    wantr   %a6, %sp
    test    29                      | level 7 comes through the mask, once
    move.w  #7,LEVEL
    wait
    want    l, 1, count

    test    30                      | bus error on a read
    move.l  #r30,resume
    lea     BAD+4,%a0
t30: move.l (%a0)+,%d0
r30: framed 0xB008, t30
    want    l, BAD+4, frame+16
    want    w, 0x0145, frame+10
    want    l, BAD+4, %a0
    test    31                      | on a write
    lea     BAD+0x10,%a0
    move.w  #0x1234,(%a0)
    nop
    want    l, 1, count
    want    w, 0xB008, frame+6
    want    l, BAD+0x10, frame+16
    want    w, 0x0125, frame+10
    want    w, 0x1234, frame+26
    test    59                      | on the second read of two: both registers go back
    move.l  #r59,resume
    lea     work+8,%a0
    lea     BAD+0x34,%a1
t59: addx.l -(%a0),-(%a1)
r59: framed 0xB008, t59
    want    l, BAD+0x30, frame+16
    want    l, work+8, %a0
    want    l, BAD+0x34, %a1
    test    60                      | on the second cycle of a read: its own address, two bytes left
    move.l  #r60,resume
t60: move.l BAD-2,%d0
r60: framed 0xB008, t60
    want    l, BAD, frame+16
    want    w, 0x0165, frame+10
    test    61                      | in a MOVEM that has loaded its own address and index
    move.l  #r61,resume
    lea     BAD-8,%a0
    moveq   #0,%d3
    move.l  #0x11111111,BAD-8
    move.l  #0x22222222,BAD-4
t61: movem.l (0,%a0,%d3.l),%d3/%a0-%a1
r61: framed 0xB008, t61
    want    l, BAD, frame+16
    want    l, BAD-8, %a0
    want    l, 0, %d3
    test    32                      | on a fetch
    move.l  #r32,resume
    jmp     BAD+0x20
r32: framed 0xB008, BAD+0x20
    .macro  atend n, code           | \code, then a fetch that fails: its last register still arrives
    test    \n
    lea     work,%a1
    move.l  #0x11223344,(%a1)
    move.l  #0x55667788,4(%a1)
    moveq   #-1,%d0
    moveq   #3,%d1
    moveq   #0,%d4
    move.l  c\n,BAD-4
    move.l  #r\n,resume
    jmp     BAD-4
    .balign 4
c\n: \code
    .balign 4
r\n: framed 0xB008, BAD
    .endm
    atend   62, "nop; exg %d1,%d0"
    want    l, 3, %d0
    want    l, -1, %d1
    atend   63, "mulu.l %d1,%d4:%d0"
    want    l, -3, %d0
    want    l, 2, %d4
    atend   64, "movep.l 0(%a1),%d4"
    want    l, 0x11335577, %d4
    test    33                      | jump to an odd address
    move.l  #r33,resume
    jmp     start+1
r33: want   l, 1, count
    want    w, 0xB00C, frame+6
    want    l, start+1, frame+16
    test    34                      | after a write fault RTE writes again
    move.w  #1,keep_df
    lea     fixer,%a0
    move.l  %a0,8
    move.l  #0xCAFEBABE,BAD+0x40
    nop
    move.l  #handler,8
    clr.w   keep_df
    want    l, 0xCAFEBABE, fixed

    test    40                      | instruction cache: a stale word, then clears
    lea     patch,%a0
    move.w  #0x7001,(%a0)
    moveq   #9,%d1
    movec   %d1,%cacr
    jsr     (%a0)
    want    l, 1, %d0
    move.w  #0x7002,(%a0)
    jsr     (%a0)
    want    l, 1, %d0
    movec   %a0,%caar
    moveq   #5,%d1
    movec   %d1,%cacr               | clear this entry
    jsr     (%a0)
    want    l, 2, %d0
    move.w  #0x7003,(%a0)
    jsr     (%a0)
    want    l, 2, %d0
    movec   %d1,%cacr
    moveq   #3,%d1                  | frozen: nothing new comes in
    movec   %d1,%cacr
    jsr     (%a0)
    move.w  #0x7004,(%a0)
    jsr     (%a0)
    want    l, 4, %d0
    moveq   #9,%d1
    movec   %d1,%cacr

    test    50                      | PACK and UNPK
    move.l  #0x11223739,%d0
    moveq   #-1,%d1
    pack    %d0,%d1,#0
    want    l, 0xFFFFFF79, %d1
    unpk    %d1,%d0,#0x3030
    want    l, 0x11223739, %d0
    lea     work+8,%a0
    lea     work+16,%a1
    move.w  #0x3538,-2(%a0)
    pack    -(%a0),-(%a1),#0x0001
    want    b, 0x59, work+15
    want    l, work+6, %a0
    want    l, work+15, %a1
    lea     work+24,%a0
    unpk    -(%a1),-(%a0),#0
    want    b, 0x59, work+15
    want    l, work+22, %a0
    test    51                      | memory shifts
    lea     work,%a0
    move.w  #0x8001,(%a0)
    asr.w   (%a0)
    move.w  %ccr,%d0
    want    w, 0x19, %d0
    want    w, 0xC000, (%a0)
    lsr.w   (%a0)
    move.w  %ccr,%d0
    want    w, 0x00, %d0
    want    w, 0x6000, (%a0)
    asl.w   (%a0)
    move.w  %ccr,%d0
    want    w, 0x0A, %d0
    lsl.w   (%a0)
    move.w  %ccr,%d0
    want    w, 0x19, %d0
    want    w, 0x8000, (%a0)
    asl.w   (%a0)
    move.w  %ccr,%d0
    want    w, 0x17, %d0
    test    52                      | CAS2
    move.l  #1111,work
    move.l  #2222,work+4
    move.l  #1111,%d0
    move.l  #2222,%d1
    moveq   #33,%d2
    moveq   #44,%d3
    lea     work,%a0
    lea     work+4,%a1
    cas2.l  %d0:%d1,%d2:%d3,(%a0):(%a1)
    bne     fail
    want    l, 33, work
    want    l, 44, work+4
    moveq   #33,%d0
    cas2.l  %d0:%d1,%d3:%d2,(%a0):(%a1)
    beq     fail
    want    l, 33, work
    want    l, 44, work+4
    want    l, 33, %d0
    want    l, 44, %d1
    moveq   #0,%d0
    moveq   #0,%d1
    cas2.w  %d0:%d1,%d3:%d2,(%a0):(%a1)
    bne     fail                    | the high words are both zero
    test    53
    moveq   #1,%d0
    moveq   #1,%d1
    cas2.w  %d0:%d1,%d3:%d2,(%a0):(%a1)
    beq     fail
    want    l, 44, %d0
    test    54                      | MOVES
    moveq   #1,%d0
    movec   %d0,%sfc
    movec   %d0,%dfc
    move.l  #0x8899AABB,%d1
    lea     work,%a0
    moves.l %d1,(%a0)
    moves.w (%a0)+,%a1
    want    l, 0xFFFF8899, %a1
    want    l, work+2, %a0
    moves.b (%a0),%d0
    want    l, 0xAA, %d0
    want    l, 0, count
    test    55                      | stack pointer as its own operand
    move.l  %sp,%a6
    link    %sp,#-16
    lea     -20(%a6),%a5
    wantr   %a5, %sp
    lea     -4(%a6),%a5
    wantr   %a5, -4(%a6)
    move.l  %a6,%sp
    move.l  %a6,%d0
    move.l  %d0,-(%sp)
    unlk    %sp
    wantr   %a6, %sp
    move.l  %sp,-(%sp)
    wantr   %a6, (%sp)
    move.l  (%sp),%sp
    wantr   %a6, %sp
    test    56
    reset
    want    l, 0, count
    test    57                      | extreme divisions
    move.l  #0x80000000,%d0
    moveq   #-1,%d1
    divs.l  %d1,%d0
    bvc     fail
    want    l, 0x80000000, %d0
    move.l  #0x80000000,%d0
    divs.w  #1,%d0
    bvc     fail
    moveq   #-1,%d2                 | -2^31 fits
    move.l  #0x80000000,%d3
    moveq   #1,%d1
    divs.l  %d1,%d2:%d3
    bvs     fail
    want    l, 0x80000000, %d3
    want    l, 0, %d2

    move.w  #1,DONE
    bra     .

super:
    addq.l  #1,count
    or.w    #0x2700,(%sp)
    rte
other:
    moveq   #77,%d0
    rte
fixer:                              | send the write to `fixed`
    move.l  #fixed,16(%sp)
    rte
    .balign 4
patch:
    moveq   #0,%d0
    rts
bounds: .byte -5, 10
    .balign 4

    .bss
    .org    0
bss:
number: .skip 2
clear_t: .skip 2
keep_df: .skip 2
	.skip 2
count:  .skip 4
resume: .skip 4
frame_at: .skip 4
fixed:  .skip 4
frame:  .skip 92
work:   .skip 64
