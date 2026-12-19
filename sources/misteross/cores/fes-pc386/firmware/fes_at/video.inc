; SPDX-License-Identifier: GPL-3.0-only
; Mode 03h, page zero, CP437. DS = EBDA, ES = B800h. Coordinates are
; zero-based. Each primitive leaves DI at the following character.
%macro cursor 2
    mov di, 2*(80*%1+%2)
%endmacro

%macro text 4+
    cursor %1, %2
    mov ah, %3
    mov si, %%string
    call puts
    jmp short %%end
%%string: db %4,0
%%end:
%endmacro

%macro fill 5
    cursor %1, %2
    mov ax, (%3 << 8) | %4
    mov cx, %5
    rep stosw
%endmacro

%macro frame 5
    cursor %1, %2
    mov ah, %3
    mov cx, (%5 << 8) | %4
    call box
%endmacro

%macro number 4
    cursor %1, %2
    mov ax, %4
    mov bl, %3
    call decimal
%endmacro

puts:
    cs lodsb
    test al, al
    jz .done
    stosw
    jmp short puts
.done:
    ret

; Double line frame, CL = outside width, CH = outside height.
box:
    mov al, 201
    mov dl, 187
    call .edge
    sub ch, 2
.middle:
    mov al, 186
    mov [es:di], ax
    movzx bx, cl
    shl bx, 1
    mov [es:bx+di-2], ax
    add di, 160
    dec ch
    jnz .middle
    mov al, 200
    mov dl, 188
.edge:
    push cx
    push di
    stosw
    xor ch, ch
    sub cl, 2
    mov al, 205
    rep stosw
    mov al, dl
    stosw
    pop di
    pop cx
    add di, 160
    ret

; Returns total extended memory above 1 MiB in KiB (EAX). DS must be EBDA.
ext_kib_total:
    push edx
    movzx eax, word [ext_kib]
    cmp eax, 0x3c00
    jbe .low_ok
    mov eax, 0x3c00
.low_ok:
    movzx edx, word [above16m_64k]
    shl edx, 6
    add eax, edx
    pop edx
    ret

decimal:
    movzx eax, ax
decimal32:
    mov esi, 10
    xor cx, cx
.digit:
    xor edx, edx
    div esi
    push dx
    inc cx
    test eax, eax
    jnz .digit
    mov ah, bl
.out:
    pop dx
    mov al, dl
    add al, '0'
    stosw
    loop .out
    ret

; AH = attribute, AL = one packed BCD byte.
pair:
    push ax
    shr al, 4
    add al, '0'
    stosw
    pop ax
    and al, 15
    add al, '0'
    stosw
    ret

timestamp:
    push bx
    mov bl, ah
    mov ah, 4
    int 0x1a
    jc .end
    mov ah, bl
    mov al, dh
    call pair
    mov al, '/'
    stosw
    mov al, dl
    call pair
    mov al, '/'
    stosw
    mov al, ch
    call pair
    mov al, cl
    call pair
    add di, 4
    mov ah, 2
    int 0x1a
    jc .end
    mov ah, bl
    mov al, ch
    call pair
    mov al, ':'
    stosw
    mov al, cl
    call pair
    mov al, ':'
    stosw
    mov al, dh
    call pair
.end:
    pop bx
    ret

cpu_name:
    mov si, .p5
    cmp byte [signature+1], 5
    je .print
    mov si, .sx
    push ax
    mov al, 0x14
    call cmos_read
    test al, 2
    pop ax
    jz .print
    mov si, .dx
.print:
    jmp puts
.p5: db 'Pentium',0
.dx: db '486DX',0
.sx: db '486SX',0

disk_name:
    cmp dword [sectors], 0
    jz .absent
    mov si, disk_model
    mov cx, 32
.copy:
    lodsb
    cmp al, ' '
    jb .blank
    cmp al, '~'
    jbe .out
.blank:
    mov al, ' '
.out:
    stosw
    loop .copy
    ret
.absent:
    mov si, .none
    jmp puts
.none: db 'None',0

; One conventional word per KiB. No writes in the IVT, DOS data, EBDA
; or the stack area. Restore the original word even on a mismatch.
sample_memory:
    push es
    mov bx, 0x100
.next:
    mov es, bx
    mov dx, [es:0]
    mov ax, 0x55aa
    mov [es:0], ax
    cmp [es:0], ax
    jne .failed
    not ax
    mov [es:0], ax
    cmp [es:0], ax
    jne .failed
    mov [es:0], dx
    add bx, 0x40
    cmp bx, 0x700
    jne .check
    mov bx, 0x800
.check:
    cmp bx, EBDA
    jb .next
    pop es
    clc
    ret
.failed:
    mov [es:0], dx
    pop es
    stc
    ret

