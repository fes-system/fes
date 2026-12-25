; SPDX-License-Identifier: GPL-3.0-only
; Disposable IDE test image, never part of the ROM. Change NumLock from
; On to Off in Setup and save. Check the resulting environment, write a
; pattern to sector 2 through CHS, then read the same sector through EDD.
bits 16
cpu 386
org 0x7c00
    cmp dl, 0x80
    jne load_error
    mov ax, 0x0204                  ; load the rest of the test as one request
    mov bx, 0x8000
    mov cx, 3                       ; sector 2 remains scratch across reboots
    xor dh, dh
    int 0x13
    jnc start
load_error:
    mov si, load_message
fail:
    lodsb
    test al, al
    jz .done
    out 0xe9, al
    jmp fail
.done:
    mov al, 10
    out 0xe9, al
    jmp $
load_message: db 'AT FAIL initial read',0
times 510-($-$$) db 0
dw 0xaa55
times 512 db 0

start:
    mov si, environment
    cmp dl, 0x80
    jne fail
    int 0x12
    cmp ax, 639
    jne fail
    ; Read CMOS memory sizes so the probe checks 16 MiB and >16 MiB alike.
    ; Clamp 17h-18h to 15 MiB because QEMU stores total extended KiB there too.
    mov al, 0x17
    call cmos_word
    cmp bx, 0x3c00
    jbe .ext_cmos_ok
    mov bx, 0x3c00
.ext_cmos_ok:
    mov [ext_kib_cmos], bx
    mov al, 0x34
    call cmos_word
    mov [above16m_cmos], bx

    movzx edx, word [ext_kib_cmos]
    movzx eax, bx
    shl eax, 6
    add edx, eax                    ; total extended KiB
    mov eax, edx
    cmp eax, 0xffc0
    jbe .ah88_expect
    mov eax, 0xffc0
.ah88_expect:
    mov bp, ax
    mov ah, 0x88
    int 0x15
    jc fail
    cmp ax, bp
    jne fail
    mov ax, 0xe801
    int 0x15
    jc fail
    mov bp, [ext_kib_cmos]
    cmp ax, bp
    jne fail
    cmp cx, bp
    jne fail
    cmp bx, [above16m_cmos]
    jne fail
    cmp dx, [above16m_cmos]
    jne fail
    xor ebx, ebx
    mov di, 0x9000
    mov edx, 0x534d4150
.map:
    mov eax, 0xe820
    mov ecx, 20
    int 0x15
    jc fail
    cmp eax, edx
    jne fail
    cmp ecx, 20
    jne fail
    add di, 20
    cmp di, 0x903c
    ja fail
    test ebx, ebx
    jnz .map
    cmp di, 0x903c
    jne fail
    movzx eax, word [ext_kib_cmos]
    shl eax, 10
    movzx ecx, word [above16m_cmos]
    shl ecx, 16
    add eax, ecx
    cmp dword [0x9030], eax
    jne fail
    cmp dword [0x9034], 0
    jne fail
    ; A restored DOS extender shutdown code must be clear after POST.
    mov al, 0x0f
    out 0x70, al
    in al, 0x71
    test al, al
    jnz fail
    mov ah, 2
    int 0x1a
    jc fail
    mov ax, 0x2402
    int 0x15
    jc fail
    test al, al
    jnz fail
    ; A copy with A20 accidentally off could pass a round trip by
    ; aliasing 110000h to 10000h. Check that the alias stayed untouched.
    push word 0x1000
    pop fs
    mov word [fs:0], 0
    mov si, descriptors
    mov cx, 2
    mov ah, 0x87
    int 0x15
    jc .move_fail
    mov dword [descriptors+0x12], 0x93110000
    mov dword [descriptors+0x1a], 0x93009000
    mov ah, 0x87
    int 0x15
    jc .move_fail
    mov eax, [0x9000]
    cmp eax, [0x7c00]
    jne .move_fail
    cmp word [fs:0], 0
    jne .move_fail
    mov ax, 0x2402
    int 0x15
    jc .move_fail
    test al, al
    jz .high_ram
.move_fail:
    mov si, move_error
    jmp fail
.high_ram:
    cmp word [above16m_cmos], 0
    je .setup
    mov si, high_ram_error
    mov ax, 0x2401
    int 0x15
    jc fail
    cli
    push ds
    push es
    lgdt [high_gdtr]
    mov eax, cr0
    or al, 1
    mov cr0, eax
    jmp 8:.pm
.pm:
    mov ax, 16
    mov ds, ax
    mov es, ax
    movzx ecx, word [above16m_cmos]
    shl ecx, 16
    add ecx, 0x1000000-16           ; top 16-byte slot of guest RAM
    mov ebx, 0x5a3c1234
    mov edx, 0x3412c3a5
    mov eax, [dword 0x9000]         ; sentinel in low RAM
    mov [dword 0x1000000], ebx
    mov [dword ecx], edx
    mov edi, 0xa55a6996
    mov [dword 0x10a0000], edi      ; must not alias 0x000A0000 hole
    cmp [dword 0x1000000], ebx
    jne .pm_fail
    cmp [dword ecx], edx
    jne .pm_fail
    cmp [dword 0x9000], eax
    jne .pm_fail
    cmp [dword 0x10a0000], edi
    jne .pm_fail
    xor bl, bl
    jmp short .pm_exit
