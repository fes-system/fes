; SPDX-License-Identifier: MIT
; pc386 VBE test disk (docs/pc386-machine-design.md, "VBE"; #2217): the VGA
; BIOS's VBE functions and the DISPI registers on a machine built with VBE.
; scripts/sim_fes_pc386.py --suite vbe assembles it with NASM into a disk
; image; machine_tb (built with VBE) boots it, records the VGA trace and writes
; a frame at every SNAP marker; the trace replay checks it against Bochs's VGA
; with DISPI.
;
; Checks the program makes itself go to port E9h as "CHECK <name> ok" or
; "FAIL <name>"; each picture is announced as "SNAP <name>" and held for
; HOLD_FRAMES vertical retraces. "DONE" ends the run.
;
;   vbe-info      (a check) 4F00h: VESA 2.0, 32 x 64 KiB, modes 101h and 103h
;                 listed and 105h (1024 x 768) not; 4F01h on 103h: LFB at
;                 03E00000h, a 64 KiB window at A000h
;   vbe-caps      (a check) DISPI's capabilities: 800 x 600 x 8; unsupported
;                 BPP writes leave 8 read back; 4F02h refuses 105h and leaves DISPI off
;   vbe-banked    mode 101h (640 x 480) through 4F05h windows: five banks of
;                 dword writes, then reads back
;   vbe-lfb       mode 4103h (800 x 600, linear): dword and byte writes through
;                 the LFB from unreal mode, then reads back
;   vbe-dac8      4F08h: an 8-bit DAC, a full-range palette
;   vbe-flip      4F07h: the display start at line 600, a second page
;   vbe-320       mode 4150h (320 x 200, linear): doubled pixels and lines
;   vbe-400       640 x 400 (Powerslave's) programmed on DISPI directly: 32 KiB
;                 granularity, separate write and read banks
;   vbe-virtual   VIRT WIDTH 1024, X and Y OFFSET: a 1024-byte pitch
;   vbe-state     (a check) 4F04h saves the DISPI state and restores VIRT
;                 WIDTH and both offsets, keeping VRAM
;   vbe-15bpp     mode 4110h (640 x 480, 15 bpp 5:5:5 linear)
;   vbe-16bpp     mode 4114h (800 x 600, 16 bpp 5:6:5 linear, page flip to y=600)
;   final         mode 03h with "DONE": the BIOS turns DISPI off

bits 16
cpu 386

PROGRAM_SECTORS equ 32
HOLD_FRAMES       equ 8
BLINK_HOLD_FRAMES equ 26
DEBUG_PORT      equ 0xe9
LFB             equ 0x03e00000
DISPI_INDEX     equ 0x1ce
DISPI_DATA      equ 0x1cf

section boot start=0 vstart=0x7c00
boot:
    cli
    xor ax, ax
    mov ds, ax
    mov ss, ax
    mov sp, 0x7c00
    sti
    mov ax, 0x1000
    mov es, ax
    xor bx, bx
    mov ax, 0x0200 | PROGRAM_SECTORS
    mov cx, 0x0002
    xor dh, dh
    int 0x13
    jc .fail
    jmp 0x1000:0
.fail:
    hlt
    jmp .fail
    times 510 - ($ - $$) db 0
    dw 0xaa55

section program start=512 vstart=0 align=1
program:
    mov ax, cs
    mov ds, ax
    mov ss, ax
    mov sp, 0xfffe
    cld

; ---- 4F00h and 4F01h ------------------------------------------------------------
    push ds
    pop es
    mov di, info
    mov dword [di], 'VBE2'
    mov ax, 0x4f00
    int 0x10
    mov si, name_info
    cmp ax, 0x004f
    jne .info_fail
    cmp dword [info], 'VESA'
    jne .info_fail
    cmp word [info + 4], 0x0200
    jne .info_fail
    cmp word [info + 18], 32            ; total memory, 64 KiB blocks
    jne .info_fail
    ; The mode list (a far pointer at 14) holds 101h, 103h, 110h, 111h, 113h, 114h, not 105h.
    xor bx, bx
    push ds
    lds si, [info + 14]
.list:
    lodsw
    cmp ax, 0xffff
    je .listed
    cmp ax, 0x0101
    jne .not_101
    or bl, 0x01
.not_101:
    cmp ax, 0x0103
    jne .not_103
    or bl, 0x02
.not_103:
    cmp ax, 0x0110
    jne .not_110
    or bl, 0x04
.not_110:
    cmp ax, 0x0111
    jne .not_111
    or bl, 0x08
.not_111:
    cmp ax, 0x0113
    jne .not_113
    or bl, 0x10
.not_113:
    cmp ax, 0x0114
    jne .not_114
    or bl, 0x20
.not_114:
    cmp ax, 0x0105
    jne .list
    or bl, 0x40
    jmp .list
.listed:
    pop ds
    mov si, name_info
    cmp bl, 0x3f
    jne .info_fail
    mov di, mode_info
    mov ax, 0x4f01
    mov cx, 0x0103
    int 0x10
    cmp ax, 0x004f
    jne .info_fail
    test byte [mode_info], 0x80         ; LFB available
    jz .info_fail
    cmp dword [mode_info + 40], LFB
    jne .info_fail
    cmp word [mode_info + 4], 64        ; window granularity, KiB
    jne .info_fail
    cmp word [mode_info + 8], 0xa000
    jne .info_fail
    ; Check 4F01h for 113h (800x600x15 direct color)
    mov di, mode_info
    mov ax, 0x4f01
    mov cx, 0x0113
    int 0x10
    cmp ax, 0x004f
    jne .info_fail
    test byte [mode_info], 0x80
    jz .info_fail
    cmp dword [mode_info + 40], LFB
    jne .info_fail
    cmp word [mode_info + 16], 1600
    jne .info_fail
    cmp byte [mode_info + 25], 15
    jne .info_fail
    cmp byte [mode_info + 27], 6
    jne .info_fail
    cmp byte [mode_info + 29], 1
    jne .info_fail
    cmp word [mode_info + 31], 0x0a05
    jne .info_fail
    cmp word [mode_info + 33], 0x0505
    jne .info_fail
    cmp word [mode_info + 35], 0x0005
    jne .info_fail
    cmp word [mode_info + 37], 0x0f01
    jne .info_fail
    ; Check 4F01h for 114h (800x600x16 direct color)
    mov di, mode_info
    mov ax, 0x4f01
    mov cx, 0x0114
    int 0x10
    cmp ax, 0x004f
    jne .info_fail
    test byte [mode_info], 0x80
    jz .info_fail
    cmp dword [mode_info + 40], LFB
    jne .info_fail
    cmp word [mode_info + 16], 1600
    jne .info_fail
    cmp byte [mode_info + 25], 16
    jne .info_fail
    cmp byte [mode_info + 27], 6
    jne .info_fail
    cmp byte [mode_info + 29], 1
    jne .info_fail
    cmp word [mode_info + 31], 0x0b05
    jne .info_fail
    cmp word [mode_info + 33], 0x0506
    jne .info_fail
    cmp word [mode_info + 35], 0x0005
    jne .info_fail
    cmp word [mode_info + 37], 0x0000
    jne .info_fail
    call check_ok
    jmp .caps
.info_fail:
    call check_fail

; ---- DISPI capabilities -----------------------------------------------------------
.caps:
    mov si, name_caps
    mov ax, 4
    mov bx, 0x0002                      ; GETCAPS, disabled
    call dispi_write
    mov ax, 1
    call dispi_read
    cmp bx, 800
    jne .caps_fail
    mov ax, 2
    call dispi_read
    cmp bx, 600
    jne .caps_fail
    mov ax, 3
    call dispi_read
    cmp bx, 16
    jne .caps_fail
    mov ax, 5
    call dispi_read                     ; BANK reads the 32 KiB granularity flag
    mov ax, 0xa
    call dispi_read
    cmp bx, 32
    jne .caps_fail
    mov ax, 4
    xor bx, bx
    call dispi_write
    mov ax, 3
    xor bx, bx
    call dispi_write                    ; Bochs's zero alias selects 8 bpp
    mov ax, 3
    call dispi_read
    cmp bx, 8
    jne .caps_fail
    mov si, unsupported_bpp
    mov cx, 4
.reject_bpp:
    lodsw
    mov bx, ax
    mov ax, 3
    call dispi_write
    mov ax, 3
    call dispi_read
    cmp bx, 8
    jne .caps_fail
    loop .reject_bpp
    mov ax, 3
    mov bx, 15
    call dispi_write
    mov ax, 3
    call dispi_read
    cmp bx, 15
    jne .caps_fail
    mov ax, 3
    mov bx, 16
    call dispi_write
    mov ax, 3
    call dispi_read
    cmp bx, 16
    jne .caps_fail
    mov ax, 3
    mov bx, 8
    call dispi_write
    mov ax, 3
    call dispi_read
    cmp bx, 8
    jne .caps_fail
    mov ax, 0x4f02                      ; 105h (1024 x 768) is in the BIOS's table
    mov bx, 0x0105                      ; but past DISPI's limits: refused,
    int 0x10
    cmp ax, 0x014f
    jne .caps_fail
    mov ax, 4                           ; and DISPI is left off
    call dispi_read
    test bl, 1
    jnz .caps_fail
    mov si, name_caps
    call check_ok
    jmp banked
.caps_fail:
    mov ax, 4
    xor bx, bx
    call dispi_write
    call check_fail

; ---- Mode 101h, banked ------------------------------------------------------------
banked:
    mov ax, 0x4f02
    mov bx, 0x0101
    int 0x10
    call grey_palette
    mov ax, 0xa000
    mov es, ax
    xor dx, dx                          ; the bank
.bank:
    push dx
    mov ax, 0x4f05
    xor bx, bx
    int 0x10
    pop dx
    mov eax, 0x03020100
    movzx ecx, dx
    imul ecx, ecx, 0x11111111
    xor di, di
.dword:
    push eax
    xor eax, ecx
    stosd
    pop eax
    add eax, 0x04040404
    test di, di
    jnz .dword
    inc dx
    cmp dx, 5
    jb .bank
    ; Read back 16 dwords of bank 3.
    mov ax, 0x4f05
    xor bx, bx
    mov dx, 3
    int 0x10
    push ds
    push es
    pop ds
    mov si, 0x1230
    mov cx, 16
.read:
    lodsd
    loop .read
    pop ds
    mov si, name_banked
    call snap

; ---- Mode 4103h, linear -----------------------------------------------------------
    mov ax, 0x4f02
    mov bx, 0x4103
    int 0x10
    call grey_palette
    call set_unreal
    mov edi, LFB
    xor dx, dx                          ; the line
.lfb_line:
    movzx ecx, dx
    imul ecx, ecx, 0x01010101
    mov eax, 0x03020100
    mov bx, 200                         ; dwords a line
    cmp dx, 300
    jae .lfb_bytes
.lfb_dword:
    push eax
    xor eax, ecx
    mov [fs:edi], eax
    pop eax
    add edi, 4
    add eax, 0x04040404
    dec bx
    jnz .lfb_dword
    jmp .lfb_next
.lfb_bytes:
    ; The lower half a byte at a time.
    push eax
    xor eax, ecx
    mov [fs:edi], al
    mov [fs:edi + 1], ah
    ror eax, 16
    mov [fs:edi + 2], al
    mov [fs:edi + 3], ah
    pop eax
    add edi, 4
    add eax, 0x04040404
    dec bx
    jnz .lfb_bytes
.lfb_next:
    inc dx
    cmp dx, 600
    jb .lfb_line
    ; Read back across the two halves.
    mov edi, LFB + 299 * 800
    mov cx, 400
.lfb_read:
    mov eax, [fs:edi]
    add edi, 4
    loop .lfb_read
    mov si, name_lfb
    call snap

; ---- 4F08h: an 8-bit DAC -----------------------------------------------------------
    mov ax, 0x4f08
    mov bx, 0x0800
    int 0x10
    mov si, name_dac8
    cmp ax, 0x004f
    jne .dac_fail
    cmp bh, 8
    jne .dac_fail
    call check_ok
    jmp .dac_palette
.dac_fail:
    call check_fail
.dac_palette:
    mov dx, 0x3c8
    xor al, al
    out dx, al
    inc dx
    xor cx, cx
.dac_entry:
    mov al, cl
    out dx, al
    not al
    out dx, al
    mov al, cl
    xor al, 0x55
    out dx, al
    inc cl
    jnz .dac_entry
    ; Read one entry back: 8 bits.
    mov dx, 0x3c7
    mov al, 0xc0
    out dx, al
    mov dx, 0x3c9
    in al, dx
    in al, dx
    in al, dx
    mov si, name_dac8
    call snap

; ---- 4F07h: a second page ----------------------------------------------------------
    call set_unreal
    mov edi, LFB + 600 * 800
    mov eax, 0x80808080
    mov ecx, 800 * 600 / 4
.page2:
    mov [fs:edi], eax
    add edi, 4
    add eax, 0x01030507
    dec ecx
    jnz .page2
    mov ax, 0x4f07
    mov bx, 0x0080                      ; set, in retrace
    xor cx, cx
    mov dx, 600
    int 0x10
    mov si, name_flip
    call snap

; ---- Mode 4150h: 320 x 200, doubled -------------------------------------------------
    mov ax, 0x4f02
    mov bx, 0x4150
    int 0x10
    call grey_palette
    call set_unreal
    mov edi, LFB
    mov eax, 0x03020100
    mov ecx, 320 * 200 / 4
.small:
    mov [fs:edi], eax
    add edi, 4
    add eax, 0x04040405
    dec ecx
    jnz .small
    mov si, name_320
    call snap

; ---- 640 x 400 on DISPI directly, 32 KiB granularity ---------------------------------
    mov ax, 4
    xor bx, bx
    call dispi_write                    ; disabled
    mov ax, 1
    mov bx, 640
    call dispi_write
    mov ax, 2
    mov bx, 400
    call dispi_write
    mov ax, 3
    mov bx, 8
    call dispi_write
    mov ax, 4
    mov bx, 0x0011                      ; enabled, 32 KiB banks, banked, cleared
    call dispi_write
    mov ax, 0xa000
    mov es, ax
    xor dx, dx
.bank32:
    mov ax, 5
    mov bx, dx
    or bx, 0x4000                       ; the write bank
    call dispi_write
    mov eax, 0x00ff00ff
    movzx ecx, dx
    imul ecx, ecx, 0x01020304
    xor di, di
.dword32:
    push eax
    add eax, ecx
    stosd
    pop eax
    rol eax, 3
    inc eax
    cmp di, 0x8000
    jb .dword32
    inc dx
    cmp dx, 8
    jb .bank32
    ; Read bank 2 while the write bank is 7.
    mov ax, 5
    mov bx, 0x8002
    call dispi_write
    push ds
    push es
    pop ds
    mov si, 0x0100
    mov cx, 16
.read32:
    lodsd
    loop .read32
    pop ds
    mov ax, 5
    call dispi_read
    mov si, name_400
    call snap

; ---- VIRT WIDTH and the offsets ------------------------------------------------------
    mov ax, 6
    mov bx, 1024
    call dispi_write
    mov ax, 7
    call dispi_read                     ; 2048 lines of 1024
    mov ax, 8
    mov bx, 16
    call dispi_write
    mov ax, 9
    mov bx, 8
    call dispi_write
    mov si, name_virtual
    call snap

; ---- 4F04h: save and restore the DISPI state ---------------------------------------
    mov si, name_state
    mov ax, 5
    xor bx, bx
    call dispi_write                    ; both banks 0
    mov ax, 0xa000
    mov es, ax
    mov byte [es:0], 0x5a               ; a pixel the restore must keep
    push ds
    pop es
    mov ax, 0x4f04
    mov dl, 1                           ; save
    mov cx, 8                           ; the VBE (DISPI) state only
    mov bx, state
    int 0x10
    cmp ax, 0x004f
    jne .state_fail
    mov ax, 8
    xor bx, bx
    call dispi_write                    ; move the offsets away
    mov ax, 9
    xor bx, bx
    call dispi_write
    mov ax, 0x4f04
    mov dl, 2                           ; restore
    mov cx, 8
    mov bx, state
    int 0x10
    cmp ax, 0x004f
    jne .state_fail
    mov ax, 6
    call dispi_read
    cmp bx, 1024
    jne .state_fail
    mov ax, 8
    call dispi_read
    cmp bx, 16
    jne .state_fail
    mov ax, 9
    call dispi_read
    cmp bx, 8
    jne .state_fail
    mov ax, 0xa000                      ; the restore put both banks back to 0
    mov es, ax
    cmp byte [es:0], 0x5a
    jne .state_fail
    call check_ok
    jmp highcolor
.state_fail:
    call check_fail

; ---- Mode 4110h: 640 x 480 x 15 bpp (5:5:5 direct color) --------------------------
highcolor:
    mov ax, 0x4f02
    mov bx, 0x4110
    int 0x10
    cmp ax, 0x004f
    jne .hc15_fail
    mov ax, 0x4f06
    mov bl, 1
    int 0x10
    cmp ax, 0x004f
    jne .hc15_fail
    cmp bx, 1280                        ; 640 * 2 bytes/line
    jne .hc15_fail
    cmp cx, 640
    jne .hc15_fail
    mov ax, 0x4f08                      ; DAC width must fail in direct color
    mov bx, 0x0800
    int 0x10
    cmp ax, 0x014f
    jne .hc15_fail
    ; Fill 640x480 with 5:5:5 RGB ramps (2 pixels/dword for fast sim)
    mov edi, LFB
    xor dx, dx                          ; y = 0..479
.hc15_row:
    xor cx, cx                          ; x = 0..638 step 2
.hc15_col:
    ; pixel 0: R = x>>4 (0..31? use x/20 -> simple bit pattern: R=cx[8:4], G=dx[8:4], B=(cx^dx)[4:0])
    mov ax, cx
    shr ax, 4
    and ax, 0x1f
    shl ax, 10                          ; R @ 10
    mov bx, dx
    shr bx, 4
    and bx, 0x1f
    shl bx, 5                           ; G @ 5
    or ax, bx
    mov bx, cx
    xor bx, dx
    and bx, 0x1f                        ; B @ 0
    or ax, bx
    mov bp, ax
    shl eax, 16
    mov ax, bp
    mov [fs:edi], eax
    add edi, 4
    add cx, 2
    cmp cx, 640
    jb .hc15_col
    inc dx
    cmp dx, 480
    jb .hc15_row
    mov si, name_15bpp
    call snap
    jmp hc16
.hc15_fail:
    mov si, name_15bpp
    call check_fail

; ---- Mode 4114h: 800 x 600 x 16 bpp (5:6:5 direct color, page flip to y=600) ------
hc16:
    mov ax, 0x4f02
    mov bx, 0x4114
    int 0x10
    cmp ax, 0x004f
    jne .hc16_fail
    ; Draw 800x600 5:6:5 pattern into page 1 (offset 960,000 bytes)
    mov edi, LFB + 960000
    xor dx, dx                          ; y = 0..599
.hc16_row:
    xor cx, cx                          ; x = 0..798 step 2
.hc16_col:
    ; R = x[9:5] (0..24), G = y[8:3] (6-bit), B = (x+y)[4:0]
    mov ax, cx
    shr ax, 5
    and ax, 0x1f
    shl ax, 11                          ; R @ 11
    mov bx, dx
    shr bx, 3
    and bx, 0x3f
    shl bx, 5                           ; G @ 5 (6 bits!)
    or ax, bx
    mov bx, cx
    add bx, dx
    and bx, 0x1f                        ; B @ 0
    or ax, bx
    mov bp, ax
    inc bp                              ; slightly vary odd pixel to verify all 800 px alignment
    and bp, 0xffff
    shl eax, 16
    mov ax, bp
    rol eax, 16                         ; low word = even pixel, high word = odd pixel
    mov [fs:edi], eax
    add edi, 4
    add cx, 2
    cmp cx, 800
    jb .hc16_col
    inc dx
    cmp dx, 600
    jb .hc16_row
    ; Flip display start to line 600 (page 1)
    mov ax, 0x4f07
    mov bx, 0x0000
    xor cx, cx
    mov dx, 600
    int 0x10
    cmp ax, 0x004f
    jne .hc16_fail
    mov si, name_16bpp
    call snap
    jmp .to_text
.hc16_fail:
    mov si, name_16bpp
    call check_fail

; ---- Back to text ------------------------------------------------------------------
.to_text:
    mov ax, 0x0003
    int 0x10
    mov ax, 0xb800
    mov es, ax
    xor di, di
    mov si, done_text
    mov ah, 0x1f
.done_char:
    lodsb
    test al, al
    jz .done_shown
    stosw
    jmp .done_char
.done_shown:
    mov si, name_final
    call snap_blink
    mov si, done_text
    call debug_line
.idle:
    hlt
    jmp .idle

; ---- Subroutines ------------------------------------------------------------------
; DISPI register AX <- BX; keeps DX.
dispi_write:
    push dx
    mov dx, DISPI_INDEX
    out dx, ax
    inc dx
    mov ax, bx
    out dx, ax
    pop dx
    ret

; BX <- DISPI register AX; keeps DX.
dispi_read:
    push dx
    mov dx, DISPI_INDEX
    out dx, ax
    inc dx
    in ax, dx
    mov bx, ax
    pop dx
    ret

; FS <- a flat 4 GiB data segment (unreal mode), for the LFB.
set_unreal:
    cli
    lgdt [gdt_pointer]
    mov eax, cr0
    or al, 1
    mov cr0, eax
    jmp $ + 2
    mov bx, 8
    mov fs, bx
    and al, 0xfe
    mov cr0, eax
    jmp $ + 2
    xor bx, bx
    mov fs, bx
    sti
    ret

; DAC 0-255 <- a grey ramp with a red and blue tint, 6 bits.
grey_palette:
    mov dx, 0x3c8
    xor al, al
    out dx, al
    inc dx
    xor cx, cx
.entry:
    mov al, cl
    shr al, 2
    out dx, al
    mov al, cl
    and al, 0x3f
    out dx, al
    mov al, cl
    not al
    shr al, 2
    out dx, al
    inc cl
    jnz .entry
    ret

; "CHECK <name> ok" or "FAIL <name>" on port E9h, the name at DS:SI.
check_ok:
    push si
    mov si, check_prefix
    call put_debug
    pop si
    call put_debug
    mov si, ok_suffix
    jmp debug_line
check_fail:
    push si
    mov si, fail_prefix
    call put_debug
    pop si
    jmp debug_line

; Port E9h <- the string at DS:SI, with no newline.
put_debug:
    mov dx, DEBUG_PORT
.next:
    lodsb
    test al, al
    jz .end
    out dx, al
    jmp .next
.end:
    ret

; Port E9h <- the string at DS:SI and a newline.
debug_line:
    call put_debug
    mov al, 10
    out dx, al
    ret

; "SNAP <name>" on port E9h, then hold for HOLD_FRAMES retraces (or
; BLINK_HOLD_FRAMES on text frames so the replay sees a matching blink phase).
snap:
    mov cx, HOLD_FRAMES
    jmp short snap_hold
snap_blink:
    mov cx, BLINK_HOLD_FRAMES
snap_hold:
    push cx
    push si
    mov si, snap_prefix
    call put_debug
    pop si
    call debug_line
    pop cx
.hold:
    push cx
    call wait_retrace
    pop cx
    loop .hold
    ret

; Wait for the start of the next vertical retrace.
wait_retrace:
    mov dx, 0x3da
.in_retrace:
    in al, dx
    test al, 8
    jnz .in_retrace
.before:
    in al, dx
    test al, 8
    jz .before
    ret

align 8
gdt:            dq 0
                dq 0x00cf92000000ffff   ; flat data, 4 GiB
gdt_pointer:    dw 15
                dd 0x10000 + gdt        ; the program runs at 1000h:0000h
done_text:      db "DONE", 0
snap_prefix:    db "SNAP ", 0
check_prefix:   db "CHECK ", 0
ok_suffix:      db " ok", 0
fail_prefix:    db "FAIL ", 0
name_info:      db "vbe-info", 0
name_caps:      db "vbe-caps", 0
name_banked:    db "vbe-banked", 0
name_lfb:       db "vbe-lfb", 0
name_dac8:      db "vbe-dac8", 0
name_flip:      db "vbe-flip", 0
name_320:       db "vbe-320", 0
name_400:       db "vbe-400", 0
name_virtual:   db "vbe-virtual", 0
name_state:     db "vbe-state", 0
name_15bpp:     db "vbe-15bpp", 0
name_16bpp:     db "vbe-16bpp", 0
name_final:     db "final", 0
unsupported_bpp: dw 4, 9, 24, 32
align 4
info:           times 512 db 0
mode_info:      times 256 db 0
state:          times 256 db 0
