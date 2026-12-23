; SPDX-License-Identifier: GPL-3.0-only
; The graphics console works in character cells over three VGA layouts.
; In CGA modes both fields have the same window and half the scan lines.
graphics_scroll:
    cmp byte [MODE],0x13
    ja .unsupported
    pusha
    call field
    popa
    cmp byte [MODE],6
    ja .unsupported
    add di,8192
    jmp field
.unsupported:
    ret

field:
    push bp
    mov bp,sp
    sub sp,8
    ; Width in bytes, stride, character height, fill colour and direction.
    mov [bp-1],bh
    mov [bp-2],ah
    mov [bp-3],al
    mov bx,[COLS]
    cmp byte [MODE],0x13
    jne .ega
    mov al,8
    jmp .scale
.ega:
    cmp byte [MODE],6
    ja .planar
    cmp byte [MODE],6
    je .two
    mov al,[bp-1]
    and al,3
    imul ax,0x55
    mov [bp-1],al
    mov al,2
    jmp .scale
.two:
    and byte [bp-1],1
    neg byte [bp-1]
    jmp .geometry
.planar:
    push dx
    mov dx,0x3ce
    mov ax,0x0105                    ; write mode 1 carries all four latches
    out dx,ax
    pop dx
    jmp .geometry
.geometry:
    mov al,1
.scale:
    movzx si,al
    multiply bx,si
    movzx ax,dl
    multiply ax,si
    mov [bp-6],ax
    movzx ax,cl
    multiply ax,si
    mov si,[HEIGHT]
    cmp byte [MODE],6
    ja .column
    shr si,1
.column:
    add di,ax
    movzx ax,ch
    multiply ax,si
    multiply ax,bx
    add di,ax
    movzx ax,dh
    multiply ax,si
    movzx cx,byte [bp-3]
    multiply cx,si
    mov [bp-8],cx
    cmp byte [bp-2],7
    jne .first
    mov dx,ax
    dec dx
    multiply dx,bx
    add di,dx
    neg bx
.first:
    mov dx,ax
    sub dx,cx
    multiply cx,bx
    mov si,di
    add si,cx
    test dx,dx
    jz .fill
.move:
    push di
    push si
    mov cx,[bp-6]
    es rep movsb
    pop si
    pop di
    add di,bx
    add si,bx
    dec dx
    jnz .move
.fill:
    cmp byte [MODE],0x0d
    jb .blank
    cmp byte [MODE],0x13
    je .blank
    mov dx,0x3ce
    mov ax,0x0205                    ; expand low nibble to four planes
    out dx,ax
.blank:
    mov al,[bp-1]
    mov si,[bp-8]
.line:
    push di
    mov cx,[bp-6]
    rep stosb
    pop di
    add di,bx
    dec si
    jnz .line
    cmp byte [MODE],0x0d
    jb .done
    cmp byte [MODE],0x13
    je .done
    mov dx,0x3ce
    mov ax,5
    out dx,ax
.done:
    leave
    ret

; Output one or more copies of AL in colour BL from the cursor. Convert
; character coordinates to dots once per character, then draw each row.
draw_characters:
    test cx,cx
    jz .done
    cmp byte [MODE],0x13
    ja .done
    pusha
    mov dx,[CURSOR+si]
.next:
    pusha
    movzx si,al
    multiply si,[HEIGHT]
    push dx
    mov ax,si
    call rom_font
    add si,ax
    pop dx
    movzx cx,dl
    shl cx,3
    movzx dx,dh
    multiply dx,[HEIGHT]
    mov di,[HEIGHT]
.row:
    mov ah,[cs:si]
    inc si
    push di
    mov di,8
.bit:
    xor al,al
    shl ah,1
    jnc .background
    mov al,bl
.background:
    pusha
    mov ah,0x0c
    call plot
    popa
    inc cx
    dec di
    jnz .bit
    sub cx,8
    pop di
    inc dx
    dec di
    jnz .row
    popa
    inc dl
    cmp dl,[COLS]
    jb .more
    xor dl,dl
    inc dh
    cmp dh,[ROWS]
    ja .end
.more:
    loop .next
.end:
    popa
.done:
    ret

pixel:
    call plot
    mov byte rAX,al
    ret

; AH=0Ch writes, AH=0Dh reads AL. In 16-colour modes bit 7 selects XOR.
plot:
    mov si,ax
    mov ax,[COLS]
    shl ax,3
    cmp cx,ax
    jae .done
    movzx ax,byte [ROWS]
    inc ax
    multiply ax,[HEIGHT]
    cmp dx,ax
    jae .done
    mov ax,si
    cmp byte [MODE],4
    jb .done
    cmp byte [MODE],6
    jbe cga_pixel
    cmp byte [MODE],0x0d
    jb .done
    cmp byte [MODE],0x13
    jb planar_pixel
    ja .done
    push word 0xa000
    pop es
    imul di,dx,320
    add di,cx
    cmp ah,0x0d
    je .read
    mov [es:di],al
    ret
.read:
    mov al,[es:di]
.done:
    ret

cga_pixel:
    push word 0xb800
    pop es
    xor di,di
    shr dx,1
    jnc .even
    mov di,8192
.even:
    imul dx,80
    add di,dx
    mov bx,cx
    mov dl,1
    cmp byte [MODE],6
    je .mask
    shl bx,1
    shl cl,1
    mov dl,3
.mask:
    shr bx,3
    add di,bx
    and cl,7
    not cl
    and cl,7
    cmp dl,3
    jne .shift
    dec cl
.shift:
    cmp ah,0x0d
    je .read
    mov ah,al
    and al,dl
    shl al,cl
    test ah,0x80
    jnz .xor
    shl dl,cl
    not dl
    and [es:di],dl
.xor:
    xor [es:di],al
    ret
.read:
    mov al,[es:di]
    shr al,cl
    and al,dl
    ret

planar_pixel:
    push word 0xa000
    pop es
    movzx di,bh
    multiply di,[SIZE]
    multiply dx,[COLS]
    add di,dx
    mov bx,cx
    shr bx,3
    add di,bx
    and cl,7
    mov bl,0x80
    shr bl,cl
    mov dx,0x3ce
    cmp ah,0x0d
    je .read
    test al,0x80
    jz .replace
    mov ax,0x1803
    out dx,ax
.replace:
    mov ax,0x0205
    out dx,ax
    mov al,8
    mov ah,bl
    out dx,ax
    mov al,[es:di]                   ; load the four VGA latches
    mov ax,si
    mov [es:di],al
    mov ax,0xff08
    out dx,ax
    mov ax,5
    out dx,ax
    mov ax,3
    out dx,ax
    mov ax,si
    ret
.read:
    mov ax,0x0304
    xor bh,bh
.loop:
    out dx,ax
    shl bh,1
    test [es:di],bl
    jz .skip
    inc bh
.skip:
    dec ah
    jns .loop
    mov al,bh
    ret
