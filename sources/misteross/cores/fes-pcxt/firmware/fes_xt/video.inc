/* SPDX-License-Identifier: GPL-3.0-only */
/* XT CGA and MDA text services, including the original CGA mode registers. */
int10:
    push bp
    mov bp, sp
    push ax
    push bx
    push cx
    push dx
    push si
    push di
    push ds
    push es
    cld
    mov ax, BDA
    mov ds, ax
    mov ax, word ptr ss:[bp-2]
    cmp ah, 0
    je video_mode
    cmp ah, 1
    je video_cursor_shape
    cmp ah, 2
    je video_set_cursor
    cmp ah, 3
    je video_get_cursor
    cmp ah, 5
    je video_page
    cmp ah, 6
    je video_scroll_up
    cmp ah, 7
    je video_scroll_down
    cmp ah, 8
    je video_read_cell
    cmp ah, 9
    je video_write_cells
    cmp ah, 10
    je video_write_chars
    cmp ah, 0x0b
    je video_palette
    cmp ah, 0x0c
    je video_pixel
    cmp ah, 0x0d
    je video_pixel
    cmp ah, 0x0e
    je video_tty
    cmp ah, 0x0f
    je video_get_mode
video_exit:
    pop es
    pop ds
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop ax
    pop bp
    iret

video_mode:
    and al, 0x7f
    cmp al, 7
    ja video_exit
    mov byte ptr [0x49], al
    mov word ptr [0x4a], 80
    mov word ptr [0x4c], 0x1000
    mov word ptr [0x63], 0x3d4
    mov si, offset cga80
    mov bl, 0x29
    cmp al, 7
    jne 1f
    mov word ptr [0x63], 0x3b4
    mov si, offset mda80
    mov bl, 0x29
    jmp 4f
1:  cmp al, 2
    jae 2f
    mov word ptr [0x4a], 40
    mov word ptr [0x4c], 0x0800
    mov si, offset cga40
    mov bl, 0x28
    test al, 1
    jnz 4f
    or bl, 4
    jmp 4f
2:  cmp al, 4
    jae 8f
    test al, 1
    jnz 4f
    or bl, 4
    jmp 4f
8:
    mov word ptr [0x4c], 0x4000
    mov word ptr [0x4a], 40
    mov si, offset cga_graphics
    mov bl, 0x0a
    cmp al, 6
    jne 3f
    mov bl, 0x1a
    mov word ptr [0x4a], 80
3:  cmp al, 5
    jne 4f
    or bl, 4
4:  mov byte ptr [0x65], bl
    mov dx, word ptr [0x63]
    add dx, 4
    xor al, al
    out dx, al
    /* Program each register as separate I/O bytes on the 8088. */
    mov dx, word ptr [0x63]
    xor cx, cx
5:  mov al, cl
    out dx, al
    inc dx
    mov al, byte ptr cs:[si]
    inc si
    out dx, al
    dec dx
    inc cl
    cmp cl, 16
    jb 5b
    add dx, 4
    mov al, bl
    out dx, al
    cmp byte ptr [0x49], 7
    je 9f
    mov dx, 0x3d9
    mov al, 0x30 /* black border, high-intensity CGA palette 1 */
    cmp byte ptr [0x49], 6
    jne 10f
    mov al, 0x0f /* white foreground in 640x200 monochrome graphics */
10: out dx, al
    mov byte ptr [0x66], al
9:  mov word ptr [0x4e], 0
    mov byte ptr [0x62], 0
    mov word ptr [0x60], 0x0607
    cmp byte ptr [0x49], 7
    jne 6f
    mov word ptr [0x60], 0x0b0c
6:  push ds
    pop es
    mov di, 0x50
    xor ax, ax
    mov cx, 8
    rep stosw
    test byte ptr ss:[bp-2], 0x80
    jnz video_exit
    call video_segment
    xor di, di
    mov ax, 0x0720
    mov cx, 8192
    cmp byte ptr [0x49], 4
    jb 7f
    cmp byte ptr [0x49], 6
    ja 7f
    xor ax, ax
7:  rep stosw
    jmp video_exit

video_cursor_shape:
    mov word ptr [0x60], cx
    mov dx, word ptr [0x63]
    mov al, 10
    out dx, al
    inc dx
    mov al, ch
    out dx, al
    dec dx
    mov al, 11
    out dx, al
    inc dx
    mov al, cl
    out dx, al
    jmp video_exit
video_get_cursor:
    call video_cursor_index
    mov dx, word ptr [si]
    mov word ptr ss:[bp-8], dx
    mov cx, word ptr [0x60]
    mov word ptr ss:[bp-6], cx
    jmp video_exit
