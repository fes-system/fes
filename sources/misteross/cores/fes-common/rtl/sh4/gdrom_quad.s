    ! Continuous double-buffered quad with one port-A GETCOND per update.
    .section .text
    .little
_start:
    mov.l privileged_sr,r0
    ldc r0,sr
    mov.l mmucr,r1
    mov #0,r0
    mov.l r0,@r1
    mov.l qacr,r1
    mov #16,r0
    mov.l r0,@r1
    mov.l r0,@(4,r1)

    ! Program the display, TA allocation and Maple DMA registers.
    mova registers,r0
    mov r0,r1
setup:
    mov.l @r1+,r2
    tst r2,r2
    bt setup_done
    mov.l @r1+,r0
    mov.l r0,@r2
    bra setup
    nop
setup_done:
    ! Five words per tile: control, opaque, opaque modifier, translucent,
    ! translucent modifier. Only the translucent list has a 32-byte OPB.
    mov.l region_addr,r1
    mov.l opb,r2
    mov.l empty,r3
    mov #0,r4
row:
    mov #0,r5
tile:
    mov r4,r0
    shll8 r0
    mov r5,r6
    shll2 r6
    or r6,r0
    mov.l r0,@r1
    mov.l r3,@(4,r1)
    mov.l r3,@(8,r1)
    mov.l r2,@(12,r1)
    mov.l r3,@(16,r1)
    add #20,r1
    add #32,r2
    add #1,r5
    mov #20,r0
    cmp/eq r0,r5
    bf tile
    add #1,r4
    mov #15,r0
    cmp/eq r0,r4
    bf row
    add #-20,r1
    mov.l @r1,r0
    or r3,r0
    mov.l r0,@r1

    ! Eight rows of eight RGB565 texels, with a yellow/cyan checker pattern.
    mov.l texture_addr,r1
    mov.l yellow,r3
    mov.l cyan,r4
    mov #8,r5
texture_row:
    mov #2,r6
texture_pair:
    mov.l r3,@r1
    mov.l r4,@(4,r1)
    add #8,r1
    dt r6
    bf texture_pair
    mov r3,r0
    mov r4,r3
    mov r0,r4
    dt r5
    bf texture_row

    mov.l descriptor_addr,r1
    mova descriptor,r0
    mov r0,r2
    mov #4,r3
descriptor_word:
    mov.l @r2+,r0
    mov.l r0,@r1
    add #4,r1
    dt r3
    bf descriptor_word
    mov #16,r12              ! Byte offset into X coordinates: start at 128.
    mov.l buffer_bit,r13     ! Start with the second buffer as the back buffer.
    mov #6,r14               ! Publish the diagnostic signature after six flips.
draw:
    mov.l write_base,r1
    mov.l r13,@r1
    mov.l irq,r8
    mov.l irq_mask,r0
    mov.l r0,@r8
    mov.l list_init,r1
    mov.l empty,r0
    mov.l r0,@r1
    mova packets,r0
    mov r0,r2
    mov #6,r6
packet:
    mov.l sq,r3
    mov #8,r4
word:
    mov.l @r2+,r0
    ! Patch only the X word of the four vertex packets.
    mov #7,r5
    cmp/eq r4,r5
    bf store
    mov #6,r5
    cmp/eq r6,r5
    bt store
    mov #1,r5
    cmp/eq r6,r5
    bt store
    mova x_coords,r0
    add r12,r0
    mov r6,r5
    mov r0,r7
    mov #1,r0
    tst r0,r5                 ! Vertex packets 4 and 2 form the right edge.
    bf left_edge
    add #8,r7
left_edge:
    mov.l @r7,r0
store:
    mov.l r0,@r3
    add #4,r3
    dt r4
    bf word
    mov.l sq,r3
    pref @r3
    dt r6
    bf packet
    mov.l list_irq,r2
wait_list:
    mov.l @r8,r0
    tst r2,r0
    bt wait_list
    mov.l start_render,r1
    mov #1,r0
    mov.l r0,@r1
wait_render:
    mov.l @r8,r0
    tst #4,r0
    bt wait_render
    ! Discard any previous VBlank interrupt and wait for the next blank.
    mov #8,r0
    mov.l r0,@r8
