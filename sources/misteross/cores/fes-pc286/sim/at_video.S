/* SPDX-License-Identifier: MIT */
/* Run under FreeCOM. Verify the 286 video ROM, every byte lane, an odd
 * word crossing a dword boundary and a complete graphics-mode raster. */
.code16
.arch i286
    /* Read the installed size through INT 15h and write an inverted
     * BIOS data word to its high alias. Only the HMA may change. */
    movb $0x88, %ah
    int $0x15
    jc fail
    cmpw $64, %ax
    jne fail
    cli
    pushw %ds
    xorw %ax, %ax
    movw %ax, %ds
    decw %ax
    movw %ax, %es
    movw 0x413, %bx
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdf, %al
    outb %al, $0x60
    movw %bx, %cx
    notw %cx
    movw %cx, %es:0x423
    cmpw %cx, %es:0x423
    jne fail
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdd, %al
    outb %al, $0x60
    cmpw %bx, %es:0x423
    jne fail
    popw %ds
    sti
    movw $0x0013, %ax
    int $0x10
    /* Reload PIT2 without touching its mode, then use both speaker paths. */
    movb $60, %al
    outb %al, $0x42
    xorb %al, %al
    outb %al, $0x42
    inb $0x61, %al
    orb $3, %al
    outb %al, $0x61
    movw $0xa000, %ax
    movw %ax, %es
    xorw %di, %di
    movw $0x0f0f, %ax
    movw $32000, %cx
    cld
    rep stosw
    movw $0x0102, %es:0
    movb $0x03, %es:2
    movw $0x0405, %es:3
    cmpw $0x0102, %es:0
    jne fail
    cmpw $0x0503, %es:2
    jne fail
    cmpw $0x0f04, %es:4
    jne fail
    inb $0x61, %al
    andb $0xfc, %al
    outb %al, $0x61
    /* Read F4 and the extended Right key through the BIOS. */
    movb $0xa4, %al
    outb %al, $0xe9
    xorw %ax, %ax
    int $0x16
    cmpw $0x3e00, %ax
    jne fail
    xorw %ax, %ax
    int $0x16
    cmpw $0x4d00, %ax
    jne fail
    movb $0xa5, %al
    outb %al, $0xe9
    sti
1:  hlt
    jmp 1b
fail:
    movb $0xee, %al
    outb %al, $0xe9
    cli
    hlt
