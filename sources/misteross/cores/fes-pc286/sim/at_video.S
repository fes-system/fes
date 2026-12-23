/* SPDX-License-Identifier: MIT */
/* Run under FreeCOM. Verify the 286 video ROM, every byte lane, an odd
 * word crossing a dword boundary and a complete graphics-mode raster. */
.code16
.arch i286
start:
.ifdef PC286_AT_SYSTEM
    /* The fixed disk parameter table and all three descriptions of
     * the empty drive must agree with the simulated devices. */
    pushw %es
    xorw %ax, %ax
    movw %ax, %es
    lesw %es:0x104, %di
    cmpw $260, %es:(%di)
    jne fail
    cmpb $16, %es:2(%di)
    jne fail
    cmpb $63, %es:14(%di)
    jne fail
    int $0x11
    testb $1, %al
    jz fail
    movb $0x10, %al
    outb %al, $0x70
    inb $0x71, %al
    cmpb $0x40, %al
    jne fail
    xorw %dx, %dx
    movb $8, %ah
    int $0x13
    jc fail
    cmpw $0x4f12, %cx
    jne fail
    cmpw $0x0101, %dx
    jne fail
    cmpb $4, %bl
    jne fail
    cmpb $18, %es:4(%di)
    jne fail
    /* Reset the controller and wait for IRQ6 via the real PIC and
     * BIOS handler. Absent hardware returning FFh must not pass. */
    xorw %ax, %ax
    movw %ax, %es
    movw $0x3f2, %dx
    outb %al, %dx
    andb $0x7f, %es:0x43e
    movb $0x0c, %al
    outb %al, %dx
    movw $1024, %cx
    sti
.Lwait_floppy:
    testb $0x80, %es:0x43e
    loope .Lwait_floppy
    jz fail
    movw $0x3f5, %dx
    movb $8, %al
    outb %al, %dx
    inb %dx, %al
    cmpb $0xc0, %al
    jne fail
    inb %dx, %al
    testb %al, %al
    jnz fail
    popw %es
