/* SPDX-License-Identifier: GPL-3.0-only */
/* SPDX-FileCopyrightText: 2026 FES contributors */
/* Original 8088 PC/XT system ROM. All I/O uses the XT motherboard and ISA cards. */
.code16
.arch i8086
.intel_syntax noprefix
.section .text
.global reset, post_complete, boot
.equ ROMSEG, 0xfe00
.equ BDA, 0x40
.equ KB_HEAD, 0x1a
.equ KB_TAIL, 0x1c
.equ KB_START, 0x1e
.equ KB_END, 0x3e
.equ TICKS, 0x6c
.equ FLOPPY_STATUS, 0x41
/* Private firmware scratch in the unused end of the BIOS data area. */
.equ IO_COMMAND, 0xa0
.equ IO_REMAIN, 0xa1
.equ IO_DONE, 0xa2
.equ IO_CYL, 0xa3
.equ IO_HEAD, 0xa4
.equ IO_SECTOR, 0xa5
.equ IO_OFFSET, 0xa6
.equ IO_SEG, 0xa8
.equ FDC_IRQ, 0xaa
.equ KEY_BAT, 0xab
.equ FDC_CYLINDER, 0xac

.macro vector number, handler
    mov word ptr es:[4*\number], offset \handler
    mov word ptr es:[4*\number+2], ROMSEG
.endm

reset:
    cli
    xor dx, dx
    jmp post_init
warm_reset:
    cli
    mov dx, 0x1234
post_init:
    cld
    xor ax, ax
    mov ss, ax
    mov sp, 0x7000
    mov ds, ax
    mov es, ax
    /* Cold entry ignores stale SDRAM; keyboard warm entry supplies its own flag. */
    xor di, di
    mov cx, 256
1:  mov ax, offset unused_interrupt
    stosw
    mov ax, ROMSEG
    stosw
    loop 1b
    mov di, 0x400
    xor ax, ax
    mov cx, 128
    rep stosw
    vector 0x08, irq_timer
    vector 0x09, irq_keyboard
    vector 0x0e, irq_floppy
    vector 0x10, int10
    vector 0x11, int11
    vector 0x12, int12
    vector 0x13, int13
    vector 0x14, unsupported
    vector 0x15, unsupported
    vector 0x16, int16
    vector 0x17, unsupported
    vector 0x18, no_boot
    vector 0x19, boot
    vector 0x1a, int1a
    vector 0x1e, disk_parameters
    vector 0x1f, graphics_font+1024
    mov ax, BDA
    mov ds, ax
    mov word ptr [0x13], 640
    mov word ptr [0x10], 0x0021 /* one diskette, 80-column colour */
    mov word ptr [KB_HEAD], KB_START
    mov word ptr [KB_TAIL], KB_START
    mov word ptr [0x80], KB_START
    mov word ptr [0x82], KB_END
    mov word ptr [0x72], dx
    /* 8255, then XT keyboard reset. Read the display DIP from port C. */
    mov al, 0x99
    out 0x63, al
    mov al, 0x30
    out 0x61, al
    mov al, 0x38
    out 0x61, al
    in al, 0x62
    and al, 3
    cmp al, 3
    jne 2f
    mov word ptr [0x10], 0x0031
2:  mov al, 0x30
    out 0x61, al
    /* 8259 in edge-triggered, single-controller, 8086 mode. */
    mov al, 0x13
    out 0x20, al
    mov al, 0x08
    out 0x21, al
    mov al, 1
    out 0x21, al
    mov al, 0xff
    out 0x21, al
    /* 8253: system tick, RAM refresh and speaker tone. */
    mov al, 0x36
    out 0x43, al
    xor al, al
    out 0x40, al
    out 0x40, al
    mov al, 0x54
    out 0x43, al
    mov al, 18
    out 0x41, al
    mov al, 0xb6
    out 0x43, al
    mov ax, 0x0533
    out 0x42, al
    mov al, ah
    out 0x42, al
    /* DMA channel 0 refresh, channel 2 reserved for the diskette. */
    xor al, al
    out 0x0d, al
    out 0x0c, al
    out 0x00, al
    out 0x00, al
    mov al, 0xff
    out 0x01, al
    out 0x01, al
    mov al, 0x58
    out 0x0b, al
    xor al, al
    out 0x0a, al
    /* Release the XT keyboard only after a genuine inhibit interval. */
    xor cx, cx
