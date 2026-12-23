; SPDX-License-Identifier: GPL-3.0-only
; FES VGA, a 32 KiB ISA option ROM at C0000h. No writable ROM or shadow RAM.
bits 16
%ifdef FES_VGA_286
cpu 286
; Zero-extend a byte without MOVZX or changing the caller's flags.
%macro movzx 2
    %ifidni %1,ax
        mov al,%2
        mov ah,0
    %elifidni %1,bx
        mov bl,%2
        mov bh,0
    %elifidni %1,cx
        mov cl,%2
        mov ch,0
    %elifidni %1,dx
        mov dl,%2
        mov dh,0
    %else
        push ax
        mov al,%2
        mov ah,0
        mov %1,ax
        pop ax
    %endif
%endmacro
%else
cpu 386
%endif
; The 286 has a one-operand signed multiply, but not the 386's two-operand
; register or memory form. Preserve the implicit AX/DX registers as needed.
%macro multiply 2
%ifdef FES_VGA_286
    %ifidni %1,ax
        push dx
        imul word %2
        pop dx
    %elifidni %1,dx
        push ax
        mov ax,dx
        imul word %2
        mov dx,ax
        pop ax
    %else
        push ax
        push dx
        mov ax,%1
        imul word %2
        mov %1,ax
        pop dx
        pop ax
    %endif
%else
    imul %1,%2
%endif
%endmacro

org 0
    db 0x55,0xaa,64
    jmp install
%ifdef FES_VGA_286
    db 'FES VGA/286 1.00',0
%else
    db 'FES VGA BIOS 1.00',0
%endif
    times 0x1e-($-$$) db 0
    db 'IBM compatible VGA',0

%define MODE        0x49
%define COLS        0x4a
%define SIZE        0x4c
%define START       0x4e
%define CURSOR      0x50
%define SHAPE       0x60
%define PAGE        0x62
%define CRTC        0x63
%define ROWS        0x84
%define HEIGHT      0x85
%define CONTROL     0x87
%define SWITCH      0x88
%define FLAGS       0x89
%define DCC         0x8a
%ifndef FES_VGA_286
%define VBE_MODE    0xb0             ; private BDA word in the FES AT pair
%endif

install:
    pushf
    cli
    push ax
    push ds
    xor ax,ax
    mov ds,ax
    mov word [0x40],video
    mov [0x42],cs
    mov word [0x7c],font8+1024
    mov [0x7e],cs
    mov word [0x4a8],save_table
    mov [0x4aa],cs
    mov byte [0x48a],8
%ifdef FES_VGA_286
    ; An ISA VGA option ROM must leave the display initialized when the
    ; AT POST calls its entry point, even when the system BIOS never
    ; issues a separate mode set.
    mov ax,3
    int 0x10
%endif
    pop ds
    pop ax
    popf
    retf

%ifdef FES_VGA_286
; PUSHA saves the eight 16-bit registers on the 286.
%define rAX [bp-6]
%define rCX [bp-8]
%define rDX [bp-10]
%define rBX [bp-12]
%define rBH [bp-11]
%define rCH [bp-7]
%define rDH [bp-9]
%else
; Preserve the high register halves for DOS programs with 32-bit callers.
%define rAX [bp-8]
%define rCX [bp-12]
%define rDX [bp-16]
%define rBX [bp-20]
%define rBH [bp-19]
%define rCH [bp-11]
%define rDH [bp-15]
%endif
%define rES [bp-4]
video:
    push bp
    mov bp,sp
    push ds
    push es
%ifdef FES_VGA_286
    pusha
%else
    pushad
%endif
    push word 0x40
    pop ds
    cld
    call dispatch
%ifdef FES_VGA_286
    popa
%else
    popad
%endif
    pop es
    pop ds
    pop bp
    iret

dispatch:
%ifndef FES_VGA_286
    cmp ah,0x4f
    je vesa
%endif
    cmp ah,0x1c
    ja ignore
    movzx si,ah
    shl si,1
    jmp [cs:functions+si]