video_set_cursor:
    call video_cursor_index
    mov word ptr [si], dx
    cmp bh, byte ptr [0x62]
    jne video_exit
    call video_update_crtc
    jmp video_exit
video_page:
    and al, 7
    mov byte ptr [0x62], al
    mov bh, al
    xor ah, ah
    mul word ptr [0x4c]
    mov word ptr [0x4e], ax
    shr ax, 1
    mov bx, ax
    mov dx, word ptr [0x63]
    mov al, 12
    out dx, al
    inc dx
    mov al, bh
    out dx, al
    dec dx
    mov al, 13
    out dx, al
    inc dx
    mov al, bl
    out dx, al
    mov bh, byte ptr [0x62]
    call video_update_crtc
    jmp video_exit
video_get_mode:
    mov al, byte ptr [0x49]
    mov ah, byte ptr [0x4a]
    mov bh, byte ptr [0x62]
    mov word ptr ss:[bp-2], ax
    mov word ptr ss:[bp-4], bx
    jmp video_exit
video_palette:
    mov dx, 0x3d9
    cmp bh, 1
    je 1f
    and bl, 0x1f
    mov al, byte ptr [0x66]
    and al, 0xe0
    or al, bl
    jmp 2f
1:  mov al, byte ptr [0x66]
    and al, 0xdf
    test bl, 1
    jz 2f
    or al, 0x20
2:  out dx, al
    mov byte ptr [0x66], al
    jmp video_exit

/* CGA packed pixels: even lines start at B800:0000, odd at B800:2000.
 * Mode 4/5 is four 2-bit pixels per byte, mode 6 is eight 1-bit pixels. */
video_pixel:
    mov al, byte ptr [0x49]
    cmp al, 4
    jb video_exit
    cmp al, 6
    ja video_exit
    cmp dx, 200
    jae video_exit
    mov si, dx
    mov ax, dx
    shr ax, 1
    mov bx, 80
    mul bx
    mov di, ax
    test si, 1
    jz 1f
    add di, 0x2000
1:  mov ax, cx
    cmp byte ptr [0x49], 6
    je pixel_one_bit
    cmp ax, 320
    jae video_exit
    shr ax, 1
    shr ax, 1
    add di, ax
    and cl, 3
    shl cl, 1
    mov ch, 6
    mov bl, 3
    jmp pixel_shift
pixel_one_bit:
    cmp ax, 640
    jae video_exit
    shr ax, 1
    shr ax, 1
    shr ax, 1
    add di, ax
    and cl, 7
    mov ch, 7
    mov bl, 1
pixel_shift:
    sub ch, cl
    mov cl, ch
    call video_segment
    mov al, byte ptr es:[di]
    cmp byte ptr ss:[bp-1], 0x0d
    jne pixel_write
    shr al, cl
    and al, bl
    mov byte ptr ss:[bp-2], al
    jmp video_exit
pixel_write:
    mov bh, byte ptr ss:[bp-2]
    and bh, bl
    shl bh, cl
    shl bl, cl
    test byte ptr ss:[bp-2], 0x80
    jnz pixel_xor
    not bl
    and al, bl
    or al, bh
    jmp pixel_store
pixel_xor:
    xor al, bh
pixel_store:
    mov byte ptr es:[di], al
    jmp video_exit

/* ES selects the physical display. SI points at the requested page cursor. */
video_segment:
    push ax
    mov ax, 0xb800
    cmp word ptr [0x63], 0x3b4
    jne 1f
    mov ax, 0xb000
1:  mov es, ax
    pop ax
    ret
video_cursor_index:
    push ax
    mov al, bh
    and al, 7
    xor ah, ah
    shl ax, 1
    mov si, 0x50
    add si, ax
    pop ax
    ret
video_cell:
    call video_segment
    call video_cursor_index
    push ax
    push dx
    mov ax, word ptr [si]
    xor dx, dx
    mov dl, al
    mov al, ah
    xor ah, ah
    push dx
    mul word ptr [0x4a]
    pop dx
    add ax, dx
    shl ax, 1
    mov di, ax
    mov al, bh
    and al, 7
    xor ah, ah
    mul word ptr [0x4c]
    add di, ax
    pop dx
    pop ax
    ret
video_update_crtc:
    call video_cell
    push bx
    mov bx, di
    shr bx, 1
    mov dx, word ptr [0x63]
    mov al, 14
    out dx, al
    inc dx
    mov al, bh
    out dx, al
    dec dx
    mov al, 15
    out dx, al
    inc dx
    mov al, bl
    out dx, al
    pop bx
    ret
video_read_cell:
    call video_cell
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    ja 1f
    xor ax, ax
    jmp 2f
