; SPDX-License-Identifier: MIT
; NETTEST.COM - End-to-end DOS verification for FESPKT.COM + fes.fabric.pc386-net
;
; Assemble with NASM 2.16.03:
;   nasm -f bin -o NETTEST.COM nettest.asm
;
; Usage:
;   NETTEST.COM nat <a.b.c.d>:<port>
;   NETTEST.COM ipx

org 100h
bits 16
cpu 8086

PKT_INT         equ 60h
ECHO_LEN        equ 256

start:
    cld
    ; Parse command line at 81h
    mov si, 81h
    xor cx, cx
    mov cl, [80h]
    call skip_ws
    jcxz j_usage

    ; Match "nat" or "ipx"
    lodsb
    or al, 20h
    cmp al, 'n'
    je parse_nat
    cmp al, 'i'
    je parse_ipx
j_usage:
    jmp usage_fail

parse_ipx:
    mov byte [mode], 2
    jmp short init_pkt

parse_nat:
    mov byte [mode], 1
    ; Skip rest of "nat"
    dec cx
    jcxz j_usage
.skip_word:
    lodsb
    dec cx
    cmp al, ' '
    je .got_sp
    cmp al, 9
    je .got_sp
    jcxz j_usage
    jmp short .skip_word
.got_sp:
    call skip_ws
    jcxz j_usage
    ; Parse a.b.c.d:port
    mov di, dst_ip
    call parse_dec
    jc usage_fail
    stosb
    call expect_char_dot
    jc usage_fail
    call parse_dec
    jc usage_fail
    stosb
    call expect_char_dot
    jc usage_fail
    call parse_dec
    jc usage_fail
    stosb
    call expect_char_dot
    jc usage_fail
    call parse_dec
    jc usage_fail
    stosb
    jcxz j_usage
    lodsb
    cmp al, ':'
    jne usage_fail
    dec cx
    call parse_dec16
    jc usage_fail
    mov [dst_port], ax

init_pkt:
    ; Verify Crynwr "PKT DRVR" signature at INT 60h + 3
    mov ax, 3500h + PKT_INT
    int 21h
    mov ax, es
    or ax, bx
    jz fail_nodrv
    cmp word [es:bx+3], 'PK'
    jne fail_nodrv
    cmp word [es:bx+5], 'T '
    jne fail_nodrv
    cmp word [es:bx+7], 'DR'
    jne fail_nodrv
    cmp word [es:bx+9], 'VR'
    jne fail_nodrv

    ; access_type (wildcard: CX=0, AL=1 Ethernet)
    mov ah, 02h
    mov al, 1
    mov bx, 0FFFFh
    mov dl, 0
    xor cx, cx
    push cs
    pop es
    mov di, rx_upcall
    int PKT_INT
    jc fail_access
    mov [pkt_handle], ax

    ; get_address
    mov ah, 06h
    mov bx, [pkt_handle]
    push cs
    pop es
    mov di, our_mac
    mov cx, 6
    int PKT_INT
    jc fail_addr

    cmp byte [mode], 2
    je run_ipx

; ============================================================================
; NAT Test: DHCP -> ARP(10.0.2.2) -> ICMP Echo(10.0.2.2) -> UDP Echo(256 B)
; ============================================================================
run_nat:
    ; 1. DHCP DISCOVER
    mov byte [dhcp_type], 1
    call build_dhcp
    call send_tx
    jc fail_dhcp
    mov ax, 50                  ; ~2.7s timeout (50 ticks)
    call wait_dhcp_offer
    jc fail_dhcp

    ; 2. DHCP REQUEST for 10.0.2.15
    mov byte [dhcp_type], 3
    call build_dhcp
    call send_tx
    jc fail_dhcp
    mov ax, 50
    call wait_dhcp_ack
    jc fail_dhcp

    ; 3. ARP Request for 10.0.2.2
    call build_arp
    call send_tx
    jc fail_arp
    mov ax, 50
    call wait_arp
    jc fail_arp

    ; 4. ICMP Echo Request to 10.0.2.2
    call build_icmp
    call send_tx
    jc fail_icmp
    mov ax, 50
    call wait_icmp
    jc fail_icmp

    ; 5. UDP Echo 256 bytes to dst_ip:dst_port
    call build_udp_echo
    call send_tx
    jc fail_udp
    mov ax, 90                  ; ~5s timeout
    call wait_udp_echo
    jc fail_udp

    call release_pkt
    mov dx, msg_nat_pass
    call print_str
    mov ax, 4C00h
    int 21h

