; SPDX-License-Identifier: GPL-3.0-only
; One ATA primary master. CHS and EDD share the same bounded LBA28 path.
; DS = EBDA. Poll the primary status register to acknowledge each event.
ata_idle:
    mov dx, 0x1f7
    mov ecx, 0x400000
.poll:
    in al, dx
    cmp al, 0xff
    je .fail
    or al, al
    jz .fail
    test al, 0x80
    jz .ready
    dec ecx
    jnz .poll
.fail:
    stc
.ready:
    ret

ata_drq:
    call ata_idle
    jc .end
    and al, 0x29                    ; ERR, DRQ, DF
    cmp al, 8
    je .end
    stc
.end:
    ret

detect_disk:
    push ds
    pop es
    mov dx, 0x1f6
    mov al, 0xa0
    out dx, al
    call ata_idle
    jc .absent
    mov al, 0xec
    out dx, al
    call ata_drq
    jc .absent
    mov dx, 0x1f0
    mov di, identify
    mov cx, 256
    rep insw
    call ata_idle
    jc .absent
    test al, 0x29
    jnz .absent
    test byte [identify+99], 2      ; must support LBA
    jz .absent
    mov eax, [identify+120]
    test eax, eax
    jz .absent
    cmp eax, 0x10000000
    ja .absent
    mov [sectors], eax
    mov ax, [identify+2]
    mov [cylinders], ax
    mov al, [identify+6]
    mov [heads], al
    mov al, [identify+12]
    mov [spt], al
    call translate
    cmp word [cylinders], 0
    je .invalid
    cmp byte [heads], 0
    je .invalid
    cmp byte [spt], 0
    je .invalid
    ; A legacy caller can inspect the completed task file (WfW WDCTRL).
    ; Use CHS commands only when the BIOS geometry matches the current
    ; hardware geometry. EDD and translated disks keep LBA28.
    movzx ax, byte [heads]
    cmp al, 16
    ja .translated
    cmp ax, [identify+110]
    jne .translated
    movzx ax, byte [spt]
    cmp ax, [identify+112]
    jne .translated
    mov ax, [cylinders]
    cmp ax, [identify+108]
    ja .translated
    mov byte [native_chs], 1
.translated:
    mov ax, [cylinders]
    mov [fdpt+12], ax
    mov word [fdpt+5], 0xffff
    mov byte [fdpt+8], 0xc0
    cmp byte [heads], 8
    jbe .model
    or byte [fdpt+8], 8
.model:
    mov si, identify+54
    mov di, disk_model
    mov cx, 16
.copy:
    lodsw
    xchg ah, al
    stosw
    loop .copy
    push word 0
    pop es
    mov word [es:0x104], fdpt      ; INT 41h
    mov word [es:0x106], EBDA
    mov byte [es:0x475], 1
    in al, 0xa1
    and al, 0xbf                    ; IRQ14 must be available to protected-mode disk drivers
    out 0xa1, al
    ret
.invalid:
    mov dword [sectors], 0
.absent:
    ret

; CMOS 39h is the launcher's physical-to-logical CHS policy. Only the
; geometry exported to software changes. The ATA geometry is untouched.
translate:
    mov al, 0x39
    call cmos_read
    and al, 3
    jz .clip
    cmp al, 1
    je .lba
    cmp al, 3
    jne .large
    mov ax, [cylinders]             ; R-ECHS starts with 15 heads
    mov bx, 16
    mul bx
    dec bx
    div bx
    mov [cylinders], ax
    mov [heads], bl
.large:
    cmp word [cylinders], 1024
    jbe .done
    shr word [cylinders], 1
    shl byte [heads], 1
    jnc .large
    mov byte [heads], 0             ; invalid translation
    ret
.lba:
    mov byte [spt], 63
    mov eax, [sectors]
    mov ebx, 63
    xor edx, edx
    div ebx
    mov edx, eax
    shr edx, 10
    mov ebx, 16
.grow:
    cmp edx, ebx
    jbe .divide
    shl bx, 1
    cmp bx, 256
    jb .grow
    dec bx
.divide:
    mov [heads], bl
    xor edx, edx
    div ebx
    mov [cylinders], ax
