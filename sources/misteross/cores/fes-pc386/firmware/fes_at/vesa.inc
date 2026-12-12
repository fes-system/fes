; SPDX-License-Identifier: GPL-3.0-only
; VBE 2.0 real mode services for pc386_dispi. Word I/O on the index/data
; pair is essential. The board decodes the linear aperture at 62 MiB.
%define LFB 0x03e00000
%define BLOCKS 32

dispi_read:
    push dx
    mov dx,0x1ce
    out dx,ax
    inc dx
    in ax,dx
    pop dx
    ret

disable_dispi:
    xor bx,bx
    mov ax,4
dispi_write:
    push dx
    mov dx,0x1ce
    out dx,ax
    inc dx
    mov ax,bx
    out dx,ax
    pop dx
    ret

%macro read_reg 1
    mov ax,%1
    call dispi_read
%endmacro
%macro write_reg 2
    mov bx,%2
    mov ax,%1
    call dispi_write
%endmacro

vesa:
    movzx si,al
    cmp si,9
    ja vbe_fail
    read_reg 0
    sub ax,0xb0c0
    cmp ax,5
    ja vbe_fail
    shl si,1
    jmp [cs:services+si]
services:
    dw controller,mode_info,vbe_set,vbe_get,vbe_state,bank,pitch,display_start,dac_width,vbe_palette
vbe_fail:
    mov word rAX,0x014f
    ret
vbe_ok:
    mov word rAX,0x004f
    ret

controller:
    mov cx,128
    cmp dword [es:di],'VBE2'
    jne .clear
    mov cx,256
.clear:
    push di
    xor ax,ax
    rep stosw
    pop di
    mov si,controller_data
    mov cx,controller_end-controller_data
    cs rep movsb
    jmp vbe_ok

controller_data:
    db 'VESA'
    dw 0x0200,oem,0xc000
    dd 1                            ; DAC width is switchable
    dw numbers,0xc000,BLOCKS,0x0100
    dw vendor,0xc000,product,0xc000,version,0xc000
controller_end:
oem:     db 'FES Super VGA 1.00',0
vendor:  db 'FES Project',0
product: db 'FES VGA 2 MiB',0
version: db '1.00',0
numbers: dw 0x100,0x101,0x103,0x150,0x151,0xffff
; X, Y, extra complete pages, character height.
geometry:
%macro display 3
    dw %1,%2
    db (BLOCKS*65536)/(%1*%2)-1,%3
%endmacro
    display 640,400,16
    display 640,480,16
    display 800,600,16
    display 320,200,8
    display 320,240,8

find_mode:
    and ax,0x3fff
    xor si,si
.loop:
    cmp ax,[cs:numbers+si]
    je .match
    add si,2
    cmp word [cs:numbers+si],0xffff
    jne .loop
    stc
    ret
.match:
    imul si,3
    add si,geometry
    clc
    ret

; The ISA preview's larger VGA has a different physical map. Offer the
; linear window only on the FES 2 MiB device. Both use 64 KiB banks.
mode_info:
    mov ax,cx
    call find_mode
    jc vbe_fail
    push di
    mov cx,128
    xor ax,ax
    rep stosw
    pop di
    mov word [es:di],0x001b          ; supported, mode info, colour, graphics
    read_reg 10
    cmp ax,BLOCKS
    jne .banked
    or byte [es:di],0x80
    mov dword [es:di+40],LFB
.banked:
    mov byte [es:di+2],7
    mov word [es:di+4],64
    mov word [es:di+6],64
    mov word [es:di+8],0xa000
    mov word [es:di+12],bank_far
    mov [es:di+14],cs
    mov ax,[cs:si]
    mov [es:di+16],ax
    mov [es:di+18],ax
    mov ax,[cs:si+2]
    mov [es:di+20],ax
    mov byte [es:di+22],8
    mov al,[cs:si+5]
    mov [es:di+23],al
    mov dword [es:di+24],0x04010801  ; 1 plane, 8bpp, 1 bank, packed
    mov byte [es:di+28],64
    mov al,[cs:si+4]
    mov [es:di+29],al
    mov byte [es:di+30],1
    jmp vbe_ok

vbe_set:
    mov ax,bx
    and ax,0x3fff
    cmp ax,0x80
    jae .extended
    call lookup_mode
    jc vbe_fail
    test bx,0x8000
    jz .legacy
    or al,0x80
.legacy:
    call set_mode
    jmp vbe_ok
.extended:
    call find_mode
    jc vbe_fail
    test bx,0x4000
    jz .checked
    read_reg 10
    cmp ax,BLOCKS
    jne vbe_fail
.checked:
    mov [VBE_MODE],bx
    mov byte [MODE],0x7f
    mov ax,[cs:si]
    shr ax,3
    mov [COLS],ax
    movzx cx,byte [cs:si+5]
    mov [HEIGHT],cx
    mov ax,[cs:si+2]
    xor dx,dx
    div cx
    dec ax
    mov [ROWS],al
    mov byte [PAGE],0
    mov word [START],0
    mov word [CURSOR],0
    call disable_dispi
    write_reg 1,[cs:si]
    write_reg 2,[cs:si+2]
    write_reg 3,8
    mov bx,[VBE_MODE]
    shr bx,8
    and bx,0xc0                      ; linear and no-clear
    or bl,1
    mov ax,4
    call dispi_write
    write_reg 5,0
    write_reg 6,[cs:si]
    call default_dac
    jmp vbe_ok
