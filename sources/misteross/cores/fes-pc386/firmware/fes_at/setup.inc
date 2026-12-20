; SPDX-License-Identifier: GPL-3.0-only
; Private CMOS 68h..6Bh. FES owns the hardware description, boot media
; and wall clock. Leave the machine checksum and all those inputs alone.
load_setup:
    mov byte [settings], DEFAULTS
    mov al, 0x68
    call cmos_read
    cmp al, 'F'
    jne .done
    mov al, 0x69
    call cmos_read
    cmp al, '1'
    jne .done
    mov al, 0x6a
    call cmos_read
    mov ah, al
    mov al, 0x6b
    call cmos_read
    not al
    cmp al, ah
    jne .invalid
    test al, 0x80
    jnz .invalid
    mov [settings], al
.done:
    ret
.invalid:
    mov byte [config_bad], 1
    ret

save_setup:
    cli
    mov al, 0x68
    out 0x70, al
    xor al, al                      ; signature is committed last
    out 0x71, al
    mov al, 0x69
    out 0x70, al
    mov al, '1'
    out 0x71, al
    mov al, 0x6a
    out 0x70, al
    mov al, [edit]
    mov [settings], al
    out 0x71, al
    mov al, 0x6b
    out 0x70, al
    mov al, [edit]
    not al
    out 0x71, al
    mov al, 0x68
    out 0x70, al
    mov al, 'F'
    out 0x71, al
    sti
    ret

apply_setup:
    push word 0x40
    pop es
    and byte [es:0x17], 0xdf
    test byte [settings], NUM_LOCK
    jz .keys
    or byte [es:0x17], 0x20
.keys:
    mov ax, 0x0305
    mov bx, 0x10b
    test byte [settings], FAST_KEYS
    jz .rate
    xor bx, bx
.rate:
    int 0x16
    mov ax, 3
    int 0x10
    ret

; Each row has a flag, a label, two possible values and two help lines.
; Keep the table in bit order so defaults and saved options use the same
; encoding even when changing the text.
%macro item 6
    db %1
    dw %%title, %%off, %%on, %%line1, %%line2
%%title: db %2,0
%%off:   db %3,0
%%on:    db %4,0
%%line1: db %5,0
%%line2: db %6,0
%endmacro

options:
    dw quick, locks, beep, protect, repeat, delay, extension
count equ ($-options)/2
quick:     item QUICK_TEST, 'Quick Power On Test', 'Disabled', 'Enabled', 'Skip the conventional RAM', 'sample during the next POST.'
locks:     item NUM_LOCK, 'Boot Up NumLock', 'Off', 'On', 'Select numeric or cursor', 'keys on the keypad at boot.'
beep:      item POST_BEEP, 'Power On Beep', 'Disabled', 'Enabled', 'Sound the PC speaker once', 'after the next POST.'
protect:   item WRITE_PROTECT, 'BIOS Disk Writes', 'Allowed', 'Blocked', 'Block INT 13h writes only.', 'Direct IDE access is unchanged.'
repeat:    item FAST_KEYS, 'Typematic Rate', 'Normal', 'Fast', 'Normal : 10 cps, 500 ms', 'Fast   : 30 cps, 250 ms'
delay:     item LONG_POST, 'Setup Key Delay', '1 sec', '3 sec', 'Time to press DEL or F2', 'at the next power on.'
extension: item CHS_ONLY, 'INT 13h Extensions', 'Enabled', 'Disabled', 'Disable packet I/O for old', 'software that expects CHS.'

setup:
    stage 0x52
    mov al, [settings]
    mov [edit], al
    mov byte [selection], 0
    mov ah, 1
    mov cx, 0x2000
    int 0x10
    push word VIDEO
    pop es
.repaint:
    fill 0,0,0x17,' ',2000
    fill 0,0,0x70,' ',80
    text 0,2,0x70,'FES AT'
    text 0,31,0x70,'CMOS SETUP UTILITY'
    text 0,68,0x70,'Rev. 1.00'
    frame 2,1,0x1f,78,6
    text 2,4,0x1e,' System Information '
    text 3,4,0x17,'Processor      : '
    mov ah, 0x1f
    call cpu_name
    text 4,4,0x17,'Installed RAM  : '
    call ext_kib_total
    add eax, 1024
    mov bl, 0x1f
    call decimal32
    mov al, 'K'
    stosw
    text 5,4,0x17,'Primary Master : '
    mov ah, 0x1f
    call disk_name
    text 6,4,0x17,'System Clock   : '
    mov ah, 0x1f
    call timestamp
    text 3,53,0x17,'Display     : '
    text 3,67,0x1f,'VGA'
    cmp dword [identify], 'VESA'
    jne .disk
    text 3,70,0x1f,' / VESA'
