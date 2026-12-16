; SPDX-License-Identifier: GPL-3.0-only
; AT floppy controller (82077AA/uPD765 at 3F2h-3F7h, IRQ6, DMA channel 2).
; DS = EBDA throughout INT 13h; ES = 0 addresses the BDA and IVT.

floppy_dbt:
    db 0xdf, 0x02, 0x25, 0x02, 0x12, 0x1b, 0xff, 0x6c, 0xf6, 0x0f, 0x08

; Four bytes per CMOS 10h drive type (0..5):
; max_cyl, max_spt, data_rate (CCR), has_changeline.
floppy_types_table:
    db  0,  0, 0, 0                 ; 0: none
    db 39,  9, 2, 0                 ; 1: 360K 5.25"
    db 79, 15, 0, 1                 ; 2: 1.2M 5.25"
    db 79,  9, 2, 1                 ; 3: 720K 3.5"
    db 79, 18, 0, 1                 ; 4: 1.44M 3.5"
    db 79, 36, 3, 1                 ; 5: 2.88M 3.5"

floppy_irq:
    push ax
    push ds
    xor ax, ax
    mov ds, ax
    or byte [0x43e], 0x80
    mov al, 0x20
    out 0x20, al
    pop ds
    pop ax
    iret

; Initialize AT floppy BDA state and controller after interrupts are enabled.
init_floppy:
    cmp byte [floppy_count], 0
    je .done
    push word 0
    pop es
    xor al, al
    movzx bx, byte [floppy_types]
    shl bx, 2
    cmp byte [cs:floppy_types_table+bx+3], 0
    je .drive1
    or al, 0x07
.drive1:
    movzx bx, byte [floppy_types+1]
    shl bx, 2
    cmp byte [cs:floppy_types_table+bx+3], 0
    je .store_info
    or al, 0x70
.store_info:
    mov [es:0x48f], al
    mov byte [es:0x490], 0
    mov byte [es:0x491], 0
    xor bx, bx
    call floppy_reset_media
    inc bx
    call floppy_reset_media
    call fdc_reset
.done:
    ret

; Reset selected media geometry/rate for drive BX (0..1) to CMOS drive defaults.
; Expects DS = EBDA. Preserves BX, CX, DX, ES. Clobbers AL, SI.
floppy_reset_media:
    movzx si, byte [floppy_types+bx]
    shl si, 2
    mov al, [cs:floppy_types_table+si]
    mov [floppy_media_maxc+bx], al
    mov al, [cs:floppy_types_table+si+1]
    mov [floppy_media_eot+bx], al
    mov al, [cs:floppy_types_table+si+2]
    mov [floppy_media_rate+bx], al
    ret

; BP = INT 13h frame from disk:, DS = EBDA, DL < 80h.
floppy_disk:
    push word 0
    pop es
    mov ah, [bp+saved_ax+1]
    cmp ah, 0
    je .reset
    cmp ah, 1
    je .status
    cmp ah, 8
    je .params
    cmp ah, 0x15
    je .disk_type
    cmp ah, 0x16
    je .change_line
    cmp ah, 0x17
    je .set_dasd
    cmp ah, 0x18
    je .set_media
    cmp ah, 2
    je .transfer
    cmp ah, 3
    je .transfer
    cmp ah, 4
    je .transfer
    cmp ah, 5
    je .transfer
    mov ah, 1
    jmp .result

.reset:
    cmp byte [floppy_count], 0
    je .reset_ok
    call fdc_reset
    jnc .reset_ok
    mov ah, 0x20
    mov byte [bp+saved_ax], 0
    jmp .result
.reset_ok:
    xor ah, ah
    mov byte [bp+saved_ax], 0
    jmp .result

.status:
    mov ah, [es:0x441]
    mov al, ah
    mov [bp+saved_ax], al
    jmp .result

.params:
    cmp dl, 2
    jae .bad_cmd
    movzx bx, dl
    mov al, [floppy_types+bx]
    test al, al
    jz .params_absent
    movzx si, al
    shl si, 2
    mov ch, [cs:floppy_types_table+si]
    mov cl, [cs:floppy_types_table+si+1]
    mov [bp+saved_bx], al           ; BL = CMOS drive type
    mov [bp+saved_cx], cx           ; CH = max cyl, CL = max spt
    mov dh, 1                       ; max head = 1
    mov dl, [floppy_count]
    mov [bp+saved_dx], dx
    mov word [bp+saved_es], ROM
    mov word [bp+saved_di], floppy_dbt
    xor ah, ah
    mov byte [bp+saved_ax], 0
    jmp .special
.params_absent:
    mov byte [bp+saved_bx], 0
    mov word [bp+saved_cx], 0
    mov dh, 0
    mov dl, [floppy_count]
    mov [bp+saved_dx], dx
    mov word [bp+saved_es], 0
    mov word [bp+saved_di], 0
    xor ah, ah
    mov byte [bp+saved_ax], 0
    jmp .special

.disk_type:
    cmp dl, 2
    jae .bad_cmd
    movzx bx, dl
    mov al, [floppy_types+bx]
    xor ah, ah                      ; 0 = not present
    test al, al
    jz .special
    inc ah                          ; 1 = no change line (360K)
    cmp al, 1
    je .special
    inc ah                          ; 2 = change line present (types 2..5)
    jmp .special

.change_line:
    cmp dl, 2
    jae .timeout
    movzx bx, dl
    mov al, [floppy_types+bx]
    test al, al
    jz .timeout
    cmp al, 1
    je .changed_ret
    mov [floppy_drive], dl
    mov [floppy_type], al
    call fdc_select_motor
    mov dx, 0x3f7
    in al, dx
    mov byte [es:0x440], 37
    test al, 0x80
    jnz .changed_clear
    xor ah, ah
    jmp .special
.changed_clear:
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    not al
    and [es:0x43e], al
    movzx bx, cl
    and byte [es:0x490+bx], 0xef
    call floppy_reset_media
.changed_ret:
    mov ah, 6
    jmp .result

.set_dasd:
    cmp dl, 2
    jae .timeout
    movzx bx, dl
    cmp byte [floppy_types+bx], 0
    je .timeout
    mov al, [bp+saved_ax]
    cmp al, 1
    je .dasd_360_in_360
    cmp al, 2
    je .dasd_360_in_1200
    cmp al, 3
    je .dasd_1200
    cmp al, 4
    je .dasd_720
    jmp short .dasd_ok
.dasd_360_in_360:
    mov byte [floppy_media_maxc+bx], 39
    mov byte [floppy_media_eot+bx], 9
    mov byte [floppy_media_rate+bx], 2
    jmp short .dasd_ok
.dasd_360_in_1200:
    mov byte [floppy_media_maxc+bx], 39
    mov byte [floppy_media_eot+bx], 9
    mov byte [floppy_media_rate+bx], 1
    jmp short .dasd_ok
.dasd_1200:
    mov byte [floppy_media_maxc+bx], 79
    mov byte [floppy_media_eot+bx], 15
    mov byte [floppy_media_rate+bx], 0
    jmp short .dasd_ok
.dasd_720:
    mov byte [floppy_media_maxc+bx], 79
    mov byte [floppy_media_eot+bx], 9
    mov byte [floppy_media_rate+bx], 2
.dasd_ok:
    xor ah, ah
    jmp .result

.set_media:
    cmp dl, 2
    jae .timeout
    movzx bx, dl
    mov al, [floppy_types+bx]
    test al, al
    jz .timeout
    movzx si, al
    shl si, 2
    cmp ch, [cs:floppy_types_table+si]
    ja .unsupported_media
    mov ah, cl
    and ah, 0x3f
    jz .unsupported_media
    cmp ah, [cs:floppy_types_table+si+1]
    ja .unsupported_media
    mov [floppy_media_maxc+bx], ch
    mov [floppy_media_eot+bx], ah
    mov dl, [cs:floppy_types_table+si+2]
    cmp ah, 9
    ja .set_media_rate
    mov dl, 2
    cmp al, 2
    jne .set_media_rate
    mov dl, 1
