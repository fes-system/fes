; SPDX-License-Identifier: GPL-3.0-only
; The 8042 translates set 2 into set 1. Waits are finite even with IF=0.
kbc_ready:
    push ax
    push cx
    xor cx, cx
.wait:
    in al, 0x64
    test al, 2
    jz .done
    loop .wait
    stc
.done:
    pop cx
    pop ax
    ret

kbc_command:
    call kbc_ready
    jc .end
    out 0x64, al
.end:
    ret

kbc_data:
    call kbc_ready
    jc .end
    out 0x60, al
.end:
    ret

kbc_read:
    push cx
    xor cx, cx
.poll:
    in al, 0x64
    test al, 1
    jnz .read
    loop .poll
    stc
    jmp short .done
.read:
    in al, 0x60
.done:
    pop cx
    ret

init_keyboard:
    mov al, 0xad
    call kbc_command
    mov al, 0xa7
    call kbc_command
    mov cx, 32
.drain:
    in al, 0x64
    test al, 1
    jz .test
    in al, 0x60
    loop .drain
.test:
    mov al, 0x60
    call kbc_command
    mov al, 0x64                    ; translation, system, aux off, IRQ1 masked during AA/55 and F4/FA
    call kbc_data
    mov al, 0xaa
    call kbc_command
    call kbc_read
    jc .failed
    cmp al, 0x55
    jne .failed
    mov al, 0xf4
    call kbc_data
    call kbc_read
    jc .failed
    cmp al, 0xfa
    jne .failed
    call clear_irq1
    mov al, 0x60
    call kbc_command
    mov al, 0x65                    ; translation, system, IRQ1 on, aux off
    call kbc_data
    jmp a20_off
.failed:
    stage 0xe3
    mov byte [es:kbd_bad], 1
a20_off:
    in al, 0x92
    and al, 0xfc
    out 0x92, al
    mov al, 0xdd
    call kbc_command
    jc .done
    call kbc_ready
.done:
    ret

keyboard_irq:
    push ax
    in al, 0x64
    test al, 0x20                   ; ignore auxiliary (PS/2 mouse) byte
    jnz .end
    in al, 0x60                     ; read byte (or latched byte if chained INT 09h read 60h)
    call scan_key
.end:
    pop ax
    jmp master_eoi

; Discard a pending IRQ1 in the master 8259 without delivering INT 09h.
; Used with IF=0 after BIOS polling paths consume port 60h and leave no
; unread keyboard byte in OBF.
clear_irq1:
    push ax
    push dx
    in al, 0x64
    and al, 0x21
    cmp al, 1                   ; keep IRQ1 if an unread keyboard byte is still in OBF
    je .done
    in al, 0x21
    mov dl, al
    mov al, 0xfd                ; unmask only IRQ1
    out 0x21, al
    mov al, 0x0e                ; OCW3: poll command, keep RR=IRR (required by KF8259)
    out 0x20, al
    in al, 0x20                 ; bit 7 set => IRQ1 was latched -> IRR[1]=0, ISR[1]=1
    test al, 0x80
    jz .restore
    mov al, 0x61                ; specific EOI for IRQ1
    out 0x20, al
.restore:
    mov al, dl
    out 0x21, al
.done:
    pop dx
    pop ax
    ret

; Decode one byte. IRQ1 and the mouse exchange both enter with IF clear.
scan_key:
    pusha
    push ds
    push word 0x40
    pop ds
    cmp al, 0xe0
    jne .decode
    or byte [0x96], 2
    jmp .end
.decode:
    mov dl, [0x96]
    and byte [0x96], 0xfd
    mov ah, al
    and al, 0x7f
    mov bl, 4
    cmp al, 0x1d
    je .modifier
    mov bl, 8
    cmp al, 0x38
    je .modifier
    test dl, 2
    jnz .key
    mov bl, 1
    cmp al, 0x36
    je .modifier
    mov bl, 2
    cmp al, 0x2a
    je .modifier
    mov bl, 0x40
    cmp al, 0x3a
    je .lock
    mov bl, 0x20
    cmp al, 0x45
    je .lock
    mov bl, 0x10
    cmp al, 0x46
    jne .key
.lock:
    test ah, 0x80
    jnz .unlock
    test [0x18], bl
    jnz .end
    or [0x18], bl
    xor [0x17], bl
    jmp .end
.unlock:
    not bl
    and [0x18], bl
    jmp .end
.modifier:
    test ah, 0x80
    jnz .release
    or [0x17], bl
    jmp .end
.release:
    not bl
    and [0x17], bl
    jmp .end