wait_blank:
    mov.l @r8,r0
    tst #8,r0
    bt wait_blank
    mov.l read_base,r1
    mov.l r13,@r1
    mov.l r13,@(4,r1)
    mov.l buffer_bit,r0
    xor r0,r13

    tst r14,r14
    bt poll_setup
    dt r14
    bf poll_setup
    mov.l signature_addr,r1
    mov.l signature,r0
    mov.l r0,@r1
poll_setup:

    mov.l maple,r8
    mov #1,r0
    mov.l r0,@(24,r8)
wait_dma:
    mov.l @(24,r8),r0
    tst r0,r0
    bf wait_dma
    mov.l response,r1
    mov.l @r1,r0
    extu.b r0,r0
    cmp/eq #8,r0
    bf next_frame
    mov.l @(8,r1),r0
    and #0xc0,r0
    cmp/eq #0x40,r0          ! Right only, active low.
    bf check_left
    mov #72,r1               ! Last valid left edge: 576.
    cmp/eq r1,r12
    bt next_frame
    add #4,r12
    bra next_frame
    nop
check_left:
    xor #0x80,r0
    tst r0,r0
    bf next_frame
    tst r12,r12
    bt next_frame
    add #-4,r12
next_frame:
    bra draw
    nop
    .balign 4
privileged_sr: .long 0x400000f0
mmucr:         .long 0xff000010
qacr:          .long 0xff000038
region_addr:   .long 0xa5140000
opb:           .long 0x00180000
empty:         .long 0x80000000
texture_addr:  .long 0xa4600000
yellow:        .long 0xffe0ffe0
cyan:          .long 0x07ff07ff
descriptor_addr: .long 0xac080000
descriptor:    .long 0x80000001,0x0c080040,0x01002009,0x01000000
response:      .long 0xac080040
maple:         .long 0xa05f6c00
irq:           .long 0xa05f6900
list_irq:      .long 0x200
irq_mask:      .long 0x207
list_init:     .long 0xa05f8144
start_render:  .long 0xa05f8014
sq:            .long 0xe0000000
buffer_bit:    .long 0x200000
read_base:     .long 0xa05f8050
write_base:    .long 0xa05f8060
x_coords:
    .float 0,32,64,96,128,160,192,224,256,288,320,352,384,416,448,480,512,544,576,608,640
signature_addr: .long 0xac040000
signature:     .long 0x46455344
registers:
    .long 0xa05f8008,0, 0xa05f8020,0x100000, 0xa05f802c,0x140000
    .long 0xa05f807c,0, 0xa05f8048,1, 0xa05f804c,160, 0xa05f8060,0
    .long 0xa05f8068,0x027f0000, 0xa05f806c,0x01df0000
    .long 0xa05f8044,0x00800005, 0xa05f8050,0, 0xa05f8054,0, 0xa05f805c,0x00177d3f
    ! Progressive 480-line scanout. Raise VBlank-in at the first blank line.
    .long 0xa05f80d0,0, 0xa05f80d8,0x020c0359, 0xa05f80dc,0x00150200
    .long 0xa05f80cc,0x00150200
    .long 0xa05f8124,0x180000, 0xa05f8128,0x100000
    .long 0xa05f812c,0x1ffffc, 0xa05f8130,0x13fffc, 0xa05f8164,0x190000
    .long 0xa05f813c,0x000e0013, 0xa05f8140,0x100
    .long 0xffa00040,0x8201, 0xa05f6c14,0, 0xa05f6c10,0
    .long 0xa05f6c8c,0x61554040, 0xa05f6c80,0x00401000, 0xa05f6ce8,1
    .long 0xa05f6c04,0x0c080000, 0xa05f6c14,1, 0
packets:
    .long 0x828c000a,0xc8800000,0x949000c0,0x0c0c0000,0,0,0,0
    ! X/Y, reciprocal depth, U/V and packed white modulation.
    .long 0xe0000000,0x43000000,0x43000000,0x3f800000,0,0,-1,0
    .long 0xe0000000,0x43400000,0x43000000,0x3f800000,0x3f800000,0,-1,0
    .long 0xe0000000,0x43000000,0x43400000,0x3f800000,0,0x3f800000,-1,0
    .long 0xf0000000,0x43400000,0x43400000,0x3f800000,0x3f800000,0x3f800000,-1,0
    .long 0,0,0,0,0,0,0,0
