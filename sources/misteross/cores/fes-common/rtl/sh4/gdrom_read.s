    .section .text
    .little
_start:
    ! G1 temporarily owns the ROM bus during DMA. Run the guest from P2 RAM.
    mov.l rom,r1
    mov.l ram,r2
    mov.l words,r3
copy:
    mov.l @r1+,r0
    mov.l r0,@r2
    add #4,r2
    dt r3
    bf copy
    mov.l entry,r1
    jmp @r1
    nop
    .balign 4
rom:   .long 0xa0000000
ram:   .long 0xac000000
words: .long (end-_start)/4
entry: .long 0xac000000+(guest-_start)

    .macro require_equal left,right
    cmp/eq \left,\right
    bt 1f
    .word 0xfffd
1:
    .endm
guest:
    mov.l guard,r1
    mov.l canary,r0
    mov.l r0,@r1
    mov.l guard_after,r1
    mov.l r0,@r1
    mov.l dmaor,r1
    mov.l enable_dma,r0
    mov.l r0,@r1
    mov.l protect_reg,r1
    mov.l protect,r0
    mov.l r0,@r1
    mov.l g1,r8
    mov.l destination,r0
    mov.l r0,@(4,r8)
    mov.l length,r0
    mov.l r0,@(8,r8)
    mov #1,r0
    mov.l r0,@(12,r8)
    mov.l r0,@(20,r8)
    mov.l r0,@(24,r8)       ! Arm G1 before the packet makes data available.

    mov.l features,r1
    mov.b r0,@r1
    mov.l command,r1
    mov #-96,r0             ! ATA PACKET (0xa0).
    mov.b r0,@r1
wait_packet:
    mov.b @r1,r0
    tst #8,r0
    bt wait_packet
    mov.l data_reg,r1
    mova packet,r0
    mov r0,r2
    mov #6,r3
send:
    mov.w @r2+,r0
    mov.w r0,@r1
    dt r3
    bf send
wait_g1:
    mov.l @(24,r8),r0
    tst r0,r0
    bf wait_g1
    mov.l counters,r1
    mov.l @r1+,r0
    mov.l final_address,r2
    require_equal r0,r2
    mov.l @r1,r0
    mov.l length,r2
    require_equal r0,r2
    mov.l normal_irq,r1
    mov.l @r1,r0
    mov.l gd_irq,r2
    and r2,r0
    require_equal r0,r2
    mov.l command,r1
    mov.b @r1,r0
    mov #64,r2
    require_equal r0,r2

    mov.l guard,r1
    mov.l canary,r0
    mov.l @r1+,r2
    require_equal r0,r2
    mov.l first_word,r3
    mov.l word_count,r4
payload:
    mov.l @r1+,r2
    require_equal r2,r3
    add #1,r3
    dt r4
    bf payload
    mov.l @r1,r2
    require_equal r0,r2
    .global pass
pass:
    bra pass
    nop
    .balign 4
packet: .byte 0x30,0x24,0,0,151,0,0,0,0,0,2,0
dmaor:         .long 0xffa00040
enable_dma:    .long 0x8201
protect_reg:   .long 0xa05f74b8
protect:       .long 0x88434040
g1:            .long 0xa05f7400
destination:   .long 0x0c002000
final_address: .long 0x0c003000
canary:        .long 0xbadc0ffe
guard_after:   .long 0xac003000
guard:         .long 0xac001ffc
length:        .long 4096
features:      .long 0xa05f7084
command:       .long 0xa05f709c
data_reg:      .long 0xa05f7080
counters:      .long 0xa05f74f4
normal_irq:    .long 0xa05f6900
gd_irq:        .long 0x4000
first_word:    .long 0x76540200
word_count:    .long 1024
end:
