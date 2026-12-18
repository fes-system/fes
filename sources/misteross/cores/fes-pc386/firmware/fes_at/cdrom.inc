; SPDX-License-Identifier: GPL-3.0-only
; ATAPI CD-ROM detection, El Torito boot (no-emulation & floppy emulation),
; and INT 13h CD/emulation services on secondary IDE master (170h-177h, 376h).
; DS = EBDA for internal helpers.

; Poll secondary IDE status until BSY clears. Returns AL = status, CF set on timeout.
atapi_wait_not_busy:
    mov dx, 0x177
    mov ecx, 0x400000
.poll:
    in al, dx
    test al, 0x80
    jz .ready
    dec ecx
    jnz .poll
    stc
    ret
.ready:
    clc
    ret

; Send 12-byte CDB at EBDA:cd_cdb via PACKET (A0h) with BCL in CX, then drain all
; data-in DRQ chunks (streaming [cd_skip_words] ignored, [cd_keep_words] to ES:DI).
; Preserves ES, updates DI. Returns CF=0 on success, CF=1 on ERR or timeout.
atapi_packet_pio:
    cmp byte [cd_present], 0
    je .fail_no_nien
    push cx
    call atapi_wait_not_busy
    pop cx
    jc .fail_no_nien
    mov dx, 0x376
    mov al, 0x02                    ; nIEN=1 during polled BIOS transfer
    out dx, al
    mov dx, 0x171
    xor al, al                      ; PIO mode, no overlap/DMA
    out dx, al
    mov dx, 0x174
    mov al, cl
    out dx, al
    inc dx                          ; 175h
    mov al, ch
    out dx, al
    inc dx                          ; 176h
    mov al, 0xa0                    ; secondary master
    out dx, al
    inc dx                          ; 177h
    mov al, 0xa0                    ; PACKET command
    out dx, al
    call atapi_wait_not_busy
    jc .fail
    test al, 0x01
    jnz .fail
    test al, 0x08
    jz .fail
    mov si, cd_cdb
    mov dx, 0x170
    mov cx, 6
    rep outsw

.chunk_loop:
    call atapi_wait_not_busy
    jc .fail
    test al, 0x08                   ; DRQ set?
    jz .check_done
    mov dx, 0x174
    in al, dx
    mov bl, al
    inc dx                          ; 175h
    in al, dx
    mov bh, al                      ; BX = chunk byte count
    inc bx
    shr bx, 1                       ; BX = chunk word count
    jz .chunk_loop
    mov dx, 0x170
.word_loop:
    in ax, dx
    cmp word [cd_skip_words], 0
    je .maybe_keep
    dec word [cd_skip_words]
    jmp short .next_word
.maybe_keep:
    cmp word [cd_keep_words], 0
    je .next_word
    stosw
    dec word [cd_keep_words]
.next_word:
    dec bx
    jnz .word_loop
    jmp short .chunk_loop

.check_done:
    test al, 0x21                   ; ERR or DF
    jnz .fail
    mov dx, 0x376
    xor al, al
    out dx, al
    clc
    ret
.fail:
    mov dx, 0x376
    xor al, al
    out dx, al
.fail_no_nien:
    stc
    ret

; Clear EBDA:cd_cdb (12 bytes). Clobbers CX, SI.
atapi_clear_cdb:
    xor ax, ax
    mov si, cd_cdb
    mov cx, 6
.clr:
    mov [si], ax
    add si, 2
    loop .clr
    ret

; Probe secondary IDE master (170h) for an ATAPI CD-ROM during POST. DS = EBDA.
detect_cdrom:
    mov byte [cd_present], 0
    mov byte [cd_emu_active], 0
    mov dx, 0x176
    mov al, 0xa0
    out dx, al
    mov dx, 0x376
    in al, dx
    in al, dx
    mov dx, 0x177
    in al, dx
    cmp al, 0xff
    je .absent
    cmp al, 0x00
    je .absent
    mov al, 0x02                    ; nIEN=1 during identify
    mov dx, 0x376
    out dx, al
    call atapi_wait_not_busy
    jc .fail
    mov dx, 0x177
    mov al, 0xa1                    ; IDENTIFY PACKET DEVICE
    out dx, al
    mov dx, 0x376
    in al, dx
    call atapi_wait_not_busy
    jc .fail
    test al, 0x01
    jnz .fail
    test al, 0x08
    jz .fail
    push es
    push ds
    pop es
    mov di, identify
    mov dx, 0x170
    mov cx, 256
    rep insw
    pop es
    call atapi_wait_not_busy
    jc .fail
    test al, 0x21
    jnz .fail
    mov ax, [identify]
    and ax, 0xdf00
    cmp ax, 0x8500                  ; ATAPI (10b) + CD-ROM (05h)
    jne .fail
    mov byte [cd_present], 1
    mov dx, 0x376
    xor al, al                      ; re-enable IRQ15
    out dx, al
    in al, 0xa1
    and al, 0x7f                    ; unmask IRQ15 on slave PIC
    out 0xa1, al
    ret