; ============================================================================
; IPX Test: send Ethernet II 0x8137 IPX ping on socket 0x4545, wait for pong
; ============================================================================
run_ipx:
    mov byte [ipx_tries], 5
.retry:
    call build_ipx_ping
    call send_tx
    jc fail_ipx
    mov ax, 20                  ; ~1.1s per attempt
    call wait_ipx_pong
    jnc .ok
    dec byte [ipx_tries]
    jnz .retry
    jmp fail_ipx
.ok:
    call release_pkt
    mov dx, msg_ipx_pass
    call print_str
    mov ax, 4C00h
    int 21h

; ============================================================================
; Error exits
; ============================================================================
usage_fail:
    mov dx, msg_usage
    call print_str
    mov ax, 4C01h
    int 21h
fail_nodrv:
    mov dx, msg_nodrv
    call print_str
    mov ax, 4C01h
    int 21h
fail_access:
    mov dx, msg_access
    call print_str
    mov ax, 4C01h
    int 21h
fail_addr:
    call release_pkt
    mov dx, msg_addr
    call print_str
    mov ax, 4C01h
    int 21h
fail_dhcp:
    call release_pkt
    mov dx, msg_dhcp
    call print_str
    mov ax, 4C01h
    int 21h
fail_arp:
    call release_pkt
    mov dx, msg_arp
    call print_str
    mov ax, 4C01h
    int 21h
fail_icmp:
    call release_pkt
    mov dx, msg_icmp
    call print_str
    mov ax, 4C01h
    int 21h
fail_udp:
    call release_pkt
    mov dx, msg_udp
    call print_str
    mov ax, 4C01h
    int 21h
fail_ipx:
    call release_pkt
    mov dx, msg_ipx_fail
    call print_str
    mov ax, 4C01h
    int 21h

release_pkt:
    mov ah, 03h
    mov bx, [pkt_handle]
    int PKT_INT
    ret

send_tx:
    mov ah, 04h
    push cs
    pop ds
    mov si, tx_buf
    mov cx, [tx_len]
    int PKT_INT
    ret

; ============================================================================
; Packet driver receiver upcall (called inside IRQ 10 ISR)
; ============================================================================
rx_upcall:
    cmp ax, 0
    je .phase0
    ; Phase 1: frame copied into rx_buf
    mov [cs:rx_len], cx
    mov byte [cs:rx_ready], 1
    retf
.phase0:
    cmp byte [cs:rx_ready], 0
    jne .drop
    cmp cx, 1520
    ja .drop
    push cs
    pop es
    mov di, rx_buf
    retf
.drop:
    xor ax, ax
    mov es, ax
    xor di, di
    retf

; Wait for a frame (AX = timeout in BIOS ticks ~55ms). Returns CF=0 if rx_ready=1.
wait_frame:
    push bx
    push dx
    push es
    mov bx, ax
    mov ax, 0040h
    mov es, ax
    mov dx, [es:006Ch]          ; BIOS tick count low
.spin:
    cmp byte [cs:rx_ready], 1
    je .got
    mov ax, [es:006Ch]
    sub ax, dx
    cmp ax, bx
    jb .spin
    pop es
    pop dx
    pop bx
    stc
    ret
.got:
    pop es
    pop dx
    pop bx
    clc
    ret