.key:
    test ah, 0x80
    jnz .end
    cmp al, 0x58
    ja .end
    mov bl, [0x17]
    cmp al, 0x53
    jne .normal
    mov cl, bl
    and cl, 0x0c
    cmp cl, 0x0c
    jne .normal
    mov word [0x72], 0x1234
    mov al, 0x20
    out 0x20, al
    push word EBDA
    pop ds
    mov dx, [signature]             ; preserve CPU identity on soft reboot
    jmp ROM:post
.normal:
    cmp al, 0x57
    jb .prefix
    add ah, 0x2e                    ; F11, F12
    xor al, al
    jmp .put
.prefix:
    test dl, 2
    jz .plain
    mov al, 0xe0
    cmp ah, 0x1c
    jne .slash
    mov ax, 0xe00d
.slash:
    cmp ah, 0x35
    jne .put
    mov ax, 0xe02f
    jmp .put
.plain:
    movzx si, al
    xor al, al
    test bl, 8
    jnz .put
    cmp ah, 0x47
    jb .chars
    cmp ah, 0x53
    ja .end
    cmp ah, 0x4a
    je .numeric
    cmp ah, 0x4e
    je .numeric
    test bl, 0x20
    jz .put
.numeric:
    mov al, [cs:keypad+si-0x47]
    jmp short .put
.chars:
    cmp ah, 0x3b
    jae .put
    mov al, [cs:lower+si]
    test bl, 3
    jz .caps
    mov al, [cs:upper+si]
.caps:
    mov cl, al
    or cl, 0x20
    cmp cl, 'a'
    jb .put
    cmp cl, 'z'
    ja .put
    test bl, 0x40
    jz .ctrl
    xor al, 0x20
.ctrl:
    test bl, 4
    jz .put
    and al, 31
.put:
    call enqueue
.end:
    pop ds
    popa
    ret

lower:
    db 0,27,'1234567890-=',8,9,'qwertyuiop[]',13,0,"asdfghjkl;'`",0,92
    db 'zxcvbnm,./',0,'*',0,' ',0
upper:
    db 0,27,'!@#$%^&*()_+',8,9,'QWERTYUIOP{}',13,0,'ASDFGHJKL:"~',0,'|'
    db 'ZXCVBNM<>?',0,'*',0,' ',0
keypad: db '789-456+1230.'

; DS=40h. Honour a DOS utility's relocated ring.
advance:
    add bx, 2
    cmp bx, [0x82]
    jb .done
    mov bx, [0x80]
.done:
    ret
enqueue:
    mov bx, [0x1c]
    mov si, bx
    call advance
    cmp bx, [0x1a]
    je .full
    mov [si], ax
    mov [0x1c], bx
    xor al, al
    ret
.full:
    mov al, 1
    ret

keyboard:
    push bp
    mov bp, sp
    push ds
    push bx
    push si
    push word 0x40
    pop ds
    cmp ah, 2
    je .flags
    cmp ah, 0x12
    je .flags
    cmp ah, 5
    je .inject
    cmp ah, 9
    je .features
    cmp ah, 3
    je .rate
    test ah, 0xee                   ; 00/01 and enhanced 10/11
    jnz .exit
    mov si, ax
.wait:
    cli
    mov bx, [0x1a]
    cmp bx, [0x1c]
    jne .key
    mov ax, si
    test ah, 1
    jnz .empty
    sti
    nop
    jmp short .wait
.empty:
    or byte [bp+6], 0x40
    jmp short .exit
.key:
    mov ax, [bx]
    mov bx, si
    test bh, 0x10
    jnz .enhanced
    cmp al, 0xe0
    jne .enhanced
    xor al, al
.enhanced:
    and byte [bp+6], 0xbf
    test bh, 1
    jnz .exit
    mov bx, [0x1a]
    call advance
    mov [0x1a], bx
    jmp short .exit
.flags:
    mov ax, [0x17]
    jmp short .exit
.inject:
    mov ax, cx
    call enqueue
    jmp short .exit
.features:
    mov al, 0x2c                    ; rate, store keystroke, enhanced calls
    jmp short .exit
.rate:
    cmp al, 5
    je .program
    or al, al
    jnz .exit
    mov bx, 0x010b
.program:
    mov al, 0xf3
    call kbc_data
    call kbc_read
    cmp al, 0xfa
    jne .rate_done
    mov al, bh
    shl al, 5
    or al, bl
    and al, 0x7f
    call kbc_data
    call kbc_read
.rate_done:
    call clear_irq1
.exit:
    pop si
    pop bx
    pop ds
    pop bp
    iret

