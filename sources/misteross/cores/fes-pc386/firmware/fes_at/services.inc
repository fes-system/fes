; SPDX-License-Identifier: GPL-3.0-only
; RTC is configured for BCD and 24 hours. CMOS selector in AL, result AL.
cmos_read:
    out 0x70, al
    in al, 0x71
    ret

; The tick counter is a time of day, not the uptime of the core. Seed it
; from the launch RTC. Convert elapsed seconds at 1573040 ticks per day.
init_clock:
    mov al, 0x0b
    out 0x70, al
    mov al, 2
    out 0x71, al
    mov al, 0x0c
    call cmos_read
    mov ah, 2
    int 0x1a
    jc .done
    mov al, ch
    call unpack_bcd
    movzx ebx, al
    imul ebx, 60
    mov al, cl
    call unpack_bcd
    movzx eax, al
    add ebx, eax
    imul ebx, 60
    mov al, dh
    call unpack_bcd
    movzx eax, al
    add eax, ebx
    imul eax, 19663                ; ticks / second = 19663 / 1080
    xor edx, edx
    mov ebx, 1080
    div ebx
    mov [0x46c], eax
.done:
    ret

unpack_bcd:
    mov ah, al
    and al, 15
    shr ah, 4
    add al, ah
    add al, ah
    shl ah, 3
    add al, ah
    ret

timer_irq:
    push ds
    push word 0
    pop ds
    inc dword [0x46c]
    cmp dword [0x46c], 0x1800b0
    jb .chain
    mov dword [0x46c], 0
    inc byte [0x470]
.chain:
    cmp byte [0x440], 0
    je .motor_done
    dec byte [0x440]
    jnz .motor_done
    test byte [0x410], 1
    jz .motor_done
    push ax
    push dx
    and byte [0x43f], 0xf0
    mov dx, 0x3f2
    mov al, 0x0c
    out dx, al
    pop dx
    pop ax
.motor_done:
    pop ds
    int 0x1c
    jmp master_eoi

clock:
    push bp
    mov bp, sp
    cmp ah, 1
    ja .rtc
    push ds
    push word 0
    pop ds
    je .set_ticks
    mov cx, [0x46e]
    mov dx, [0x46c]
    mov al, [0x470]
    jmp short .clear
.set_ticks:
    mov [0x46e], cx
    mov [0x46c], dx
.clear:
    mov byte [0x470], 0
    pop ds
    jmp success
.rtc:
    cmp ah, 5
    ja unsupported
    push bx
    mov bx, 0xffff
.wait:
    mov al, 0x0a
    call cmos_read
    test al, 0x80
    jz .ready
    dec bx
    jnz .wait
    pop bx
    jmp failure
.ready:
    pop bx
    cmp ah, 4
    je .date
    test ah, 1
    jnz .write
    mov al, 4
    call cmos_read
    mov ch, al
    mov al, 2
    call cmos_read
    mov cl, al
    xor al, al
    call cmos_read
    mov dh, al
    xor dl, dl
    jmp success
.date:
    mov al, 0x32
    call cmos_read
    mov ch, al
    mov al, 9
    call cmos_read
    mov cl, al
    mov al, 8
    call cmos_read
    mov dh, al
    mov al, 7
    call cmos_read
    mov dl, al
    jmp success
.write:
    mov al, 0x0b
    call cmos_read
    push ax
    or al, 0x80
    out 0x71, al
    cmp ah, 5
    je .set_date
    mov al, 4
    out 0x70, al
    mov al, ch
    out 0x71, al
    mov al, 2
    out 0x70, al
    mov al, cl
    out 0x71, al
    xor al, al
    out 0x70, al
    mov al, dh
    out 0x71, al
    jmp short .resume
.set_date:
    mov al, 0x32
    out 0x70, al
    mov al, ch
    out 0x71, al
    mov al, 9
    out 0x70, al
    mov al, cl
    out 0x71, al
    mov al, 8
    out 0x70, al
    mov al, dh
    out 0x71, al
    mov al, 7
    out 0x70, al
    mov al, dl
    out 0x71, al
.resume:
    mov al, 0x0b
    out 0x70, al
    pop ax
    out 0x71, al
    jmp success

system:
    push bp
    mov bp, sp
    cmp ah, 0xc2
    je mouse_service
    cmp ah, 0xc0
    je .configuration
    cmp ah, 0xc1
    je .ebda
    cmp ah, 0x24
    je .a20
    cmp ah, 0x86
    je .wait
    cmp ah, 0x87
    je move_block
    cmp ah, 0x88
    je .extended
    cmp ax, 0xe801
    je .extended
    cmp eax, 0xe820
    je .map
    jmp unsupported
.configuration:
    push cs
    pop es
    mov bx, configuration
    xor ah, ah
    jmp success
.ebda:
    push word EBDA
    pop es
    xor ah, ah
    jmp success
.extended:
    push ds
    push word EBDA
    pop ds
    cmp ah, 0x88
    jne .e801
    call ext_kib_total
    cmp eax, 0xffc0
    jbe .ext_ok
    mov eax, 0xffc0
.ext_ok:
    pop ds
    jmp success
.e801:
    mov ax, [ext_kib]
    cmp ax, 0x3c00
    jbe .e801_low
    mov ax, 0x3c00