clear_rx:
    mov byte [rx_ready], 0
    ret

; ============================================================================
; Frame builders
; ============================================================================
zero_tx:
    push cs
    pop es
    mov di, tx_buf
    xor ax, ax
    mov cx, 320
    rep stosw
    ret

; Fill Ethernet header: dst=SI (6), src=our_mac, type=AX (network byte order in AX: e.g. 0008h for 0x0800)
put_eth_hdr:
    push cs
    pop es
    mov di, tx_buf
    mov cx, 6
    rep movsb
    mov si, our_mac
    mov cx, 6
    rep movsb
    stosw
    ret

; Compute IPv4 checksum over DS:SI length CX bytes -> AX (host byte order stored in network order via mov)
ip_checksum:
    xor dx, dx                  ; sum high
    xor bx, bx                  ; sum low
    shr cx, 1
.loop:
    lodsw
    add bx, ax
    adc dx, 0
    loop .loop
.fold:
    add bx, dx
    adc dx, 0
    test dx, dx
    jnz .fold
    not bx
    mov ax, bx
    ret

build_dhcp:
    call zero_tx
    mov si, bcast_mac
    mov ax, 0008h               ; EtherType 0x0800
    call put_eth_hdr
    ; IPv4 header at tx_buf+14 (20 bytes)
    mov di, tx_buf + 14
    mov word [di+0], 0045h      ; ver/ihl=45, tos=00
    mov word [di+2], 2C01h      ; total len = 300 (0x012C)
    mov word [di+4], 0100h      ; id
    mov word [di+6], 0000h      ; flags/frag
    mov word [di+8], 1140h      ; ttl=64, proto=17 (UDP)
    mov word [di+10], 0
    ; src 0.0.0.0, dst 255.255.255.255
    mov word [di+16], 0FFFFh
    mov word [di+18], 0FFFFh
    mov si, di
    mov cx, 20
    call ip_checksum
    mov [tx_buf+14+10], ax
    ; UDP header at tx_buf+34 (src 68, dst 67, len 280 = 0x0118)
    mov di, tx_buf + 34
    mov word [di+0], 4400h      ; 68
    mov word [di+2], 4300h      ; 67
    mov word [di+4], 1801h      ; 280
    mov word [di+6], 0
    ; DHCP payload at tx_buf+42 (272 bytes)
    mov di, tx_buf + 42
    mov byte [di+0], 1          ; BOOTREQUEST
    mov byte [di+1], 1          ; Ethernet
    mov byte [di+2], 6          ; hlen
    mov word [di+4], 1234h      ; xid
    mov word [di+6], 5678h
    mov si, our_mac
    push di
    add di, 28
    mov cx, 6
    rep movsb
    pop di
    ; Magic cookie at +236: 63 82 53 63
    mov word [di+236], 8263h
    mov word [di+238], 6353h
    ; Option 53 (DHCP msg type)
    mov byte [di+240], 53
    mov byte [di+241], 1
    mov al, [dhcp_type]
    mov [di+242], al
    cmp al, 3
    jne .end_opt
    ; Option 50 (Requested IP = 10.0.2.15)
    mov byte [di+243], 50
    mov byte [di+244], 4
    mov word [di+245], 000Ah    ; 10.0
    mov word [di+247], 0F02h    ; 2.15
    mov byte [di+249], 255
    jmp short .done
.end_opt:
    mov byte [di+243], 255
.done:
    mov word [tx_len], 314      ; 14 + 300
    ret

wait_dhcp_offer:
    mov bl, 2                   ; expect DHCP OFFER
    jmp short wait_dhcp_type
wait_dhcp_ack:
    mov bl, 5                   ; expect DHCP ACK
wait_dhcp_type:
    mov [wait_limit], ax
.next:
    call clear_rx
