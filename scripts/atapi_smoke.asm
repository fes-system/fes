; SPDX-License-Identifier: MIT
; DOS .COM ATAPI CD-ROM probe for DE25 pc386/pcp5 HIL (secondary IDE master: 170h-177h, 376h).
; Usage: atapitst <i|u|r|p|s|e>
;   i: INQUIRY (FES / pc386 CD-ROM)
;   u: TEST UNIT READY + REQUEST SENSE (UNIT ATTENTION, sense 06h/28h)
;   r: READ(10) LBA 21 (prints the first $-terminated marker line)
;   p: PLAY AUDIO(10) LBA 32, length 1500 sectors (20.0 s)
;   s: STOP PLAY / SCAN
;   g: set VGA Mode 13h (320x200, 320x400 scanout for native capture)
;   t: set VGA Mode 03h (80x25 text mode)
;   e: TEST UNIT READY + REQUEST SENSE (NOT READY / medium not present, sense 02h/3Ah)
    bits 16
    org 0x100

start:
    cld
    mov ax, cs
    mov ds, ax
    mov es, ax

    ; Parse first non-whitespace command character from PSP tail.
    xor cx, cx
    mov cl, [0x80]
    mov si, 0x81
.skip_ws:
    test cx, cx
    jz .bad_arg
    lodsb
    dec cx
    cmp al, ' '
    je .skip_ws
    cmp al, 9
    je .skip_ws
    or al, 0x20

    cmp al, 'i'
    je cmd_inquiry
    cmp al, 'u'
    je cmd_attention
    cmp al, 'r'
    je cmd_read
    cmp al, 'p'
    je cmd_play
    cmp al, 's'
    je cmd_stop
    cmp al, 'g'
    je cmd_gfx
    cmp al, 't'
    je cmd_text
    cmp al, 'e'
    je cmd_eject
.bad_arg:
    mov byte [last_status], 0xee
    mov byte [last_key], 0
    mov byte [last_asc], 0
    jmp print_fail

cmd_inquiry:
    mov si, cdb_inquiry
    mov di, buf
    mov cx, 36
    call atapi_packet_pio
    jc fail_status
    test al, 0x21
    jnz fail_status
    mov si, buf + 8
    mov di, str_vendor
    mov cx, 3
    repe cmpsb
    jne fail_status
    mov si, buf + 16
    mov di, str_product
    mov cx, 12
    repe cmpsb
    jne fail_status
    mov dx, msg_inquiry_ok
    jmp print_and_exit

cmd_attention:
    mov bl, 0x06
    mov bh, 0x28
    mov dx, msg_attention_ok
    jmp check_tur_sense

cmd_eject:
    mov bl, 0x02
    mov bh, 0x3a
    mov dx, msg_eject_ok
    jmp check_tur_sense

check_tur_sense:
    push bx
    push dx
    mov si, cdb_tur
    mov di, buf
    xor cx, cx
    call atapi_packet_pio
    jc .tur_fail
    test al, 0x20                   ; DF must be clear
    jnz .tur_fail
    test al, 0x01                   ; ERR (CHECK CONDITION) must be set
    jz .tur_fail
    mov si, cdb_sense
    mov di, buf
    mov cx, 18
    call atapi_packet_pio
    jc .tur_fail
    test al, 0x21
    jnz .tur_fail
    pop dx
    pop bx
    mov ah, [buf + 2]
    and ah, 0x0f
    mov [last_key], ah
    mov cl, [buf + 12]
    mov [last_asc], cl
    cmp ah, bl
    jne .sense_mismatch
    cmp cl, bh
    jne .sense_mismatch
    jmp print_and_exit
.tur_fail:
    pop dx
    pop bx
    jmp fail_status
.sense_mismatch:
    mov [last_status], al
    jmp print_fail

cmd_read:
    mov si, cdb_read
    mov di, buf
    mov cx, 64
    call atapi_packet_pio
    jc fail_status
    test al, 0x21
    jnz fail_status
    mov byte [buf + 63], '$'
    mov dx, buf
    jmp print_and_exit

cmd_play:
    mov si, cdb_play
    mov di, buf
    xor cx, cx
    call atapi_packet_pio
    jc fail_status
    test al, 0x21
    jnz fail_status
    mov dx, msg_play_ok
    jmp print_and_exit

cmd_stop:
    mov si, cdb_stop
    mov di, buf
    xor cx, cx
    call atapi_packet_pio
    jc fail_status
    test al, 0x21
    jnz fail_status
    mov dx, msg_stop_ok
    jmp print_and_exit

cmd_gfx:
    mov ax, 0x0013
    int 0x10
    mov ax, 0x4c00
    int 0x21

cmd_text:
    mov ax, 0x0003
    int 0x10
    mov ax, 0x4c00
    int 0x21

