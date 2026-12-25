; SPDX-License-Identifier: GPL-3.0-only
; VBE 2.0 real mode services for pc386_dispi. Word I/O on the index/data
; pair is essential. The board decodes the linear aperture at 62 MiB.
%define LFB 0x03e00000
%define BLOCKS 32
%define rDI [bp-36]                 ; low 16 bits of saved EDI in vga.asm pushad frame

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
    cmp si,10
    ja vbe_fail
    read_reg 0
    sub ax,0xb0c0
    cmp ax,5
    ja vbe_fail
    shl si,1
    jmp [cs:services+si]
services:
    dw controller,mode_info,vbe_set,vbe_get,vbe_state,bank,pitch,display_start,dac_width,vbe_palette,pm_interface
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
numbers: dw 0x100,0x101,0x103,0x150,0x151,0x10d,0x110,0x113,0x152,0x154,0x10e,0x111,0x114,0x153,0x155,0xffff
; X, Y, BPP, bytes/pixel, character height, extra complete pages (8 bytes/entry).
geometry:
%macro display 4
    dw %1,%2
    db %3,((%3+7)/8),%4,(BLOCKS*65536)/(%1*%2*((%3+7)/8))-1
%endmacro
    display 640,400,8,16
    display 640,480,8,16
    display 800,600,8,16
    display 320,200,8,8
    display 320,240,8,8
    display 320,200,15,8
    display 640,480,15,16
    display 800,600,15,16
    display 320,240,15,8
    display 640,400,15,16
    display 320,200,16,8
    display 640,480,16,16
    display 800,600,16,16
    display 320,240,16,8
    display 640,400,16,16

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
    shl si,2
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
    mov [es:di+18],ax
    cmp byte [cs:si+5],2
    jne .pitch_ok
    shl ax,1
.pitch_ok:
    mov [es:di+16],ax
    mov ax,[cs:si+2]
    mov [es:di+20],ax
    mov byte [es:di+22],8
    mov al,[cs:si+6]
    mov [es:di+23],al
    mov byte [es:di+24],1            ; 1 plane
    mov al,[cs:si+4]
    mov [es:di+25],al                ; bpp
    mov byte [es:di+26],1            ; 1 bank
    mov byte [es:di+27],4            ; packed pixel (8 bpp)
    cmp al,8
    je .model_ok
    mov byte [es:di+27],6            ; direct color (15/16 bpp)
.model_ok:
    mov byte [es:di+28],64
    mov al,[cs:si+7]
    mov [es:di+29],al
    mov byte [es:di+30],1
    mov al,[cs:si+4]
    cmp al,15
    je .mask15
    cmp al,16
    jne .mask_done
    mov word [es:di+31],0x0b05       ; Red:   5 @ 11
    mov word [es:di+33],0x0506       ; Green: 6 @ 5
    mov word [es:di+35],0x0005       ; Blue:  5 @ 0
    mov word [es:di+37],0x0000       ; Rsvd:  0 @ 0
    jmp .mask_done
.mask15:
    mov word [es:di+31],0x0a05       ; Red:   5 @ 10
    mov word [es:di+33],0x0505       ; Green: 5 @ 5
    mov word [es:di+35],0x0005       ; Blue:  5 @ 0
    mov word [es:di+37],0x0f01       ; Rsvd:  1 @ 15
.mask_done:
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
    movzx cx,byte [cs:si+6]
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
    movzx bx,byte [cs:si+4]
    mov ax,3
    call dispi_write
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
    read_reg 3
    xor si,si                        ; SI = log2(bytes_per_pixel): 0 for 8 bpp, 1 for 15/16 bpp
    cmp ax,8
    je .pitch_shift_ok
    inc si
.pitch_shift_ok:
    cmp bl,3
    je .maximum
    cmp bl,1
    je .get
    test bl,0xfd                     ; set pixels (0) or bytes (2)
    jnz vbe_fail
    cmp bl,2
    jne .pitch_px
    test si,si
    jz .pitch_px
    movzx eax,cx
    inc eax
    shr eax,1
    cmp eax,0xffff
    ja vbe_fail
    mov cx,ax
.pitch_px:
    read_reg 1
    cmp cx,ax
    jb vbe_fail
    read_reg 2
    movzx eax,ax
    movzx edx,cx
    mul edx
    push cx
    mov cx,si
    shl eax,cl
    pop cx
    cmp eax,BLOCKS*65536
    ja vbe_fail
    write_reg 6,cx
.get:
    read_reg 7
    mov rDX,ax
    read_reg 6
