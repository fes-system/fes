; SPDX-License-Identifier: GPL-3.0-only
; Disposable IDE test image, never part of the ROM. Change NumLock from
; On to Off in Setup and save. Check the resulting environment, write a
; pattern to sector 2 through CHS, then read the same sector through EDD.
bits 16
cpu 386
org 0x7c00
    cmp dl, 0x80
    jne load_error
    mov ax, 0x0202                  ; load the rest of the test as one request
    mov bx, 0x8000
    mov cx, 3                       ; sector 2 remains scratch across reboots
    xor dh, dh
    int 0x13
    jnc start
load_error:
    mov si, load_message
fail:
    lodsb
    test al, al
    jz .done
    out 0xe9, al
    jmp fail
.done:
    mov al, 10
    out 0xe9, al
    jmp $
load_message: db 'AT FAIL initial read',0
times 510-($-$$) db 0
dw 0xaa55
times 512 db 0

start:
    mov si, environment
    cmp dl, 0x80
    jne fail
    int 0x12
    cmp ax, 639
    jne fail
    mov ah, 0x88
    int 0x15
    jc fail
    cmp ax, 15360
    jne fail
    mov ax, 0xe801
    int 0x15
    jc fail
    cmp cx, 15360
    jne fail
    test dx, dx
    jnz fail
    xor ebx, ebx
    mov di, 0x9000
    mov edx, 0x534d4150
.map:
    mov eax, 0xe820
    mov ecx, 20
    int 0x15
    jc fail
    cmp eax, edx
    jne fail
    cmp ecx, 20
    jne fail
    add di, 20
    cmp di, 0x903c
    ja fail
    test ebx, ebx
    jnz .map
    cmp di, 0x903c
    jne fail
    cmp dword [0x9030], 15360*1024
    jne fail
    ; A restored DOS extender shutdown code must be clear after POST.
    mov al, 0x0f
    out 0x70, al
    in al, 0x71
    test al, al
    jnz fail
    mov ah, 2
    int 0x1a
    jc fail
    mov ax, 0x2402
    int 0x15
    jc fail
    test al, al
    jnz fail
    ; A copy with A20 accidentally off could pass a round trip by
    ; aliasing 110000h to 10000h. Check that the alias stayed untouched.
    push word 0x1000
    pop fs
    mov word [fs:0], 0
    mov si, descriptors
    mov cx, 2
    mov ah, 0x87
    int 0x15
    jc .move_fail
    mov dword [descriptors+0x12], 0x93110000
    mov dword [descriptors+0x1a], 0x93009000
    mov ah, 0x87
    int 0x15
    jc .move_fail
    mov eax, [0x9000]
    cmp eax, [0x7c00]
    jne .move_fail
    cmp word [fs:0], 0
    jne .move_fail
    mov ax, 0x2402
    int 0x15
    jc .move_fail
    test al, al
    jz .setup
.move_fail:
    mov si, move_error
    jmp fail
.setup:
    mov si, configuration
    mov ah, 2
    int 0x16
    test al, 0x20
    jnz fail
    mov al, 0x6a
    out 0x70, al
    in al, 0x71
    cmp al, 5
    jne fail
    mov al, 0x6b
    out 0x70, al
    in al, 0x71
    cmp al, 0xfa
    jne fail
    mov si, geometry
    mov dl, 0x80
    mov ah, 8
    int 0x13
    jc fail
    cmp dl, 1
    jne fail
    mov dl, 0x80
    mov ah, 0x41
    mov bx, 0x55aa
    int 0x13
    jc fail
    cmp bx, 0xaa55
    jne fail
    mov si, write_error
    mov ax, 0x0301
    mov bx, 0x7c00
    mov cx, 2
    mov dx, 0x80
    int 0x13
    jc fail
    mov si, packet
    mov ah, 0x42
    int 0x13
    mov si, read_error
    jc fail
    mov si, 0x7c00
    mov di, 0x9000
    mov cx, 256
    repe cmpsw
    mov si, mismatch
    jne fail
    mov si, invalid
    mov cx, 0                       ; CHS sector zero must be rejected
    mov ax, 0x0201
    int 0x13
    jnc fail
    mov si, packet
    mov word [si+8], 8191           ; two sectors straddling end of disk
    mov byte [si+2], 2
    mov ah, 0x42
    int 0x13
    mov si, invalid
    jnc fail
    cmp ah, 4
    jne fail
%ifdef FES_CPU_RESET
    ; On FES the 8042 pulse resets just the CPU. The system flag and RAM
    ; survive. A QEMU system reset clears the controller too.
    cli
    mov ax, 0x2401
    int 0x15
    mov word [0x467], resumed
    mov word [0x469], 0
    mov al, 0x0f
    out 0x70, al
    mov al, 0x0a
    out 0x71, al
    mov al, 0xfe
    out 0x64, al
    jmp $
resumed:
    xor ax, ax
    mov ss, ax
    mov sp, 0x7c00
    mov ds, ax
    mov si, resume_error
    mov al, 0x0f
    out 0x70, al
    in al, 0x71
    test al, al
    jnz fail
    mov ax, 0x2402
    int 0x15
    cmp ax, 1
    jne fail
    mov ax, 0x2400
    int 0x15
    jc fail
%endif
    mov si, passed
    jmp fail
align 4
packet: db 16,0
    dw 1,0x9000,0
    dq 1
descriptors:
    times 16 db 0
    dw 0xffff,0x7c00,0x9300,0
    dw 0xffff,0,0x9311,0
move_error: db 'AT FAIL move',0
environment: db 'AT FAIL environment',0
configuration: db 'AT FAIL setup',0
geometry: db 'AT FAIL geometry',0
write_error: db 'AT FAIL write',0
read_error: db 'AT FAIL read',0
mismatch: db 'AT FAIL data',0
invalid: db 'AT FAIL bounds',0
resume_error: db 'AT FAIL resume',0
passed: db 'AT BIOS PASS',0
times 2048-($-$$) db 0
times 4*1024*1024-($-$$) db 0