.set_media_rate:
    mov [floppy_media_rate+bx], dl
    mov word [bp+saved_es], ROM
    mov word [bp+saved_di], floppy_dbt
    xor ah, ah
    jmp .result
.unsupported_media:
    mov ah, 0x0c
    jmp .result

.bad_cmd:
    mov ah, 1
    jmp .result
.timeout:
    mov ah, 0x80
    jmp .result

.transfer:
    cmp dl, 2
    jae .bad_cmd
    movzx bx, dl
    mov bl, [floppy_types+bx]
    test bl, bl
    jz .timeout
    mov [floppy_drive], dl
    mov [floppy_type], bl
    movzx si, bl
    shl si, 2
    mov dl, [cs:floppy_types_table+si]      ; max_cyl
    mov dh, [cs:floppy_types_table+si+1]    ; max_spt
    mov [floppy_maxc], dl
    mov [floppy_eot], dh
    mov al, [bp+saved_ax]                   ; requested sector count
    test al, al
    jz .xfer_bad_param
    mov dh, [bp+saved_dx+1]                 ; caller head
    cmp dh, 1
    ja .xfer_bad_param
    cmp ch, [floppy_maxc]
    ja .xfer_not_found
    mov ah, [bp+saved_ax+1]
    cmp ah, 5
    je .check_boundary
    mov cl, [bp+saved_cx]
    and cl, 0x3f
    jz .xfer_not_found
    cmp cl, [floppy_eot]
    ja .xfer_not_found
    mov [floppy_cyl], ch
    mov [floppy_head], dh
    mov [floppy_sec], cl
    jmp short .check_boundary
.xfer_bad_param:
    mov ah, 1
    jmp .xfer_fail_zero
.xfer_not_found:
    mov ah, 4
    jmp .xfer_fail_zero

.check_boundary:
    mov ah, [bp+saved_ax+1]
    movzx ecx, byte [bp+saved_ax]
    cmp ah, 5
    je .format_len
    cmp ecx, 128
    ja .dma_boundary
    shl ecx, 9                              ; AL * 512 bytes
    jmp short .calc_phys
.format_len:
    shl ecx, 2                              ; AL * 4 bytes (C,H,R,N per sector)
.calc_phys:
    movzx eax, word [bp+saved_es]
    shl eax, 4
    movzx edx, word [bp+saved_bx]
    add eax, edx
    mov esi, eax
    add esi, ecx
    dec esi
    xor eax, esi
    test eax, 0xffff0000
    jnz .dma_boundary

    call fdc_select_motor
    ; Check disk change line before positioning/transfer (motor is now on).
    movzx si, byte [floppy_type]
    shl si, 2
    cmp byte [cs:floppy_types_table+si+3], 0
    je .ensure_recal
    mov dx, 0x3f7
    in al, dx
    test al, 0x80
    jz .ensure_recal
    ; Clear recalibration and media-established bits, step 0->1->0 to latch new disk.
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    not al
    and [es:0x43e], al
    movzx bx, cl
    and byte [es:0x490+bx], 0xef
    call floppy_reset_media
    mov al, [floppy_media_rate+bx]
    mov dx, 0x3f7
    out dx, al
    mov ah, 1                               ; seek cylinder 1
    xor ch, ch
    call fdc_seek
    jc .fdc_timeout
    call fdc_recalibrate
    jc .fdc_timeout
    mov dx, 0x3f7
    in al, dx
    test al, 0x80
    jnz .fdc_timeout                        ; still high -> empty drive
    jmp short .check_track

.ensure_recal:
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    test [es:0x43e], al
    jnz .check_track
    call fdc_recalibrate
    jc .fdc_timeout

