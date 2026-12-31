; SPDX-License-Identifier: MIT
; FESPKT.COM - Crynwr Packet Driver (Class 1 Ethernet) for DE25 pc386
; Paravirtualized Ethernet frame ring (fes.fabric.pc386-net, I/O 0x300-0x30F, IRQ 10).
;
; Assemble with NASM 2.16.03:
;   nasm -f bin -o FESPKT.COM fespkt.asm
;
; Usage:
;   FESPKT.COM [int_hex]   (default 60h, range 60h..7Eh)
;   FESPKT.COM /u [int_hex]

org 100h
bits 16
cpu 8086

NET_BASE        equ 0300h
NET_ID_CMD      equ 0300h
NET_STATUS      equ 0301h
NET_ISR         equ 0302h
NET_IMR         equ 0303h
NET_DATA        equ 0304h
NET_TX_LEN_LO   equ 0306h
NET_TX_LEN_HI   equ 0307h
NET_RX_LEN_LO   equ 0308h
NET_RX_LEN_HI   equ 0309h
NET_MAC0        equ 030Ah

NIC_ID          equ 0F5h
CMD_RESET       equ 01h
CMD_TX_SUBMIT   equ 02h
CMD_RX_ACK      equ 03h
CMD_RX_REWIND   equ 04h

ST_ACTIVE       equ 01h
ST_LINK_UP      equ 02h
ST_TX_READY     equ 04h
ST_RX_READY     equ 08h

MAX_HANDLES     equ 8
IRQ_VEC         equ 72h         ; IRQ 10 (Slave PIC offset 70h + 2)
PIC1_MASK       equ 021h
PIC2_MASK       equ 0A1h

; Crynwr error codes (DH)
ERR_BAD_HANDLE      equ 1
ERR_NO_CLASS        equ 2
ERR_NO_TYPE         equ 3
ERR_NO_NUMBER       equ 4
ERR_BAD_TYPE        equ 5
ERR_NO_MULTICAST    equ 6
ERR_CANT_TERMINATE  equ 7
ERR_BAD_MODE        equ 8
ERR_NO_SPACE        equ 9
ERR_TYPE_INUSE      equ 10
ERR_BAD_COMMAND     equ 11
ERR_CANT_SEND       equ 12

start:
    jmp init_main

; ============================================================================
; Resident data & entry points
; ============================================================================

; Crynwr software interrupt entry: MUST have JMP SHORT at +0, NOP at +2,
; and ASCII "PKT DRVR\0" at +3. pkt_dispatch follows immediately so JMP SHORT
; is exactly +10 bytes (EB 0A 90).
pkt_entry:
    jmp short pkt_dispatch
    nop
    db 'PKT DRVR', 0

; Helper: set/clear caller CF in saved FLAGS at [bp+6]
; Stack layout inside pkt_dispatch after push bp/ax/bx/cx/dx/si/di/ds/es:
;   [bp+0]=saved bp, [bp+2]=ret ip, [bp+4]=ret cs, [bp+6]=flags
%macro SET_CF 0
    or byte [bp+6], 01h
%endmacro
%macro CLR_CF 0
    and byte [bp+6], 0FEh
%endmacro

pkt_dispatch:
    push bp
    mov bp, sp
    push ax
    push bx
    push cx
    push dx
    push si
    push di
    push ds
    push es
    sti

    cmp ah, 01h
    je fn_driver_info
    cmp ah, 02h
    je fn_access_type
    cmp ah, 03h
    je fn_release_type
    cmp ah, 04h
    je fn_send_pkt
    cmp ah, 05h
    je fn_terminate
    cmp ah, 06h
    je fn_get_address
    cmp ah, 07h
    je fn_reset_iface
    cmp ah, 14h
    je fn_set_rcv_mode
    cmp ah, 15h
    je fn_get_rcv_mode
    cmp ah, 18h
    je fn_get_stats

    mov byte [bp-7], ERR_BAD_COMMAND
    jmp short pkt_ret_err

; Offsets relative to BP for pushed regs:
; [bp-2]=AX, [bp-4]=BX, [bp-6]=CX, [bp-8]=DX, [bp-10]=SI, [bp-12]=DI, [bp-14]=DS, [bp-16]=ES

pkt_ret_ok:
    CLR_CF
    jmp short pkt_ret_common

pkt_ret_err:
    ; DH already stored in [bp-7]
    SET_CF