.loop:
    mov ax, [wait_limit]
    call wait_frame
    jc .fail
    ; Inspect rx_buf while rx_ready == 1 so IRQ 10 cannot overwrite mid-check.
    cmp word [rx_buf+12], 0008h
    jne .next
    cmp byte [rx_buf+23], 17
    jne .next
    cmp word [rx_buf+36], 4400h ; dst port 68
    jne .next
    cmp byte [rx_buf+42], 2     ; BOOTREPLY
    jne .next
    cmp word [rx_buf+42+236], 8263h
    jne .next
    cmp word [rx_buf+42+238], 6353h
    jne .next
    ; Verify yiaddr = 10.0.2.15
    cmp word [rx_buf+42+16], 000Ah
    jne .next
    cmp word [rx_buf+42+18], 0F02h
    jne .next
    ; Scan options starting at +240 for opt 53 == BL
    mov si, rx_buf + 42 + 240
    mov cx, 64
.opt:
    lodsb
    cmp al, 255
    je .next
    cmp al, 0
    je .opt_next
    mov bh, al
    lodsb                       ; len
    xor ah, ah
    cmp bh, 53
    jne .skip_opt
    mov al, [si]
    cmp al, bl
    je .found
    jmp .next
.skip_opt:
    add si, ax
.opt_next:
    loop .opt
    jmp .next
.found:
    call clear_rx
    clc
    ret
.fail:
    call clear_rx
    stc
    ret

build_arp:
    call zero_tx
    mov si, bcast_mac
    mov ax, 0608h               ; EtherType 0x0806
    call put_eth_hdr
    mov di, tx_buf + 14
    mov word [di+0], 0100h      ; HTYPE = 1
    mov word [di+2], 0008h      ; PTYPE = 0x0800
    mov word [di+4], 0406h      ; HLEN=6, PLEN=4
    mov word [di+6], 0100h      ; OPER = 1 (request)
    mov si, our_mac
    push di
    add di, 8
    mov cx, 6
    rep movsb
    pop di
    ; SPA = 10.0.2.15
    mov word [di+14], 000Ah
    mov word [di+16], 0F02h
    ; TPA = 10.0.2.2
    mov word [di+24], 000Ah
    mov word [di+26], 0202h
    mov word [tx_len], 60
    ret

wait_arp:
    mov [wait_limit], ax
.next:
    call clear_rx
.loop:
    mov ax, [wait_limit]
    call wait_frame
    jc .fail
    cmp word [rx_buf+12], 0608h
    jne .next
    cmp word [rx_buf+20], 0200h ; OPER = 2 (reply)
    jne .next
    cmp word [rx_buf+28], 000Ah ; SPA = 10.0.2.2
    jne .next
    cmp word [rx_buf+30], 0202h
    jne .next
    ; Save gateway MAC
    mov si, rx_buf + 22
    push cs
    pop es
    mov di, gw_mac
    mov cx, 6
    rep movsb
    call clear_rx
    clc
    ret
.fail:
    call clear_rx
    stc
    ret

build_icmp:
    call zero_tx
    mov si, gw_mac
    mov ax, 0008h
    call put_eth_hdr
    mov di, tx_buf + 14
    mov word [di+0], 0045h
    mov word [di+2], 2C00h      ; total len = 44 (20 IP + 24 ICMP)
    mov word [di+4], 0200h
    mov word [di+8], 0140h      ; ttl=64, proto=1 (ICMP)
    mov word [di+12], 000Ah     ; src 10.0.2.15
    mov word [di+14], 0F02h
    mov word [di+16], 000Ah     ; dst 10.0.2.2
    mov word [di+18], 0202h
    mov si, di
    mov cx, 20
    call ip_checksum
    mov [tx_buf+14+10], ax
    ; ICMP Echo Request at tx_buf+34
    mov di, tx_buf + 34
    mov word [di+0], 0008h      ; type=8, code=0
    mov word [di+4], 3412h      ; id=0x1234
    mov word [di+6], 0100h      ; seq=1
    mov word [di+8], 4546h      ; "FE"
    mov word [di+10], 4E53h     ; "SN"
    mov si, di
    mov cx, 24
    call ip_checksum
    mov [tx_buf+34+2], ax
    mov word [tx_len], 60
    ret

