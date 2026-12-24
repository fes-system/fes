; SPDX-License-Identifier: GPL-3.0-only
; FES AT system ROM. Real mode, 64 KiB at F0000h. The C000h VGA option ROM
; is an independent program. No VGA fonts, tables or foreign BIOS code here.
bits 16
cpu 386
org 0

ROM     equ 0xf000
EBDA    equ 0x9fc0                  ; last KiB of conventional memory
VIDEO   equ 0xb800
QUICK_TEST    equ 1
NUM_LOCK      equ 2
POST_BEEP     equ 4
WRITE_PROTECT equ 8
FAST_KEYS     equ 16
LONG_POST     equ 32
CHS_ONLY      equ 64
DEFAULTS      equ QUICK_TEST | NUM_LOCK | POST_BEEP
; Private EBDA offsets. Keep the 16-byte INT 41h table at 3Dh.
signature   equ 2
ext_kib     equ 4
settings    equ 6
edit        equ 7
selection   equ 8
config_bad  equ 9
mouse_hook  equ 10
mouse_count equ 14
mouse_buf   equ 15
sectors     equ 18                  ; dword, ATA IDENTIFY words 60-61
disk_model  equ 22                  ; 32 printable characters + terminator
fdpt        equ 0x3d
cylinders   equ fdpt
heads       equ fdpt+2
spt         equ fdpt+14
kbd_bad     equ 0x50
native_chs  equ 0x51
floppy_types equ 0x52
floppy_count equ 0x54
floppy_drive equ 0x55
floppy_cyl   equ 0x56
floppy_head  equ 0x57
floppy_sec   equ 0x58
floppy_eot   equ 0x59
floppy_maxc  equ 0x5a
floppy_type  equ 0x5b
floppy_total equ 0x5c
floppy_done  equ 0x5d
saved_vbe    equ 0x60
floppy_media_maxc equ 0x64          ; 2 bytes (selected max_cyl per drive 0..1)
floppy_media_eot  equ 0x66          ; 2 bytes (selected spt/EOT per drive 0..1)
floppy_media_rate equ 0x68          ; 2 bytes (selected CCR rate per drive 0..1)
above16m_64k      equ 0x6a          ; 2 bytes (CMOS 34h-35h: 64 KiB blocks above 16 MiB)
cd_present        equ 0x70
cd_emu_active     equ 0x71
cd_boot_drive     equ 0x72
cd_media_type     equ 0x73
cd_floppy_type    equ 0x74
cd_floppy_maxc    equ 0x75
cd_floppy_spt     equ 0x76
cd_last_status    equ 0x77
cd_boot_lba       equ 0x78          ; dword
cd_load_seg       equ 0x7c          ; word
cd_sec_count      equ 0x7e          ; word
cd_skip_words     equ 0x80          ; word
cd_keep_words     equ 0x82          ; word
cd_cdb            equ 0x84          ; 12 bytes
cd_spec_pkt       equ 0x90          ; 19 bytes (..0xA2)
identify          equ 0x200         ; POST scratch area

%macro vector 2
    mov word [%1*4], %2
    mov word [%1*4+2], ROM
%endmacro

%macro stage 1
    mov al, %1
    out 0x80, al
%endmacro

post:
    cli
    cld
    xor ax, ax
    mov ds, ax
    mov es, ax
    mov ss, ax
    mov sp, 0x7c00
    ; A restored game record may contain an old shutdown request. Only the
    ; controller's system flag survives a CPU-only reset with RAM intact.
    in al, 0x64
    mov ah, al
    mov al, 0x0f
    call cmos_read
    mov bl, al
    xor al, al
    out 0x71, al
    test ah, 4
    jz .cold
    cmp bl, 0x0a
    jne .cold
    jmp far [0x467]
.cold:
    stage 0x10
    xor ax, ax
    xor di, di
    mov cx, 0x280
    rep stosw
    push word EBDA
    pop es
    xor di, di
    mov cx, 512
    rep stosw
    mov byte [es:0], 1
    mov [es:signature], dx
    mov word [0x40e], EBDA
    mov word [0x413], 639
    mov al, 0x14
    call cmos_read
    and al, 0x06                    ; no serial or parallel ports
    mov [0x410], al
    mov al, 0x10
    call cmos_read
    mov ah, al
    shr ah, 4
    cmp ah, 5
    jbe .type0_ok
    xor ah, ah
.type0_ok:
    mov [es:floppy_types], ah
    and al, 0x0f
    cmp al, 5
    jbe .type1_ok
    xor al, al
.type1_ok:
    mov [es:floppy_types+1], al
    xor cl, cl
    test ah, ah
    jz .check_f1
    inc cl
.check_f1:
    test al, al
    jz .count_done
    inc cl
.count_done:
    mov [es:floppy_count], cl
    test cl, cl
    jz .equip_done
    or byte [0x410], 0x01
    cmp cl, 2
    jne .equip_done
    or byte [0x410], 0x40