show_post:
    mov ah, 1
    mov cx, 0x2000                  ; hide cursor until the boot handoff
    int 0x10
    push word VIDEO
    pop es
    fill 0,0,0x07,' ',2000
    text 1,2,0x0f,'FES AT System BIOS  v1.00'
    text 2,2,0x07,'Copyright (C) 2026  FES Project'
    text 1,59,0x0b,219,223,223,223,'  ',219,223,223,223,'  ',219,223,223,223
    text 2,59,0x0b,219,223,223,'   ',219,223,223,'   ',223,223,223,219
    text 3,59,0x09,223,'     ',223,223,223,223,'  ',223,223,223,223
    text 5,2,7,'Main Processor  : '
    mov ah, 15
    call cpu_name
    text 6,2,7,'Memory Size     : '
    call ext_kib_total
    add eax, 1024
    mov bl, 15
    call decimal32
    mov al, 'K'
    stosw
    test byte [settings], QUICK_TEST
    jnz .ide
    text 7,2,7,'Base RAM Sample : '
    call sample_memory
    jc .failed
    text 7,20,0x0a,'Passed'
.ide:
    text 9,2,7,'Primary Master  : '
    mov ah, 15
    call disk_name
    frame 11,2,7,76,8
    text 11,28,15,' System Configuration '
    text 13,5,7,'Base Memory  : 639K'
    text 14,5,7,'Extended RAM : '
    cursor 14,20
    call ext_kib_total
    mov bl, 7
    call decimal32
    mov al, 'K'
    stosw
    ; ATA model and geometry have been copied out of the scratch sector.
    ; Report the actual video services available on this machine.
    push es
    push ds
    pop es
    mov di, identify
    mov dword [di], 'VBE2'
    mov ax, 0x4f00
    int 0x10
    pop es
    cmp ax, 0x004f
    jne .vga
    cmp word [identify+4], 0x0200
    jne .vga
    text 15,5,7,'Display Type : VGA / VESA 2.0 '
    mov ax, [identify+18]
    shl ax, 6
    mov bl, 7
    call decimal
    mov al, 'K'
    stosw
    jmp short .video
.vga:
    mov dword [identify], 0
    text 15,5,7,'Display Type : VGA'
.video:
    text 16,5,7,'Keyboard     : Enhanced AT'
    text 13,42,7,'Disk  Cyl   Head  Sect  Size (MB)'
    text 14,42,7,' C:'
    cmp dword [sectors], 0
    je .none
    number 14,48,15,[cylinders]
    movzx ax, byte [heads]
    cursor 14,55
    call decimal
    movzx ax, byte [spt]
    cursor 14,61
    call decimal
    mov eax, [sectors]
    shr eax, 11
    cursor 14,67
    call decimal
    jmp short .clock
.none:
    text 14,48,7,'Not detected'
.clock:
    text 16,42,7,'RTC   '
    call timestamp
    cmp byte [kbd_bad], 0
    je .config
    text 20,2,0x0c,'Keyboard controller error'
.config:
    cmp byte [config_bad], 0
    je .keys
    text 21,2,0x0e,'CMOS checksum error - Defaults loaded'
.keys:
    text 22,2,7,'Press '
    text 22,8,15,'DEL'
    text 22,12,7,'to enter SETUP, '
    text 22,28,15,'ENTER'
    text 22,34,7,'to boot now'
    text 24,2,8,'12/12/26-AT-FES-01'
    test byte [settings], POST_BEEP
    jz .wait
    in al, 0x61
    or al, 3
    out 0x61, al
    mov ah, 0x86
    xor cx, cx
    mov dx, 50000
    int 0x15
    in al, 0x61
    and al, 0xfc
    out 0x61, al
.wait:
    mov bp, 18
    test byte [settings], LONG_POST
    jz .start
    mov bp, 54
.start:
    stage 0x51
    xor ah, ah
    int 0x1a
    mov si, dx
.poll:
    mov ah, 0x11
    int 0x16
    jz .time
    mov ah, 0x10
    int 0x16
    cmp ah, 0x53
    je setup
    cmp ah, 0x3c
    je setup
    cmp al, 13
    je .done
.time:
    xor ah, ah
    int 0x1a
    sub dx, si
    cmp dx, bp
    jb .poll
.done:
    ret
.failed:
    stage 0xe4
    text 7,20,0x0c,'FAILED - System halted'
    jmp $

boot_error:
    mov ax, 3
    int 0x10
    push word VIDEO
    pop es
    text 1,2,15,'FES AT System BIOS'
    text 3,2,7,'Primary Master  : '
    call disk_name
    text 5,2,0x0e,'Disk boot failure'
    text 7,2,7,'Press ENTER to retry or DEL to enter SETUP'
.key:
    mov ah, 0x10
    int 0x16
    cmp ah, 0x53
    je .setup
    cmp al, 13
    jne .key
    jmp apply_setup
.setup:
    call setup
    jmp apply_setup
