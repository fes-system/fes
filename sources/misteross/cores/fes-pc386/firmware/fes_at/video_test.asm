; SPDX-License-Identifier: GPL-3.0-only
; Self-checking boot disk for the option ROM, including the 64 KiB bank
; boundary and a colour chart. The DE25-only aperture has a separate test.
bits 16
cpu 386
org 0x7c00
    cli
    xor ax,ax
    mov ss,ax
    mov sp,0x7c00
    mov ds,ax
    mov es,ax
    sti
    cld
    mov bx,0x7e00
    mov ax,0x0207
    mov cx,2
    xor dh,dh
    int 0x13
    jc fail
    jmp start
fail:
    mov al,'!'
    out 0xe9,al
    mov al,[step]
    out 0xe9,al
    jmp done
step: db '0'
done:
    mov al,10
    out 0xe9,al
    cli
    hlt
    jmp $
    times 510-($-$$) db 0
    dw 0xaa55

%macro check 2
    cmp %1,%2
    jne fail
%endmacro
%macro vbe 1
    mov ax,0x4f00+%1
    int 0x10
    check ax,0x004f
%endmacro
start:
    mov byte [step],'T'
    check word [0x42],0xc000
    mov ax,0x1a00
    int 0x10
    check bl,8
    mov ax,0x1130
    mov bh,6
    int 0x10
    check cx,16
    check dl,24
    mov ax,es
    check ax,0xc000
    check byte [es:bp+219*16],255
    mov ax,0x0200
    mov bh,1
    mov dx,0x050a
    int 0x10
    mov ax,0x0941
    mov bl,0x1e
    mov cx,4
    int 0x10
    mov ah,8
    int 0x10
    check ax,0x1e41
    mov ax,0x0501
    int 0x10
    mov ah,0x0f
    int 0x10
    check bh,1
    check ax,0x5003
    xor ax,ax
    mov es,ax
    mov ax,0x1303
    mov bp,msg
    mov cx,2
    mov dx,0x060b
    int 0x10
    mov ah,3
    int 0x10
    check dx,0x060d
    mov ax,0x0601
    mov bx,0x1700
    mov cx,0x050a
    mov dx,0x060c
    int 0x10
    check word [0x44e],4096
    push word 0xb800
    pop es
    check word [es:4096+5*160+22],0x1f42
    check word [es:4096+6*160+22],0x1720
    mov byte [step],'S'
    xor ax,ax
    mov es,ax
    mov ax,0x1c00
    mov cx,7
    int 0x10
    check al,0x1c
    check bx,15
    mov bx,buffer
    mov ax,0x1c01
    int 0x10
    mov ax,3
    int 0x10
    mov ax,0x1c02
    int 0x10
    check byte [0x462],1
    mov byte [step],'P'
    mov ax,0x12
    int 0x10
    mov ax,0x0c0d
    xor bx,bx
    mov cx,431
    mov dx,312
    int 0x10
    mov ah,0x0d
    int 0x10
    check al,13
    mov ax,0x0c8f
    int 0x10
    mov ah,0x0d
    int 0x10
    check al,2
    mov ax,0x13
    int 0x10
    mov ax,0x0cfe
    mov cx,319
    mov dx,199
    int 0x10
    mov ah,0x0d
    int 0x10
    check al,254
    mov byte [step],'V'
    mov di,buffer
    mov dword [di],'VBE2'
    vbe 0
    check dword [di],'VESA'
    check word [di+4],0x200
    check word [di+18],32
    mov cx,0x103
    vbe 1
    check word [di+18],800
    check word [di+20],600
    check byte [di+25],8
    mov bx,0x101
    vbe 2
    mov bx,0x105
    mov ax,0x4f02
    int 0x10
    check ax,0x014f
    vbe 3
    check bx,0x101
    mov byte [step],'B'
    push word 0xa000
    pop es
    xor bx,bx
    mov dx,1
    vbe 5
    mov byte [es:0],0x5a
    xor dx,dx
    vbe 5
    mov byte [es:0],0xa5
    mov byte [es:0xffff],0xcc
    mov dx,1
    call far [buffer+12]
    check byte [es:0],0x5a
    mov bh,1
    vbe 5
    check dx,1
    mov byte [step],'L'
    xor bx,bx
    mov cx,800
    vbe 6
    check bx,800
    check cx,800
    mov cx,8
    mov dx,5
    xor bx,bx
    vbe 7
    mov bx,1
    vbe 7
    check cx,8
    check dx,5
    mov byte [step],'D'
    xor ax,ax
    mov es,ax
    mov di,buffer
    mov dword [di],0x0005192a
    xor bx,bx
    mov cx,1
    mov dx,57
    vbe 9
    mov dword [di],0
    mov bl,1
    vbe 9
    check dword [di],0x0005192a

    ; VBE 2.0 4F0Ah protected mode interface: copy into RAM and invoke in 32-bit PM.
    mov byte [step],'M'
    mov ax,0x4f0a
    mov bx,1
    int 0x10
    check ax,0x014f
    xor bx,bx
    vbe 10
    mov ax,es
    check ax,0xc000
    cmp cx,8
    jb fail
    cmp cx,512
    ja fail
    mov [pm_len],cx
    push ds
    push es
    pop ds
    mov si,di
    xor ax,ax
    mov es,ax
    mov di,buffer
    rep movsb
    pop ds
    mov cx,[pm_len]
    xor bx,bx
