; SPDX-License-Identifier: GPL-3.0-only
; INT 10h AH=1Ch and VBE 4F04h share the buffer format. All sections are
; optional and a whole number of 64-byte blocks. No framebuffer copy.
video_state:
    cmp al,2
    ja .end
    and cx,7
    call state_io
    mov byte rAX,0x1c
.end:
    ret

; AL 0 = size in BX, 1 = save, 2 = restore. ES:BX points at the buffer.
state_io:
    mov di,bx
    mov dl,al
    xor bx,bx
    test cx,1
    jz .bios
    test dl,dl
    jz .regs_size
    pusha
    call registers
    popa
.regs_size:
    inc bx
    add di,64
.bios:
    test cx,2
    jz .extended
    test dl,dl
    jz .bios_size
    pusha
    call bda_state
    popa
.bios_size:
    inc bx
    add di,64
.extended:
%ifndef FES_VGA_286
    ; Set the DAC depth before restoring the RGB values.
    test cx,8
    jz .colors
    test dl,dl
    jz .vbe_size
    pusha
    call dispi_state
    popa
.vbe_size:
    inc bx
    add di,64
%endif
.colors:
    test cx,4
    jz .result
    add bx,13
    test dl,dl
    jz .result
    mov al,dl
    mov dx,0x3c6
    cmp al,2
    je .restore
    in al,dx
    stosb
    inc dx
    xor al,al
    out dx,al
    mov dx,0x3c9
    mov cx,768
    rep insb
    ret
.restore:
    mov al,[es:di]
    out dx,al
    mov dx,0x3c8
    xor al,al
    out dx,al
    inc dx
    push ds
    push es
    pop ds
    mov si,di
    inc si
    mov cx,768
    rep outsb
    pop ds
    ret
.result:
    test dl,dl
    jnz .done
    mov rBX,bx
.done:
    ret

; The BDA is non-contiguous. Include both graphics font vectors.
bda_state:
    mov si,MODE
    mov cx,30
    call .transfer
    mov si,ROWS
    mov cx,7
    call .transfer
%ifndef FES_VGA_286
    mov si,VBE_MODE
    mov cx,2
    call .transfer
%endif
    push ds
    xor ax,ax
    mov ds,ax
    mov si,0x7c
    mov cx,4
    call .transfer
    mov si,0x10c
    mov cx,4
    call .transfer
    pop ds
    ret
.transfer:
    cmp dl,1
    jne .back
    rep movsb
    ret
.back:
    mov al,[es:di]
    mov [si],al
    inc si
    inc di
    loop .back
    ret

; Misc, sequencer, CRT controller, graphics controller and attributes
; occupy 61 bytes. Read the correct status port for the saved CRT base.
registers:
    mov bh,dl
    cmp bh,1
    jne .restore
    mov dx,0x3cc
    in al,dx
    stosb
    jmp .base
.restore:
    mov dx,0x3c2
    mov al,[es:di]
    inc di
    out dx,al
.base:
    mov si,0x3d4
    test al,1
    jnz .color
    mov si,0x3b4
.color:
    mov dx,0x3c4
    mov cx,5
    call .indexed
    mov dx,si
    cmp bh,2
    jne .crt
    mov ax,0x0011
    out dx,ax
.crt:
    mov cx,25
    call .indexed
    mov dx,0x3ce
    mov cx,9
    call .indexed
    xor bl,bl
.attr:
    mov dx,si
    add dx,6
    in al,dx
    mov dx,0x3c0
    mov al,bl
    cmp bh,1
    jne .write_attr
    call attr_read
    stosb
    jmp .next
.write_attr:
    mov ah,[es:di]
    inc di
    call attr_pair
.next:
    inc bl
    cmp bl,21
    jb .attr
    mov dx,si
    add dx,6
    in al,dx
    mov dx,0x3c0
    jmp attr_end
.indexed:
    xor bl,bl
.reg:
    mov al,bl
    cmp bh,1
    jne .write
    out dx,al
    inc dx
    in al,dx
    dec dx
    stosb
    jmp .again
.write:
    mov ah,[es:di]
    inc di
    out dx,ax
.again:
    inc bl
    loop .reg
    ret