wait_icmp:
    mov [wait_limit], ax
.next:
    call clear_rx
.loop:
    mov ax, [wait_limit]
    call wait_frame
    jc .fail
    cmp word [rx_buf+12], 0008h
    jne .next
    cmp byte [rx_buf+23], 1     ; ICMP
    jne .next
    cmp byte [rx_buf+34], 0     ; Echo Reply
    jne .next
    cmp word [rx_buf+38], 3412h ; id
    jne .next
    cmp word [rx_buf+40], 0100h ; seq
    jne .next
    call clear_rx
    clc
    ret
.fail:
    call clear_rx
    stc
    ret

build_udp_echo:
    call zero_tx
    mov si, gw_mac
    mov ax, 0008h
    call put_eth_hdr
    mov di, tx_buf + 14
    mov word [di+0], 0045h
    mov word [di+2], 1C01h      ; total len = 284 (20 + 8 + 256 = 0x011C)
    mov word [di+4], 0300h
    mov word [di+8], 1140h      ; ttl=64, proto=17 (UDP)
    mov word [di+12], 000Ah     ; src 10.0.2.15
    mov word [di+14], 0F02h
    mov si, dst_ip
    mov ax, [si]
    mov [di+16], ax
    mov ax, [si+2]
    mov [di+18], ax
    mov si, di
    mov cx, 20
    call ip_checksum
    mov [tx_buf+14+10], ax
    ; UDP header at tx_buf+34
    mov di, tx_buf + 34
    mov word [di+0], 409Ch      ; src port 40000 (0x9C40)
    mov ax, [dst_port]
    xchg al, ah                 ; big-endian
    mov [di+2], ax
    mov word [di+4], 0801h      ; len = 264 (0x0108)
    mov word [di+6], 0          ; checksum optional in IPv4 UDP
    ; Fill 256-byte incrementing pattern at tx_buf+42
    mov di, tx_buf + 42
    xor al, al
    mov cx, ECHO_LEN
.fill:
    stosb
    inc al
    loop .fill
    mov word [tx_len], 298      ; 14 + 284
    ret

wait_udp_echo:
    mov [wait_limit], ax
.next:
    call clear_rx
.loop:
    mov ax, [wait_limit]
    call wait_frame
    jc .fail
    cmp word [rx_buf+12], 0008h
    jne .next
    cmp byte [rx_buf+23], 17
    jne .next
    cmp word [rx_buf+36], 409Ch ; dst port 40000
    jne .next
    cmp word [rx_buf+38], 0801h ; len 264
    jne .next
    ; Verify 256-byte payload
    mov si, rx_buf + 42
    xor al, al
    mov cx, ECHO_LEN
.chk:
    cmp [si], al
    jne .next
    inc si
    inc al
    loop .chk
    call clear_rx
    clc
    ret
.fail:
    call clear_rx
    stc
    ret

build_ipx_ping:
    call zero_tx
    mov si, bcast_mac
    mov ax, 3781h               ; EtherType 0x8137 (IPX)
    call put_eth_hdr
    mov di, tx_buf + 14
    mov word [di+0], 0FFFFh     ; checksum
    mov word [di+2], 2E00h      ; len = 46 (0x002E)
    mov byte [di+4], 0          ; transport control
    mov byte [di+5], 0          ; packet type
    ; dst net = 0, dst node = FF:FF:FF:FF:FF:FF, dst sock = 0x4545
    mov word [di+10], 0FFFFh
    mov word [di+12], 0FFFFh
    mov word [di+14], 0FFFFh
    mov word [di+16], 4545h
    ; src net = 0, src node = our_mac, src sock = 0x4545
    mov si, our_mac
    push di
    add di, 22
    mov cx, 6
    rep movsb
    pop di
    mov word [di+28], 4545h
    ; Payload at +30: "FES_IPX_PING_01\0" (16 bytes)
    mov si, ipx_ping_str
    push di
    add di, 30
    mov cx, 16
    rep movsb
    pop di
    mov word [tx_len], 60       ; 14 + 46
    ret