.pm_off:
    mov ax,[buffer+bx]
    cmp ax,8
    jb fail
    cmp ax,cx
    jae fail
    add bx,2
    cmp bx,8
    jb .pm_off
    mov si,[buffer+6]
    add si,buffer
    mov dx,buffer
    add dx,cx
.pm_ports_scan:
    lea ax,[si+4]
    cmp ax,dx
    ja fail
    cmp dword [si],0xffffffff
    je .pm_ports_ok
    add si,2
    jmp .pm_ports_scan
.pm_ports_ok:
    mov si,[buffer+0]
    mov di,[buffer+2]
    cmp di,si
    jbe fail
    add si,buffer
    add di,buffer
    dec di
    cmp byte [di],0xc3
    jne fail
.pm_win_scan:
    cmp si,di
    je .pm_win_ok
    cmp byte [si],0xc3
    je fail
    inc si
    jmp .pm_win_scan
.pm_win_ok:
    mov [pm_sp],sp
    cli
    lgdt [pm_gdtr]
    mov eax,cr0
    or al,1
    mov cr0,eax
    jmp 0x08:pm32_entry
bits 32
pm32_entry:
    mov ax,0x10
    mov ds,ax
    mov es,ax
    mov ss,ax
    movzx eax,word [buffer+0]
    add eax,buffer
    xor ebx,ebx
    mov edx,2
    call eax
    movzx eax,word [buffer+0]
    add eax,buffer
    mov ebx,1
    xor edx,edx
    call eax
    movzx eax,word [buffer+0]
    add eax,buffer
    xor ebx,ebx
    mov edx,32
    call eax
    movzx eax,word [buffer+2]
    add eax,buffer
    xor ebx,ebx
    mov ecx,2004
    xor edx,edx
    call eax
    cmp ax,0x004f
    jne pm32_fail
    movzx eax,word [buffer+4]
    add eax,buffer
    xor ebx,ebx
    mov ecx,1
    mov edx,58
    mov edi,pm_pal
    call eax
    cmp ax,0x004f
    jne pm32_fail
    mov byte [pm_ok],1
    jmp pm32_exit
pm32_fail:
    mov byte [pm_ok],0
pm32_exit:
    jmp 0x18:pm16_exit
bits 16
pm16_exit:
    mov ax,0x20
    mov ds,ax
    mov es,ax
    mov ss,ax
    mov eax,cr0
    and al,0xfe
    mov cr0,eax
    jmp 0x0000:pm_real_back
pm_real_back:
    xor ax,ax
    mov ds,ax
    mov es,ax
    mov ss,ax
    mov sp,[pm_sp]
    sti
    check byte [pm_ok],1
    mov bx,0x0100
    vbe 5
    check dx,2
    mov bx,1
    vbe 7
    check cx,16
    check dx,10
    mov dword [buffer],0
    mov bx,1
    mov cx,1
    mov dx,58
    mov di,buffer
    vbe 9
    check dword [buffer],0x00112233
    xor bx,bx
    xor cx,cx
    xor dx,dx
    vbe 7

    ; Six 100-pixel bands of 36 swatches, drawn through eight banks.
    mov byte [step],'C'
    mov bx,0x103
    vbe 2
    push word 0xa000
    pop es
    xor di,di
    xor dx,dx
    mov si,6
    mov al,32
.band:
    mov bp,100
.line:
    push ax
    mov cx,36
.square:
    push cx
    mov cx,22
.dot:
    stosb
    test di,di
    jnz .next
    push ax
    inc dx
    xor bx,bx
    vbe 5
    pop ax
.next:
    loop .dot
    inc al
    pop cx
    loop .square
    ; The right margin is at most 8 pixels. Pitch and bank size are
    ; multiples of 16, so it cannot hide a bank transition.
    add di,8
    jnz .more
    inc dx
    xor bx,bx
    vbe 5
.more:
    pop ax
    dec bp
    jnz .line
    add al,36
    dec si
    jnz .band
    mov si,pass
.report:
    lodsb
    test al,al
    jz done
    out 0xe9,al
    jmp .report

msg: db 'B',0x1f,'C',0x2f
pass: db 'VGA VBE PASS',0
align 8
pm_gdt:
    dq 0
    dq 0x00cf9a000000ffff           ; 0x08: flat 32-bit code
    dq 0x00cf92000000ffff           ; 0x10: flat 32-bit data
    dq 0x00009a000000ffff           ; 0x18: 16-bit code
    dq 0x000092000000ffff           ; 0x20: 16-bit data
pm_gdtr:
    dw pm_gdtr-pm_gdt-1
    dd pm_gdt
pm_pal: dd 0x00112233
pm_len: dw 0
pm_sp:  dw 0
pm_ok:  db 0
buffer equ 0x9000
    times 4*1024*1024-($-$$) db 0