pkt_ret_common:
    pop es
    pop ds
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop ax
    pop bp
    iret

; ----------------------------------------------------------------------------
; AH = 01h: driver_info (AL = 0FFh)
; ----------------------------------------------------------------------------
fn_driver_info:
    mov byte [bp-2], 1          ; AL = 1 (basic functionality)
    mov word [bp-4], 1          ; BX = version 1
    mov byte [bp-5], 1          ; CH = Class 1 (Ethernet)
    mov word [bp-8], 1          ; DX = type 1
    mov byte [bp-6], 0          ; CL = number 0
    mov word [bp-14], cs        ; DS = CS
    mov word [bp-10], driver_name ; SI = "FESNET"
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 02h: access_type
;   AL = if_class (1), BX = if_type, DL = if_number
;   DS:SI -> type, CX = typelength (0..8), ES:DI -> receiver upcall
; ----------------------------------------------------------------------------
fn_access_type:
    cmp al, 1
    je .class_ok
    mov byte [bp-7], ERR_NO_CLASS
    jmp pkt_ret_err
.class_ok:
    cmp cx, 8
    jbe .len_ok
    mov byte [bp-7], ERR_BAD_TYPE
    jmp pkt_ret_err
.len_ok:
    ; Find free handle slot (AX = index, BX = offset)
    xor bx, bx
    xor ax, ax
.find_slot:
    cmp byte [cs:handles + bx], 0
    je .found_slot
    add bx, H_SIZE
    inc ax
    cmp ax, MAX_HANDLES
    jb .find_slot
    mov byte [bp-7], ERR_NO_SPACE
    jmp pkt_ret_err
.found_slot:
    cli
    mov byte [cs:handles + bx], 1
    mov byte [cs:handles + bx + 1], cl
    mov [cs:handles + bx + 2], di   ; ES:DI from caller
    mov [cs:handles + bx + 4], es
    ; Copy CX type bytes from caller DS:SI
    jcxz .copied
    push ax
    push cx
    push di
    mov ax, cs
    mov es, ax
    lea di, [handles + bx + 8]
    cld
    rep movsb
    pop di
    pop cx
    pop ax
.copied:
    sti
    mov [bp-2], ax              ; return handle in AX
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 03h: release_type (BX = handle)
; ----------------------------------------------------------------------------
fn_release_type:
    cmp bx, MAX_HANDLES
    jb .ok_h
    mov byte [bp-7], ERR_BAD_HANDLE
    jmp pkt_ret_err
.ok_h:
    push ax
    mov ax, bx
    mov cl, 4
    shl ax, cl
    mov bx, ax
    pop ax
    cmp byte [cs:handles + bx], 0
    jne .used
    mov byte [bp-7], ERR_BAD_HANDLE
    jmp pkt_ret_err
.used:
    mov byte [cs:handles + bx], 0
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 04h: send_pkt (DS:SI -> frame, CX = length)
; ----------------------------------------------------------------------------
fn_send_pkt:
    cmp cx, 14
    jb .bad_send
    cmp cx, 1518
    ja .bad_send
    ; Pad frame length < 60 to 60 bytes
    mov bx, cx                  ; BX = padded length
    cmp bx, 60
    jae .len_ready
    mov bx, 60
.len_ready:
    cli
    ; Wait for TX_READY (bounded poll)
    mov dx, NET_STATUS
    push cx
    mov cx, 0FFFFh
.wait_tx:
    in al, dx
    test al, ST_ACTIVE
    jz .tx_fail_pop
    test al, ST_TX_READY
    jnz .tx_ready
    loop .wait_tx
.tx_fail_pop:
    pop cx
    sti
.bad_send:
    add word [cs:stat_err_out], 1
    adc word [cs:stat_err_out+2], 0
    mov byte [bp-7], ERR_CANT_SEND
    jmp pkt_ret_err

.tx_ready:
    pop cx                      ; CX = caller length, BX = padded length
    ; Write TX_LEN (writing HI rewinds tx_wptr to 0)
    mov dx, NET_TX_LEN_LO
    mov al, bl
    out dx, al
    mov dx, NET_TX_LEN_HI
    mov al, bh
    out dx, al

    ; Stream words from DS:SI to NET_DATA (pad trailing bytes with 0)
    mov dx, NET_DATA
    mov di, bx                  ; DI = padded words left
    inc di
    shr di, 1
    cld