.endif
    /* DOS calls these services even when the BDA lists no ports. */
    movw $0x00a3, %ax
    movw $3, %dx
    int $0x14
    cmpw $0x80a3, %ax
    jne fail
    movw $0x0155, %ax
    movw $2, %dx
    int $0x17
    cmpw $0x0155, %ax
    jne fail
    movb $2, %ah
    int $0x17
    cmpw $0x0155, %ax
    jne fail
    movw $0x92f4, %ax
    int $0x16
    cmpw $0x92f4, %ax
    jne fail
    movb $0xa2, %ah
    int $0x16
    cmpw $0xa2f4, %ax
    jne fail
    /* DOS Shell offers an optional resident hook on entry and exit.
     * With no hook, neither call may return the 4D4Bh signature. */
    movw $0x55fe, %ax
    xorw %dx, %dx
    int $0x16
    cmpw $0x55fe, %ax
    jne fail
    movw $0xffff, %dx
    int $0x16
    cmpw $0x55fe, %ax
    jne fail
    /* Norton probes the Compaq speed extension with AL=FFh. */
    movw $0xf1ff, %ax
    int $0x16
    cmpw $0xf1ff, %ax
    jne fail
    .include "at_ticks.inc"
    .include "at_write.inc"
    /* Read the installed size through INT 15h and write an inverted
     * BIOS data word to its high alias. Only the HMA may change. */
    movb $0x88, %ah
    int $0x15
    jc fail
    cmpw $3072, %ax
    jne fail
    cli
    pushw %ds
    xorw %ax, %ax
    movw %ax, %ds
    /* A20 probes compare the #UD/#NM vectors with their HMA aliases.
     * The AT must install handlers before any memory manager starts. */
    movw 0x18, %bx
    orw 0x1a, %bx
    jz fail
    movw 0x1c, %bx
    orw 0x1e, %bx
    jz fail
    decw %ax
    movw %ax, %es
    cmpb $0xfc, %es:0x0e        /* AT model byte checked by RAMDrive */
    jne fail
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
    /* Back up the first word of the LOADALL area. The BIOS must restore
     * it, preserve the A20 gate and copy through both 24-bit bases. */
    movw 0x800, %dx
    pushw %cs
    popw %es
    movw $(0x100 + move_up - start), %si
    movw $1, %cx
    movb $0x87, %ah
    int $0x15
    jc fail
    movw $(0x100 + move_down - start), %si
    movb $0x87, %ah
    int $0x15
    jc fail
    cmpw %dx, 0x800
    jne fail
    /* Truncate the destination descriptor. The copy must be rejected. */
    movw $0, %es:24(%si)
    movb $0x87, %ah
    int $0x15
    jnc fail
    cmpb $2, %ah
    jne fail
    /* FreeCOM's swap includes the active stack. INT 15h pushes BP
     * just below FLAGS, CS and IP. Reject writes to that word, then
     * read it through the same BIOS service and check the copy. */
    movw %ss, %ax
    movw %ax, %dx
    shlw $4, %ax
    shrw $12, %dx
    movw %sp, %cx
    subw $8, %cx
    addw %cx, %ax
    adcw $0, %dx
    movw $1, %cx
    movw $1, %es:24(%si)
    movw %ax, %es:26(%si)
    movb %dl, %es:28(%si)
    movw %ax, %es:18(%si)
    movb %dl, %es:20(%si)
    movw $0x5ca7, %bp
    movb $0x87, %ah
    int $0x15
    jnc fail
    cmpb $2, %ah
    jne fail
    movw $0x0417, %es:26(%si)
    movb $0x10, %es:28(%si)
    movb $0x87, %ah
    int $0x15
    jc fail
    movw $0xffff, %ax
    movw %ax, %es
    cmpw %bx, %es:0x423       /* A20 off, original BDA word. */
    jne fail
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdf, %al
    outb %al, $0x60
    cmpw $0x5ca7, %es:0x427
    jne fail
    cmpw %bx, %es:0x425       /* A20 on, word returned from 110003h. */
    jne fail
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdd, %al
    outb %al, $0x60
    popw %ds
    sti
    .ifdef PC286_FES_VGA
    /* Original VGA only. Verify VBE is absent, text cursor outputs survive
     * the 16-bit INT 10h frame, and the six-bit DAC can be read back. */
    movw $0x4f00, %ax
    int $0x10
    cmpw $0x004f, %ax
    je fail
    movw $3, %ax
    int $0x10
    movw $0x0200, %ax
    xorw %bx, %bx
    movw $0x040a, %dx
    int $0x10
    movw $0x0300, %ax
    xorw %dx, %dx
    int $0x10
    cmpw $0x040a, %dx
    jne fail
    movw $0x0f00, %ax
    int $0x10
    cmpw $0x5003, %ax
    jne fail
    movw $0x1010, %ax
    movw $0x007e, %bx
    movw $0x1122, %cx
    movw $0x3300, %dx
    int $0x10
    movw $0x1015, %ax
    xorw %cx, %cx
    xorw %dx, %dx
    int $0x10
    cmpw $0x1122, %cx
    jne fail
    cmpb $0x33, %dh
    jne fail
    movw $0x0012, %ax
    int $0x10
    xorw %bx, %bx
    movw $40, %cx
    movw $25, %dx
    movw $0x0c09, %ax
    int $0x10
    movw $0x0d00, %ax
    int $0x10
    cmpb $9, %al
    jne fail
    .endif
    movw $0x0013, %ax
    int $0x10
    /* Civilization programs the VGA DAC with REP OUTSB. Write two
     * unused entries and read back all six components with REP INSB. */
    cld
    pushw %cs
    popw %es
    movw $0x3c8, %dx
    movb $0x7d, %al
    outb %al, %dx
    incw %dx
    movw $(0x100 + palette - start), %si
    movw $6, %cx
    rep outsb
    movw $0x3c7, %dx
    movb $0x7d, %al
    outb %al, %dx
    movw $0x3c9, %dx
    movw $(0x100 + readback - start), %di
    movw $6, %cx
    rep insb
    movw $(0x100 + palette - start), %si
    movw $(0x100 + readback - start), %di
    movw $6, %cx
    repe cmpsb
    jne fail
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
    /* Ctrl+S is Ultima VI's save command. Check the scan code, the
     * control character, case and both subsequent modifier releases. */
    xorw %ax, %ax
    int $0x16
    cmpw $0x1f13, %ax
    jne fail
    xorw %ax, %ax
    int $0x16
    cmpw $0x1f53, %ax
    jne fail
    xorw %ax, %ax
    int $0x16
    cmpw $0x1f73, %ax
    jne fail
    movb $2, %ah
    int $0x16
    testb $6, %al
    jnz fail
    /* QBasic uses Alt+F to open File. The guest must see a scan-only
     * key and a held Alt before the bench switches to right Alt. */
    xorw %ax, %ax
    int $0x16
    cmpw $0x2100, %ax
    jne fail
    movb $2, %ah
    int $0x16
    testb $8, %al
    jz fail
    movb $0xa6, %al
    outb %al, $0xe9
    /* Releasing only left Alt keeps Alt+F4 and Alt+1 active. After
     * right Alt is released the same letter must be printable. */
    xorw %ax, %ax
    int $0x16
    cmpw $0x6b00, %ax
    jne fail
    xorw %ax, %ax
    int $0x16
    cmpw $0x7800, %ax
    jne fail
    xorw %ax, %ax
    int $0x16
    cmpw $0x2166, %ax
    jne fail
    movb $2, %ah
    int $0x16
    testb $14, %al
    jnz fail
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

/* Each move uses one odd word. Source and destination are at +10h/+18h. */
.balign 2
move_up:
    .zero 16
    .word 1, 0x0413, 0x9300, 0
    .word 1, 0x0003, 0x9311, 0
    .zero 16
move_down:
    .zero 16
    .word 1, 0x0003, 0x9311, 0
    .word 1, 0x0415, 0x9310, 0
    .zero 16
palette:
    .byte 1, 7, 31, 63, 42, 16
readback:
    .zero 6