.fail:
    mov dx, 0x376
    xor al, al
    out dx, al
.absent:
    ret

; Issue TEST UNIT READY, clearing Unit Attention via REQUEST SENSE up to 4 times.
; Returns CF=0 when medium is ready. Clobbers AX, BX, CX, DX, SI, DI.
atapi_ready:
    mov cx, 4
.try:
    push cx
    call atapi_clear_cdb
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 0
    xor cx, cx
    call atapi_packet_pio
    jnc .ready
    call atapi_clear_cdb
    mov byte [cd_cdb], 0x03         ; REQUEST SENSE
    mov byte [cd_cdb+4], 18
    mov word [cd_skip_words], 9     ; drain 18 bytes without buffer
    mov word [cd_keep_words], 0
    mov cx, 18
    call atapi_packet_pio
    pop cx
    loop .try
    stc
    ret
.ready:
    pop cx
    clc
    ret

; Read 1 CD sector (2048 bytes) at LBA EAX via READ(10), skipping [cd_skip_words]
; and storing [cd_keep_words] to ES:DI. Preserves ES, updates DI.
atapi_read_sector:
    push eax
    call atapi_clear_cdb
    pop eax
    mov byte [cd_cdb], 0x28         ; READ(10)
    xchg al, ah
    rol eax, 16
    xchg al, ah
    mov [cd_cdb+2], eax
    mov byte [cd_cdb+8], 1          ; 1 CD block (2048 bytes)
    mov cx, 2048
    jmp atapi_packet_pio

; Populate the 19-byte El Torito specification packet at EBDA:cd_spec_pkt.
; Inputs: DS = EBDA. Clobbers AX, CX, DI.
cdrom_fill_spec_pkt:
    push es
    push ds
    pop es
    xor ax, ax
    mov di, cd_spec_pkt
    mov cx, 19
    rep stosb
    pop es
    mov byte [cd_spec_pkt+0], 0x13
    mov al, [cd_media_type]
    mov [cd_spec_pkt+1], al
    mov al, [cd_boot_drive]
    mov [cd_spec_pkt+2], al
    mov eax, [cd_boot_lba]
    mov [cd_spec_pkt+4], eax
    mov ax, [cd_load_seg]
    mov [cd_spec_pkt+12], ax
    mov ax, [cd_sec_count]
    mov [cd_spec_pkt+14], ax
    cmp byte [cd_emu_active], 2
    jne .done
    mov al, [cd_floppy_maxc]
    mov [cd_spec_pkt+16], al
    mov al, [cd_floppy_spt]
    mov [cd_spec_pkt+17], al
    mov byte [cd_spec_pkt+18], 1    ; max head = 1
.done:
    ret

; Attempt El Torito CD-ROM boot. Jumps to boot image on success; returns if not bootable.
; Expects CS = F000h, interrupts enabled.
boot_cdrom:
    push word EBDA
    pop ds
    cmp byte [cd_present], 0
    je .fail
    call atapi_ready
    jc .fail

    ; Read Primary/Boot Record Volume Descriptor at LBA 17 to 0000:7C00
    xor ax, ax
    mov es, ax
    mov di, 0x7c00
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 1024
    mov eax, 17
    call atapi_read_sector
    jc .fail

    ; Check Boot Record Volume Descriptor signature & "EL TORITO SPECIFICATION"
    cmp byte [es:0x7c00], 0x00
    jne .fail
    mov si, str_eltorito
    mov di, 0x7c01
    mov cx, 29
.cmp_br:
    cs lodsb
    cmp al, [es:di]
    jne .fail
    inc di
    loop .cmp_br

    ; Read Boot Catalog at LBA [es:0x7c47]
    mov eax, [es:0x7c47]
    mov di, 0x7c00
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 1024
    call atapi_read_sector
    jc .fail

    ; Validate El Torito Validation Entry checksum (16 words sum to 0) and 55 AAh marker
    cmp byte [es:0x7c00], 0x01
    jne .fail
    cmp word [es:0x7c1e], 0xaa55
    jne .fail
    xor ax, ax
    mov si, 0x7c00
    mov cx, 16
.sum_val:
    add ax, [es:si]
    add si, 2
    loop .sum_val
    test ax, ax
    jnz .fail

    ; Validate Initial/Default Entry (+0x20)
    cmp byte [es:0x7c20], 0x88      ; bootable
    jne .fail
    mov al, [es:0x7c21]
    and al, 0x0f
    mov [cd_media_type], al
    mov ax, [es:0x7c22]
    test ax, ax
    jnz .have_seg
    mov ax, 0x07c0
.have_seg:
    mov [cd_load_seg], ax
    mov ax, [es:0x7c26]
    test ax, ax
    jnz .have_cnt
    inc ax
.have_cnt:
    mov [cd_sec_count], ax
    mov eax, [es:0x7c28]
    mov [cd_boot_lba], eax

    mov al, [cd_media_type]
    test al, al
    jz .no_emu
    cmp al, 1
    je .emu_120
    cmp al, 2
    je .emu_144
    cmp al, 3
    je .emu_288
.fail:
    push word 0
    pop ds
    ret

.emu_120:
    mov byte [cd_floppy_type], 2
    mov byte [cd_floppy_maxc], 79
    mov byte [cd_floppy_spt], 15
    jmp short .load_floppy
.emu_144:
    mov byte [cd_floppy_type], 4
    mov byte [cd_floppy_maxc], 79
    mov byte [cd_floppy_spt], 18
    jmp short .load_floppy
.emu_288:
    mov byte [cd_floppy_type], 5
    mov byte [cd_floppy_maxc], 79
    mov byte [cd_floppy_spt], 36
.load_floppy:
    xor ax, ax
    mov es, ax
    mov di, 0x7c00
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 256   ; first 512B boot sector
    mov eax, [cd_boot_lba]
    call atapi_read_sector
    jc .fail
    cmp word [es:0x7dfe], 0xaa55
    jne .fail
    mov byte [cd_emu_active], 2
    mov byte [cd_boot_drive], 0x00
    mov byte [cd_last_status], 0
    call cdrom_fill_spec_pkt
    or byte [es:0x410], 0x01        ; report floppy present while emulated
    stage 0x7c
    xor ax, ax
    mov ds, ax
    mov ss, ax
    mov sp, 0x7c00
    xor dx, dx
    jmp 0:0x7c00

.no_emu:
    mov cx, [cd_sec_count]
    add cx, 3
    shr cx, 2                       ; 2048-byte CD sectors to load
    test cx, cx
    jnz .load_loop_init
    inc cx
.load_loop_init:
    mov ax, [cd_load_seg]
    mov es, ax
    mov eax, [cd_boot_lba]
.load_loop:
    push cx
    push eax
    push es
    xor di, di
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 1024
    call atapi_read_sector
    pop es
    pop eax
    pop cx
    jc .fail
    inc eax
    mov bx, es
    add bx, 0x80                    ; +2048 bytes
    mov es, bx
    loop .load_loop

    mov byte [cd_emu_active], 1
    mov byte [cd_boot_drive], 0xe0
    mov byte [cd_last_status], 0
    call cdrom_fill_spec_pkt
    stage 0x7c
    mov bx, [cd_load_seg]
    xor ax, ax
    mov ds, ax
    mov es, ax
    cli
    mov ss, ax
    mov sp, 0x7c00
    sti
    push bx
    push word 0
    xor dx, dx
    mov dl, 0xe0
    retf

str_eltorito:
    db 'CD001', 0x01, 'EL TORITO SPECIFICATION'

; ---- INT 13h CD-ROM & El Torito Emulation Dispatchers (DS = EBDA) ---------

; INT 13h AH=4Bh (El Torito Disk Emulation Termination / Status)
cdrom_int13_4b:
    cmp byte [cd_emu_active], 0
    je .bad
    cmp al, 1
    ja .bad
    cmp dl, 0x7f
    je .match
    cmp dl, [cd_boot_drive]
    jne .bad