functions:
    dw set_mode,set_shape,set_cursor,get_cursor,ignore,select_page,scroll,scroll
    dw read_cell,write_cells,write_cells,background,pixel,pixel,teletype,get_mode
    dw palette,character_set,alternate,string,ignore,ignore,ignore,ignore
    dw ignore,ignore,combination,function_info,video_state
ignore:
    ret

; Register blocks. Miscellaneous output, S1 to S4, C0 to C18h, G5/G6,
; attribute mode control and horizontal panning. The palette is separate.
text80:
    db 0x67, 0,3,0,2
    db 0x5f,79,80,0x82,85,0x81,0xbf,0x1f,0,0x4f,13,14,0,0,0,0
    db 0x9c,0x8e,0x8f,40,0x1f,0x96,0xb9,0xa3,0xff
    db 0x10,0x0e,0x0c,8
text40:
    db 0x67, 8,3,0,2
    db 0x2d,39,40,0x90,43,0x80,0xbf,0x1f,0,0x4f,13,14,0,0,0,0
    db 0x9c,0x8e,0x8f,20,0x1f,0x96,0xb9,0xa3,0xff
    db 0x10,0x0e,0x0c,8
mono:
    db 0x66, 0,3,0,2
    db 0x5f,79,80,0x82,85,0x81,0xbf,0x1f,0,0x4f,13,14,0,0,0,0
    db 0x9c,0x8e,0x8f,40,0x1f,0x96,0xb9,0xa3,0xff
    db 0x10,0x0a,0x0e,8
planar480:
    db 0xe3, 1,15,0,6
    db 0x5f,79,80,0x82,84,0x80,0x0b,0x3e,0,0x40,0,0,0,0,0,0
    db 0xea,0x8c,0xdf,40,0,0xe7,4,0xe3,0xff
    db 0,5,1,0
planar350:
    db 0xa3, 1,15,0,6
    db 0x5f,79,80,0x82,84,0x80,0xbf,0x1f,0,0x40,0,0,0,0,0,0
    db 0x83,0x85,0x5d,40,0x0f,0x63,0xba,0xe3,0xff
    db 0,5,1,0
%macro lines200 4
    db 0x63, %1,%2,0,%3
%if %1 = 9
    db 0x2d,39,40,0x90,43,0x80
%else
    db 0x5f,79,80,0x82,84,0x80
%endif
    db 0xbf,0x1f,0,0x41,0,0,0,0,0,0,0x9c,0x8e,0x8f,%4
%endmacro
packed:
    lines200 1,15,14,40
    db 0x40,0x96,0xb9,0xa3,0xff
    db 0x40,5,0x41,0
planar320:
    lines200 9,15,6,20
    db 0,0x96,0xb9,0xe3,0xff
    db 0,5,1,0
planar640:
    lines200 1,15,6,40
    db 0,0x96,0xb9,0xe3,0xff
    db 0,5,1,0
cga4:
    lines200 9,3,2,20
    db 0,0x96,0xb9,0xa2,0xff
    db 0x30,0x0f,1,0
cga6:
    lines200 1,1,6,40
    db 0,0x96,0xb9,0xc2,0xff
    db 0,0x0d,1,0

; Word pointer, columns, last row, cell height, page bytes in units of 256.
modes:
%macro mode 5
    dw %1
    db %2,%3-1,%4,%5
%endmacro
    mode text40,40,25,16,8
    mode text40,40,25,16,8
    mode text80,80,25,16,16
    mode text80,80,25,16,16
    mode cga4,40,25,8,64
    mode cga4,40,25,8,64
    mode cga6,80,25,8,64
    mode mono,80,25,16,16
    times 5*6 db 0
    mode planar320,40,25,8,32
    mode planar640,80,25,8,64
    mode planar350,80,25,14,128
    mode planar350,80,25,14,128
    mode planar480,80,30,16,160
    mode planar480,80,30,16,160
    mode packed,40,25,8,250