.clip:
    cmp word [cylinders], 1024
    jbe .done
    mov word [cylinders], 1024
.done:
    ret

; BP addresses the caller's saved registers, including the high halves.
; On success leave all input registers alone except documented results.
saved_ds equ -2
saved_es equ -4
saved_ax equ -8
saved_cx equ -12
saved_dx equ -16
saved_bx equ -20
saved_si equ -32
saved_di equ -36

disk:
    push bp
    mov bp, sp
    push ds
    push es
    pushad
    cld
    push word EBDA
    pop ds
    cmp ah, 0x4b
    je cdrom_int13_4b
    cmp byte [cd_emu_active], 1
    jne .check_cd_floppy
    cmp dl, 0xe0
    je cdrom_noemu_int13
.check_cd_floppy:
    cmp byte [cd_emu_active], 2
    jne .no_cd_emu
    test dl, dl
    jz cdrom_floppy_int13
.no_cd_emu:
    cmp dl, 0x80
    jb floppy_disk
    jne .bad
    cmp dword [sectors], 0
    je .bad
    cmp ah, 0
    je .reset
    cmp ah, 1
    je .status
    cmp ah, 8
    je .geometry
    cmp ah, 0x15
    je .type
    test byte [settings], CHS_ONLY
    jz .check_edd
    cmp ah, 0x40
    jae .bad
.check_edd:
    cmp ah, 0x41
    je .extensions
    cmp ah, 0x48
    je .parameters
    cmp ah, 0x42
    je .packet
    cmp ah, 0x43
    je .packet
    cmp ah, 2
    je .chs
    cmp ah, 3
    jne .bad
.chs:
    ; The cylinder high bits are CL[7:6]. Reject a bad starting CHS
    ; before converting to the zero-based LBA used for the whole request.
    mov di, bx
    movzx ebx, al
    movzx eax, cl
    and al, 0xc0
    shl ax, 2
    mov al, ch
    cmp ax, [cylinders]
    jae .range
    cmp dh, [heads]
    jae .range
    movzx esi, byte [heads]
    imul eax, esi
    movzx esi, dh
    add eax, esi
    movzx esi, byte [spt]
    imul eax, esi
    and ecx, 63
    dec cx
    cmp cl, [spt]
    jae .range
    add eax, ecx
    jmp short .bounds
.packet:
    mov es, [bp+saved_ds]
    cmp word [es:si], 0x10
    jne .bad
    cmp dword [es:si+12], 0
    jne .range
    movzx ebx, word [es:si+2]
    mov eax, [es:si+8]
    mov di, [es:si+4]
    mov es, [es:si+6]
.bounds:
    test bx, bx
    jz .bad
    cmp bx, 127
    ja .bad
    cmp eax, [sectors]
    jae .range
    mov edx, [sectors]
    sub edx, eax
    cmp ebx, edx
    ja .range
    test byte [bp+saved_ax+1], 1
    jz .start
    test byte [settings], WRITE_PROTECT
    jnz .protected
.start:
    mov esi, eax
    mov ax, es
    mov dx, di
    shr dx, 4
    add ax, dx
    jc .boundary
    mov es, ax
    and di, 15
    mov bh, 0                       ; completed sectors
    sti
.sector:
    ; One command per sector. In particular a DE25 store may leave BSY
    ; asserted until the paged disk RPC completes. Always wait for it.
    push di
    push esi
    call transfer
    pop esi
    pop di
    jc .io_error
    inc bh
    cmp bh, bl
    je .done
    inc esi
    mov ax, es
    add ax, 32
    jc .boundary
    mov es, ax
    jmp short .sector
.io_error:
    mov ah, 0x20
    jmp short .progress
.boundary:
    mov ah, 9
    jmp short .progress
.done:
    xor ah, ah
.progress:
    cmp byte [bp+saved_ax+1], 0x42
    jb .legacy
    mov es, [bp+saved_ds]
    mov si, [bp+saved_si]
    mov [es:si+2], bh
    jmp .result
.legacy:
    mov [bp+saved_ax], bh
    jmp .result
.reset:
    mov dx, 0x1f6
    mov al, 0xa0
    out dx, al
    call ata_idle
    jc .io_error_reset
    jmp .ok
