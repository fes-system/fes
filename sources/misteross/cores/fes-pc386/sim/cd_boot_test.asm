; SPDX-License-Identifier: MIT
; El Torito no-emulation CD boot smoke image for fes-pc386 (2048 bytes loaded at 07C0:0000).
    bits 16
    org 0x0000

start:
    cli
    xor ax, ax
    mov ss, ax
    mov sp, 0x7C00
    mov ax, cs
    mov ds, ax
    mov es, ax
    sti

    cmp dl, 0xE0
    jne fail

    ; Extended Read (INT 13h AH=42h) of 1 CD sector at LBA 21 into 07C0:read_buf
    mov ah, 0x42
    mov dl, 0xE0
    mov si, dap
    int 0x13
    jc fail

    mov si, read_buf
    mov di, magic
    mov cx, 8
    cld
    repe cmpsb
    jne fail

    mov si, msg_ok
    jmp emit

fail:
    mov si, msg_fail

emit:
    mov dx, 0x00E9
.next:
    lodsb
    test al, al
    jz .halt
    out dx, al
    jmp .next

.halt:
    cli
    hlt
    jmp .halt

    align 4
dap:
    db 0x10                 ; DAP size (16 bytes)
    db 0x00                 ; reserved
    dw 0x0001               ; transfer 1 block (2048 bytes)
    dw read_buf             ; offset
    dw 0x07C0               ; segment
    dd 21                   ; starting LBA low
    dd 0                    ; starting LBA high

magic:
    db 'FESCD01!'
msg_ok:
    db 'CD NOEMU OK', 10, 0
msg_fail:
    db 'CD NOEMU FAIL', 10, 0

    times 1024 - ($ - $$) db 0
read_buf:
    times 2048 - ($ - $$) db 0