.e801_low:
    mov bx, [above16m_64k]
    mov cx, ax
    mov dx, bx
    pop ds
    jmp success
.map:
    cmp edx, 0x534d4150
    jne unsupported
    cmp ecx, 20
    jb unsupported
    cmp ebx, 2
    ja unsupported
    push ds
    push si
    push di
    push cs
    pop ds
    imul si, bx, 20
    add si, memory_map
    mov ecx, 20
    cld
    rep movsb
    pop di
    pop si
    inc ebx
    cmp bl, 3
    jne .more
    push word EBDA
    pop ds
    call ext_kib_total
    shl eax, 10
    mov [es:di+8], eax
    mov dword [es:di+12], 0
    xor ebx, ebx
.more:
    pop ds
    mov eax, edx
    mov cx, 20
    jmp success
.a20:
    cmp al, 3
    ja unsupported
    je .methods
    cmp al, 2
    je .query
    or al, al
    jz .disable
    call test_a20
    jnz .ok
    in al, 0x92
    and al, 0xfe
    or al, 2
    out 0x92, al
    jmp short .ok
.disable:
    call a20_off
    jc failure
    jmp short .ok
.methods:
    mov bx, 3
.ok:
    xor ax, ax
    jmp success
.query:
    call test_a20
    mov ax, 0
    je success
    inc ax
    jmp success
.wait:
    ; Convert CX:DX microseconds to whole AT refresh periods, 18 PIT
    ; clocks each. Measure the actual elapsed clocks on channel 0 so an
    ; intervening IRQ does not extend the wait by its service time.
    pushad
    movzx eax, cx
    shl eax, 16
    mov ax, dx
    xor edx, edx
    mov ebx, 15
    div ebx
    test eax, eax
    jz .elapsed
    mov ebx, 18
    mul ebx
    mov ebx, eax                    ; EDX:EBX clocks remaining
    call .pit
.next:
    mov si, ax
    mov cx, 0xffff
.poll:
    call .pit
    cmp si, ax
    jne .changed
    loop .poll
    popad
    jmp unsupported
.changed:
    sub si, ax                      ; mode 2, reload 65536
    movzx esi, si
    sub ebx, esi
    sbb edx, 0
    jc .elapsed
    mov ecx, ebx
    or ecx, edx
    jnz .next
.elapsed:
    popad
    xor ah, ah
    jmp success
.pit:
    cli
    xor al, al
    out 0x43, al
    in al, 0x40
    mov ah, al
    in al, 0x40
    xchg ah, al
    sti
    ret

; The two gates are ORed. ZF means the addresses alias. Enter with
; interrupts masked and restore the scratch byte before returning.
test_a20:
    push ds
    push es
    push word 0
    pop ds
    push word 0xffff
    pop es
    mov ah, [0x500]
    mov al, [es:0x510]
    not al
    mov [0x500], al
    cmp al, [es:0x510]
    mov [0x500], ah
    pop es
    pop ds
    ret

memory_map:
    dq 0, 639*1024
    dd 1
    dq 639*1024, (1024-639)*1024
    dd 2
    dq 0x100000, 0                  ; length comes from the machine
    dd 1

; INT 15h AH=87h. AT drivers pass source and target 24-bit base addresses
; in descriptors 2 and 3 of ES:SI. Copy through a private, read-only GDT.
; Do not use the caller's stack in protected mode. FES has no NMI sources.
move_block:
    pushad
    push ds
    push es
    cld
    movzx ecx, cx
    cmp cx, 0x8000
    ja .range
    cmp si, 0xffe0
    ja .range
    mov edi, [es:si+0x1a]
    mov esi, [es:si+0x12]
    and edi, 0xffffff
    and esi, 0xffffff
    ; Reject a range that would exceed the 16 MiB fitted on these ATs.
    mov eax, 0x1000000
    sub eax, ecx
    sub eax, ecx
    cmp esi, eax
    ja .range
    cmp edi, eax
    ja .range
    call test_a20
    mov ax, 0
    jnz .already_on                 ; leave the 8042 gate in sole control
    in al, 0x92
    and al, 0xfe
    mov ah, al
    or al, 2
    out 0x92, al
.already_on:
    push ax
    lgdt [cs:copy_gdtr]
    mov ebx, cr0
    mov eax, ebx
    or al, 1
    mov cr0, eax
    jmp 8:.copy
.copy:
    mov ax, 16
    mov ds, ax
    mov es, ax
    a32 rep movsw
    mov ax, 24
    mov ds, ax
    mov es, ax
    mov cr0, ebx
    jmp ROM:.real
.real:
    pop ax
    test al, 2
    jz .restore
    mov al, ah
    out 0x92, al
.restore:
    pop es
    pop ds
    popad
    xor ah, ah
    jmp success
.range:
    pop es
    pop ds
    popad
    mov ah, 2
    jmp failure

align 8
copy_gdt:
    dq 0
    dq 0x00009b0f0000ffff            ; 16-bit code, F0000h
    dq 0x0080930000000fff            ; data, 16 MiB
    dq 0x000093000000ffff            ; restore 64 KiB limits
copy_gdtr:
    dw $-copy_gdt-1
    dd ROM*16+copy_gdt
