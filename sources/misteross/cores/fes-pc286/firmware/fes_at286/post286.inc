/* SPDX-License-Identifier: GPL-3.0-only */
/* SPDX-FileCopyrightText: 2026 FES contributors */
/* FES AT/286 POST for the fixed 32 KiB ISA VGA option ROM. */
fes_at286_post:
    movb $0x20, %al
    outb %al, $0x80
    pushw %ds
    movw $0xc000, %ax
    movw %ax, %ds
    cmpw $0xaa55, 0
    jne .Lfes_at286_bad_vga
    xorw %ax, %ax
    movb 2, %al
    testw %ax, %ax
    jz .Lfes_at286_bad_vga
    cmpw $64, %ax
    ja .Lfes_at286_bad_vga
    shlw $9, %ax
    movw %ax, %cx
    xorw %si, %si
    xorw %dx, %dx
    cld
.Lfes_at286_checksum:
    lodsb
    addb %al, %dl
    loop .Lfes_at286_checksum
    testb %dl, %dl
    jnz .Lfes_at286_bad_vga

    popw %ds
    lcall $0xc000, $3
    cld
    movw $0x0003, %ax
    int $0x10
    movw $(fes_at286_banner - rom_start), %si
    call fes_at286_print
    int $0x12
    call fes_at286_number
    movw $(fes_at286_memory - rom_start), %si
    call fes_at286_print
    movb $0x88, %ah
    int $0x15
    jc .Lfes_at286_boot
    call fes_at286_number
    movw $(fes_at286_extended - rom_start), %si
    call fes_at286_print
.Lfes_at286_boot:
    movw $(fes_at286_disk - rom_start), %si
    call fes_at286_print
    movb $0x30, %al
    outb %al, $0x80
    ret

.Lfes_at286_bad_vga:
    movb $0xe1, %al
    outb %al, $0x80
    cli
.Lfes_at286_halt:
    hlt
    jmp .Lfes_at286_halt

/* Print the NUL-terminated CS:SI string through the installed VGA BIOS. */
fes_at286_print:
    pushw %si
.Lfes_at286_next_char:
    movb %cs:(%si), %al
    incw %si
    testb %al, %al
    jz .Lfes_at286_end_string
    call fes_at286_char
    jmp .Lfes_at286_next_char
.Lfes_at286_end_string:
    popw %si
    ret

/* Print unsigned AX in decimal. Zero produces one digit. */
fes_at286_number:
    xorw %cx, %cx
    movw $10, %bx
.Lfes_at286_divide:
    xorw %dx, %dx
    divw %bx
    pushw %dx
    incw %cx
    testw %ax, %ax
    jnz .Lfes_at286_divide
.Lfes_at286_digit:
    popw %ax
    addb $'0', %al
    call fes_at286_char
    loop .Lfes_at286_digit
    ret

fes_at286_char:
    pusha
    movw $7, %bx
    movb $0x0e, %ah
    int $0x10
    popa
    ret

fes_at286_banner:
    .asciz "FES AT/286 BIOS 1.00\r\n\r\n"
fes_at286_memory:
    .asciz " KB base memory\r\n"
fes_at286_extended:
    .asciz " KB extended memory\r\n"
fes_at286_disk:
    .asciz "\r\nBooting from drive C:\r\n"