vbe_get:
    mov ax,[VBE_MODE]
    mov rBX,ax
    jmp vbe_ok

bank_far:
    mov ax,0x4f05
    int 0x10
    retf
bank:
    test bl,bl
    jnz vbe_fail
    cmp bh,1
    je .get
    test bh,bh
    jnz vbe_fail
    cmp dx,BLOCKS
    jae vbe_fail
    write_reg 5,dx
    jmp vbe_ok
.get:
    read_reg 5
    mov rDX,ax
    jmp vbe_ok

pitch:
    cmp bl,3
    je .maximum
    cmp bl,1
    je .get
    test bl,0xfd                     ; set pixels or bytes
    jnz vbe_fail
    read_reg 1
    cmp cx,ax
    jb vbe_fail
    read_reg 2
    mul cx
    cmp dx,BLOCKS
    ja vbe_fail
    jb .set
    test ax,ax
    jnz vbe_fail
.set:
    write_reg 6,cx
.get:
    read_reg 7
    mov rDX,ax
    read_reg 6
.width:
    mov rBX,ax
    mov rCX,ax
    jmp vbe_ok
.maximum:
    read_reg 2
    mov rDX,ax
    mov cx,ax
    mov dx,BLOCKS
    xor ax,ax
    div cx
    jmp .width

display_start:
    cmp bl,1
    je .get
    test bl,0x7f
    jnz vbe_fail
    read_reg 6
    mov si,ax
    read_reg 1
    add ax,cx
    jc vbe_fail
    cmp ax,si
    ja vbe_fail
    read_reg 7
    mov si,ax
    read_reg 2
    add ax,dx
    jc vbe_fail
    cmp ax,si
    ja vbe_fail
    call retrace
    write_reg 8,cx
    write_reg 9,dx
    jmp vbe_ok
.get:
    read_reg 8
    mov rCX,ax
    read_reg 9
    mov rDX,ax
    mov byte [bp-19],0
    jmp vbe_ok

; BL bit 7 requests synchronization. Do not deadlock on a stopped raster.
retrace:
    test bl,0x80
    jz .done
    push dx
    push cx
    mov dx,0x3da
    xor cx,cx
.wait:
    in al,dx
    test al,8
    loopz .wait
    pop cx
    pop dx
.done:
    ret

dac_width:
    read_reg 4
    cmp bl,1
    je .get
    test bl,bl
    jnz vbe_fail
    and al,0xdf
    cmp bh,6
    je .set
    cmp bh,8
    jne vbe_fail
    or al,0x20
.set:
    write_reg 4,ax
.get:
    mov byte [bp-19],6
    test al,0x20
    jz vbe_ok
    mov byte [bp-19],8
    jmp vbe_ok

vbe_palette:
    mov ax,cx
    add ax,dx
    jc vbe_fail
    cmp ax,256
    ja vbe_fail
    test cx,cx
    jz vbe_ok
    cmp bl,1
    je .read
    test bl,0x7f
    jnz vbe_fail
    call retrace
    mov al,dl
    mov dx,0x3c8
    out dx,al
    inc dx
.write:
    mov al,[es:di+2]
    out dx,al
    mov al,[es:di+1]
    out dx,al
    mov al,[es:di]
    out dx,al
    add di,4
    loop .write
    jmp vbe_ok
.read:
    mov al,dl
    mov dx,0x3c7
    out dx,al
    mov dx,0x3c9
.next:
    in al,dx
    mov [es:di+2],al
    in al,dx
    mov [es:di+1],al
    in al,dx
    mov [es:di],al
    mov byte [es:di+3],0
    add di,4
    loop .next
    jmp vbe_ok

; DISPI state is an additional 64-byte block after the selected VGA state.
; Restore X/Y/BPP while disabled, then enable with preserve-memory, followed
; by the pitch, bank and offsets (reset by a rising ENABLE).
vbe_state:
    cmp dl,2
    ja vbe_fail
    test cx,0xfff0
    jnz vbe_fail
    mov al,dl
    call state_io
    jmp vbe_ok

dispi_state:
    cmp dl,1
    jne .restore
    mov si,1
.save:
    mov ax,si
    call dispi_read
    stosw
    inc si
    cmp si,10
    jb .save
    mov ax,[VBE_MODE]
    stosw
    ret
.restore:
    call disable_dispi
    write_reg 1,[es:di]
    write_reg 2,[es:di+2]
    write_reg 3,[es:di+4]
    mov bx,[es:di+6]
    or bl,0x80
    mov ax,4
    call dispi_write
    write_reg 5,[es:di+8]
    write_reg 6,[es:di+10]
    write_reg 8,[es:di+14]
    write_reg 9,[es:di+16]
    mov ax,[es:di+18]
    mov [VBE_MODE],ax
    ret