.match:
    mov es, [bp+saved_ds]
    mov di, [bp+saved_si]
    mov si, cd_spec_pkt
    mov cx, 19
    rep movsb
    cmp byte [bp+saved_ax], 0       ; AL=0 -> terminate emulation
    jne .done
    cmp byte [cd_emu_active], 2
    jne .clear_emu
    cmp byte [floppy_count], 0
    jne .clear_emu
    push word 0
    pop es
    and byte [es:0x410], 0xfe
.clear_emu:
    mov byte [cd_emu_active], 0
.done:
    xor ah, ah
    jmp cdrom_special
.bad:
    mov ah, 1
    jmp cdrom_result

; INT 13h for El Torito no-emulation drive (DL=0xE0)
cdrom_noemu_int13:
    cmp ah, 0x00
    je .reset
    cmp ah, 0x01
    je .status
    cmp ah, 0x41
    je .extensions
    cmp ah, 0x42
    je .ext_read
    cmp ah, 0x48
    je .ext_params
    mov ah, 1
    jmp cdrom_result

.reset:
    call atapi_ready
    jc .not_ready
    xor ah, ah
    jmp cdrom_result
.status:
    mov ah, [cd_last_status]
    mov al, ah
    jmp cdrom_return
.extensions:
    cmp bx, 0x55aa
    jne .bad
    mov word [bp+saved_bx], 0xaa55
    mov word [bp+saved_cx], 5       ; EDD + removable/CD-ROM
    mov ah, 0x21
    jmp cdrom_special
.ext_params:
    mov es, [bp+saved_ds]
    cmp word [es:si], 26
    jb .bad
    mov word [es:si], 26
    mov word [es:si+2], 4           ; removable
    xor eax, eax
    mov [es:si+4], eax
    mov [es:si+8], eax
    mov [es:si+12], eax
    mov dword [es:si+16], 0x00080000
    mov [es:si+20], eax
    mov word [es:si+24], 2048
    xor ah, ah
    jmp cdrom_special
.ext_read:
    mov es, [bp+saved_ds]
    cmp byte [es:si], 0x10
    jb .bad
    cmp dword [es:si+12], 0
    jne .range
    mov cx, [es:si+2]               ; 2048B blocks requested
    mov word [es:si+2], 0
    test cx, cx
    jz .read_zero
    mov eax, [es:si+8]
    mov di, [es:si+4]
    mov es, [es:si+6]
    mov bx, es
    mov dx, di
    shr dx, 4
    add bx, dx
    jc .boundary
    mov es, bx
    and di, 15
    xor bx, bx                      ; completed blocks
    sti
.read_loop:
    push cx
    push bx
    push eax
    push di
    mov word [cd_skip_words], 0
    mov word [cd_keep_words], 1024
    call atapi_read_sector
    pop di
    pop eax
    pop bx
    pop cx
    jc .io_err_loop
    inc bx
    inc eax
    dec cx
    jz .read_ok
    mov dx, es
    add dx, 0x80
    jc .boundary_prog
    mov es, dx
    jmp short .read_loop
.read_zero:
    xor ah, ah
    jmp cdrom_result
.read_ok:
    mov es, [bp+saved_ds]
    mov si, [bp+saved_si]
    mov [es:si+2], bx
    xor ah, ah
    jmp cdrom_result
.io_err_loop:
    mov es, [bp+saved_ds]
    mov si, [bp+saved_si]
    mov [es:si+2], bx
    mov ah, 0x20
    jmp cdrom_result
.boundary_prog:
    mov es, [bp+saved_ds]
    mov si, [bp+saved_si]
    mov [es:si+2], bx
.boundary:
    mov ah, 9
    jmp cdrom_result
.not_ready:
    mov ah, 0x80
    jmp cdrom_result
.range:
    mov ah, 4
    jmp cdrom_result
.bad:
    mov ah, 1
    jmp cdrom_result

; INT 13h for El Torito floppy emulation (DL=0x00)
cdrom_floppy_int13:
    cmp ah, 0x00
    je .reset
    cmp ah, 0x01
    je .status
    cmp ah, 0x02
    je .read
    cmp ah, 0x04
    je .verify
    cmp ah, 0x08
    je .params
    cmp ah, 0x15
    je .disk_type
    cmp ah, 0x16
    je .change_line
    cmp ah, 0x03
    je .wp
    cmp ah, 0x05
    je .wp
    mov ah, 1
    jmp cdrom_result

.reset:
    xor ah, ah
    mov byte [bp+saved_ax], 0
    jmp cdrom_result