.equip_done:
    call detect_serial
    mov al, 0x17
    call cmos_read
    mov [es:ext_kib], al
    mov al, 0x18
    call cmos_read
    mov [es:ext_kib+1], al
    mov al, 0x34
    call cmos_read
    mov [es:above16m_64k], al
    mov al, 0x35
    call cmos_read
    mov [es:above16m_64k+1], al
    mov word [0x41a], 0x1e
    mov word [0x41c], 0x1e
    mov word [0x480], 0x1e
    mov word [0x482], 0x3e
    mov byte [0x496], 0x10          ; enhanced keyboard
    mov byte [0x487], 0x60          ; colour VGA, 256 KiB
    mov byte [0x488], 0x09
    mov byte [0x489], 0x51

    ; Leave unused DOS and application vectors null. A default IRET is
    ; sufficient for the user timer and the firmware notification hooks.
    ; WfW switches these low vectors when a DOS VM exits. Keep real
    ; handlers installed before DOS takes over the exception table.
    vector 0x00, fault
    vector 0x01, ignore
    vector 0x02, ignore
    vector 0x03, ignore
    vector 0x04, ignore
    vector 0x05, ignore
    vector 0x06, fault
    vector 0x07, fault
    vector 0x08, timer_irq
    vector 0x09, keyboard_irq
    mov di, 0x0a*4
    call install_irqs
    vector 0x0e, floppy_irq
    mov di, 0x70*4
    call install_irqs
    vector 0x74, mouse_irq
    vector 0x75, numeric_error
    vector 0x10, ignore
    vector 0x11, equipment
    vector 0x12, memory
    vector 0x13, disk
    vector 0x14, serial
    vector 0x15, system
    vector 0x16, keyboard
    vector 0x17, printer
    vector 0x18, boot_failed
    vector 0x19, bootstrap
    vector 0x1a, clock
    vector 0x1b, ignore
    vector 0x1c, ignore
    vector 0x1e, floppy_dbt
    vector 0x4a, ignore
    ; Default IRET stub for VDS (INT 4Bh) when no VDS manager is present;
    ; drivers such as UDVD2.SYS invoke INT 4Bh unconditionally and check
    ; the returned buffer address rather than probing the IVT for zero.
    vector 0x4b, ignore

    stage 0x20
    ; 8259A cascade on IRQ2. Initially unmask only PIT, keyboard and cascade.
    mov al, 0x11
    out 0x20, al
    out 0xa0, al
    mov al, 8
    out 0x21, al
    mov al, 0x70
    out 0xa1, al
    mov al, 4
    out 0x21, al
    mov al, 2
    out 0xa1, al
    dec al
    out 0x21, al
    out 0xa1, al
    mov al, 0xb8
    out 0x21, al
    mov al, 0xef                    ; allow IRQ12, controller inhibits the auxiliary port
    test byte [0x410], 2
    jz .mask
    out 0xf0, al                    ; release the AT coprocessor BUSY latch
    and al, 0xdf                    ; enable IRQ13 on the DX and Pentium
.mask:
    out 0xa1, al
    out 0x0d, al                    ; 8237 master clear
    out 0xda, al
    mov al, 0xc0                    ; cascade on channel 4
    out 0xd6, al
    mov al, 0x34                    ; PIT0 rate generator, 65536 clocks per tick
    out 0x43, al
    xor al, al
    out 0x40, al
    out 0x40, al
    out 0xd4, al
    mov al, 0x54                    ; PIT1 refresh toggle
    out 0x43, al
    mov al, 18
    out 0x41, al
    mov al, 0xb6                    ; PIT2 square wave, speaker off
    out 0x43, al
    mov al, 0x33
    out 0x42, al
    mov al, 5
    out 0x42, al
    in al, 0x61
    and al, 0xfc
    out 0x61, al
    call init_clock
    call init_keyboard

    stage 0x30
    ; Validate the option ROM header and the whole declared image before
    ; dispatch. This machine decodes exactly 32 KiB at C0000h.
    push word 0xc000
    pop ds
    cmp word [0], 0xaa55
    jne .video_error
    cmp byte [2], 64
    jne .video_error
    xor si, si
    xor bl, bl
    mov cx, 0x8000
.sum:
    lodsb
    add bl, al
    loop .sum
    or bl, bl
    jnz .video_error
    xor ax, ax
    mov ds, ax
    mov es, ax
    call 0xc000:3
    cld
    mov ax, 3
    int 0x10
    push word EBDA
    pop ds
    stage 0x40
    call detect_disk
    call detect_cdrom
    call load_setup
    sti
    call init_floppy
    stage 0x50
    call show_post
    call apply_setup
    int 0x19
.video_error:
    stage 0xe1
    jmp $

