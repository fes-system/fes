    .section .text
    .little
    .macro write address,value
    mov.l 1f,r1
    mov.l 2f,r0
    mov.l r0,@r1
    bra 3f
    nop
    .balign 4
1:  .long \address
2:  .long \value
3:
    .endm

    .macro check address,value
    mov.l 1f,r1
    mov.l @r1,r0
    mov.l 2f,r2
    cmp/eq r0,r2
    bt 3f
    .word 0xfffd
    .balign 4
1:  .long \address
2:  .long \value
3:
    .endm

    .macro write_byte address,value
    mov.l 1f,r1
    mov.l 2f,r0
    mov.b r0,@r1
    bra 3f
    nop
    .balign 4
1:  .long \address
2:  .long \value
3:
    .endm

    .macro flash_command command
    write_byte 0xa0205555,0xaa
    write_byte 0xa0202aaa,0x55
    write_byte 0xa0205555,\command
    .endm

_start:
    ! KOS still uses the BIOS stack after clearing CCR.ORA.
    write 0x7e000ffc,0xa5a5a5a5
    check 0x7e000ffc,0
    write 0xff00001c,0x00000021
    write 0x7e000ffc,0x12345678
    check 0x7e000ffc,0x12345678
    write 0xff00001c,0x0000090d
    check 0x7e000ffc,0
    write 0xff00001c,0

    ! End of main RAM, byte enables, and the three physical mirrors.
    write 0xacfffffc,0x12345678
    write_byte 0xadfffffd,0xdc
    check 0xaefffffc,0x1234dc78
    check 0xaffffffc,0x1234dc78
    write 0xac000000,0xdeadbeef
    check 0xaf000000,0xdeadbeef

    ! The BIOS image is immutable and distinct from RAM and VRAM.
    mov.l rom_address,r1
    mov.l @r1,r4
    mov #0,r0
    mov.l r0,@r1
    mov.l @r1,r0
    cmp/eq r4,r0
    bt rom_ok
    .word 0xfffd
    .balign 4
rom_address: .long 0xa0000000
rom_ok:
    flash_command 0x90
    check 0xa0200000,0x0000b004
    check 0xa021a000,0x0001b004
    write_byte 0xa0200000,0xf0
    ! Factory record begins with ASCII '0000' in the default settings image.
    check 0xa021a000,0x30303030
    flash_command 0xa0
    write_byte 0xa021a000,0
    check 0xa021a000,0x30303030
    flash_command 0xa0
    write_byte 0xa021c103,0xa6
    flash_command 0xa0
    write_byte 0xa021c103,0x5a
    check 0xa021c100,0x02ffffff
    flash_command 0x80
    write_byte 0xa0205555,0xaa
    write_byte 0xa0202aaa,0x55
    write_byte 0xa021c000,0x30
    check 0xa021c100,0xffffffff
    check 0xa021a000,0x30303030
    flash_command 0xa0
    write_byte 0xa0200100,0
    flash_command 0x80
    write_byte 0xa0205555,0xaa
    write_byte 0xa0202aaa,0x55
    write_byte 0xa0205555,0x10
    check 0xa0200100,0xffffffff
    check 0xa021a000,0x30303030
    ! Two adjacent 64-bit-aperture words live in separate linear banks.
    write 0xa4000100,0x01234567
    write 0xa4000104,0x89abcdef
    check 0xa5000080,0x01234567
    check 0xa5400080,0x89abcdef

    ! A byte write through the second bank preserves neighbouring byte lanes.
    mov.l byte_address,r1
    mov #0x5a,r0
    mov.b r0,@r1
    check 0xa4000104,0x89ab5aef
    check 0xa4000100,0x01234567
    bra limit_checks
    nop
    .balign 4
byte_address: .long 0xa5400081

limit_checks:
    write 0xa57ffffc,0xc001d00d
    check 0xa47ffffc,0xc001d00d
    write 0xa4800000,0x0badfeed
    check 0xa5800000,0xffffffff
    check 0xa47ffffc,0xc001d00d

    ! The retail startup write uses the low halfword of the first fog entry.
    write 0xa05f8200,0xdeadfffe
    write_byte 0xa05f8201,0x7f
    write_byte 0xa05f8202,0xa5
    check 0xa25f8200,0x00007ffe
    write 0xa25f83fc,0xabcd0123
    check 0xa05f83fc,0x00000123

    ! Palette entries are separate and preserve all four byte lanes.
    write 0xa05f9000,0x89abcdef
    write 0xa25f9ffc,0x12345678
    write_byte 0xa05f9fff,0x9a
    check 0xa25f9000,0x89abcdef
    check 0xa05f9ffc,0x9a345678
    check 0xa05f8200,0x00007ffe
    check 0xa47ffffc,0xc001d00d

    write 0xac040000,0x44435244
    sett
    .global pass
pass:
    bt pass
