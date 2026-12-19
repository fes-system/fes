; SPDX-License-Identifier: GPL-3.0-only
; COM1 NS16550A UART detection and INT 14h serial BIOS services.

; Called during POST with DS = 0. Probe COM1's scratch register (3FFh) so
; machines without a UART (e.g. QEMU -nodefaults open bus FFh) leave BDA
; 0400h and the equipment word untouched.
detect_serial:
    push ax
    push dx
    mov dx, 0x03ff                  ; COM1 SCR
    mov al, 0x55
    out dx, al
    in al, dx
    cmp al, 0x55
    jne .absent
    mov al, 0xaa
    out dx, al
    in al, dx
    cmp al, 0xaa
    jne .absent
    xor al, al
    out dx, al                      ; clear SCR
    mov dx, 0x03f9                  ; IER = 0
    out dx, al
    mov dx, 0x03fa                  ; FCR = 0 (16450 boot state)
    out dx, al
    mov dx, 0x03fc                  ; MCR = 0
    out dx, al
    mov word [0x400], 0x03f8        ; BDA COM1 base port
    mov byte [0x47c], 1             ; COM1 timeout count
    or byte [0x411], 0x02           ; equipment word bits 11:9 = 001 (1 COM port)
.absent:
    pop dx
    pop ax
    ret

baud_table:
    dw 0x0417                       ; 110
    dw 0x0300                       ; 150
    dw 0x0180                       ; 300
    dw 0x00c0                       ; 600
    dw 0x0060                       ; 1200
    dw 0x0030                       ; 2400
    dw 0x0018                       ; 4800
    dw 0x000c                       ; 9600

serial:
    push ds
    push bx
    push cx
    push dx
    push si
    push di
    xor bx, bx
    mov ds, bx
    cmp dx, 4
    jae .timeout
    mov bx, dx
    mov di, dx                      ; DI = COM index (0..3)
    shl bx, 1
    mov dx, [0x400 + bx]            ; DX = UART base port
    test dx, dx
    jz .timeout
    cmp ah, 0
    je .init
    cmp ah, 1
    je .send
    cmp ah, 2
    je .recv
    cmp ah, 3
    je .status
.timeout:
    mov ah, 0x80
    jmp .done

.init:
    mov bl, al                      ; save line params
    push dx
    add dx, 3                       ; LCR
    mov al, 0x80                    ; DLAB = 1
    out dx, al
    pop dx
    movzx si, bl
    shr si, 5
    shl si, 1
    mov cx, [cs:baud_table + si]
    mov al, cl
    out dx, al                      ; DLL
    inc dx
    mov al, ch
    out dx, al                      ; DLM
    add dx, 2                       ; LCR
    mov al, bl
    and al, 0x1f                    ; DLAB = 0, word/stop/parity
    out dx, al
    jmp .read_status_at_lcr

.send:
    sti
    mov ch, al                      ; save byte to send
    mov cl, [0x47c + di]
    inc cl                          ; wait at least one full tick interval
    mov si, [0x46c]
    add dx, 5                       ; LSR
.send_poll:
    in al, dx
    and al, 0x60
    cmp al, 0x60                    ; THRE & TEMT
    je .send_ready
    mov bx, [0x46c]
    cmp bx, si
    je .send_poll
    mov si, bx
    dec cl
    jnz .send_poll
    mov ah, 0x80
    jmp .done
.send_ready:
    sub dx, 5                       ; THR
    mov al, ch
    out dx, al
    add dx, 5                       ; LSR
    in al, dx
    and al, 0x7f
    mov ah, al
    mov al, ch
    jmp .done

.recv:
    sti
    mov cl, [0x47c + di]
    inc cl                          ; wait at least one full tick interval
    mov si, [0x46c]
    add dx, 5                       ; LSR
.recv_poll:
    in al, dx
    test al, 0x01                   ; DR
    jnz .recv_ready
    mov bx, [0x46c]
    cmp bx, si
    je .recv_poll
    mov si, bx
    dec cl
    jnz .recv_poll
    mov ah, 0x80
    jmp .done
.recv_ready:
    and al, 0x7f
    mov ah, al
    sub dx, 5                       ; RBR
    in al, dx
    jmp .done

.status:
    add dx, 5                       ; LSR
    jmp .read_status
.read_status_at_lcr:
    add dx, 2                       ; LCR (base+3) -> LSR (base+5)
.read_status:
    in al, dx
    mov ah, al
    inc dx                          ; MSR (base+6)
    in al, dx

.done:
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop ds
    iret