install_irqs:
    ; DI = first unused IRQ vector. Both PIC ranges end on an 8-vector boundary.
    mov ax, master_eoi
    cmp di, 0x70*4
    jb .next
    mov ax, slave_eoi
.next:
    mov [di], ax
    mov word [di+2], ROM
    add di, 4
    test di, 31
    jnz .next
    ret

; Unhandled divide, opcode and coprocessor faults would retry forever
; after IRET. Stop at a distinct POST code with the fault frame intact.
fault:
    cli
    stage 0xe5
.stop:
    hlt
    jmp short .stop

numeric_error:
    push ax
    xor al, al
    out 0xf0, al
    mov al, 0x20
    out 0xa0, al
    out 0x20, al
    pop ax
    int 2
    iret

slave_eoi:
    push ax
    mov al, 0x20
    out 0xa0, al
    jmp short master_eoi.send
master_eoi:
    push ax
    mov al, 0x20
.send:
    out 0x20, al
    pop ax
ignore:
    iret

; Enter the MBR with interrupts enabled, DL=80h, DS=ES=SS=0 and a
; downward-growing stack below 7C00h. INT 19h also works after DOS.
bootstrap:
    cli
    xor ax, ax
    mov ss, ax
    mov sp, 0x7c00
    mov ds, ax
    mov es, ax
    cld
    sti
    stage 0x60
    ; CMOS 3Dh[3:0] = 1st, 3Dh[7:4] = 2nd, 38h[7:4] = 3rd (1=floppy, 2=HDD, 3=CD).
    ; Default to (1, 2, 3) when CMOS boot order is unset.
    mov al, 0x3d
    call cmos_read
    mov bl, al
    mov al, 0x38
    call cmos_read
    shr al, 4
    mov bh, al
    test bx, bx
    jnz .have_order
    mov bl, 0x21
    mov bh, 0x03
.have_order:
    mov al, bl
    and al, 0x0f
    call .try_slot
    mov al, bl
    shr al, 4
    call .try_slot
    mov al, bh
    and al, 0x0f
    call .try_slot
    jmp boot_failed

.try_slot:
    cmp al, 1
    je .boot_floppy
    cmp al, 2
    je .boot_hdd
    cmp al, 3
    je .boot_cd
    ret

.boot_floppy:
    push bx
    push word EBDA
    pop ds
    cmp byte [floppy_types], 0
    push word 0
    pop ds
    je .floppy_done
    mov cx, 2
.floppy_try:
    push cx
    mov ax, 0x0201
    mov bx, 0x7c00
    mov cx, 1
    xor dx, dx
    int 0x13
    pop cx
    jnc .floppy_check
    cmp ah, 6
    jne .floppy_done
    loop .floppy_try
    jmp short .floppy_done
.floppy_check:
    cmp word [0x7dfe], 0xaa55
    jne .floppy_done
    stage 0x7c
    xor ax, ax
    xor dx, dx
    jmp 0:0x7c00
.floppy_done:
    pop bx
    ret

.boot_hdd:
    push bx
    mov ax, 0x0201
    mov bx, 0x7c00
    mov cx, 1
    mov dx, 0x80
    int 0x13
    jc .hdd_done
    cmp word [0x7dfe], 0xaa55
    jne .hdd_done
    stage 0x7c
    xor ax, ax
    mov dl, 0x80
    jmp 0:0x7c00
.hdd_done:
    pop bx
    ret

.boot_cd:
    push bx
    call boot_cdrom
    xor ax, ax
    mov ds, ax
    mov es, ax
    pop bx
    ret

boot_failed:
    stage 0xe2
    sti
    push word EBDA
    pop ds
    call boot_error
    jmp bootstrap

equipment:
    xor ax, ax        ; DS belongs to the caller
    push ds
    mov ds, ax
    mov ax, [0x410]
    pop ds
    iret
memory:
    mov ax, 639
    iret
printer:
    mov ah, 1                       ; timeout, no LPT
    iret

; INT handlers that return CF push BP and address the interrupt frame
; through BP. Never leak arithmetic flags or DF back into the caller.
success:
    and byte [bp+6], 0xfe
    pop bp
    iret
unsupported:
    mov ah, 0x86
failure:
    or byte [bp+6], 1
    pop bp
    iret

%include "services.inc"
%include "disk.inc"
%include "floppy.inc"
%include "cdrom.inc"
%include "serial.inc"
%include "keyboard.inc"
%include "video.inc"
%include "setup.inc"

times 0xe05b-($-$$) db 0xff
    jmp post
times 0xe6f5-($-$$) db 0xff
configuration:
    dw 8
    db 0xfc, 0, 1, 0x74, 0, 0, 0, 0
    db 'FES AT System BIOS 1.0',0
    db 'Compatible 1984, FES AT.',0
times 0xfff0-($-$$) db 0xff
    jmp ROM:0xe05b
    db '12/12/26',0,0xfc,0           ; fixed revision date, AT model, checksum