.pm_fail:
    mov bl, 1
.pm_exit:
    mov ax, 24
    mov ds, ax
    mov es, ax
    mov eax, cr0
    and al, 0xfe
    mov cr0, eax
    jmp 0:.rm
.rm:
    pop es
    pop ds
    sti
    push bx
    mov ax, 0x2400
    int 0x15
    pop bx
    jc fail
    test bl, bl
    jnz fail
.setup:
    mov si, configuration
    mov ah, 2
    int 0x16
    test al, 0x20
    jnz fail
    mov al, 0x6a
    out 0x70, al
    in al, 0x71
    cmp al, 5
    jne fail
    mov al, 0x6b
    out 0x70, al
    in al, 0x71
    cmp al, 0xfa
    jne fail
    mov si, geometry
    mov dl, 0x80
    mov ah, 8
    int 0x13
    jc fail
    cmp dl, 1
    jne fail
    mov dl, 0x80
    mov ah, 0x41
    mov bx, 0x55aa
    int 0x13
    jc fail
    cmp bx, 0xaa55
    jne fail
    mov si, write_error
    mov ax, 0x0301
    mov bx, 0x7c00
    mov cx, 2
    mov dx, 0x80
    int 0x13
    jc fail
    mov si, packet
    mov ah, 0x42
    int 0x13
    mov si, read_error
    jc fail
    mov si, 0x7c00
    mov di, 0x9000
    mov cx, 256
    repe cmpsw
    mov si, mismatch
    jne fail
    ; Regression: simulate a CD-ROM driver leaving primary slave (0xB0)
    ; selected on 0x1F6, then verify INT 13h reset, EDD read, and CHS read.
    mov si, slave_reset_error
    mov dx, 0x1f6
    mov al, 0xb0
    out dx, al
    mov ah, 0x00
    mov dl, 0x80
    int 0x13
    jc fail
    mov dx, 0x1f6
    mov al, 0xb0
    out dx, al
    mov word [0x9000], 0
    mov si, packet
    mov ah, 0x42
    mov dl, 0x80
    int 0x13
    mov si, slave_edd_error
    jc fail
    mov si, 0x7c00
    mov di, 0x9000
    mov cx, 256
    repe cmpsw
    mov si, slave_edd_error
    jne fail
    mov si, slave_chs_error
    mov dx, 0x1f6
    mov al, 0xb0
    out dx, al
    mov word [0x9000], 0
    mov ax, 0x0201
    mov bx, 0x9000
    mov cx, 2
    mov dx, 0x0080
    int 0x13
    jc fail
    mov si, 0x7c00
    mov di, 0x9000
    mov cx, 256
    repe cmpsw
    mov si, slave_chs_error
    jne fail
    ; Regression: INT 4Bh (VDS) must point to a valid IRET stub rather than
    ; 0000:0000 so UDVD2.SYS does not fault on CD-ROM reads.
    clc
    mov ax, 0x8103
    xor dx, dx
    int 0x4b
    mov si, vds_error
    jc fail
    mov dl, 0x80
    mov si, invalid
    mov cx, 0                       ; CHS sector zero must be rejected
    mov ax, 0x0201
    int 0x13
    jnc fail
    mov si, packet
    mov word [si+8], 8191           ; two sectors straddling end of disk
    mov byte [si+2], 2
    mov ah, 0x42
    int 0x13
    mov si, invalid
    jnc fail
    cmp ah, 4
    jne fail
%ifdef FES_CPU_RESET
    ; On FES the 8042 pulse resets just the CPU. The system flag and RAM
    ; survive. A QEMU system reset clears the controller too.
    cli
    mov ax, 0x2401
    int 0x15
    mov word [0x467], resumed
    mov word [0x469], 0
    mov al, 0x0f
    out 0x70, al
    mov al, 0x0a
    out 0x71, al
    mov al, 0xfe
    out 0x64, al
    jmp $
resumed:
    xor ax, ax
    mov ss, ax
    mov sp, 0x7c00
    mov ds, ax
    mov si, resume_error
    mov al, 0x0f
    out 0x70, al
    in al, 0x71
    test al, al
    jnz fail
    mov ax, 0x2402
    int 0x15
    cmp ax, 1
    jne fail
    mov ax, 0x2400
    int 0x15
    jc fail
%endif
    mov si, kbd_chain_error
    ; Verify chained INT 09h handlers (e.g. Tyrian 2000) that read port 60h
    ; before calling the BIOS INT 09h still populate INT 16h.
.drain_kbd:
    mov ah, 0x01
    int 0x16
    jz .kbd_drained
    xor ah, ah
    int 0x16
    jmp .drain_kbd