lookup_mode:
    and al,0x7f
    cmp al,0x13
    ja .bad
    movzx si,al
    imul si,6
    add si,modes
    cmp word [cs:si],0
    je .bad
    clc
    ret
.bad:
    stc
    ret

set_mode:
    mov ah,al
    call lookup_mode
    jc ignore
    mov [MODE],al
%ifndef FES_VGA_286
    movzx bx,al
    mov [VBE_MODE],bx
%endif
    and ah,0x80
    or ah,0x60
    mov [CONTROL],ah
    movzx bx,byte [cs:si+2]
    mov [COLS],bx
    mov bl,[cs:si+3]
    mov [ROWS],bl
    mov bl,[cs:si+4]
    mov [HEIGHT],bx
    mov bh,[cs:si+5]
    xor bl,bl
    mov [SIZE],bx
    mov word [SHAPE],0x0d0e
    mov byte [PAGE],0
    mov word [CRTC],0x3d4
    mov word [0x65],0x0029
    cmp al,7
    jne .color
    mov byte [CRTC],0xb4
.color:
    push ds
    pop es
    xor ax,ax
    mov di,START
    mov cx,9
    rep stosw
    mov si,[cs:si]
%ifndef FES_VGA_286
    call disable_dispi
%endif
    call program_vga
    call rom_font
    xor ax,ax
    mov es,ax
    mov [es:0x10c],si
    mov [es:0x10e],cs
    call framebuffer
    jc .graphics
    test byte [CONTROL],0x80
    jnz .font
%ifdef FES_VGA_286
    mov ax,0x0720
    mov cx,16384
    rep stosw
%else
    mov eax,0x07200720
    mov cx,8192
    rep stosd
%endif
.font:
    push cs
    pop es
    mov bx,0x1000
    xor dx,dx
    mov cx,256
    call load_font
    jmp .done
.graphics:
    test byte [CONTROL],0x80
    jnz .done
    mov cx,16384
    cmp byte [MODE],0x0d
    jae .clear
    mov cx,4096
.clear:
%ifdef FES_VGA_286
    xor ax,ax
    shl cx,1
    rep stosw
%else
    xor eax,eax
    rep stosd
%endif
.done:
    mov byte rAX,0x20
    cmp byte [MODE],7
    jne .return
    mov byte rAX,0x30
.return:
    ret

; Select ES:DI for the current page. Carry marks a graphics mode.
framebuffer:
    mov di,[START]
    mov ax,0xb800
    cmp byte [MODE],4
    jb .text
    cmp byte [MODE],7
    jb .graphics
    jne .planar
    mov ax,0xb000
.text:
    mov es,ax
    clc
    ret
.planar:
    mov ax,0xa000
.graphics:
    mov es,ax
    stc
    ret

program_vga:
    mov dx,0x3c2
    cs lodsb
    out dx,al
    mov dx,0x3c4
    mov ax,0x0100
    out dx,ax
    mov al,1
.seq:
    mov ah,[cs:si]
    inc si
    out dx,ax
    inc al
    cmp al,5
    jb .seq
    mov ax,0x0300
    out dx,ax
    mov dx,[CRTC]
    mov ax,0x0011
    out dx,ax
    xor al,al
.crtc:
    mov ah,[cs:si]
    inc si
    out dx,ax
    inc al
    cmp al,25
    jb .crtc
    mov dx,0x3ce
    xor ax,ax
.gc:
    out dx,ax
    inc ax
    cmp al,5
    jb .gc
    mov ah,[cs:si]
    out dx,ax
    inc al
    mov ah,[cs:si+1]
    out dx,ax
    mov ax,0x0f07
    out dx,ax
    mov ax,0xff08
    out dx,ax
    call attr_begin
    mov di,ega_map
    cmp byte [MODE],0x13
    jne .map
    mov di,index_map
.map:
    xor bl,bl
