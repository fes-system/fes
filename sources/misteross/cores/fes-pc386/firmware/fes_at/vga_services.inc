; SPDX-License-Identifier: GPL-3.0-only
; AX=10xx. Load/read VGA attributes and 6-bit RGB triples. Windows runs
; some of this code with trapped I/O in V86 mode. Keep strings on DS:SI.
background:
    test bh,bh
    jnz .done
    mov bh,bl
    mov bl,0x11
    jmp attr_write
.done:
    ret

palette:
    cmp al,0
    je attr_write
    cmp al,1
    je .border
    cmp al,2
    je .map
    cmp al,3
    je .blink
    cmp al,7
    je .read
    cmp al,8
    je .read_border
    cmp al,9
    je .read_map
    cmp al,0x10
    je dac_one
    cmp al,0x12
    je dac_block
    cmp al,0x15
    je dac_read
    cmp al,0x17
    je dac_read_block
    mov dx,0x3c6
    cmp al,0x18
    je .write_mask
    cmp al,0x19
    jne .done
    in al,dx
    mov byte rBX,al
.done:
    ret
.write_mask:
    mov al,bl
    out dx,al
    ret
.border:
    mov bl,0x11
    jmp attr_write
.blink:
    call attr_begin
    mov al,0x10
    call attr_read
    and al,0xf7
    and bl,1
    shl bl,3
    or al,bl
    mov bh,al
    mov bl,0x10
    jmp attr_write
.map:
    mov si,dx
    call attr_begin
    xor bl,bl
.next:
    mov al,bl
    mov ah,[es:si]
    call attr_pair
    inc si
    inc bl
    cmp bl,16
    jb .next
    mov al,17
    mov ah,[es:si]
    call attr_pair
    jmp attr_end
.read_border:
    mov bl,17
.read:
    call attr_begin
    mov al,bl
    call attr_read
    mov [bp-19],al
    call attr_begin
    jmp attr_end
.read_map:
    mov di,dx
    xor bl,bl
.next_read:
    call attr_begin
    mov al,bl
    call attr_read
    stosb
    inc bl
    cmp bl,16
    jb .next_read
    call attr_begin
    mov al,17
    call attr_read
    stosb
    call attr_begin
    jmp attr_end
attr_read:
    out dx,al
    inc dx
    in al,dx
    ret
attr_write:
    call attr_begin
    mov ax,bx
    call attr_pair
    jmp attr_end
dac_one:
    mov si,dx
    mov dx,0x3c8
    mov al,bl
    out dx,al
    inc dx
    mov ax,si
    mov al,ah
    out dx,al
    mov al,ch
    out dx,al
    mov al,cl
    out dx,al
    ret
dac_read:
    mov dx,0x3c7
    mov al,bl
    out dx,al
    mov dx,0x3c9
    in al,dx
    mov [bp-15],al
    in al,dx
    mov [bp-11],al
    in al,dx
    mov byte rCX,al
    ret
dac_block:
    mov si,dx
    push es
    pop ds
    mov dx,0x3c8
    mov al,bl
    out dx,al
    inc dx
    imul cx,3
    rep outsb
    ret
dac_read_block:
    mov di,dx
    mov dx,0x3c7
    mov al,bl
    out dx,al
    mov dx,0x3c9
    imul cx,3
    rep insb
    ret
