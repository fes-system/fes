/* SPDX-License-Identifier: MIT */
/* Read one ATA sector at 28-bit LBA DX:AX into ES:DI. Advance DI by 512
 * on success, returning CF on error. The caller sets DF clear and
 * selects polling mode in the device control register. */
ata_read_sector:
    pushw %ax
    pushw %bx
    pushw %cx
    pushw %dx
    movw %ax, %bx
    movw %dx, %cx
    movb %dh, %al
    andb $0x0f, %al
    orb $0xe0, %al
    movw $0x1f6, %dx
    outb %al, %dx
    movw $0x1f2, %dx
    movb $1, %al
    outb %al, %dx
    incw %dx
    movb %bl, %al
    outb %al, %dx
    incw %dx
    movb %bh, %al
    outb %al, %dx
    incw %dx
    movb %cl, %al
    outb %al, %dx
    movw $0x1f7, %dx
    movb $0x20, %al
    outb %al, %dx
    movw $0xffff, %cx
.Lata_wait:
    inb %dx, %al
    testb $0x80, %al
    jnz .Lata_retry
    testb $0x21, %al
    jnz .Lata_error
    testb $8, %al
    jnz .Lata_data
.Lata_retry:
    loop .Lata_wait
.Lata_error:
    stc
    jmp .Lata_return
.Lata_data:
    movw $256, %cx
    movw $0x1f0, %dx
.Lata_read:
    inw %dx, %ax
    stosw
    loop .Lata_read
    clc
.Lata_return:
    popw %dx
    popw %cx
    popw %bx
    popw %ax
    ret