.ac:
    mov al,bl
    mov ah,[cs:di]
    call attr_pair
    inc di
    inc bl
    cmp bl,16
    jb .ac
    mov al,16
    mov ah,[cs:si+2]
    call attr_pair
    mov ax,0x0011
    call attr_pair
    mov ax,0x0f12
    call attr_pair
    mov al,19
    mov ah,[cs:si+3]
    call attr_pair
    mov ax,0x0014
    call attr_pair
    call attr_end
    test byte [FLAGS],8
    jnz .done
    call default_dac
.done:
    ret

attr_begin:
    mov dx,[CRTC]
    add dx,6
    in al,dx
    mov dx,0x3c0
    ret
attr_pair:
    out dx,al
    mov al,ah
    out dx,al
    ret
attr_end:
    mov al,0x20
    out dx,al
    ret
default_dac:
    mov dx,0x3c6
    mov al,0xff
    out dx,al
    mov dx,0x3c8
    xor al,al
    out dx,al
    inc dx
    mov si,colors
    mov cx,768
    cmp byte [MODE],0x13
    jae .load
    mov si,ega_dac
    mov cx,192
.load:
    ; WfW's V86 I/O emulation assumes DS for REP OUTSB.
    push ds
    push cs
    pop ds
    rep outsb
    pop ds
    ret
ega_map:   db 0,1,2,3,4,5,20,7,56,57,58,59,60,61,62,63
index_map: db 0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15
ega_dac:
%assign k 0
%rep 64
    db ((k >> 2) & 1)*42 + ((k >> 5) & 1)*21
    db ((k >> 1) & 1)*42 + ((k >> 4) & 1)*21
    db (k & 1)*42 + ((k >> 3) & 1)*21
%assign k k+1
%endrep
colors:
    db 0,0,0, 0,0,42, 0,42,0, 0,42,42, 42,0,0, 42,0,42, 42,21,0, 42,42,42
    db 21,21,21, 21,21,63, 21,63,21, 21,63,63, 63,21,21, 63,21,63, 63,63,21, 63,63,63
%assign k 0
%rep 16
    db k*63/15,k*63/15,k*63/15
%assign k k+1
%endrep
%assign k 0
%rep 216
    db k/36*63/5,(k/6 % 6)*63/5,(k % 6)*63/5
%assign k k+1
%endrep
    times 24 db 0

rom_font:
    mov si,font16
    cmp byte [HEIGHT],16
    je .done
    mov si,font14
    cmp byte [HEIGHT],14
    je .done
    mov si,font8
.done:
    ret

; Copy ES:SI to font RAM. VGA allocates 32 scan lines per character.
load_font:
    test bh,bh
    jz .done
    cmp bh,32
    ja .done
    test cx,cx
    jz .done
    mov di,dx
    shl di,5
    mov dx,0x3c4
    mov ax,0x0402
    out dx,ax
    mov ax,0x0604
    out dx,ax
    mov dx,0x3ce
    mov ax,0x0204
    out dx,ax
    mov ax,0x0005
    out dx,ax
    mov ax,0x0406
    out dx,ax
    push ds
    push es
    pop ds
    push word 0xa000
    pop es
    mov al,bl
    and al,3
    shl ax,14
    add di,ax
    test bl,4
    jz .copy
    add di,8192
.copy:
    push cx
    movzx cx,bh
    mov dx,32
    sub dx,cx
    rep movsb
    add di,dx
    pop cx
    loop .copy
    pop ds
    mov dx,0x3c4
    mov ax,0x0302
    out dx,ax
    mov ax,0x0204
    out dx,ax
    mov dx,0x3ce
    mov ax,0x0004
    out dx,ax
    mov ax,0x1005
    out dx,ax
    mov ax,0x0e06
    cmp byte [MODE],7
    jne .restore
    mov ah,0x0a
.restore:
    out dx,ax
.done:
    ret

%include "console.inc"
%include "graphics.inc"
%include "vga_info.inc"
%include "vga_state.inc"
%include "vga_services.inc"
%ifndef FES_VGA_286
%include "vesa.inc"
%endif
font8:  incbin "font8.bin"
font14: incbin "font14.bin"
font16: incbin "font16.bin"
    times 32767-($-$$) db 0xff
    db 0
