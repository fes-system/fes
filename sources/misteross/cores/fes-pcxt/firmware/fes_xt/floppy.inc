/* SPDX-License-Identifier: GPL-3.0-only */
/* XT diskette service, 40 cylinders x 2 heads x 9 512-byte sectors.
 * Commands travel through the 765, real IRQ6 and real 8237 channel 2. */
boot:
    sti
    xor ax, ax
    mov es, ax
    xor dx, dx
    int 0x13
    mov ax, 0x0201
    mov cx, 1
    xor dx, dx
    mov bx, 0x7c00
    int 0x13
    jc no_boot
    cmp word ptr es:[0x7dfe], 0xaa55
    jne no_boot
    xor ax, ax
    mov ds, ax
    mov es, ax
    xor dx, dx
    ljmp 0, 0x7c00
no_boot:
    sti
    mov si, offset boot_error
    call print
    xor ah, ah
    int 0x16
    int 0x19
    jmp no_boot

/* Saved flags are explicitly updated so IRET returns the BIOS carry status. */
int13:
    push bp
    mov bp, sp
    push bx
    push cx
    push dx
    push si
    push di
    push ds
    push es
    push ax
    mov ax, BDA
    mov ds, ax
    pop ax
    sti
    cmp dl, 0
    je 1f
    cmp ah, 0x15
    jne disk_bad_drive
    xor ah, ah
    and word ptr ss:[bp+6], 0xfffe
    jmp disk_exit
1:  cmp ah, 0
    je disk_reset
    cmp ah, 1
    je disk_status
    cmp ah, 2
    je disk_read
    cmp ah, 3
    je disk_write
    cmp ah, 8
    je disk_geometry
    cmp ah, 0x15
    je disk_type
    jmp disk_bad_function
disk_status:
    mov ah, byte ptr [FLOPPY_STATUS]
    test ah, ah
    jnz disk_error
    jmp disk_success
disk_geometry:
    mov word ptr ss:[bp-4], 0x2709
    mov word ptr ss:[bp-6], 0x0101
    mov word ptr ss:[bp-14], ROMSEG
    mov word ptr ss:[bp-10], offset disk_parameters
    mov word ptr ss:[bp-2], 1
    xor ax, ax
    jmp disk_success
disk_type:
    mov ah, 1
    and word ptr ss:[bp+6], 0xfffe
    jmp disk_exit
disk_reset:
    call fdc_reset
    jc disk_timeout
    xor ax, ax
    jmp disk_success
disk_read:
    mov byte ptr [IO_COMMAND], 0x46
    jmp disk_transfer
disk_write:
    mov byte ptr [IO_COMMAND], 0x45
disk_transfer:
    test al, al
    jz disk_bad_function
    cmp al, 36
    ja disk_bad_function
    cmp ch, 39
    ja disk_bad_function
    cmp dh, 1
    ja disk_bad_function
    cmp cl, 1
    jb disk_bad_function
    cmp cl, 9
    ja disk_bad_function
    mov byte ptr [IO_REMAIN], al
    mov byte ptr [IO_DONE], 0
    mov byte ptr [IO_CYL], ch
    mov byte ptr [IO_HEAD], dh
    mov byte ptr [IO_SECTOR], cl
    mov word ptr [IO_OFFSET], bx
    mov word ptr [IO_SEG], es
    /* An explicit motor-on, DMA and interrupt enable. */
    mov dx, 0x3f2
    mov al, 0x1c
    out dx, al
    mov byte ptr [0x3f], 1
    mov byte ptr [0x40], 0xff
transfer_next:
    mov al, byte ptr [IO_CYL]
    cmp al, byte ptr [FDC_CYLINDER]
    je 4f
    call fdc_seek
    jc disk_timeout
    mov al, byte ptr [IO_CYL]
    mov byte ptr [FDC_CYLINDER], al
4:  call dma_program
    jc disk_boundary
    mov byte ptr [FDC_IRQ], 0
    mov al, byte ptr [IO_COMMAND]
    call fdc_write
    jc disk_timeout
    mov al, byte ptr [IO_HEAD]
    shl al, 1
    shl al, 1
    call fdc_write
    jc disk_timeout
    mov al, byte ptr [IO_CYL]
    call fdc_write
    jc disk_timeout
    mov al, byte ptr [IO_HEAD]
    call fdc_write
    jc disk_timeout
    mov al, byte ptr [IO_SECTOR]
    call fdc_write
    jc disk_timeout
    mov al, 2
    call fdc_write
    jc disk_timeout
    mov al, 9
    call fdc_write
    jc disk_timeout
    mov al, 0x2a
    call fdc_write
    jc disk_timeout
    mov al, 0xff
    call fdc_write
    jc disk_timeout
    call fdc_wait_irq
    jc disk_timeout
    call fdc_read
    jc disk_timeout
    mov bl, al
    call fdc_read
    jc disk_timeout
    mov bh, al
    call fdc_read
    jc disk_timeout
    mov dl, al
    mov cx, 4
1:  call fdc_read
    jc disk_timeout
    loop 1b
    mov al, 6
    out 0x0a, al
    test bl, 0xc0
    jnz disk_media_error
    or bh, dl
    jnz disk_media_error
    inc byte ptr [IO_DONE]
    dec byte ptr [IO_REMAIN]
    jz disk_transferred
    add word ptr [IO_OFFSET], 512
    jnc 2f
    add word ptr [IO_SEG], 0x1000