1:  mov ax, word ptr es:[di]
2:
    mov word ptr ss:[bp-2], ax
    jmp video_exit
video_write_cells:
    call video_cell
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    jbe video_graphics_chars
1:  mov ah, bl
    rep stosw
    jmp video_exit
video_write_chars:
    call video_cell
    cmp byte ptr [0x49], 4
    jb 3f
    cmp byte ptr [0x49], 6
    jbe video_graphics_chars
3:  jcxz 2f
1:  mov byte ptr es:[di], al
    add di, 2
    loop 1b
2:  jmp video_exit

video_graphics_chars:
    mov dx, word ptr [si]
    jcxz 2f
1:  call graphics_character
    inc dl
    cmp dl, byte ptr [0x4a]
    jb 3f
    xor dl, dl
    inc dh
    cmp dh, 25
    jae 2f
3:  loop 1b
2:  jmp video_exit

/* Teletype. Scroll the active page on the last line; preserve caller state. */
video_tty:
    call video_cell
    mov dx, word ptr [si]
    cmp al, 7
    je tty_bell
    cmp al, 8
    je tty_backspace
    cmp al, 13
    je tty_return
    cmp al, 10
    je tty_linefeed
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    ja 1f
    call graphics_character
    jmp 2f
1:  mov byte ptr es:[di], al
2:  inc dl
    cmp dl, byte ptr [0x4a]
    jb tty_finish
    xor dl, dl
    jmp tty_linefeed
tty_return:
    xor dl, dl
    jmp tty_finish
tty_backspace:
    test dl, dl
    jz tty_finish
    dec dl
    jmp tty_finish
tty_bell:
    in al, 0x61
    mov ah, al
    or al, 3
    out 0x61, al
    mov cx, 3000
1:  loop 1b
    mov al, ah
    out 0x61, al
    jmp video_exit
tty_linefeed:
    inc dh
    cmp dh, 25
    jb tty_finish
    dec dh
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    ja 1f
    call graphics_scroll
    jmp tty_finish
1:  push dx
    push si
    push bx
    mov bh, 7
    mov al, 1
    xor cx, cx
    mov dh, 24
    mov dl, byte ptr [0x4a]
    dec dl
    call scroll_up
    pop bx
    pop si
    pop dx
tty_finish:
    mov word ptr [si], dx
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    jbe video_exit
1:  cmp bh, byte ptr [0x62]
    jne video_exit
    call video_update_crtc
    jmp video_exit

/* Render the same public-domain CP437 8x8 glyphs wired into the CGA card.
 * BL is a colour (bit 7 is the BIOS XOR convention), DH/DL are row/column. */
graphics_character:
    push ax
    push bx
    push cx
    push dx
    push si
    push di
    push es
    xor ah, ah
    mov si, ax
    shl si, 1
    shl si, 1
    shl si, 1
    add si, offset graphics_font
    xor ax, ax
    mov al, dh
    push dx
    mov cx, 320
    mul cx
    pop dx
    mov di, ax
    xor dh, dh
    cmp byte ptr [0x49], 6
    je 1f
    shl dx, 1
1:  add di, dx
    call video_segment
    xor dh, dh
2:  mov al, byte ptr cs:[si]
    inc si
    cmp byte ptr [0x49], 6
    jne graphics_two_bits
    test bl, 1
    jnz 3f
    xor al, al
3:  test bl, 0x80
    jz 4f
    xor al, byte ptr es:[di]
4:  mov byte ptr es:[di], al
    jmp graphics_next_row
graphics_two_bits:
    push dx
    mov dl, al
    mov dh, bl
    and dh, 3
    mov cx, 2
5:  xor al, al
    mov ah, 4
6:  shl al, 1
    shl al, 1
    shl dl, 1
    jnc 7f
    or al, dh
7:  dec ah
    jnz 6b
    test bl, 0x80
    jz 8f
    xor al, byte ptr es:[di]
8:  mov byte ptr es:[di], al
    inc di
    loop 5b
    sub di, 2
    pop dx
graphics_next_row:
    test dh, 1
    jnz 9f
    add di, 0x2000
    jmp 10f
9:  sub di, 0x2000
    add di, 80
10: inc dh
    cmp dh, 8
    jb 2b
    pop es
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop ax
    ret

graphics_scroll:
    push ax
    push cx
    push dx
    push si
    push di
    push ds
    push es
    call video_segment
    push es
    pop ds
    xor di, di
    mov si, 320
    mov cx, 3840
    rep movsw
    xor ax, ax
    mov cx, 160
    rep stosw
    mov di, 0x2000
    mov si, 0x2140
    mov cx, 3840
    rep movsw
    mov cx, 160
    rep stosw
    pop es
    pop ds
    pop di
    pop si
    pop dx
    pop cx
    pop ax
    ret