.io_error_reset:
    mov ah, 0x80
    jmp .result
.status:
    push word 0
    pop es
    mov ah, [es:0x474]
    jmp .result
.geometry:
    call usable_cylinders
    dec ax
    mov ch, al
    mov cl, ah
    shl cl, 6
    or cl, [spt]
    mov [bp+saved_cx], cx
    mov dh, [heads]
    dec dh
    mov dl, 1
    mov [bp+saved_dx], dx
    mov byte [bp+saved_ax], 0
    jmp .ok
.type:
    call usable_cylinders
    movzx eax, ax
    movzx ecx, byte [heads]
    imul eax, ecx
    movzx ecx, byte [spt]
    imul eax, ecx
    mov [bp+saved_dx], ax
    shr eax, 16
    mov [bp+saved_cx], ax
    mov ah, 3
    jmp short .special
.extensions:
    cmp bx, 0x55aa
    jne .bad
    mov word [bp+saved_bx], 0xaa55
    mov word [bp+saved_cx], 1
    mov ah, 0x20
    jmp short .special
.parameters:
    mov es, [bp+saved_ds]
    cmp word [es:si], 26
    jb .bad
    mov word [es:si], 26
    mov word [es:si+2], 2
    movzx eax, word [cylinders]
    mov [es:si+4], eax
    movzx eax, byte [heads]
    mov [es:si+8], eax
    mov al, [spt]
    mov [es:si+12], eax
    mov eax, [sectors]
    mov [es:si+16], eax
    mov dword [es:si+20], 0
    mov word [es:si+24], 512
.ok:
    xor ah, ah
.special:
    xor al, al
    jmp short .return
.bad:
    mov ah, 1
    jmp short .result
.protected:
    mov ah, 3
    jmp short .result
.range:
    mov ah, 4
.result:
    mov al, ah
.return:
    cli
    push word 0
    pop es
    mov [es:0x474], al
    mov [bp+saved_ax+1], ah
    test al, al
    popad
    pop es
    pop ds
    jz success
    jmp failure

; AT software expects the final cylinder to be reserved for diagnostics.
; Real accesses to it remain valid, and a single-cylinder disk stays usable.
usable_cylinders:
    mov ax, [cylinders]
    cmp ax, 1
    jbe .end
    dec ax
.end:
    ret

; ESI = LBA, ES:DI = buffer. Carry means a timeout or device error.
transfer:
    ; Ensure primary master is selected before polling status; a driver that
    ; probed primary slave (0xB0) leaves status reading 0x00.
    mov dx, 0x1f6
    mov al, 0xa0
    out dx, al
    call ata_idle
    jc .end
    cmp byte [native_chs], 0
    je .lba
    cmp byte [bp+saved_ax+1], 0x40
    jae .lba
    ; Build H:CC:S in ESI. Successive sectors can cross a track.
    mov eax, esi
    xor edx, edx
    movzx ecx, byte [spt]
    div ecx
    push dx
    xor edx, edx
    movzx ecx, byte [heads]
    div ecx
    pop cx
    cmp ax, [cylinders]
    jae .lba
    shl eax, 8
    inc cl
    mov al, cl
    mov esi, eax
    mov al, dl
    or al, 0xa0
    jmp short .select
.lba:
    mov eax, esi
    shr eax, 24
    or al, 0xe0
.select:
    mov dx, 0x1f6
    out dx, al
    mov dx, 0x1f2
    mov al, 1
    out dx, al
    inc dx
    mov eax, esi
    out dx, al
    inc dx
    mov al, ah
    out dx, al
    inc dx
    shr eax, 16
    out dx, al
    mov dx, 0x1f7
    mov al, 0x20
    test byte [bp+saved_ax+1], 1
    jz .send
    mov al, 0x30
.send:
    out dx, al
    call ata_drq
    jc .end
    mov dx, 0x1f0
    mov cx, 256
    test byte [bp+saved_ax+1], 1
    jnz .write
    rep insw
    jmp short .finish
.write:
    push ds
    push es
    pop ds
    mov si, di
    rep outsw
    pop ds
.finish:
    call ata_idle
    jc .end
    test al, 0x29
    jz .end
    stc
.end:
    ret