3:  loop 3b
    mov al, 0x70
    out 0x61, al
    mov al, 0xbc
    out 0x21, al
    sti
    mov ax, 3
    test byte ptr [0x10], 0x10
    jz 4f
    test byte ptr [0x10], 0x20
    jz 4f
    mov ax, 7
4:  int 0x10
    mov si, offset title
    call print
    cmp word ptr [0x72], 0x1234
    jne 5f
    mov si, offset warm_message
    jmp 6f
5:  mov si, offset cold_message
6:  call print
    mov word ptr [0x72], 0
    call memory_post
    jc memory_failed
    mov si, offset memory_message
    call print
    /* Allow the BAT byte to complete and require it before claiming POST. */
    mov ax, word ptr [TICKS]
7:  cmp byte ptr [KEY_BAT], 1
    je post_complete
    mov bx, word ptr [TICKS]
    sub bx, ax
    cmp bx, 36
    jb 7b
    mov si, offset keyboard_error
    call print
    jmp no_boot
post_complete:
    /* The XT signals successful POST with one short PIT channel 2 tone.
       IRQ0 is enabled here; keep the gate on for two elapsed BIOS ticks. */
    in al, 0x61
    push ax
    or al, 3
    out 0x61, al
    mov bx, word ptr [TICKS]
1:  mov ax, word ptr [TICKS]
    sub ax, bx
    cmp ax, 2
    jb 1b
    pop ax
    out 0x61, al
    mov si, offset boot_message
    call print
    int 0x19
    jmp no_boot
memory_failed:
    mov si, offset memory_error
    call print
    cli
1:  hlt
    jmp 1b

/* Check the ROM checksum and the end of each 16 KiB conventional RAM bank.
 * Restore the original RAM bytes, including those of a warm DOS session. */
memory_post:
    push ax
    push bx
    push cx
    push dx
    push di
    push es
    xor ax, ax
    xor bx, bx
    mov cx, 8192
1:  add al, byte ptr cs:[bx]
    inc bx
    loop 1b
    test al, al
    jnz 4f
    xor ax, ax
    mov cx, 40
    mov di, 0x3ffe
2:  mov es, ax
    mov bx, word ptr es:[di]
    mov word ptr es:[di], 0x55aa
    cmp word ptr es:[di], 0x55aa
    jne 3f
    mov word ptr es:[di], 0xaa55
    cmp word ptr es:[di], 0xaa55
    jne 3f
    mov word ptr es:[di], bx
    add ax, 0x0400
    loop 2b
    clc
    jmp 5f
3:  mov word ptr es:[di], bx
4:  stc
5:  pop es
    pop di
    pop dx
    pop cx
    pop bx
    pop ax
    ret

/* INT 08/09/0E use the motherboard's PIC and ordinary BIOS data area. */
irq_timer:
    push ax
    push ds
    mov ax, BDA
    mov ds, ax
    add word ptr [TICKS], 1
    adc word ptr [TICKS+2], 0
    cmp word ptr [TICKS+2], 0x18
    jb 1f
    cmp word ptr [TICKS], 0x00b0
    jb 1f
    mov word ptr [TICKS], 0
    mov word ptr [TICKS+2], 0
    inc byte ptr [0x70]
1:  cmp byte ptr [0x40], 0xff
    je 2f
    cmp byte ptr [0x40], 0
    je 2f
    dec byte ptr [0x40]
    jnz 2f
    push dx
    mov dx, 0x3f2
    mov al, 0x0c
    out dx, al
    mov byte ptr [0x3f], 0
    pop dx
2:  int 0x1c
    mov al, 0x20
    out 0x20, al
    pop ds
    pop ax
    iret