/* AL lines, BH blank attribute, CH/CL upper left, DH/DL lower right.
 * Copy a row at a time so rectangular scroll never corrupts adjacent cells. */
video_scroll_up:
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    ja 1f
    /* The graphics teletype supports scrolling full lines. */
    test cx, cx
    jnz video_exit
    cmp dh, 24
    jne video_exit
    mov dl, byte ptr [0x4a]
    dec dl
    cmp dl, byte ptr ss:[bp-8]
    jne video_exit
    test al, al
    jnz 2f
    call video_segment
    xor di, di
    xor ax, ax
    mov cx, 8192
    rep stosw
    jmp video_exit
2:  xor ah, ah
    mov cx, ax
3:  call graphics_scroll
    loop 3b
    jmp video_exit
1:  call scroll_up
    jmp video_exit
video_scroll_down:
    cmp byte ptr [0x49], 4
    jb 1f
    cmp byte ptr [0x49], 6
    jbe video_exit
1:  call scroll_down
    jmp video_exit
scroll_up:
    clc
    jmp scroll
scroll_down:
    stc
scroll:
    pushf
    cmp ch, dh
    ja scroll_invalid
    cmp cl, dl
    ja scroll_invalid
    cmp dh, 25
    jae scroll_invalid
    cmp dl, byte ptr [0x4a]
    jae scroll_invalid
    popf
    /* Keep direction and arguments in a short stack frame. */
    push bp
    mov bp, sp
    pushf
    push ax
    push bx
    push cx
    push dx
    call video_segment
    mov al, byte ptr ss:[bp-4]
    mov ah, dh
    sub ah, ch
    inc ah
    cmp al, ah
    jb 1f
    mov al, ah
1:  test al, al
    jnz 2f
    mov al, ah
2:  mov byte ptr ss:[bp-4], al
    mov bl, dl
    sub bl, cl
    inc bl
    xor bh, bh
    push bx /* width in cells */
    mov dl, ch /* first destination row */
    test word ptr ss:[bp-2], 1
    jz scroll_row
    mov dl, dh
scroll_row:
    xor ax, ax
    mov al, dl
    push dx
    mul word ptr [0x4a]
    pop dx
    xor cx, cx
    mov cl, byte ptr ss:[bp-8] /* upper-left column */
    add ax, cx
    shl ax, 1
    add ax, word ptr [0x4e]
    mov di, ax
    mov al, dl
    test word ptr ss:[bp-2], 1
    jnz scroll_source_down
    add al, byte ptr ss:[bp-4]
    cmp al, byte ptr ss:[bp-10+1]
    ja scroll_blank
    jmp scroll_copy
scroll_source_down:
    sub al, byte ptr ss:[bp-4]
    jc scroll_blank
    cmp al, byte ptr ss:[bp-8+1]
    jb scroll_blank
scroll_copy:
    xor ah, ah
    push dx
    mul word ptr [0x4a]
    pop dx
    xor cx, cx
    mov cl, byte ptr ss:[bp-8]
    add ax, cx
    shl ax, 1
    add ax, word ptr [0x4e]
    mov si, ax
    mov cx, word ptr ss:[bp-12]
    push ds
    push es
    pop ds
    rep movsw
    pop ds
    jmp scroll_next
scroll_blank:
    mov ah, byte ptr ss:[bp-6+1]
    mov al, 0x20
    mov cx, word ptr ss:[bp-12]
    rep stosw
scroll_next:
    mov dh, byte ptr ss:[bp-10+1]
    test word ptr ss:[bp-2], 1
    jnz 3f
    cmp dl, dh
    je 4f
    inc dl
    jmp scroll_row
3:  cmp dl, byte ptr ss:[bp-8+1]
    je 4f
    dec dl
    jmp scroll_row
4:  mov sp, bp
    pop bp
    ret
scroll_invalid:
    popf
    ret

cga80: .byte 0x71,80,0x5a,0x0a,31,6,25,28,2,7,6,7,0,0,0,0
cga40: .byte 0x38,40,0x2d,0x0a,31,6,25,28,2,7,6,7,0,0,0,0
cga_graphics: .byte 56,40,45,10,127,6,100,112,2,1,0x20,7,0,0,0,0
mda80: .byte 97,80,82,15,25,6,25,25,2,13,11,12,0,0,0,0

/* The existing card font is public-domain; see THIRD-PARTY-NOTICES.md. */
graphics_font: .incbin "cga-font-8x8.bin"
