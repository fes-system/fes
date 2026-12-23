; SPDX-License-Identifier: GPL-3.0-only
; INT 10h cursor, page and character services. Coordinates in DX are zero-based.
get_mode:
    mov al,[MODE]
    mov ah,[CONTROL]
    and ah,0x80
    or al,ah
    mov ah,[COLS]
    mov rAX,ax
    mov bh,[PAGE]
    mov rBX,bx
    ret

set_shape:
    mov [SHAPE],cx
    mov dx,[CRTC]
    mov al,10
    mov ah,ch
    out dx,ax
    inc al
    mov ah,cl
    out dx,ax
    ret

cursor_slot:
    movzx si,bh
    and si,7
    shl si,1
    ret
get_cursor:
    call cursor_slot
    mov ax,[CURSOR+si]
    mov rDX,ax
    mov ax,[SHAPE]
    mov rCX,ax
    ret

select_page:
    cmp al,8
    jae .done
    mov bh,al
    movzx ax,al
    mul word [SIZE]
    test dx,dx
    jnz .done
    mov [START],ax
    mov [PAGE],bh
    cmp byte [MODE],7
    ja .start
    shr ax,1
.start:
    mov cl,12
    call address
    call cursor_slot
    mov dx,[CURSOR+si]
    jmp set_cursor
.done:
    ret

set_cursor:
    call cursor_slot
    mov [CURSOR+si],dx
    cmp bh,[PAGE]
    jne address.done
    call cell
    jc address.done
    mov ax,di
    shr ax,1
    mov cl,14
address:
    mov dx,[CRTC]
    mov ch,al
    mov al,cl
    out dx,ax
    inc al
    mov ah,ch
    out dx,ax
.done:
    ret

; Locate the cursor on BH. The requested page may be hidden.
cell:
    call framebuffer
    jc .graphics
    movzx ax,bh
    multiply ax,[SIZE]
    mov di,ax
    mov al,[CURSOR+si+1]
    mul byte [COLS]
    add al,[CURSOR+si]
    adc ah,0
    shl ax,1
    add di,ax
    clc
.graphics:
    ret

read_cell:
    call cursor_slot
    call cell
    jc .done
    mov ax,[es:di]
    mov rAX,ax
.done:
    ret

write_cells:
    push ax
    call cursor_slot
    call cell
    pop ax
    jc draw_characters
    test cx,cx
    jz .done
    cmp ah,9
    jne .plain
    mov ah,bl
    rep stosw
    ret
.plain:
    stosb
    inc di
    loop .plain
.done:
    ret

teletype:
    mov bh,[PAGE]
    mov ah,10
print:
    call cursor_slot
    mov dx,[CURSOR+si]
    cmp al,7
    je .done
    cmp al,8
    je .left
    cmp al,13
    je .cr
    cmp al,10
    je .lf
    push dx
    mov cx,1
    call write_cells
    pop dx
    inc dl
    cmp dl,[COLS]
    jb set_cursor
    xor dl,dl
.lf:
    cmp dh,[ROWS]
    jb .next
    push dx
    push bx
    mov ax,0x0601
    mov bh,7
    cmp byte [MODE],7
    jbe .window
    xor bh,bh
.window:
    xor cx,cx
    mov dh,[ROWS]
    mov dl,[COLS]
    dec dl
    call scroll
    pop bx
    pop dx
    jmp set_cursor
.next:
    inc dh
    jmp set_cursor
.cr:
    xor dl,dl
    jmp set_cursor
.left:
    test dl,dl
    jz .done
    dec dl
    jmp set_cursor
.done:
    ret

; AL bit 1 selects inline attributes, bit 0 commits the cursor.
string:
    call cursor_slot
    push word [CURSOR+si]
    push ax
    push bx
    push cx
    push es
    call set_cursor
    pop es
    pop cx
    mov di,[bp]
    jcxz .end
.character:
    mov al,[es:di]
    inc di
    test byte rAX,2
    jz .single
    mov bl,[es:di]
    inc di
.single:
    push es
    pusha
    mov ah,9
    call print
    popa
    pop es
    loop .character
.end:
    pop bx
    pop ax
    pop dx
    test al,1
    jz set_cursor
    ret

; Walk the window in display order for up, reverse order for down. Compute
; the remaining height as a count so that scrolling down through row 0 ends.
scroll:
    cmp ch,[ROWS]
    ja .done
    cmp cl,[COLS]
    jae .done
    cmp dh,[ROWS]
    jbe .right
    mov dh,[ROWS]
.right:
    cmp dl,[COLS]
    jb .clip
    mov dl,[COLS]
    dec dl
.clip:
    sub dh,ch
    jb .done
    inc dh
    sub dl,cl
    jb .done
    inc dl
    test al,al
    jz .clear
    cmp al,dh
    jbe .lines
.clear:
    mov al,dh
.lines:
    push ax
    call framebuffer
    pop ax
    jc graphics_scroll
    ; DI points at the left edge, SI at the source. BX is the signed
    ; stride. Two passes copy the surviving lines then fill the exposed rows.
    push bp
    mov bp,bx
    mov bx,[COLS]
    shl bx,1
    cmp ah,7
    jne .up
    add ch,dh
    dec ch
    neg bx
.up:
    movzx si,cl
    shl si,1
    add di,si
    push ax
    mov al,ch
    mul byte [COLS]
    shl ax,1
    add di,ax
    pop ax
    sub dh,al
    movzx ax,al
    push ax
    multiply ax,bx
    mov si,di
    add si,ax
    test dh,dh
    jz .fill
.copy:
    push si
    push di
    movzx cx,dl
    es rep movsw
    pop di
    pop si
    add di,bx
    add si,bx
    dec dh
    jnz .copy
.fill:
    pop cx
    mov ax,bp
    mov al,32
.blank:
    push di
    push cx
    movzx cx,dl
    rep stosw
    pop cx
    pop di
    add di,bx
    loop .blank
    pop bp
.done:
    ret