fail_status:
    mov [last_status], al
    mov byte [last_key], 0
    mov byte [last_asc], 0
print_fail:
    mov al, [last_status]
    mov di, fail_hex_status
    call write_hex_byte
    mov al, [last_key]
    mov di, fail_hex_key
    call write_hex_byte
    mov al, [last_asc]
    mov di, fail_hex_asc
    call write_hex_byte
    mov dx, msg_fail
    mov ah, 0x09
    int 0x21
    mov ax, 0x4c01
    int 0x21

print_and_exit:
    mov ah, 0x09
    int 0x21
    mov ax, 0x4c00
    int 0x21

; Write byte AL as two uppercase hex ASCII digits at ES:DI.
write_hex_byte:
    push ax
    shr al, 4
    call .nibble
    pop ax
    and al, 0x0f
.nibble:
    add al, '0'
    cmp al, '9'
    jbe .store
    add al, 7
.store:
    stosb
    ret

; Poll secondary IDE status (177h) until BSY clears. Returns AL=status, CF=1 on timeout.
atapi_wait_not_busy:
    mov dx, 0x177
    mov ecx, 0x00400000
.poll:
    in al, dx
    test al, 0x80
    jz .ready
    dec ecx
    jnz .poll
    mov al, 0xff
    stc
    ret
.ready:
    clc
    ret

; Send 12-byte CDB at DS:SI via PACKET (A0h), keeping up to CX bytes in ES:DI
; and draining every remaining DRQ word. Returns AL=status, CF=1 on timeout/protocol fault.
atapi_packet_pio:
    mov [bytes_left], cx
    mov [keep_ptr], di
    push si
    call atapi_wait_not_busy
    pop si
    jc .fail_no_nien
    mov dx, 0x376
    mov al, 0x02                    ; nIEN=1 during polled transfer
    out dx, al
    mov dx, 0x171
    xor al, al                      ; PIO mode, no DMA/overlap
    out dx, al
    mov dx, 0x174
    xor al, al                      ; BCL = 0x0800 (2048)
    out dx, al
    inc dx                          ; 175h
    mov al, 0x08
    out dx, al
    inc dx                          ; 176h
    mov al, 0xa0                    ; secondary master
    out dx, al
    inc dx                          ; 177h
    mov al, 0xa0                    ; PACKET command
    out dx, al
    push si
    call atapi_wait_not_busy
    pop si
    jc .fail
    test al, 0x21                   ; ERR or DF
    jnz .fail
    test al, 0x08                   ; DRQ must be set for CDB intake
    jz .fail
    mov dx, 0x170
    mov cx, 6
    rep outsw

.chunk_loop:
    call atapi_wait_not_busy
    jc .fail
    test al, 0x08                   ; DRQ set?
    jz .done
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
    mov di, [keep_ptr]
.word_loop:
    in ax, dx
    cmp word [bytes_left], 2
    jb .check_odd
    stosw
    sub word [bytes_left], 2
    jmp short .next_word
.check_odd:
    cmp word [bytes_left], 1
    jne .next_word
    stosb
    mov word [bytes_left], 0
.next_word:
    dec bx
    jnz .word_loop
    mov [keep_ptr], di
    jmp short .chunk_loop

.done:
    mov bl, al
    mov dx, 0x376
    xor al, al
    out dx, al
    mov al, bl
    clc
    ret
.fail:
    mov bl, al
    mov dx, 0x376
    xor al, al
    out dx, al
    mov al, bl
.fail_no_nien:
    stc
    ret

cdb_tur:     db 0x00,0,0,0,0,0,0,0,0,0,0,0
cdb_sense:   db 0x03,0,0,0,18,0,0,0,0,0,0,0
cdb_inquiry: db 0x12,0,0,0,36,0,0,0,0,0,0,0
cdb_read:    db 0x28,0,0,0,0,21,0,0,1,0,0,0
cdb_play:    db 0x45,0,0,0,0,32,0,0x05,0xdc,0,0,0
cdb_stop:    db 0x4e,0,0,0,0,0,0,0,0,0,0,0

str_vendor:  db 'FES'
str_product: db 'pc386 CD-ROM'

msg_inquiry_ok:   db 'atapi inquiry ok', 13, 10, '$'
msg_attention_ok: db 'atapi attention ok', 13, 10, '$'
msg_play_ok:      db 'atapi play ok', 13, 10, '$'
msg_stop_ok:      db 'atapi stop ok', 13, 10, '$'
msg_eject_ok:     db 'atapi eject ok', 13, 10, '$'
msg_fail:         db 'atapi fail '
fail_hex_status:  db '00 '
fail_hex_key:     db '00 '
fail_hex_asc:     db '00', 13, 10, '$'

bytes_left:  dw 0
keep_ptr:    dw 0
last_status: db 0
last_key:    db 0
last_asc:    db 0
buf:         times 64 db 0
