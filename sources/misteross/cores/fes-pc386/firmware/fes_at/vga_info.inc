; SPDX-License-Identifier: GPL-3.0-only
; VGA identification, font selection and display configuration.
combination:
    cmp al,1
    ja .end
    jb .get
    mov [DCC],bl
.get:
    movzx bx,byte [DCC]
    mov rBX,bx
    mov byte rAX,0x1a
.end:
    ret

; The save pointer table has no RAM override tables. The secondary table
; links the VGA display combination table (index 8, colour VGA alone).
save_table:
    times 4 dd 0
    dw secondary,0xc000
    times 2 dd 0
secondary:
    dw 26,combinations,0xc000
    times 5 dd 0
combinations:
    db 9,1,1,0
    times 8 dw 0
    dw 8
static_info:
    db 0xff,0xe0,0x0f,0,0,0,0      ; supported legacy modes
    db 7,7,2,0,0,0,0,0,0

function_info:
    test bx,bx
    jnz .end
    push di
    xor ax,ax
    mov cx,32
    rep stosw
    pop di
    mov ax,static_info
    stosw
    mov ax,cs
    stosw
    mov si,MODE
    mov cx,30
    rep movsb
    mov al,[ROWS]
    inc al
    stosb
    mov ax,[HEIGHT]
    stosw
    movzx ax,byte [DCC]
    stosw
    mov ax,16
    mov bl,[MODE]
    mov bh,8
    mov dl,2                         ; 400 scan lines
    cmp bl,4
    jb .out
    cmp bl,7
    je .out
    mov bh,1
    cmp bl,0x13
    jae .packed
    cmp bl,0x11
    jae .high
    cmp bl,0x0f
    jae .medium
    xor dl,dl
    cmp bl,6
    ja .out
    mov ax,4
    cmp bl,6
    jne .out
    mov ax,2
    jmp .out
.medium:
    mov dl,1
    mov bh,2
    jmp .out
.high:
    mov dl,3
    jmp .out
.packed:
    mov ax,256
    xor dl,dl
.out:
    stosw
    mov al,bh
    mov ah,dl
    stosw
    mov byte [es:di+4],3             ; 256 KiB base VGA
    mov byte rAX,0x1b
.end:
    ret

alternate:
    cmp bl,0x10
    je .config
    cmp bl,0x31
    je .defaults
    cmp bl,0x34
    je .cursor
    cmp bl,0x36
    jne .end
    mov dx,0x3c4
    mov ah,al
    mov al,1
    out dx,al
    inc dx
    in al,dx
    and al,0xdf
    test ah,1
    jz .set
    or al,0x20
.set:
    out dx,al
    jmp .ok
.config:
    mov word rBX,3
    movzx ax,byte [SWITCH]
    mov rCX,ax
    ret
.defaults:
    and byte [FLAGS],0xf7
    test al,1
    jz .ok
    or byte [FLAGS],8
    jmp .ok
.cursor:
    and byte [CONTROL],0xfe
    and al,1
    or [CONTROL],al
.ok:
    mov byte rAX,0x12
.end:
    ret

character_set:
    cmp al,0x30
    je font_info
    cmp al,3
    je .block
    cmp al,0x14
    ja .end
    test al,0xe0
    jnz .end
    and al,15
    mov si,[bp]
    test al,al
    jz .load
    push cs
    pop es
    xor dx,dx
    mov cx,256
    mov si,font16
    mov bh,16
    cmp al,4
    je .load
    mov si,font14
    mov bh,14
    cmp al,1
    je .load
    mov si,font8
    mov bh,8
    cmp al,2
    jne .end
.load:
    test bh,bh
    jz .end
    cmp bh,32
    ja .end
    call load_font
    test byte rAX,0x10
    jz .end
    mov [HEIGHT],bh
    mov ax,400
    div byte [HEIGHT]
    dec al
    mov [ROWS],al
    inc al
    mul byte [COLS]
    shl ax,1
    add ax,0xff
    xor al,al
    mov [SIZE],ax
    mov dx,[CRTC]
    mov al,9
    out dx,al
    inc dx
    in al,dx
    and al,0xe0
    dec bh
    or al,bh
    out dx,al
    mov cl,bh
    dec cl
    mov ch,cl
    dec ch
    jmp set_shape
.block:
    mov dx,0x3c4
    mov al,3
    mov ah,bl
    out dx,ax
.end:
    ret

font_info:
    cmp bh,7
    ja .end
    mov ax,[HEIGHT]
    mov rCX,ax
    movzx dx,byte [ROWS]
    mov rDX,dx
    mov si,0x7c
    test bh,bh
    jz .vector
    mov si,0x10c
    cmp bh,1
    je .vector
    movzx si,bh
    shl si,1
    mov si,[cs:.fonts+si-4]
    mov [bp],si
    mov rES,cs
    ret
.fonts:
    dw font14,font8,font8+1024,font14,font16,font16
.vector:
    xor ax,ax
    mov ds,ax
    mov ax,[si]
    mov [bp],ax
    mov ax,[si+2]
    mov rES,ax
.end:
    ret