.kbd_drained:
    cli
    xor ax, ax
    mov es, ax
    mov eax, [es:0x09*4]
    mov [old_int09], eax
    mov word [es:0x09*4], chained_int09
    mov [es:0x09*4+2], cs
    mov byte [chained_scan], 0
    mov al, 0x31                    ; 'n' make
    call kbc_inject
    sti
    mov cx, 0xffff
.wait_chain:
    cmp byte [chained_scan], 0x31
    je .chain_got_scan
    loop .wait_chain
    cli
    jmp .kbd_chain_restore_fail
.chain_got_scan:
    mov ah, 0x01
    int 0x16
    jz .kbd_chain_restore_fail
    xor ah, ah
    int 0x16
    cmp ax, 0x316e                  ; scancode 0x31, ASCII 'n'
    jne .kbd_chain_restore_fail
    cli
    mov al, 0xb1                    ; 'n' break so no key remains latched
    call kbc_inject
    sti
    mov cx, 0xffff
.wait_break:
    cmp byte [chained_scan], 0xb1
    je .chain_done
    loop .wait_break
    cli
    jmp .kbd_chain_restore_fail
.chain_done:
    cli
    mov eax, [old_int09]
    mov [es:0x09*4], eax
    ; Verify BIOS polling paths (INT 15h C204h mouse ID, INT 16h AX=0305h)
    ; clear already-consumed pending IRQ1 so stale output bytes are ignored.
    mov si, kbd_drain_error
    mov al, 0x31                    ; 'n' make left in OBF with IRQ1 pending
    call kbc_inject
    mov ax, 0xc204                  ; drains 'n' and reads mouse ID 00h
    int 0x15
    jc fail
    sti
    nop
    nop
    mov ah, 0x01
    int 0x16
    jz fail
    xor ah, ah
    int 0x16
    cmp ax, 0x316e                  ; exactly one 'n', no phantom 0000h
    jne fail
    mov ah, 0x01
    int 0x16
    jnz fail
    mov ax, 0x0305                  ; typematic rate polling must not enqueue key
    mov bx, 0x010b
    int 0x16
    sti
    nop
    nop
    mov ah, 0x01
    int 0x16
    jnz fail
    cli
    mov al, 0xb1                    ; 'n' break so no key remains latched
    call kbc_inject
    sti
    xor cx, cx
.wait_drain_break:
    in al, 0x64
    test al, 1
    jz .drain_done
    loop .wait_drain_break
.drain_done:
    mov si, passed
    jmp fail
.kbd_chain_restore_fail:
    cli
    mov eax, [old_int09]
    mov [es:0x09*4], eax
    sti
    jmp fail
kbc_inject:
    push ax
    xor cx, cx
.ibf1:
    in al, 0x64
    test al, 2
    loopnz .ibf1
    mov al, 0xd2                    ; write keyboard output buffer (triggers IRQ1)
    out 0x64, al
    xor cx, cx
.ibf2:
    in al, 0x64
    test al, 2
    loopnz .ibf2
    pop ax
    out 0x60, al
    xor cx, cx
.obf:
    in al, 0x64
    test al, 1
    loopz .obf
    ret
chained_int09:
    push ax
    in al, 0x60
    mov [cs:chained_scan], al
    pop ax
    pushf
    call far [cs:old_int09]
    iret
old_int09: dd 0
chained_scan: db 0
align 4
packet: db 16,0
    dw 1,0x9000,0
    dq 1
descriptors:
    times 16 db 0
    dw 0xffff,0x7c00,0x9300,0
    dw 0xffff,0,0x9311,0
cmos_word:
    push ax
    out 0x70, al
    in al, 0x71
    mov bl, al
    pop ax
    inc al
    out 0x70, al
    in al, 0x71
    mov bh, al
    ret
ext_kib_cmos: dw 0
above16m_cmos: dw 0
high_gdt:
    dq 0
    dw 0xffff,0,0x9a00,0            ; 8: 16-bit code base 0
    dw 0xffff,0,0x9200,0x00cf       ; 16: flat 4 GiB data
    dw 0xffff,0,0x9200,0            ; 24: 16-bit data base 0
high_gdtr:
    dw high_gdtr-high_gdt-1
    dd high_gdt
high_ram_error: db 'AT FAIL high ram',0
move_error: db 'AT FAIL move',0
environment: db 'AT FAIL environment',0
configuration: db 'AT FAIL setup',0
geometry: db 'AT FAIL geometry',0
write_error: db 'AT FAIL write',0
read_error: db 'AT FAIL read',0
mismatch: db 'AT FAIL data',0
slave_reset_error: db 'AT FAIL slave reset',0
slave_edd_error: db 'AT FAIL slave edd',0
slave_chs_error: db 'AT FAIL slave chs',0
vds_error: db 'AT FAIL vds',0
invalid: db 'AT FAIL bounds',0
resume_error: db 'AT FAIL resume',0
kbd_chain_error: db 'AT FAIL kbd chain',0
kbd_drain_error: db 'AT FAIL kbd drain',0
passed: db 'AT BIOS PASS',0
times 3072-($-$$) db 0
times 4*1024*1024-($-$$) db 0