.status:
    mov ah, [cd_last_status]
    mov al, ah
    jmp cdrom_return
.wp:
    mov byte [bp+saved_ax], 0
    mov ah, 3
    jmp cdrom_result
.disk_type:
    mov ah, 1                       ; floppy without change-line
    xor al, al
    jmp cdrom_return
.change_line:
    xor ah, ah
    jmp cdrom_result
.params:
    movzx ax, byte [cd_floppy_type]
    mov [bp+saved_bx], ax
    mov ch, [cd_floppy_maxc]
    mov cl, [cd_floppy_spt]
    mov [bp+saved_cx], cx
    mov dh, 1
    mov dl, [floppy_count]
    test dl, dl
    jnz .have_cnt
    inc dl
.have_cnt:
    mov [bp+saved_dx], dx
    mov word [bp+saved_es], ROM
    mov word [bp+saved_di], floppy_dbt
    xor ah, ah
    mov byte [bp+saved_ax], 0
    jmp cdrom_special
.verify:
    movzx cx, byte [bp+saved_ax]
    mov [bp+saved_ax], cl
    xor ah, ah
    jmp cdrom_result
.read:
    ; Convert CHS (CH=cyl, DH=head, CL[5:0]=sec) to 512B LBA inside emulated floppy
    cmp dh, 1
    ja .range
    cmp ch, [cd_floppy_maxc]
    ja .range
    test cl, 0xc0
    jnz .range
    mov al, cl
    and al, 0x3f
    jz .range
    cmp al, [cd_floppy_spt]
    ja .range
    movzx esi, ch                   ; cyl
    shl esi, 1                      ; * 2 heads
    movzx edx, dh
    add esi, edx
    movzx edx, byte [cd_floppy_spt]
    imul esi, edx
    movzx edx, al
    dec edx
    add esi, edx                    ; ESI = 512B linear sector

    movzx cx, byte [bp+saved_ax]    ; AL = 512B sectors requested
    mov byte [bp+saved_ax], 0
    test cx, cx
    jz .read_done
    mov di, [bp+saved_bx]
    mov es, [bp+saved_es]
    mov ax, es
    mov dx, di
    shr dx, 4
    add ax, dx
    jc .boundary
    mov es, ax
    and di, 15
    xor bx, bx                      ; completed 512B sectors
    sti
.floppy_loop:
    ; Group consecutive 512B sectors within the same 2048B CD sector
    mov eax, esi
    and eax, 3                      ; slot 0..3 inside CD sector
    mov dx, 4
    sub dx, ax                      ; max consecutive 512B sectors in this CD sector
    cmp cx, dx
    jae .use_dx
    mov dx, cx
.use_dx:
    push dx
    shl ax, 8
    mov [cd_skip_words], ax         ; skip = slot * 256 words
    mov ax, dx
    shl ax, 8
    mov [cd_keep_words], ax         ; keep = chunk_secs * 256 words
    mov eax, esi
    shr eax, 2
    add eax, [cd_boot_lba]          ; target CD LBA
    push cx
    push bx
    push esi
    push di
    call atapi_read_sector
    pop di
    pop esi
    pop bx
    pop cx
    pop dx
    jc .read_err
    movzx edx, dx
    add bx, dx
    add esi, edx
    sub cx, dx
    jz .read_done_cnt
    shl dx, 5                       ; chunk_secs * 32 paragraphs (512B each)
    mov ax, es
    add ax, dx
    jc .boundary_cnt
    mov es, ax
    jmp short .floppy_loop
.read_done_cnt:
    mov [bp+saved_ax], bl
.read_done:
    xor ah, ah
    jmp cdrom_result
.read_err:
    mov [bp+saved_ax], bl
    mov ah, 0x20
    jmp cdrom_result
.boundary_cnt:
    mov [bp+saved_ax], bl
.boundary:
    mov ah, 9
    jmp cdrom_result
.range:
    mov ah, 4
    jmp cdrom_result

cdrom_special:
    xor al, al
    jmp cdrom_return
cdrom_result:
    mov al, ah
cdrom_return:
    cli
    mov [cd_last_status], al
    cmp byte [cd_emu_active], 2
    jne .skip_bda_fdc
    push word 0
    pop es
    mov [es:0x441], al
.skip_bda_fdc:
    mov [bp+saved_ax+1], ah
    test al, al
    popad
    pop es
    pop ds
    jz success
    jmp failure
