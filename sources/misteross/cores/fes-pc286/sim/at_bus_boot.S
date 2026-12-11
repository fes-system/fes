/* SPDX-License-Identifier: MIT */
.code16
.arch i286

.org 0x10
.byte 0x5a

.org 0x7c00
boot:
    cli
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %ss
    movw $0x9000, %sp
    movw $irq0, 0x20
    movw %ax, 0x22

    /* Mask A20 through the 8042, then reopen it through system control A. */
    movb $0xdd, %al
    outb %al, $0x64
    movw $0xffff, %ax
    movw %ax, %ds
    movb 0x20, %al
    outb %al, $0xe9
    movb $2, %al
    outb %al, $0x92
    movb 0x20, %al
    outb %al, $0xe9
    xorw %ax, %ax
    movw %ax, %ds

    /* Set mode 3 and a divisor of 60 on PIT2, then gate it from port B. */
    movb $0xb6, %al
    outb %al, $0x43
    movb $60, %al
    outb %al, $0x42
    xorw %ax, %ax
    outb %al, $0x42
    movb $3, %al
    outb %al, $0x61
    inw $0x60, %ax
    movb %ah, %al
    andb $3, %al
    outb %al, $0xe9

    /* Master PIC vectors 08h-0fh and only IRQ0 enabled. */
    movb $0x11, %al
    outb %al, $0x20
    movb $8, %al
    outb %al, $0x21
    movb $4, %al
    outb %al, $0x21
    movb $1, %al
    outb %al, $0x21
    movb $0xfe, %al
    outb %al, $0x21

    /* PIT0 mode 0, one IRQ after 200 timer clocks. */
    movb $0x30, %al
    outb %al, $0x43
    movb $200, %al
    outb %al, $0x40
    xorw %ax, %ax
    outb %al, $0x40
    sti
    hlt
    cli
    movb $0x7d, %al
    outb %al, $0xe9

    /* Boot one sector through the real AT disk controller, LBA 1. */
    movw $0x3f6, %dx
    movb $2, %al
    outb %al, %dx
    movw $0x1f6, %dx
    movb $0xe0, %al
    outb %al, %dx
    movw $0x1f2, %dx
    movb $1, %al
    outb %al, %dx
    incw %dx
    outb %al, %dx
    incw %dx
    xorb %al, %al
    outb %al, %dx
    incw %dx
    outb %al, %dx
    movw $0x1f7, %dx
    movb $0x20, %al
    outb %al, %dx
ata_wait:
    inb %dx, %al
    testb $0x80, %al
    jnz ata_wait
    testb $1, %al
    jnz bad_sector
    testb $8, %al
    jz ata_wait
    xorw %ax, %ax
    movw %ax, %es
    cld
    movw $0x0600, %di
    movw $256, %cx
    movw $0x1f0, %dx
ata_read:
    inw %dx, %ax
    stosw
    loop ata_read
    cmpw $0xaa55, 0x07fe
    jne bad_sector
    ljmp $0x0000, $0x0600
bad_sector:
    movb $0xee, %al
    outb %al, $0xe9
    hlt

irq0:
    pushw %ax
    inb $0x61, %al
    orb $3, %al
    outb %al, $0x61
    andb $3, %al
    orb $0xa0, %al
    outb %al, $0xe9
    movb $0xff, %al
    outb %al, $0x21
    movb $0x20, %al
    outb %al, $0x20
    popw %ax
    iret

.org 0xfff0
    ljmp $0x0000, $0x7c00

.section .ata_boot,"a"
    movb $0x1d, %al
    outb %al, $0xe9
    hlt
.org 510, 0xcc
    .word 0xaa55