2:  inc byte ptr [IO_SECTOR]
    cmp byte ptr [IO_SECTOR], 9
    jbe transfer_next
    mov byte ptr [IO_SECTOR], 1
    xor byte ptr [IO_HEAD], 1
    jnz transfer_next
    inc byte ptr [IO_CYL]
    cmp byte ptr [IO_CYL], 40
    jb transfer_next
    jmp disk_media_error
disk_transferred:
    mov al, byte ptr [IO_DONE]
    xor ah, ah
    jmp disk_success
disk_media_error:
    mov ah, 4
    test bh, 2
    jz 3f
    mov ah, 3
3:  mov al, byte ptr [IO_DONE]
    jmp disk_error
disk_timeout:
    mov ah, 0x80
    jmp disk_error
disk_boundary:
    mov ah, 9
    mov al, byte ptr [IO_DONE]
    jmp disk_error
disk_bad_drive:
    mov ah, 0x80
    jmp disk_error
disk_bad_function:
    mov ah, 1
disk_error:
    push ax
    mov al, 6
    out 0x0a, al
    pop ax
    mov byte ptr [FDC_CYLINDER], 0xff
    mov byte ptr [FLOPPY_STATUS], ah
    or word ptr ss:[bp+6], 1
    jmp disk_exit
disk_success:
    mov byte ptr [FLOPPY_STATUS], 0
    and word ptr ss:[bp+6], 0xfffe
disk_exit:
    cmp byte ptr [0x40], 0xff
    jne 1f
    mov byte ptr [0x40], 36
1:  pop es
    pop ds
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop bp
    iret

/* Program one sector's DMA address using the real 20-bit ES:offset address. */
dma_program:
    push ax
    push bx
    push cx
    push dx
    mov al, 6
    out 0x0a, al
    mov ax, word ptr [IO_SEG]
    mov dx, 16
    mul dx
    add ax, word ptr [IO_OFFSET]
    adc dx, 0
    cmp ax, 0xfe00
    ja 1f
    mov bx, ax
    xor al, al
    out 0x0c, al
    mov ax, bx
    out 0x04, al
    mov al, ah
    out 0x04, al
    mov al, 0xff
    out 0x05, al
    mov al, 1
    out 0x05, al
    mov al, dl
    and al, 0x0f
    out 0x81, al
    mov al, 0x46
    cmp byte ptr [IO_COMMAND], 0x46
    je 2f
    mov al, 0x4a
2:  out 0x0b, al
    mov al, 2
    out 0x0a, al
    clc
    jmp 3f
1:  stc
3:  pop dx
    pop cx
    pop bx
    pop ax
    ret

fdc_reset:
    push ax
    push dx
    mov byte ptr [FDC_IRQ], 0
    mov byte ptr [FDC_CYLINDER], 0xff
    mov dx, 0x3f2
    mov al, 8
    out dx, al
    mov al, 0x0c
    out dx, al
    call fdc_wait_irq
    jc 1f
    mov al, 8
    call fdc_write
    jc 1f
    call fdc_read
    jc 1f
    call fdc_read
    jc 1f
    mov al, 3
    call fdc_write
    jc 1f
    mov al, 0xdf
    call fdc_write
    jc 1f
    mov al, 2
    call fdc_write
    jc 1f
1:  pop dx
    pop ax
    ret
fdc_seek:
    mov byte ptr [FDC_IRQ], 0
    mov al, 0x0f
    call fdc_write
    jc 1f
    mov al, byte ptr [IO_HEAD]
    shl al, 1
    shl al, 1
    call fdc_write
    mov al, byte ptr [IO_CYL]
    call fdc_write
    jc 1f
    call fdc_wait_irq
    jc 1f
    mov al, 8
    call fdc_write
    jc 1f
    call fdc_read
    jc 1f
    cmp al, 0x80
    je 2f
    mov ah, al
    call fdc_read
    jc 1f
    test ah, 0xc0
    jnz 2f
    cmp al, byte ptr [IO_CYL]
    jne 2f
    clc
1:  ret
2:  stc
    ret
fdc_wait_irq:
    push ax
    push bx
    mov bx, word ptr [TICKS]
1:  cmp byte ptr [FDC_IRQ], 1
    je 2f
    mov ax, word ptr [TICKS]
    sub ax, bx
    cmp ax, 100
    jae 3f
    hlt
    jmp 1b
2:  clc
    jmp 4f
3:  stc
4:  pop bx
    pop ax
    ret
fdc_write:
    push ax
    push cx
    push dx
    mov ah, al
    mov dx, 0x3f4
    xor cx, cx
1:  in al, dx
    and al, 0xc0
    cmp al, 0x80
    je 2f
    loop 1b
    stc
    jmp 3f
2:  inc dx
    mov al, ah
    out dx, al
    clc
3:  pop dx
    pop cx
    pop ax
    ret
fdc_read:
    push cx
    push dx
    mov dx, 0x3f4
    xor cx, cx
1:  in al, dx
    and al, 0xc0
    cmp al, 0xc0
    je 2f
    loop 1b
    stc
    jmp 3f
2:  inc dx
    in al, dx
    clc
3:  pop dx
    pop cx
    ret

/* BIOS diskette parameter table: SRT/HUT, HLT/ND, timeout, N, EOT, gaps,
 * fill, settle and motor start. */
disk_parameters: .byte 0xdf,2,37,2,9,0x2a,0xff,0x50,0xf6,15,8