irq_keyboard:
    push ax
    push bx
    push cx
    push dx
    push ds
    mov ax, BDA
    mov ds, ax
    in al, 0x60
    mov dl, al
    in al, 0x61
    mov dh, al
    or al, 0x80
    out 0x61, al
    mov al, dh
    out 0x61, al
    mov al, 0x20
    out 0x20, al
    mov al, dl
    cmp al, 0xaa
    jne 1f
    cmp byte ptr [KEY_BAT], 0
    jne 1f
    mov byte ptr [KEY_BAT], 1
    jmp key_done
1:  mov ah, al
    and al, 0x7f
    mov cl, 2
    cmp al, 0x2a
    je modifier
    mov cl, 1
    cmp al, 0x36
    je modifier
    mov cl, 4
    cmp al, 0x1d
    je modifier
    mov cl, 8
    cmp al, 0x38
    je modifier
    mov cl, 0x40
    cmp al, 0x3a
    je lock_key
    mov cl, 0x20
    cmp al, 0x45
    je lock_key
    mov cl, 0x10
    cmp al, 0x46
    je lock_key
    test ah, 0x80
    jnz key_done
    cmp al, 0x53
    jne 5f
    mov bl, byte ptr [0x17]
    and bl, 0x0c
    cmp bl, 0x0c
    jne 5f
    mov word ptr [0x72], 0x1234
    ljmp ROMSEG, offset warm_reset
5:  cmp al, 0x58
    ja key_done
    cmp al, 0x47
    jb key_ascii
    cmp al, 0x53
    ja key_ascii
    mov bl, al
    cmp al, 0x4a
    je keypad_numeric
    cmp al, 0x4e
    je keypad_numeric
    mov cl, byte ptr [0x17]
    and cl, 0x20
    test byte ptr [0x17], 3
    jz 13f
    xor cl, 0x20
13: test cl, 0x20
    jz key_ascii
keypad_numeric:
    xor bh, bh
    sub bl, 0x47
    mov al, byte ptr cs:[keypad_keys+bx]
    jmp key_insert
key_ascii:
    xor bx, bx
    mov bl, al
    mov al, byte ptr cs:[normal_keys+bx]
    test byte ptr [0x17], 3
    jz 6f
    mov al, byte ptr cs:[shift_keys+bx]
6:  test byte ptr [0x17], 0x40
    jz 7f
    cmp al, 'a'
    jb 8f
    cmp al, 'z'
    ja 8f
    sub al, 32
    jmp 7f
8:  cmp al, 'A'
    jb 7f
    cmp al, 'Z'
    ja 7f
    add al, 32
7:  test byte ptr [0x17], 4
    jz 9f
    cmp al, 'A'
    jb 9f
    and al, 0x1f
9:  test byte ptr [0x17], 8
    jz 10f
    xor al, al
10:
key_insert:
    mov bx, word ptr [KB_TAIL]
    mov cx, bx
    add cx, 2
    cmp cx, KB_END
    jb 11f
    mov cx, KB_START
11: cmp cx, word ptr [KB_HEAD]
    je key_done
    mov word ptr [bx], ax
    mov word ptr [KB_TAIL], cx
    jmp key_done
lock_key:
    test ah, 0x80
    jnz 14f
    test byte ptr [0x18], cl
    jnz key_done
    or byte ptr [0x18], cl
    xor byte ptr [0x17], cl
    jmp key_done
14: not cl
    and byte ptr [0x18], cl
    jmp key_done
modifier:
    test ah, 0x80
    jnz 12f
    or byte ptr [0x17], cl
    jmp key_done
12: not cl
    and byte ptr [0x17], cl
key_done:
    pop ds
    pop dx
    pop cx
    pop bx
    pop ax
    iret

irq_floppy:
    push ax
    push ds
    mov ax, BDA
    mov ds, ax
    mov byte ptr [FDC_IRQ], 1
    mov al, 0x20
    out 0x20, al
    pop ds
    pop ax
    iret
unused_interrupt:
    iret
unsupported:
    push bp
    mov bp, sp
    or word ptr ss:[bp+6], 1
    pop bp
    mov ah, 0x86
    iret