.width:
    mov rCX,ax
    push cx
    mov cx,si
    shl ax,cl
    pop cx
    mov rBX,ax
    jmp vbe_ok
.maximum:
    read_reg 2
    mov rDX,ax
    movzx ecx,ax
    mov eax,BLOCKS*65536
    push cx
    mov cx,si
    shr eax,cl
    pop cx
    xor edx,edx
    div ecx
    cmp eax,0xffff
    jbe .width
    mov ax,0xffff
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
    read_reg 3
    cmp ax,8
    jne vbe_fail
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

; VBE 2.0 4F0Ah protected mode interface. The returned block is self-contained
; and position-independent so callers (such as SciTech UVBELib) may copy it
; into RAM and invoke the 32-bit routines directly.
pm_interface:
    test bl,bl
    jnz vbe_fail
    mov rES,cs
    mov word rDI,pm_table
    mov word rCX,pm_end-pm_table
    jmp vbe_ok

pm_table:
    dw pm_set_window-pm_table
    dw pm_set_display_start-pm_table
    dw pm_set_palette_data-pm_table
    dw pm_ports-pm_table

bits 32
; Straight-line 32-bit stub with no 0xC3 byte before the final ret: callers
; such as UVBELib scan from this entry point for the first 0xC3 to determine
; its byte length for inline copying. Window A only, 64 KiB bank granularity.
pm_set_window:
    test bx,bx
    jnz .done
    cmp dx,BLOCKS
    jae .done
    push edx
    push eax
    mov eax,edx
    mov dx,0x1ce
    push eax
    mov ax,5
    out dx,ax
    inc edx
    pop eax
    out dx,ax
    pop eax
    pop edx
.done:
    ret

pm_set_display_start:
    test bl,0x7f
    jnz .fail
    push ebx
    push ecx
    push edx
    push esi
    push edi
    movzx eax,dx
    shl eax,16
    mov ax,cx
    shl eax,2                       ; 32-bit units -> byte offset
    mov esi,eax
    mov dx,0x1ce
    mov ax,3                        ; DISPI BPP
    out dx,ax
    inc edx
    in ax,dx
    cmp ax,8
    jbe .bpp_ok
    shr esi,1                       ; 15/16 bpp -> pixel offset
.bpp_ok:
    mov dx,0x1ce
    mov ax,6                        ; DISPI virtual width (pixels)
    out dx,ax
    inc edx
    in ax,dx
    movzx ecx,ax
    test ecx,ecx
    jnz .div_ok
    xor eax,eax
    xor edx,edx
    jmp .have_xy
.div_ok:
    mov eax,esi
    xor edx,edx
    div ecx                         ; eax = Y, edx = X
.have_xy:
    mov esi,edx
    mov edi,eax
    test bl,0x80
    jz .no_wait
    mov dx,0x3da
    mov ecx,0x10000
.wait:
    in al,dx
    test al,8
    loopz .wait
.no_wait:
    mov dx,0x1ce
    mov ax,8                        ; DISPI X_OFFSET
    out dx,ax
    inc edx
    mov ax,si
    out dx,ax
    mov dx,0x1ce
    mov ax,9                        ; DISPI Y_OFFSET
    out dx,ax
    inc edx
    mov ax,di
    out dx,ax
    pop edi
    pop esi
    pop edx
    pop ecx
    pop ebx
    mov ax,0x004f
    ret
.fail:
    mov ax,0x014f
    ret

pm_set_palette_data:
    test bl,0x7f
    jnz .fail
    push ebx
    push ecx
    push edx
    push edi
    movzx ecx,cx
    movzx eax,dx
    add eax,ecx
    cmp eax,256
    ja .bad_range
    test ecx,ecx
    jz .ok
    test bl,0x80
    jz .no_wait
    push edx
    push ecx
    mov dx,0x3da
    mov ecx,0x10000
.wait:
    in al,dx
    test al,8
    loopz .wait
    pop ecx
    pop edx
.no_wait:
    mov al,dl
    mov dx,0x3c8
    out dx,al
    inc edx
.loop:
    mov al,[es:edi+2]
    out dx,al
    mov al,[es:edi+1]
    out dx,al
    mov al,[es:edi]
    out dx,al
    add edi,4
    loop .loop
.ok:
    pop edi
    pop edx
    pop ecx
    pop ebx
    mov ax,0x004f
    ret
.bad_range:
    pop edi
    pop edx
    pop ecx
    pop ebx
.fail:
    mov ax,0x014f
    ret

pm_ports:
    dw 0x01ce,0x01cf,0x01d0,0x03c8,0x03c9,0x03da,0xffff,0xffff
pm_end:
bits 16