; INT 15h C2xx PS/2 services. Serialize replies with IRQ1 so a pending
; key is neither mistaken for an ACK nor left blocking the response.
mouse_service:
    push ds
    push si
    push cx
    push word EBDA
    pop ds
    cmp al, 7
    je .install
    mov ah, al
    mov al, 0xad
    call kbc_command
    jc .error
    mov cx, 32
.drain:
    in al, 0x64
    test al, 1
    jz .ready
    test al, 0x20
    jnz .discard
    in al, 0x21
    test al, 2
    jnz .discard
    in al, 0x60
    call scan_key
    jmp short .next
.discard:
    in al, 0x60
.next:
    loop .drain
    jmp .error
.ready:
    mov byte [mouse_count], 0
    cmp ah, 5
    jne .function
    cmp bh, 3
    jne .invalid
    jmp short .reset
.function:
    cmp ah, 1
    je .reset
    cmp ah, 2
    je .rate
    cmp ah, 3
    je .resolution
    cmp ah, 4
    je .id
    cmp ah, 6
    je .status
    test ah, ah
    jnz .invalid
    cmp bh, 1
    ja .invalid
    je .enable
    mov al, 0xf5
    call mouse_command
    jc .error
    in al, 0xa1
    or al, 0x10
    out 0xa1, al
    jmp .ok
.enable:
    cmp dword [mouse_hook], 0
    je .invalid
    mov al, 0x60
    call kbc_command
    mov al, 0x57                    ; aux enabled, keyboard still inhibited
    call kbc_data
    mov al, 0xf4
    call mouse_command
    jc .error
    in al, 0xa1
    and al, 0xef
    out 0xa1, al
    jmp .ok
.reset:
    mov al, 0xff
    call mouse_command
    jc .error
    call kbc_read
    jc .error
    cmp al, 0xaa
    jne .error
    mov bl, al
    jmp short .read_id
.id:
    mov al, 0xf2
    call mouse_command
    jc .error
.read_id:
    call kbc_read
    jc .error
    mov bh, al
    jmp .ok
; WfW's PS/2 driver sets rate, resolution and scaling before installing
; a callback. Translate the BIOS rate index into a PS/2 sample count.
.rate:
    cmp bh, 6
    ja .invalid
    movzx si, bh
    mov al, 0xf3
    call mouse_command
    jc .error
    mov al, [cs:.rates+si]
    jmp short .send
.rates: db 10,20,40,60,80,100,200
.resolution:
    cmp bh, 3
    ja .invalid
    mov al, 0xe8
    call mouse_command
    jc .error
    mov al, bh
    jmp short .send
.status:
    test bh, bh
    jz .query
    cmp bh, 2
    ja .invalid
    mov al, 0xe5
    add al, bh                      ; E6h = 1:1, E7h = 2:1
.send:
    call mouse_command
    jc .error
    jmp .ok
.query:
    mov al, 0xe9
    call mouse_command
    jc .error
    call kbc_read
    jc .error
    mov bl, al
    call kbc_read
    jc .error
    mov [bp-6], al                  ; saved CL
    call kbc_read
    jc .error
    mov dl, al
    jmp .ok
.install:
    mov [mouse_hook], bx
    mov [mouse_hook+2], es
    xor ah, ah
    jmp short .return
.invalid:
    mov ah, 1
    jmp short .finish
.error:
    mov ah, 3
    jmp short .finish
.ok:
    xor ah, ah
.finish:
    call clear_irq1
    mov al, 0xae
    call kbc_command
.return:
    pop cx
    pop si
    pop ds
    test ah, ah
    jz success
    jmp failure

mouse_command:
    push ax
    mov al, 0xd4
    call kbc_command
    pop ax
    jc .end
    call kbc_data
    jc .end
    call kbc_read
    jc .end
    cmp al, 0xfa
    je .end
    stc
.end:
    ret

mouse_irq:
    pushad
    push ds
    push es
    push word EBDA
    pop ds
    in al, 0x64
    and al, 0x21
    cmp al, 0x21
    jne .done
    in al, 0x60
    movzx bx, byte [mouse_count]
    mov [mouse_buf+bx], al
    inc byte [mouse_count]
    cmp bl, 2
    jne .done
    mov byte [mouse_count], 0
    cmp dword [mouse_hook], 0
    je .done
    movzx ax, byte [mouse_buf]
    push ax
    mov al, [mouse_buf+1]
    push ax
    mov al, [mouse_buf+2]
    push ax
    push word 0
    sti
    call far [mouse_hook]
    cli
    add sp, 8
.done:
    pop es
    pop ds
    popad
    jmp slave_eoi
