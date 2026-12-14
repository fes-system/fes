; SPDX-License-Identifier: GPL-3.0-only
; Disposable disk for the Setup policy tests. Try to write the boot
; sector over a blank sector and check that all 512 bytes stayed zero.
bits 16
cpu 386
org 0x7c00
    mov dl, 0x80
    mov bx, 0x7c00
    mov cx, 2
    mov ax, 0x0301
    int 0x13
    jnc fail
    cmp ah, 3
    jne fail
    mov ah, 0x41
    mov bx, 0x55aa
    int 0x13
    jc .legacy
    mov ah, 0x43
    xor al, al
    mov si, packet
    int 0x13
    jnc fail
    cmp ah, 3
    jne fail
    mov word [packet+4], 0x8000
    mov ah, 0x42
    int 0x13
    jc fail
    mov si, blocked
    jmp short .verify
.legacy:
    mov si, packet
    mov ah, 0x42
    int 0x13
    jnc fail
    cmp ah, 1
    jne fail
    mov ax, 0x0201
    mov bx, 0x8000
    mov cx, 2
    int 0x13
    jc fail
    mov si, chs
.verify:
    mov di, 0x8000
    mov cx, 256
    xor ax, ax
    repe scasw
    je report
fail:
    mov si, error
report:
    lodsb
    out 0xe9, al
    cmp al, 10
    jne report
    jmp $
align 4
packet: db 16,0
    dw 1,0x7c00,0
    dq 1
blocked: db 'CHS and EDD blocked',10
chs: db 'CHS blocked, EDD absent',10
error: db 'AT FAIL policy',10
times 510-($-$$) db 0
dw 0xaa55
times 4*1024*1024-($-$$) db 0