.tx_loop:
    xor ax, ax
    cmp cx, 2
    jb .tx_tail
    lodsw
    sub cx, 2
    jmp short .tx_out
.tx_tail:
    cmp cx, 1
    jne .tx_out
    lodsb
    dec cx
.tx_out:
    out dx, ax
    dec di
    jnz .tx_loop

    ; Submit frame
    mov dx, NET_ID_CMD
    mov al, CMD_TX_SUBMIT
    out dx, al
    sti

    ; Update stats
    add word [cs:stat_pkts_out], 1
    adc word [cs:stat_pkts_out+2], 0
    add word [cs:stat_bytes_out], bx
    adc word [cs:stat_bytes_out+2], 0
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 05h: terminate (BX = handle) -> release handle & unhook if all free
; ----------------------------------------------------------------------------
fn_terminate:
    mov byte [bp-7], ERR_CANT_TERMINATE
    jmp pkt_ret_err

; ----------------------------------------------------------------------------
; AH = 06h: get_address (BX = handle, ES:DI -> buf, CX = len)
; ----------------------------------------------------------------------------
fn_get_address:
    cmp cx, 6
    jbe .copy
    mov cx, 6
.copy:
    push cs
    pop ds
    mov si, our_mac
    cld
    rep movsb
    mov word [bp-6], 6
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 07h: reset_interface (BX = handle)
; ----------------------------------------------------------------------------
fn_reset_iface:
    mov dx, NET_IMR
    mov al, 01h
    out dx, al
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 14h: set_rcv_mode (CX = mode 1..6)
; ----------------------------------------------------------------------------
fn_set_rcv_mode:
    cmp cx, 1
    jb .bad_m
    cmp cx, 6
    ja .bad_m
    mov [cs:rcv_mode], cx
    jmp pkt_ret_ok
.bad_m:
    mov byte [bp-7], ERR_BAD_MODE
    jmp pkt_ret_err

; ----------------------------------------------------------------------------
; AH = 15h: get_rcv_mode -> AX = mode
; ----------------------------------------------------------------------------
fn_get_rcv_mode:
    mov ax, [cs:rcv_mode]
    mov [bp-2], ax
    jmp pkt_ret_ok

; ----------------------------------------------------------------------------
; AH = 18h: get_statistics -> DS:SI -> stats
; ----------------------------------------------------------------------------
fn_get_stats:
    mov word [bp-14], cs
    mov word [bp-10], stats
    jmp pkt_ret_ok

; ============================================================================
; IRQ 10 (INT 72h) Receive Interrupt Handler
; ============================================================================
irq10_isr:
    push ax
    push bx
    push cx
    push dx
    push si
    push di
    push bp
    push ds
    push es

    ; Switch to private TSR stack
    cli
    mov [cs:saved_ss], ss
    mov [cs:saved_sp], sp
    mov ax, cs
    mov ss, ax
    mov sp, isr_stack_top
    mov ds, ax

.rx_drain:
    mov dx, NET_STATUS
    in al, dx
    test al, ST_RX_READY
    jz .rx_done

    ; Read RX frame length
    mov dx, NET_RX_LEN_LO
    in al, dx
    mov cl, al
    mov dx, NET_RX_LEN_HI
    in al, dx
    mov ch, al                  ; CX = rx_len

    cmp cx, 14
    jb .rx_ack_drop
    cmp cx, 1518
    ja .rx_ack_drop

    ; Peek first 20 bytes (10 words) for EtherType matching
    mov dx, NET_DATA
    mov di, peek_buf
    mov ax, cs
    mov es, ax
    push cx
    mov cx, 10
    cld
.peek_loop:
    in ax, dx
    stosw
    loop .peek_loop
    pop cx

    ; Scan handles for matching EtherType (or wildcard typelen=0)
    xor bx, bx                  ; offset in handles
    xor bp, bp                  ; handle index
.match_loop:
    cmp byte [handles + bx], 0
    je .next_handle
    xor ax, ax
    mov al, [handles + bx + 1]  ; typelen
    test al, al
    jz .matched                 ; wildcard matches everything
    ; Compare AL bytes at peek_buf+12 vs handles+bx+8
    push cx
    push si
    push di
    mov cx, ax
    mov si, peek_buf + 12
    lea di, [handles + bx + 8]
    repe cmpsb
    pop di
    pop si
    pop cx
    jne .next_handle

