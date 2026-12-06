    ! Original diagnostic program loaded from the disc filesystem by the BIOS.
    .section .text
    .little
_start:
    ! Draw three 160-line RGB565 bands through the uncached VRAM aperture.
    mov.l framebuffer,r1
    mova colors,r0
    mov r0,r4
    mov #3,r3
band:
    mov.l @r4+,r0
    mov.l words_per_band,r2
pixels:
    mov.l r0,@r1
    add #4,r1
    dt r2
    bf pixels
    dt r3
    bf band

    ! Present the completed buffer. Both interlaced fields share the image.
    mov.l display_base,r1
    mov #0,r0
    mov.l r0,@(12,r1)
    mov.l line_bytes,r0
    mov.l r0,@(16,r1)
    mov.l field_size,r0
    mov.l r0,@(24,r1)
    mov #5,r0
    mov.l r0,@r1
    mov.l signature_addr,r1
    mov.l signature,r0
    mov.l r0,@r1
halt:
    bra halt
    nop
    .balign 4
framebuffer:    .long 0xa5000000
words_per_band: .long 51200
colors:         .long 0xf800f800, 0x07e007e0, 0x001f001f
display_base:   .long 0xa05f8044
line_bytes:     .long 1280
field_size:     .long (321 << 20) | (239 << 10) | 319
signature_addr: .long 0xac040000
signature:      .long 0x46455344
    .org 3072
    .long 0x25dc0011