wait_ipx_pong:
    mov [wait_limit], ax
.next:
    call clear_rx
.loop:
    mov ax, [wait_limit]
    call wait_frame
    jc .fail
    cmp word [rx_buf+12], 3781h ; IPX EtherType
    jne .next
    cmp word [rx_buf+14+16], 4545h ; dst sock 0x4545
    jne .next
    mov si, rx_buf + 14 + 30
    mov di, ipx_pong_str
    mov cx, 15
    repe cmpsb
    jne .next
    call clear_rx
    clc
    ret
.fail:
    call clear_rx
    stc
    ret

; ============================================================================
; CLI parsing & console helpers
; ============================================================================
skip_ws:
    jcxz .done
.lp:
    cmp byte [si], ' '
    je .adv
    cmp byte [si], 9
    jne .done
.adv:
    inc si
    dec cx
    jnz .lp
.done:
    ret

expect_char_dot:
    jcxz .bad
    lodsb
    dec cx
    cmp al, '.'
    jne .bad
    clc
    ret
.bad:
    stc
    ret

parse_dec:
    call parse_dec16
    jc .bad
    cmp ax, 255
    ja .bad
    clc
    ret
.bad:
    stc
    ret

parse_dec16:
    xor ax, ax
    xor bx, bx                  ; digit count
.lp:
    jcxz .end
    mov dl, [si]
    cmp dl, '0'
    jb .end
    cmp dl, '9'
    ja .end
    inc si
    dec cx
    inc bx
    ; ax = ax*10 + (dl-'0')
    push dx
    mov dx, 10
    mul dx
    pop dx
    sub dl, '0'
    xor dh, dh
    add ax, dx
    jmp short .lp
.end:
    test bx, bx
    jz .bad
    clc
    ret
.bad:
    stc
    ret

print_str:
    mov ah, 09h
    int 21h
    ret

; ============================================================================
; Data
; ============================================================================
bcast_mac:      db 0FFh, 0FFh, 0FFh, 0FFh, 0FFh, 0FFh
ipx_ping_str:   db 'FES_IPX_PING_01', 0
ipx_pong_str:   db 'FES_IPX_PONG_01', 0

msg_usage:      db 'USAGE: NETTEST nat ip:port | ipx', 13, 10, '$'
msg_nodrv:      db 'NET_FAIL NO_FESPKT', 13, 10, '$'
msg_access:     db 'NET_FAIL ACCESS', 13, 10, '$'
msg_addr:       db 'NET_FAIL ADDR', 13, 10, '$'
msg_dhcp:       db 'NET_FAIL DHCP', 13, 10, '$'
msg_arp:        db 'NET_FAIL ARP', 13, 10, '$'
msg_icmp:       db 'NET_FAIL ICMP', 13, 10, '$'
msg_udp:        db 'NET_FAIL UDP', 13, 10, '$'
msg_ipx_fail:   db 'NET_FAIL IPX', 13, 10, '$'
msg_nat_pass:   db 'NET_NAT_PASS 256', 13, 10, '$'
msg_ipx_pass:   db 'NET_IPX_PASS 46', 13, 10, '$'

mode:           db 0
dhcp_type:      db 0
ipx_tries:      db 0
rx_ready:       db 0
pkt_handle:     dw 0
dst_port:       dw 0
dst_ip:         times 4 db 0
our_mac:        times 6 db 0
gw_mac:         times 6 db 0
tx_len:         dw 0
rx_len:         dw 0
wait_limit:     dw 0

tx_buf:         times 512 db 0
rx_buf:         times 1520 db 0