.check_track:
    movzx bx, byte [floppy_drive]
    mov al, [floppy_media_maxc+bx]
    mov [floppy_maxc], al
    mov al, [floppy_media_eot+bx]
    mov [floppy_eot], al
    mov ah, [bp+saved_ax+1]
    cmp ah, 4
    je .do_verify
    cmp ah, 5
    je .do_format
    ; Read (AH=02h) or Write (AH=03h).
    mov ch, [bp+saved_dx+1]                 ; head
    mov ah, [bp+saved_cx+1]                 ; cylinder
    movzx bx, byte [floppy_drive]
    cmp [es:0x494+bx], ah
    je .rw_program
    call fdc_seek
    jc .seek_error
.rw_program:
    movzx ecx, byte [bp+saved_ax]
    shl ecx, 9
    dec ecx
    movzx eax, word [bp+saved_es]
    shl eax, 4
    movzx edx, word [bp+saved_bx]
    add eax, edx
    mov bl, 0x46                            ; DMA ch2: single, inc, read (to RAM)
    mov bh, 0xe6                            ; FDC Read Data (MT+MFM)
    cmp byte [bp+saved_ax+1], 3
    jne .rw_go
    mov bl, 0x4a                            ; DMA ch2: single, inc, write (from RAM)
    mov bh, 0xc5                            ; FDC Write Data (MT+MFM)
.rw_go:
    call fdc_dma_setup
    mov al, bh
    call fdc_exec_rw
    jc .fdc_timeout
    call fdc_translate_rw_error
    test ah, ah
    jnz .xfer_finish_error
    movzx bx, byte [floppy_drive]
    or byte [es:0x490+bx], 0x10
    jmp .xfer_success

.do_verify:
    ; fes_dma8237 skips DEV_SEND/MEM_SEND in DMA verify mode, so read 1 sector
    ; at a time into the 512-byte EBDA scratch buffer without touching caller RAM.
    mov eax, [identify]
    mov [saved_vbe], eax
    mov al, [bp+saved_ax]
    mov [floppy_total], al
    mov byte [floppy_done], 0
.verify_loop:
    movzx bx, byte [floppy_drive]
    mov ah, [floppy_cyl]
    cmp [es:0x494+bx], ah
    je .verify_dma
    mov ch, [floppy_head]
    call fdc_seek
    jc .verify_seek_err
