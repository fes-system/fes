; SPDX-License-Identifier: MIT
; UARTTEST.COM: COM1 NS16550A UART and BIOS INT 14h check under FreeDOS.
; scripts/sim_fes_pc386.py --suite uart runs it at the FreeDOS prompt.
; Each check prints "UART <name> ok" (or FAIL) to the screen and port E9h,
; and the run ends with "UART DONE ok" or "UART DONE FAIL".

        bits 16
        cpu 386
        org 0x100

DEBUG_PORT equ 0xe9
COM1       equ 0x03f8
COUNT      equ 16

start:
        ; 1. Equipment word and BDA COM1 entry
        int 0x11
        shr ax, 9
        and ax, 7
        cmp ax, 1
        jne .bda_fail
        xor ax, ax
        mov es, ax
        cmp word [es:0x0400], COM1
        jne .bda_fail
        cmp byte [es:0x047c], 1
        jne .bda_fail
        mov si, msg_bda_ok
        call emit
        jmp .test_int14_init
.bda_fail:
        mov si, msg_bda_fail
        call fail

        ; 2. INT 14h AH=00h (9600 8N1) and AH=03h (status)
.test_int14_init:
        xor dx, dx
        mov ax, 0x00e3
        int 0x14
        cmp ah, 0x60
        jne .init_fail
        xor dx, dx
        mov ah, 0x03
        int 0x14
        cmp ah, 0x60
        jne .init_fail
        test al, al
        jnz .init_fail
        mov si, msg_init_ok
        call emit
        jmp .test_int14_loop
.init_fail:
        mov si, msg_init_fail
        call fail

        ; 3. INT 14h loopback send/receive
.test_int14_loop:
        mov dx, COM1 + 4                ; MCR
        mov al, 0x10                    ; LOOP
        out dx, al
        mov dx, COM1 + 3                ; LCR = DLAB | 8N1 -> 115200 baud for fast sim
        mov al, 0x83
        out dx, al
        mov dx, COM1 + 0
        mov al, 0x01
        out dx, al
        inc dx
        xor al, al
        out dx, al
        mov dx, COM1 + 3
        mov al, 0x03
        out dx, al
        xor dx, dx
        mov ax, 0x015a                  ; AH=01h send 'Z'
        int 0x14
        test ah, 0x80
        jnz .loop_fail
        xor dx, dx
        mov ah, 0x02                    ; AH=02h recv
        int 0x14
        test ah, 0x80
        jnz .loop_fail
        cmp al, 'Z'
        jne .loop_fail
        mov si, msg_loop_ok
        call emit
        jmp .test_fifo_irq
.loop_fail:
        mov si, msg_loop_fail
        call fail

        ; 4. 16550A FIFO + INT 0Ch (IRQ 4) loopback (14-byte RDA trigger + 2-byte CTI)
.test_fifo_irq:
        mov dx, COM1 + 2                ; FCR = trigger 14, clear RX/TX, enable FIFO
        mov al, 0xc7
        out dx, al
        in al, dx                       ; IIR
        and al, 0xc0
        cmp al, 0xc0
        jne .irq_fail

        ; Save old INT 0Ch and PIC mask
        cli
        xor ax, ax
        mov es, ax
        mov ax, [es:0x0c * 4]
        mov [old_vec], ax
        mov ax, [es:0x0c * 4 + 2]
        mov [old_vec + 2], ax
        mov word [es:0x0c * 4], irq4_handler
        mov [es:0x0c * 4 + 2], cs
        in al, 0x21
        mov [old_pic], al
        and al, 0xef                    ; unmask IRQ 4
        out 0x21, al

        mov byte [rx_cnt], 0
        mov dx, COM1 + 4                ; MCR = LOOP | OUT2
        mov al, 0x18
        out dx, al
        mov dx, COM1 + 1                ; IER = RDA/CTI
        mov al, 0x01
        out dx, al
        sti

        ; Transmit 16 bytes (0x41..0x50)
        mov dx, COM1 + 0
        mov cx, COUNT
        mov al, 0x41
.tx_loop:
        out dx, al
        inc al
        loop .tx_loop

        ; Wait for IRQ 4 handler to collect all 16 bytes (with bounded timeout)
        mov bx, 0x046c
        mov si, [es:bx]
        mov cl, 10                      ; up to ~0.55 s
.wait_rx:
        cmp byte [rx_cnt], COUNT
        jae .rx_done
        mov ax, [es:bx]
        cmp ax, si
        je .wait_rx
        mov si, ax
        dec cl
        jnz .wait_rx
.rx_done:
        ; Restore UART, PIC, and INT 0Ch vector
        cli
        mov dx, COM1 + 1
        xor al, al
        out dx, al                      ; IER = 0
        mov dx, COM1 + 4
        out dx, al                      ; MCR = 0
        mov dx, COM1 + 2
        out dx, al                      ; FCR = 0
        mov al, [old_pic]
        out 0x21, al
        xor ax, ax
        mov es, ax
        mov ax, [old_vec]
        mov [es:0x0c * 4], ax
        mov ax, [old_vec + 2]
        mov [es:0x0c * 4 + 2], ax
        sti

        cmp byte [rx_cnt], COUNT
        jne .irq_fail
        mov si, rx_buf
        mov cx, COUNT
        mov al, 0x41
.verify:
        cmp [si], al
        jne .irq_fail
        inc si
        inc al
        loop .verify
        mov si, msg_irq_ok
        call emit
        jmp .finish

.irq_fail:
        mov si, msg_irq_fail
        call fail

.finish:
        cmp byte [any_fail], 0
        jne .bad
        mov si, msg_done_ok
        call emit
        mov ax, 0x4c00
        int 0x21
.bad:
        mov si, msg_done_fail
        call emit
        mov ax, 0x4c01
        int 0x21

irq4_handler:
        push ax
        push bx
        push dx
        push ds
        push cs
        pop ds
.drain:
        mov dx, COM1 + 5                ; LSR
        in al, dx
        test al, 0x01                   ; DR
        jz .eoi
        mov dx, COM1 + 0                ; RBR
        in al, dx
        movzx bx, byte [rx_cnt]
        cmp bx, COUNT
        jae .drain
        mov [rx_buf + bx], al
        inc byte [rx_cnt]
        jmp .drain
.eoi:
        mov al, 0x20
        out 0x20, al
        pop ds
        pop dx
        pop bx
        pop ax
        iret

fail:
        mov byte [any_fail], 1
emit:
        lodsb
        test al, al
        jz .done
        out DEBUG_PORT, al
        cmp al, 10
        je .tty
        mov ah, 0x0e
        xor bx, bx
        int 0x10
        jmp emit
.tty:
        mov ah, 0x0e
        mov al, 13
        xor bx, bx
        int 0x10
        mov al, 10
        int 0x10
        jmp emit
.done:
        ret

any_fail:      db 0
old_pic:       db 0
rx_cnt:        db 0
old_vec:       dw 0, 0
rx_buf:        times COUNT db 0

msg_bda_ok:    db 'UART bda ok', 10, 0
msg_bda_fail:  db 'UART bda FAIL', 10, 0
msg_init_ok:   db 'UART init ok', 10, 0
msg_init_fail: db 'UART init FAIL', 10, 0
msg_loop_ok:   db 'UART loop ok', 10, 0
msg_loop_fail: db 'UART loop FAIL', 10, 0
msg_irq_ok:    db 'UART irq ok', 10, 0
msg_irq_fail:  db 'UART irq FAIL', 10, 0
msg_done_ok:   db 'UART DONE ok', 10, 0
msg_done_fail: db 'UART DONE FAIL', 10, 0