.disk:
    text 4,53,0x17,'Boot Device : '
    text 4,67,0x1f,'IDE-0'
    frame 8,1,0x1f,43,10
    frame 8,45,0x1f,34,10
    text 8,4,0x1e,' BIOS Features '
    text 8,48,0x1e,' Item Help '
    text 15,48,0x17,'Use +/- to change a value.'
    text 16,48,0x17,'F10 saves to CMOS.'
    fill 19,1,0x1b,196,78
    text 20,4,0x1f,24,25,'    : Select Item'
    text 20,34,0x1f,27,26,' / +/- : Change'
    text 20,59,0x1f,'F6  : Defaults'
    text 21,4,0x1f,'Esc   : Exit Without Saving'
    text 21,34,0x1f,'Enter    : Toggle'
    text 21,59,0x1f,'F10 : Save & Exit'
    fill 23,0,0x30,' ',80
    text 23,24,0x30,'FES  -  AT System Configuration'
.rows:
    xor bx, bx
    cursor 10,3
.next:
    push di
    mov ah, 0x1f
    cmp bl, [selection]
    jne .paint
    mov ah, 0x70
.paint:
    mov al, ' '
    mov cx, 39
    rep stosw
    sub di, 76
    mov si, bx
    shl si, 1
    mov bp, [cs:options+si]
    push di
    mov si, [cs:bp+1]
    call puts
    pop di
    add di, 52
    mov si, [cs:bp+3]
    mov al, [cs:bp]
    test [edit], al
    jz .value
    mov si, [cs:bp+5]
.value:
    mov al, '['
    stosw
    call puts
    mov al, ']'
    stosw
    pop di
    add di, 160
    inc bx
    cmp bl, count
    jb .next
    movzx si, byte [selection]
    shl si, 1
    mov bp, [cs:options+si]
    fill 10,47,0x1e,' ',30
    fill 11,47,0x1e,' ',30
    cursor 10,47
    mov si, [cs:bp+7]
    call puts
    cursor 11,47
    mov si, [cs:bp+9]
    call puts
.timer:
    xor ah, ah
    int 0x1a
    mov si, dx
.poll:
    mov ah, 0x11
    int 0x16
    jnz .key
    xor ah, ah
    int 0x1a
    cmp si, dx
    je .poll
    cursor 6,21
    mov ah, 0x1f
    call timestamp
    jmp short .timer
.key:
    mov ah, 0x10
    int 0x16
    cmp ah, 0x48
    je .up
    cmp ah, 0x50
    je .down
    cmp ah, 0x40
    je .defaults
    cmp ah, 0x44
    je .save
    cmp al, 27
    je .exit
    cmp al, 13
    je .toggle
    cmp al, ' '
    je .toggle
    cmp al, '+'
    je .toggle
    cmp al, '-'
    je .toggle
    cmp ah, 0x4b
    je .toggle
    cmp ah, 0x4d
    je .toggle
    cmp ah, 0x49
    je .toggle
    cmp ah, 0x51
    jne .rows
.toggle:
    mov al, [cs:bp]
    xor [edit], al
    jmp .rows
.up:
    cmp byte [selection], 0
    jne .prev
    mov byte [selection], count
.prev:
    dec byte [selection]
    jmp .rows
.down:
    inc byte [selection]
    cmp byte [selection], count
    jb .rows
    mov byte [selection], 0
    jmp .rows
.defaults:
    mov byte [edit], DEFAULTS
    jmp .rows
.exit:
    mov al, [edit]
    cmp al, [settings]
    je .done
    mov si, .discard
    call confirm
    jne .repaint
.done:
    ret
.save:
    mov si, .question
    call confirm
    jne .repaint
    jmp save_setup
.discard:  db 'Discard changes and exit (Y/N)?',0
.question: db 'Save to CMOS and exit (Y/N)?',0

confirm:
    cursor 10,19
    mov bx, 5
.fill:
    mov ax, 0x4020
    mov cx, 42
    rep stosw
    add di, 76
    dec bx
    jnz .fill
    frame 10,19,0x4f,42,5
    cursor 12,24
    mov ah, 0x4f
    call puts
.read:
    mov ah, 0x10
    int 0x16
    cmp al, 27
    je .cancel
    or al, 0x20
    cmp al, 'n'
    je .cancel
    cmp al, 'y'
    jne .read
    ret
.cancel:
    or al, al
    ret