.matched:
    ; Rewind NIC RX buffer to offset 0 for full frame copy
    push cx
    mov [cs:cur_h_off], bx
    mov [cs:cur_h_idx], bp
    mov dx, NET_ID_CMD
    mov al, CMD_RX_REWIND
    out dx, al

    ; Phase 1 upcall: AX=0, BX=handle, CX=rx_len -> returns ES:DI (or 0:0 to drop)
    mov di, bx
    mov bx, bp
    xor ax, ax
    call far [cs:handles + di + 2]

    ; Restore DS = CS and reload CX
    mov ax, cs
    mov ds, ax
    pop cx

    ; Check if ES:DI is null (drop)
    mov ax, es
    or ax, di
    jz .upcall_drop

    ; Copy frame words from NET_DATA into ES:DI
    push es
    push di
    push cx
    mov dx, NET_DATA
    mov si, cx
    shr si, 1                   ; full words
    cld
    test si, si
    jz .rx_odd_check
.rx_word_loop:
    in ax, dx
    stosw
    dec si
    jnz .rx_word_loop
.rx_odd_check:
    test cl, 1
    jz .rx_copy_done
    in ax, dx
    stosb
.rx_copy_done:
    pop cx
    pop si                      ; DS:SI = buffer returned by phase 1
    pop ds

    ; Phase 2 upcall: AX=1, BX=handle, CX=rx_len, DS:SI=buffer
    push cx
    mov ax, 1
    mov bx, [cs:cur_h_idx]
    mov di, [cs:cur_h_off]
    call far [cs:handles + di + 2]
    pop cx

    ; Restore DS = CS and matched handle cursor
    mov ax, cs
    mov ds, ax
    mov bx, [cur_h_off]
    mov bp, [cur_h_idx]
    jmp short .rx_ack_ok

.upcall_drop:
    mov bx, [cur_h_off]
    mov bp, [cur_h_idx]
    jmp short .rx_ack_ok

.next_handle:
    add bx, H_SIZE
    inc bp
    cmp bp, MAX_HANDLES
    jb .match_loop

.rx_ack_ok:
    add word [stat_pkts_in], 1
    adc word [stat_pkts_in+2], 0
    add word [stat_bytes_in], cx
    adc word [stat_bytes_in+2], 0
    jmp short .rx_ack

.rx_ack_drop:
    add word [stat_err_in], 1
    adc word [stat_err_in+2], 0

.rx_ack:
    mov dx, NET_ID_CMD
    mov al, CMD_RX_ACK
    out dx, al
    jmp .rx_drain

.rx_done:
    ; W1C ISR
    mov dx, NET_ISR
    mov al, 07h
    out dx, al

    ; EOI to Slave PIC (IRQ 10) and Master PIC
    mov al, 20h
    out 0A0h, al
    out 020h, al

    ; Restore caller stack
    mov ss, [cs:saved_ss]
    mov sp, [cs:saved_sp]

    pop es
    pop ds
    pop bp
    pop di
    pop si
    pop dx
    pop cx
    pop bx
    pop ax
    iret

; Resident data tables (kept before resident_end, after pkt_dispatch/irq10_isr)
driver_name:
    db 'FESNET', 0

int_num:        db 60h
rcv_mode:       dw 3            ; mode 3 = accept own + broadcast
our_mac:        times 6 db 0
old_pkt_off:    dw 0
old_pkt_seg:    dw 0
old_irq_off:    dw 0
old_irq_seg:    dw 0
saved_ss:       dw 0
saved_sp:       dw 0
cur_h_off:      dw 0
cur_h_idx:      dw 0

; Handle table: 16 bytes per entry
;   +0: used (byte)
;   +1: typelen (byte, 0 = wildcard)
;   +2: rcv_off (word)
;   +4: rcv_seg (word)
;   +6: reserved (2 bytes)
;   +8: type bytes (8 bytes)
H_SIZE          equ 16
handles:        times (MAX_HANDLES * H_SIZE) db 0

; Crynwr statistics block (7 x uint32 = 28 bytes)
stats:
stat_pkts_in:   dd 0
stat_pkts_out:  dd 0
stat_bytes_in:  dd 0
stat_bytes_out: dd 0
stat_err_in:    dd 0
stat_err_out:   dd 0
stat_lost:      dd 0