.verify_dma:
    mov eax, (EBDA << 4) + identify
    mov cx, 511
    mov bl, 0x46
    call fdc_dma_setup
    mov al, 0xe6
    call fdc_exec_rw
    jc .verify_timeout
    call fdc_translate_rw_error
    test ah, ah
    jnz .verify_err
    inc byte [floppy_done]
    mov al, [floppy_done]
    cmp al, [floppy_total]
    je .verify_ok
    ; Roll over head/cylinder when the FDC wrapped back to sector 1 (using the
    ; inserted medium's sectors_per_track) or once past selected [floppy_eot].
    cmp byte [es:0x447], 1
    jne .verify_next_sec
    cmp byte [floppy_sec], 1
    ja .verify_wrap_track
.verify_next_sec:
    inc byte [floppy_sec]
    mov al, [floppy_sec]
    cmp al, [floppy_eot]
    jbe .verify_loop
.verify_wrap_track:
    mov byte [floppy_sec], 1
    xor byte [floppy_head], 1
    jnz .verify_loop
    inc byte [floppy_cyl]
    mov al, [floppy_cyl]
    cmp al, [floppy_maxc]
    jbe .verify_loop
    mov ah, 4
    jmp short .verify_err
.verify_ok:
    mov eax, [saved_vbe]
    mov [identify], eax
    movzx bx, byte [floppy_drive]
    or byte [es:0x490+bx], 0x10
    jmp .xfer_success
.verify_seek_err:
    mov eax, [saved_vbe]
    mov [identify], eax
    jmp .seek_error
.verify_timeout:
    mov eax, [saved_vbe]
    mov [identify], eax
    jmp .fdc_timeout
.verify_err:
    push ax
    mov eax, [saved_vbe]
    mov [identify], eax
    pop ax
    mov cl, [floppy_done]
    mov [bp+saved_ax], cl
    jmp .xfer_finish_error_keep_al

.do_format:
    mov ch, [bp+saved_dx+1]                 ; head
    mov ah, [bp+saved_cx+1]                 ; cylinder
    movzx bx, byte [floppy_drive]
    cmp [es:0x494+bx], ah
    je .fmt_seek_ok
    call fdc_seek
    jc .seek_error
.fmt_seek_ok:
    ; Look up INT 1Eh DBT fill byte (offset +8) and format GPL (offset +7).
    push es
    les si, [es:0x1e*4]
    mov dl, [es:si+7]                       ; GPL for format
    mov dh, [es:si+8]                       ; fill byte (F6h)
    pop es
    push dx
    movzx ecx, byte [bp+saved_ax]
    shl ecx, 2
    dec ecx
    movzx eax, word [bp+saved_es]
    shl eax, 4
    movzx edx, word [bp+saved_bx]
    add eax, edx
    mov bl, 0x4a                            ; DMA ch2: read from caller ID buffer
    call fdc_dma_setup
    pop dx
    and byte [es:0x43e], 0x7f
    mov al, 0x4d                            ; MFM Format Track
    call fdc_send_byte
    jc .fdc_timeout
    mov al, [bp+saved_dx+1]                 ; head
    shl al, 2
    or al, [floppy_drive]
    call fdc_send_byte
    jc .fdc_timeout
    mov al, 2                               ; 512 bytes/sector
    call fdc_send_byte
    jc .fdc_timeout
    mov al, [bp+saved_ax]                   ; sectors per track
    call fdc_send_byte
    jc .fdc_timeout
    mov al, dl                              ; format GPL
    call fdc_send_byte
    jc .fdc_timeout
    mov al, dh                              ; fill byte
    call fdc_send_byte
    jc .fdc_timeout
    call fdc_wait_irq
    jc .fdc_timeout
    call fdc_read_results
    jc .fdc_timeout
    call fdc_translate_rw_error
    test ah, ah
    jnz .xfer_finish_error
    movzx bx, byte [floppy_drive]
    or byte [es:0x490+bx], 0x10
    mov byte [bp+saved_ax], 0
    mov byte [es:0x440], 37
    jmp .result

.seek_error:
    call fdc_reset
    mov ah, 0x40
    jmp short .xfer_finish_error

.fdc_timeout:
    call fdc_reset
    mov ah, 0x80
    jmp short .xfer_finish_error

.dma_boundary:
    mov ah, 9
.xfer_fail_zero:
    mov byte [bp+saved_ax], 0
    jmp short .result

.xfer_finish_error:
    mov byte [bp+saved_ax], 0
    cmp ah, 3
    je .xfer_finish_error_keep_al
    cmp ah, 6
    je .xfer_finish_error_keep_al
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    not al
    and [es:0x43e], al
.xfer_finish_error_keep_al:
    mov byte [es:0x440], 37
    jmp short .result

.xfer_success:
    mov byte [es:0x440], 37
    xor ah, ah
    jmp short .result

.special:
    xor al, al
    jmp short .return
.result:
    mov al, ah
.return:
    cli
    mov [es:0x441], al
    mov [bp+saved_ax+1], ah
    test al, al
    popad
    pop es
    pop ds
    jz success
    jmp failure

; Turn on motor bit for [floppy_drive], select it in DOR, hold motor timeout
; at 0xFF until the operation finishes, and program CCR rate.
; Expects DS = EBDA, ES = 0. Clobbers AX, BX, CX, DX, SI.
fdc_select_motor:
    mov byte [es:0x440], 0xff
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    or [es:0x43f], al
    and byte [es:0x43f], 0xcf
    mov bl, cl
    shl bl, 4
    or [es:0x43f], bl
    mov al, [es:0x43f]
    and al, 0x0f
    shl al, 4
    or al, 0x0c
    or al, cl
    mov dx, 0x3f2
    out dx, al
    movzx bx, byte [floppy_drive]
    mov al, [floppy_media_rate+bx]
    mov dx, 0x3f7
    out dx, al
    ret

; Reset the 82077AA controller, run 4x Sense Interrupt Status, and Specify.
; Expects ES = 0. Returns CF set on timeout. Clobbers AX, CX, DX.
fdc_reset:
    mov al, 6                       ; mask DMA channel 2 before resetting FDC
    out 0x0a, al
    and byte [es:0x43e], 0x7c       ; clear IRQ6 + recal flags
    mov byte [es:0x43f], 0
    mov word [es:0x494], 0
    mov dx, 0x3f2
    mov al, 0x08
    out dx, al
    mov cx, 2000
.hold:
    in al, 0x61
    loop .hold
    and byte [es:0x43e], 0x7f
    mov al, 0x0c
    out dx, al
    call fdc_wait_irq
    jc .fail
    mov cx, 4
.sense:
    push cx
    mov al, 0x08
    call fdc_send_byte
    jc .sense_pop_fail
    call fdc_read_results
    jc .sense_pop_fail
    pop cx
    loop .sense
    mov al, 0x03                    ; Specify
    call fdc_send_byte
    jc .fail
    mov al, [cs:floppy_dbt]         ; SRT/HUT
    call fdc_send_byte
    jc .fail
    mov al, [cs:floppy_dbt+1]       ; HLT/ND=0
    call fdc_send_byte
    jc .fail
    xor al, al
    mov dx, 0x3f7
    out dx, al
    clc
    ret
.sense_pop_fail:
    pop cx
.fail:
    stc
    ret

; Recalibrate [floppy_drive]. Updates [0x43e] and [0x494+drive] on success.
; Expects DS = EBDA, ES = 0. Returns CF set on error/timeout.
fdc_recalibrate:
    and byte [es:0x43e], 0x7f
    mov al, 0x07
    call fdc_send_byte
    jc .fail
    mov al, [floppy_drive]
    call fdc_send_byte
    jc .fail
    call fdc_wait_irq
    jc .fail
    mov al, 0x08
    call fdc_send_byte
    jc .fail
    call fdc_read_results
    jc .fail
    test byte [es:0x442], 0xc0
    jnz .fail
    mov cl, [floppy_drive]
    mov al, 1
    shl al, cl
    or [es:0x43e], al
    movzx bx, cl
    mov byte [es:0x494+bx], 0
    clc
    ret
.fail:
    stc
    ret

; Seek [floppy_drive] head CH to cylinder AH. Updates [0x494+drive] on success.
; Expects DS = EBDA, ES = 0. Returns CF set on error/timeout.
fdc_seek:
    push bx
    push dx
    mov bl, ah                      ; target cylinder
    mov bh, ch                      ; head
    and byte [es:0x43e], 0x7f
    mov al, 0x0f
    call fdc_send_byte
    jc .fail
    mov al, bh
    shl al, 2
    or al, [floppy_drive]
    call fdc_send_byte
    jc .fail
    mov al, bl
    call fdc_send_byte
    jc .fail
    call fdc_wait_irq
    jc .fail
    mov al, 0x08
    call fdc_send_byte
    jc .fail
    call fdc_read_results
    jc .fail
    test byte [es:0x442], 0xc0
    jnz .fail
    push di
    movzx di, byte [floppy_drive]
    mov [es:0x494+di], bl
    pop di
    pop dx
    pop bx
    clc
    ret
.fail:
    pop dx
    pop bx
    stc
    ret

; Program DMA1 channel 2. EAX = 24-bit phys addr, CX = count-1, BL = mode (46h/4Ah).
; Preserves ES. Clobbers AL.
fdc_dma_setup:
    push eax
    cli
    mov al, 6                       ; mask channel 2
    out 0x0a, al
    xor al, al                      ; clear flip-flop
    out 0x0c, al
    mov al, bl
    out 0x0b, al
    pop eax
    push eax
    out 0x04, al                    ; address low
    mov al, ah
    out 0x04, al                    ; address high
    shr eax, 16
    out 0x81, al                    ; page
    mov al, cl
    out 0x05, al                    ; count low
    mov al, ch
    out 0x05, al                    ; count high
    mov al, 2                       ; unmask channel 2
    out 0x0a, al
    sti
    pop eax
    ret

; Write command/parameter byte AL to FDC FIFO (3F5h). Returns CF set on timeout.
fdc_send_byte:
    push ax
    push ecx
    push dx
    mov ah, al
    mov dx, 0x3f4
    mov ecx, 0x100000
.wait:
    in al, dx
    and al, 0xc0
    cmp al, 0x80
    je .send
    dec ecx
    jnz .wait
    pop dx
    pop ecx
    pop ax
    stc
    ret
.send:
    inc dx
    mov al, ah
    out dx, al
    pop dx
    pop ecx
    pop ax
    clc
    ret

; Wait for IRQ6 flag [0x43e] bit 7. Expects ES = 0. Returns CF set on timeout.
fdc_wait_irq:
    push ax
    push dx
    mov dx, [es:0x46c]
.wait:
    test byte [es:0x43e], 0x80
    jnz .got
    sti
    nop
    mov ax, [es:0x46c]
    sub ax, dx
    cmp ax, 20                      ; ~1.1 s (> 500 ms spin-up + max xfer)
    jb .wait
    pop dx
    pop ax
    stc
    ret
.got:
    and byte [es:0x43e], 0x7f
    pop dx
    pop ax
    clc
    ret

; Read up to 7 result bytes into BDA 0442h-0448h while FDC busy (MSR bit 4) stays set.
; Expects ES = 0. Returns CF set on timeout.
fdc_read_results:
    push ax
    push bx
    push ecx
    push dx
    xor bx, bx
.next:
    mov dx, 0x3f4
    mov ecx, 0x100000
.wait:
    in al, dx
    test al, 0x80
    jnz .ready
    dec ecx
    jnz .wait
    pop dx
    pop ecx
    pop bx
    pop ax
    stc
    ret
.ready:
    test al, 0x10
    jz .done
    test al, 0x40
    jz .done
    inc dx
    in al, dx
    cmp bx, 7
    jae .next
    mov [es:0x442+bx], al
    inc bx
    jmp short .next
.done:
    pop dx
    pop ecx
    pop bx
    pop ax
    clc
    ret

; Issue a 9-byte FDC Read/Write Data command (opcode in AL) and wait for results.
; Expects DS = EBDA, ES = 0. Returns CF set on timeout.
fdc_exec_rw:
    and byte [es:0x43e], 0x7f
    call fdc_send_byte
    jc .fail
    mov al, [floppy_head]
    shl al, 2
    or al, [floppy_drive]
    call fdc_send_byte
    jc .fail
    mov al, [floppy_cyl]
    call fdc_send_byte
    jc .fail
    mov al, [floppy_head]
    call fdc_send_byte
    jc .fail
    mov al, [floppy_sec]
    call fdc_send_byte
    jc .fail
    mov al, 2                               ; N = 2 (512 bytes/sector)
    call fdc_send_byte
    jc .fail
    mov al, [floppy_eot]
    call fdc_send_byte
    jc .fail
    mov al, 0x1b                            ; GPL
    call fdc_send_byte
    jc .fail
    mov al, 0xff                            ; DTL
    call fdc_send_byte
    jc .fail
    call fdc_wait_irq
    jc .fail
    jmp fdc_read_results
.fail:
    stc
    ret

; Translate FDC ST0/ST1 at 0442h/0443h into BIOS INT 13h AH status. Expects ES = 0.
fdc_translate_rw_error:
    mov al, [es:0x442]
    test al, 0xc0
    jz .ok
    test al, 0x08
    jnz .not_ready
    mov al, [es:0x443]
    test al, 0x02
    jnz .wp
    test al, 0x10
    jnz .overrun
    test al, 0x20
    jnz .crc
    test al, 0x85
    jnz .not_found
    mov ah, 0x20
    ret
.ok:
    xor ah, ah
    ret
.not_ready:
    mov ah, 0x80
    ret
.wp:
    mov ah, 3
    ret
.overrun:
    mov ah, 8
    ret
.crc:
    mov ah, 0x10
    ret
.not_found:
    mov ah, 4
    ret
