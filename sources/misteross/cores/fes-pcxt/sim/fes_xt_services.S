/* SPDX-License-Identifier: GPL-3.0-only */
/* Synthetic boot sector for the new FES XT BIOS. No DOS or host interception. */
.code16
.arch i8086
.intel_syntax noprefix
.global _start
_start:
    cli
    xor ax, ax
    mov ss, ax
    mov sp, 0x7c00
    mov ds, ax
    mov es, ax
    sti
    cld
    int 0x12
    cmp ax, 640
    jne failure
    int 0x11
    and ax, 0x31
    cmp ax, 0x21
    jne failure
    mov ax, 3
    int 0x10
    xor bx, bx
    mov dx, 0x0203
    mov ah, 2
    int 0x10
    mov ax, 0x0958 /* X, bright white */
    mov bx, 0x000f
    mov cx, 1
    int 0x10
    mov ah, 8
    int 0x10
    cmp ax, 0x0f58
    jne failure
    mov ah, 3
    int 0x10
    cmp dx, 0x0203
    jne failure
    /* CGA packed-pixel write, read and XOR. */
    mov ax, 4
    int 0x10
    xor bx, bx
    mov cx, 5
    mov dx, 7
    mov ax, 0x0c03
    int 0x10
    mov ah, 0x0d
    int 0x10
    cmp al, 3
    jne failure
    mov ax, 0x0c82
    int 0x10
    mov ah, 0x0d
    int 0x10
    cmp al, 1
    jne failure
    mov ax, 6
    int 0x10
    cmp byte ptr [0x0466], 0x0f
    jne failure
    mov cx, 638
    mov dx, 199
    mov ax, 0x0c01
    int 0x10
    mov ah, 0x0d
    int 0x10
    cmp al, 1
    jne failure
    mov ax, 3
    int 0x10
    xor dx, dx
    mov ah, 8
    int 0x13
    jc failure
    cmp cx, 0x2709
    jne failure
    cmp dx, 0x0101
    jne failure
    /* Boot sector already proved DMA read; check a second sector with a
     * known pattern, then write it back with a deliberate change. */
    xor ax, ax
    mov es, ax
    mov bx, 0x0600
    mov ax, 0x0201
    mov cx, 2
    xor dx, dx
    int 0x13
    jc failure
    cmp word ptr [0x0600], 0x5aa5
    jne failure
    mov word ptr [0x0600], 0xa55a
    mov ax, 0x0301
    int 0x13
    jc failure
    mov word ptr [0x0600], 0
    mov ax, 0x0201
    int 0x13
    jc failure
    cmp word ptr [0x0600], 0xa55a
    jne failure
    /* Reject a transfer crossing the physical 8237 64 KiB boundary. */
    mov bx, 0xff00
    mov ax, 0x0201
    int 0x13
    jnc failure
    cmp ah, 9
    jne failure
    /* BIOS keyboard service must return actual scan and ASCII from IRQ1. */
    mov si, offset ready
    call print
    xor ah, ah
    int 0x16
    cmp ax, 0x256b
    jne failure
    mov si, offset pass
    call print
    jmp stop
failure:
    mov ax, 3
    int 0x10
    xor ax, ax
    mov ds, ax
    mov si, offset fail
    call print
stop:
    hlt
    jmp stop
print:
    lodsb
    test al, al
    jz 1f
    mov ah, 0x0e
    mov bx, 7
    int 0x10
    jmp print
1:  ret
ready: .asciz "FES XT SERVICES READY\r\n"
pass: .asciz "FES XT SERVICES PASS\r\n"
fail: .asciz "FES XT SERVICES FAIL\r\n"
.org 510,0
.word 0xaa55