peek_buf:       times 20 db 0
isr_stack:      times 512 db 0
isr_stack_top:

resident_end:

; ============================================================================
; Non-resident initialization code
; ============================================================================
init_main:
    cld
    ; Parse optional command line arguments at 80h
    mov si, 81h
    xor cx, cx
    mov cl, [80h]
    jcxz .args_done
.skip_sp:
    lodsb
    dec cx
    cmp al, ' '
    je .more_sp
    cmp al, 9
    je .more_sp
    jmp short .parse_arg
.more_sp:
    jcxz .args_done
    jmp short .skip_sp

.parse_arg:
    ; Check /u uninstall (prints note and exits; use only as informational)
    cmp al, '/'
    jne .parse_hex
    jcxz .args_done
    lodsb
    or al, 20h
    cmp al, 'u'
    jne .args_done
    mov dx, msg_no_uninstall
    mov ah, 09h
    int 21h
    mov ax, 4C01h
    int 21h

.parse_hex:
    call hex_nibble
    jc .args_done
    mov bl, al
    shl bl, 1
    shl bl, 1
    shl bl, 1
    shl bl, 1
    jcxz .args_done
    lodsb
    call hex_nibble
    jc .args_done
    or bl, al
    cmp bl, 60h
    jb .bad_vec
    cmp bl, 7Eh
    ja .bad_vec
    mov [int_num], bl
.args_done:

    ; Probe DE25 paravirt NIC at 0x300
    mov dx, NET_ID_CMD
    in al, dx
    cmp al, NIC_ID
    je .nic_found
    mov dx, msg_no_nic
    mov ah, 09h
    int 21h
    mov ax, 4C01h
    int 21h

.bad_vec:
    mov dx, msg_bad_vec
    mov ah, 09h
    int 21h
    mov ax, 4C01h
    int 21h

.nic_found:
    ; Reset NIC and read MAC0..MAC5
    mov dx, NET_ID_CMD
    mov al, CMD_RESET
    out dx, al
    mov dx, NET_MAC0
    mov di, our_mac
    mov cx, 6
.mac_loop:
    in al, dx
    stosb
    inc dx
    loop .mac_loop

    ; Save and install software INT vector
    mov ah, 35h
    mov al, [int_num]
    int 21h
    mov [old_pkt_off], bx
    mov [old_pkt_seg], es

    mov ah, 25h
    mov al, [int_num]
    mov dx, pkt_entry
    int 21h

    ; Save and install IRQ 10 (INT 72h) handler
    mov ah, 35h
    mov al, IRQ_VEC
    int 21h
    mov [old_irq_off], bx
    mov [old_irq_seg], es

    mov ah, 25h
    mov al, IRQ_VEC
    mov dx, irq10_isr
    int 21h

    ; Unmask IRQ 10 on Slave PIC (bit 2) and cascade IRQ 2 on Master PIC (bit 2)
    cli
    in al, PIC2_MASK
    and al, 0FBh
    out PIC2_MASK, al
    in al, PIC1_MASK
    and al, 0FBh
    out PIC1_MASK, al

    ; Enable RX_READY interrupt in NIC IMR
    mov dx, NET_IMR
    mov al, 01h
    out dx, al
    sti

    ; Print banner
    mov dx, msg_loaded
    mov ah, 09h
    int 21h

    ; Terminate and stay resident (paragraphs = ceil(resident_end / 16))
    mov dx, resident_end
    add dx, 15
    shr dx, 1
    shr dx, 1
    shr dx, 1
    shr dx, 1
    mov ax, 3100h
    int 21h

hex_nibble:
    cmp al, '0'
    jb .bad
    cmp al, '9'
    jbe .dig
    or al, 20h
    cmp al, 'a'
    jb .bad
    cmp al, 'f'
    ja .bad
    sub al, 'a' - 10
    clc
    ret
.dig:
    sub al, '0'
    clc
    ret
.bad:
    stc
    ret

msg_loaded:       db 'FESPKT loaded (INT 60h, IRQ 10, 0300h)', 13, 10, '$'
msg_no_nic:       db 'FESPKT: NIC not present at 0300h', 13, 10, '$'
msg_bad_vec:      db 'FESPKT: INT must be 60..7E', 13, 10, '$'
msg_no_uninstall: db 'FESPKT: unload not supported in v1', 13, 10, '$'