int11:
    push ds
    mov ax, BDA
    mov ds, ax
    mov ax, word ptr [0x10]
    pop ds
    iret
int12:
    push ds
    mov ax, BDA
    mov ds, ax
    mov ax, word ptr [0x13]
    pop ds
    iret
int16:
    push bp
    mov bp, sp
    push ds
    push bx
    push cx
    mov cx, BDA
    mov ds, cx
    cmp ah, 2
    je key_flags
    cmp ah, 1
    je key_peek
    cmp ah, 0
    jne key_exit
    sti
1:  mov bx, word ptr [KB_HEAD]
    cmp bx, word ptr [KB_TAIL]
    jne 2f
    hlt
    jmp 1b
2:  cli
    mov ax, word ptr [bx]
    add bx, 2
    cmp bx, KB_END
    jb 3f
    mov bx, KB_START
3:  mov word ptr [KB_HEAD], bx
    jmp key_exit
key_peek:
    mov bx, word ptr [KB_HEAD]
    cmp bx, word ptr [KB_TAIL]
    je 4f
    mov ax, word ptr [bx]
    and word ptr ss:[bp+6], 0xffbf
    jmp key_exit
4:  or word ptr ss:[bp+6], 0x40
    jmp key_exit
key_flags:
    mov al, byte ptr [0x17]
key_exit:
    pop cx
    pop bx
    pop ds
    pop bp
    iret
int1a:
    push bp
    mov bp, sp
    push ds
    push bx
    mov bx, BDA
    mov ds, bx
    cmp ah, 0
    jne 1f
    mov cx, word ptr [TICKS+2]
    mov dx, word ptr [TICKS]
    mov al, byte ptr [0x70]
    mov byte ptr [0x70], 0
    jmp 2f
1:  cmp ah, 1
    jne 3f
    mov word ptr [TICKS+2], cx
    mov word ptr [TICKS], dx
    mov byte ptr [0x70], 0
2:  and word ptr ss:[bp+6], 0xfffe
    jmp 4f
3:  or word ptr ss:[bp+6], 1
4:  pop bx
    pop ds
    pop bp
    iret

.include "video.inc"
.include "floppy.inc"

print:
    push ax
    push bx
1:  mov al, byte ptr cs:[si]
    inc si
    test al, al
    jz 2f
    mov ah, 0x0e
    mov bx, 7
    int 0x10
    jmp 1b
2:  pop bx
    pop ax
    ret

title: .asciz "FES XT BIOS 1.00\r\n8088 Personal Computer\r\n\r\n"
cold_message: .asciz "Boot   [ COLD ]\r\n"
warm_message: .asciz "Boot   [ WARM ]\r\n"
memory_message: .asciz "640 KB system memory\r\n"
memory_error: .asciz "201 Memory or ROM error\r\n"
keyboard_error: .asciz "301 Keyboard error\r\n"
boot_message: .asciz "Diskette drive A: 360K\r\n"
boot_error: .asciz "Non-system disk or disk error\r\nInsert system disk and press a key\r\n"
/* IBM set 1. Function and cursor keys return zero ASCII and their scan byte. */
normal_keys:
    .byte 0,27
    .ascii "1234567890-="
    .byte 8,9
    .ascii "qwertyuiop[]"
    .byte 13,0
    .ascii "asdfghjkl;'`"
    .byte 0
    .ascii "\\zxcvbnm,./"
    .byte 0,'*',0,' ',0
    .fill 30,1,0
shift_keys:
    .byte 0,27
    .ascii "!@#$%^&*()_+"
    .byte 8,9
    .ascii "QWERTYUIOP{}"
    .byte 13,0
    .ascii "ASDFGHJKL:\"~"
    .byte 0
    .ascii "|ZXCVBNM<>?"
    .byte 0,'*',0,' ',0
    .fill 30,1,0
keypad_keys: .ascii "789-456+1230."

.org 0x1ff0, 0xff
    ljmp ROMSEG, 0
    .ascii "10/01/86" /* XT-era compatibility date, not an authorship date. */
    .byte 0, 0xfe, 0 /* reserved, XT model, checksum filled by the builder */
