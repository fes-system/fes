/* SPDX-License-Identifier: MIT */
/* Real-mode AT firmware. The board initializes VGA and boots from ATA.
 * The small standalone fixtures may instead supply the IVT/BDA and
 * disk data from the simulator, with a debug console at port E9h. */
.code16
.arch i286
rom_start:
.ifdef PC286_ATA_WRITE
.ifndef PC286_ATA_FIXED
.error "PC286_ATA_WRITE requires PC286_ATA_FIXED"
.endif
.if PC286_ATA_WRITE != 1
.error "Enable writes explicitly with PC286_ATA_WRITE=1"
.endif
.endif
.ifdef PC286_ATA_FIXED
.ifndef PC286_ATA_DOS
.error "PC286_ATA_FIXED requires PC286_ATA_DOS"
.endif
.equ ATA_DRIVE, 0x80
.else
.equ ATA_DRIVE, 0
.endif

.org 0x100, 0xf4
tty:
    cmpb $0x0e, %ah
    jne .Lvideo_mode
    outb %al, $0xe9
    iret
.Lvideo_mode:
    cmpb $0x0f, %ah
    jne .Lvideo_cursor_shape
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movb 0x49, %al
    movb 0x4a, %ah
    movb 0x62, %bh
    popw %ds
    iret
.Lvideo_cursor_shape:
    cmpb $1, %ah
    jne .Lvideo_other
    pushw %ax
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movw %cx, 0x60
    popw %ds
    popw %ax
    iret
.Lvideo_other:
    /* Leave text bring-up on the console. The first request that needs a
     * video adapter initializes the optional ROM, which installs its own
     * INT 10h vector. Reissue this request to that handler. */
    pushw %ax
    pushw %ds
    movw $0xc000, %ax
    movw %ax, %ds
    cmpw $0xaa55, 0
    popw %ds
    popw %ax
    jne .Lvideo_unsupported
    pusha
    pushw %ds
    pushw %es
    lcall $0xc000, $3
    popw %es
    popw %ds
    popa
    int $0x10
    iret
.Lvideo_unsupported:
    movb %ah, %al
    outb %al, $0xed
    hlt

.org 0x200, 0xf4
disk:
.ifdef PC286_ATA_DOS
.ifdef PC286_AT_SYSTEM
    /* Drive A exists but has no medium. Only allow reset and drive
     * queries. Never translate a floppy transfer into an ATA request. */
    testb %dl, %dl
    jnz .Lcheck_fixed
    cmpb $8, %ah
    je .Ldisk_function
    cmpb $0x15, %ah
    je .Ldisk_function
    testb %ah, %ah
    jz .Ldisk_function
.Lcheck_fixed:
.endif
    cmpb $ATA_DRIVE, %dl
    jne .Ldisk_absent
.else
    testb %dl, %dl
    jz .Ldisk_function
    cmpb $0x80, %dl
    jne .Ldisk_absent
    pushw %ax
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    cmpb $0, 0x75
    popw %ds
    popw %ax
    je .Ldisk_absent
.endif
.Ldisk_function:
    testb %ah, %ah
    jz .Ldisk_reset
    cmpb $8, %ah
    je .Ldisk_geometry
    cmpb $0x15, %ah
    je .Ldisk_type
    cmpb $3, %ah
    jne .Ldisk_is_read
.ifdef PC286_ATA_DOS
.ifdef PC286_ATA_WRITE
    jmp .Ldisk_transfer
.else
    jmp .Ldisk_read_only
.endif
.else
    testb %dl, %dl
    jz .Ldisk_read_only
    jmp .Ldisk_transfer
.endif
.Ldisk_is_read:
    cmpb $2, %ah
    jne .Ldisk_absent
.Ldisk_transfer:
.ifdef PC286_ATA_DOS
    jmp ata_chs_transfer
.else
    /* Record the function, count and CHS before changing registers. */
    pushw %bp
    movw %sp, %bp
    pushw %ax
    outb %al, $0xe5
    movb %ah, %al
    outb %al, $0xe6
    pushw %cx
    pushw %di
    pushw %ds
    movb %ch, %al
    outb %al, $0xe0
    movb %cl, %al
    outb %al, $0xe1
    movb %dh, %al
    outb %al, $0xe2
    movb %dl, %al
    outb %al, $0xe3

    pushw %es
    popw %ds
    movw %bx, %di
    xorw %cx, %cx
    movb -2(%bp), %ch
    shlw $1, %cx   /* AL sectors * 512 bytes, bounded by the endpoint. */
    cmpb $3, -1(%bp)
    je .Ldisk_write_bytes
1:
    inb $0xe4, %al
    movb %al, (%di)
    incw %di
    loop 1b
.Ldisk_done:
    popw %ds
    popw %di
    popw %cx
    popw %ax
    popw %bp
    xorb %ah, %ah
    jmp .Ldisk_success
.Ldisk_write_bytes:
    movb (%di), %al
    outb %al, $0xe4
    incw %di
    loop .Ldisk_write_bytes
    jmp .Ldisk_done
.endif
.Ldisk_reset:
    xorw %ax, %ax
    jmp .Ldisk_success
.Ldisk_type:
    testb %dl, %dl
    jnz .Lfixed_type
    movb $1, %ah       /* Floppy drive without a change line. */
    jmp .Ldisk_success
.Lfixed_type:
.ifdef PC286_ATA_DOS
    call ata_geometry
    jc .Ldisk_absent
    pushw %dx
    mulw %cx
    popw %cx
    mulw %cx
    movw %dx, %cx
    movw %ax, %dx
.else
    inb $0xf8, %al
    movb %al, %cl
    inb $0xf9, %al
    movb %al, %ch
    inb $0xfa, %al
    movb %al, %dl
    inb $0xfb, %al
    movb %al, %dh
.endif
    movb $3, %ah       /* Fixed disk, sector count in CX:DX. */
    jmp .Ldisk_success
.Ldisk_geometry:
    testb %dl, %dl
    jnz .Lfixed_geometry
    pushw %cs
    popw %es
    movw $(floppy_parameters - rom_start), %di
.ifdef PC286_AT_SYSTEM
    movw $0x4f12, %cx  /* Last track 79, sectors 1..18. */
    movw $0x0101, %dx
    movb $4, %bl       /* 1.44 MB drive. */
.else
    movw $0x2709, %cx  /* Last track 39, sectors 1..9. */
    movw $0x0101, %dx  /* Last head 1, one drive. */
    movb $1, %bl       /* 360 KiB drive type. */
.endif
    jmp .Ldisk_geometry_success
.Lfixed_geometry:
.ifdef PC286_ATA_DOS
    call ata_geometry
    jc .Ldisk_absent
    decw %ax           /* CH = last cylinder low byte, CL[7:6] = high bits. */
    decw %cx
    movb %cl, %dh
    movb %al, %ch
    shlb $6, %ah
    movb %ah, %cl
    orb %dl, %cl
    movb $1, %dl
.else
    inb $0xe7, %al
    movb %al, %ch
    inb $0xe8, %al
    movb %al, %cl
    inb $0xea, %al
    movb %al, %dh
    movb $1, %dl
.endif
.Ldisk_geometry_success:
    xorw %ax, %ax
.Ldisk_success:
    pushw %bp
    movw %sp, %bp
    andw $0xfffe, 6(%bp) /* clear CF in the interrupt return FLAGS */
    popw %bp
    iret
.Ldisk_read_only:
    movw $0x0300, %ax  /* Write protected, no sectors transferred. */
    jmp .Ldisk_error
.Ldisk_absent:
    movb $1, %ah
.Ldisk_error:
    pushw %bp
    movw %sp, %bp
    orw $1, 6(%bp)
    popw %bp
    iret

.org 0x300, 0xf4
base_memory:
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movw 0x13, %ax
    popw %ds
    iret

.org 0x400, 0xf4
equipment_list:
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movw 0x10, %ax
    popw %ds
    iret

.org 0x500, 0xf4
keyboard:
    /* INT 16h reads the BIOS keyboard ring. */
    pushw %bp
    movw %sp, %bp
    pushw %bx
    pushw %ds
    movw $0x40, %bx
    movw %bx, %ds
    cmpb $2, %ah
    je .Lkeyboard_shift
    cmpb $0x11, %ah
    je .Lkeyboard_poll
    cmpb $1, %ah
    je .Lkeyboard_poll
    cmpb $0x10, %ah
    je .Lkeyboard_read
    testb %ah, %ah
    jne .Lkeyboard_unsupported
.Lkeyboard_read:
    movw 0x1a, %bx
    cmpw 0x1c, %bx
.ifdef PC286_ATA_DOS
    jne .Lkeyboard_key_ready
    sti
    hlt
    cli
    jmp .Lkeyboard_read
.Lkeyboard_key_ready:
.else
    je .Lkeyboard_read
.endif
    movw (%bx), %ax
    addw $2, %bx
    cmpw $0x3e, %bx
    jb .Lkeyboard_store
    movw $0x1e, %bx
.Lkeyboard_store:
    movw %bx, 0x1a
    jmp .Lkeyboard_done
.Lkeyboard_poll:
    movw 0x1a, %bx
    cmpw 0x1c, %bx
    je .Lkeyboard_empty
    movw (%bx), %ax
    andw $0xffbf, 6(%bp) /* ZF clear, without consuming the key. */
    jmp .Lkeyboard_done
.Lkeyboard_empty:
    orw $0x0040, 6(%bp)
    jmp .Lkeyboard_done
.Lkeyboard_shift:
    movb 0x17, %al
.Lkeyboard_done:
    popw %ds
    popw %bx
    popw %bp
    iret
.Lkeyboard_unsupported:
    /* Above the AT services, software probes for resident handlers
     * and vendor extensions. Leave AX and the keyboard ring alone.
     * This declines KEYB, DOS Shell and Compaq speed queries. */
    cmpb $0x12, %ah
    ja .Lkeyboard_done
    movb %ah, %al
    outb %al, $0xeb  /* Trap on an unknown fixture BIOS function. */
    hlt

.macro cmos_read index, dest
    movb $\index, %al
    outb %al, $0x70
    inb $0x71, %al
    movb %al, \dest
.endm
.macro cmos_write index, source
    movb $\index, %al
    outb %al, $0x70
    movb \source, %al
    outb %al, $0x71
.endm

.org 0x600, 0xf4
rtc:
    /* AT callers can poll the tick count with IF clear. Let a pending
     * IRQ0 run after STI's shadow, then make the BDA or CMOS access
     * atomic. IRET restores the caller's interrupt flag. */
    sti
    /* Deterministic BCD CMOS registers, not a ticking RTC. */
    testb %ah, %ah
    cli
    je .Lclock_ticks
    cmpb $1, %ah
    je .Lclock_set_ticks
    cmpb $2, %ah
    je .Lclock_time
    cmpb $3, %ah
    je .Lclock_set_time
    cmpb $4, %ah
    je .Lclock_date
    cmpb $5, %ah
    jne .Lclock_unsupported
    cmos_write 0x32, %ch
    cmos_write 0x09, %cl
    cmos_write 0x08, %dh
    cmos_write 0x07, %dl
    jmp .Lclock_success
.Lclock_date:
    cmos_read 0x32, %ch
    cmos_read 0x09, %cl
    cmos_read 0x08, %dh
    cmos_read 0x07, %dl
    jmp .Lclock_success
.Lclock_set_time:
    cmos_write 0x04, %ch
    cmos_write 0x02, %cl
    cmos_write 0x00, %dh
    pushw %dx
    andb $1, %dl
    orb $2, %dl
    cmos_write 0x0b, %dl
    popw %dx
    jmp .Lclock_success
.Lclock_time:
    cmos_read 0x04, %ch
    cmos_read 0x02, %cl
    cmos_read 0x00, %dh
    cmos_read 0x0b, %dl
    andb $1, %dl
    jmp .Lclock_success
.Lclock_ticks:
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movw 0x6c, %dx
    movw 0x6e, %cx
    xorw %ax, %ax
    xchgb %al, 0x70
    popw %ds
    jmp .Lclock_success
.Lclock_set_ticks:
    pushw %ax
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    movw %dx, 0x6c
    movw %cx, 0x6e
    movb $0, 0x70
    popw %ds
    popw %ax
.Lclock_success:
    sti
    pushw %bp
    movw %sp, %bp
    andw $0xfffe, 6(%bp)
    popw %bp
    iret
.Lclock_unsupported:
    /* Unknown INT 1Ah calls return carry on the AT. ScanDisk probes
     * for a ROM compression server here. Never echo a server signature. */
    pushw %bp
    movw %sp, %bp
    orw $1, 6(%bp)
    popw %bp
    iret

.org 0x700, 0xf4
floppy_parameters:
.ifdef PC286_AT_SYSTEM
    .byte 0xdf, 0x02, 0x25, 0x02, 18, 0x2a, 0xff, 0x50, 0xf6, 0x0f, 0x02

floppy_irq:
    pushw %ax
    pushw %ds
    xorw %ax, %ax
    movw %ax, %ds
    orb $0x80, 0x43e
    movb $0x20, %al
    outb %al, $0x20
    popw %ds
    popw %ax
    iret
.else
    .byte 0xdf, 0x02, 0x25, 0x02, 9, 0x2a, 0xff, 0x50, 0xf6, 0x0f, 0x02
.endif

.org 0x800, 0xf4
boot:
.ifdef PC286_ATA_DOS
    cli
    xorw %ax, %ax
    movw %ax, %ss
    movw $0x7c00, %sp
.ifdef PC286_FES_BIOS
    movb $0x10, %al
    outb %al, $0x80
.endif
    call ata_bios_init
.else
    /* The opt-in AT fixture supplies the video ROM and the discrete
     * PIC/PIT models. The standalone FAT regression has neither. */
    movw $0xc000, %ax
    movw %ax, %ds
    cmpw $0xaa55, 0
    jne .Lenter_vbr
.endif
    movb $0x11, %al
    outb %al, $0x20
    outb %al, $0xa0
    movb $0x08, %al
    outb %al, $0x21
    movb $0x70, %al
    outb %al, $0xa1
    movb $0x04, %al
    outb %al, $0x21
    movb $0x02, %al
    outb %al, $0xa1
    movb $0x01, %al
    outb %al, $0x21
    outb %al, $0xa1
.ifdef PC286_ATA_DOS
.ifdef PC286_AT_SYSTEM
    movb $0xbc, %al       /* PIT IRQ0, keyboard IRQ1 and floppy IRQ6. */
.else
    movb $0xfc, %al       /* PIT IRQ0 and keyboard IRQ1. */
.endif
.else
    movb $0xfe, %al       /* Only IRQ0 is wired in the C++ fixture. */
.endif
    outb %al, $0x21
    movb $0xff, %al
    outb %al, $0xa1
.ifdef PC286_ATA_DOS
    /* 82C211 normal mode, four 8-bit and one 16-bit AT wait state. */
    movb $0x62, %al
    outb %al, $0x22
    movb $0x18, %al
    outb %al, $0x23
    /* PIT 1, mode 2, LSB only. Request refresh every 18 input clocks. */
    movb $0x54, %al
    outb %al, $0x43
    movb $18, %al
    outb %al, $0x41
.endif
    movb $0x36, %al       /* PIT 0, mode 3, 65536 input clocks. */
    outb %al, $0x43
    xorb %al, %al
    outb %al, $0x40
    outb %al, $0x40
    /* AT POST leaves the speaker timer in mode 3, low byte then high.
     * Leave the speaker gate low. DOS programs may write only a count. */
    movb $0xb6, %al
    outb %al, $0x43
    movb $0x33, %al       /* 0533h is the AT POST beep divisor. */
    outb %al, $0x42
    movb $0x05, %al
    outb %al, $0x42
.ifdef PC286_SCREEN
    /* Install the option ROM's INT 10h before DOS writes its first
     * character. The debug-only teletype has no physical display. */
.ifdef PC286_FES_BIOS
    call fes_at286_post
.else
    lcall $0xc000, $3
    cld
.endif
.endif
.Lenter_vbr:
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %dx
.ifdef PC286_ATA_DOS
    movw %ax, %es
    movw $0x7c00, %bx
    movw $0x0201, %ax
    movw $1, %cx
    movb $ATA_DRIVE, %dl
    int $0x13
    jc .Lboot_failed
    cmpw $0xaa55, 0x7dfe
    jne .Lboot_failed
.endif
.ifdef PC286_FES_BIOS
    movb $0x7c, %al
    outb %al, $0x80
.endif
    ljmp $0, $0x7c00
.ifdef PC286_ATA_DOS
.Lboot_failed:
.ifdef PC286_FES_BIOS
    movb $0xe2, %al
    outb %al, $0x80
.else
    movb $0x1e, %al
    outb %al, $0xe9
.endif
.ifdef PC286_SCREEN
    movw $(no_boot - rom_start), %si
    movw $7, %bx
1:  movb %cs:(%si), %al
    incw %si
    testb %al, %al
    jz 2f
    movb $0x0e, %ah
    int $0x10
    jmp 1b
2:  cli
.endif
    hlt
.endif

.org 0x900, 0xf4
timer_irq:
    pushw %ax
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    addw $1, 0x6c
    adcw $0, 0x6e
    cmpw $0x18, 0x6e
    jne .Lclock_callback
    cmpw $0x00b0, 0x6c
    jb .Lclock_callback
    xorw %ax, %ax
    movw %ax, 0x6c
    movw %ax, 0x6e
    incb 0x70
.Lclock_callback:
    /* AT software also uses the BDA diskette motor timeout as a delay.
     * Its eight-bit count wraps. Expiry clears the four running bits
     * before INT 1Ch, even without a diskette controller. */
    decb 0x40
    jnz .Lclock_to_user
    andb $0xf0, 0x3f
.Lclock_to_user:
    popw %ds
    int $0x1c
    movb $0x20, %al
    outb %al, $0x20
    popw %ax
    iret

.org 0xa00, 0xf4
default_iret:
    /* No INT 1Ch callback installed yet, or a spurious master IRQ7.
     * Only IRQ0 is wired, so IRQ7 does not need an EOI. */
    iret

.ifdef PC286_ATA_DOS
/* The BDA advertises no COM or LPT ports. DOS probes the BIOS
 * services during boot anyway. Report a timeout, preserving AL. */
serial_absent:
    movb $0x80, %ah
    iret
printer_absent:
    movb $0x01, %ah
    iret
.endif

.org 0xb00, 0xf4
system_service:
    pushw %bp
    movw %sp, %bp
    cmpb $0x88, %ah
    je .Lextended_size
.ifdef PC286_ATA_DOS
.ifdef PC286_XMS
    cmpb $0x87, %ah
    jne .Lsystem_unsupported
    jmp int15_loadall
.else
    jmp .Lsystem_unsupported
.endif
.else
    cmpb $0x87, %ah
    jne .Lsystem_unsupported
    /* Send ES:SI and the word count to the simulated BIOS copy service. */
    movw %si, %ax
    outw %ax, $0xd0
    movw %es, %ax
    outw %ax, $0xd2
    movw %cx, %ax
    outw %ax, $0xd4
    inb $0xd6, %al
    movb %al, %ah
    testb %ah, %ah
    jnz .Lsystem_error
    jmp .Lsystem_success
.endif
.Lextended_size:
.ifdef PC286_ATA_DOS
    /* Report installed extended memory from the AT configuration. */
    cmos_read 0x18, %ah
    movb $0x17, %al
    outb %al, $0x70
    inb $0x71, %al
.else
    movw $3072, %ax       /* 4 MiB total, including the first MiB. */
.endif
.Lsystem_success:
    andw $0xfffe, 6(%bp)
    popw %bp
    iret
.Lsystem_unsupported:
    movb $0x86, %ah
.Lsystem_error:
    orw $1, 6(%bp)
    popw %bp
    iret

.ifdef PC286_ATA_DOS
.org 0xc00, 0xf4
.macro ata_vector number, handler
    movw $(\handler - rom_start), (4 * \number)
    movw $0xf000, (4 * \number + 2)
.endm
ata_bios_init:
    xorw %ax, %ax
    movw %ax, %ds
    movw %ax, %es
    cld
    movw $0x400, %di
    movw $128, %cx
    rep stosw
    /* Initialize the AT interrupt vectors before installing services.
     * INT 1Dh..1Fh are parameter pointers, not code. */
    xorw %di, %di
    movw $0x1d, %cx
1:  movw $(default_iret - rom_start), %ax
    stosw
    movw %cs, %ax
    stosw
    loop 1b
    ata_vector 0x08, timer_irq
    ata_vector 0x09, keyboard_irq
    ata_vector 0x10, tty
    ata_vector 0x11, equipment_list
    ata_vector 0x12, base_memory
    ata_vector 0x13, disk
    ata_vector 0x14, serial_absent
    ata_vector 0x15, system_service
    ata_vector 0x16, keyboard
    ata_vector 0x17, printer_absent
    ata_vector 0x1a, rtc
    ata_vector 0x1e, floppy_parameters
.ifdef PC286_ATA_FIXED
.ifdef PC286_AT_SYSTEM
    ata_vector 0x0e, floppy_irq
    movw $0x21, 0x410
.else
    movw $0x20, 0x410
.endif
    movb $1, 0x475
.else
    movw $0x21, 0x410
.endif
.ifdef PC286_XMS
    movw $639, 0x413
    movw $0x9fc0, 0x40e
    movw $0x9fc0, %ax
    movw %ax, %es
    movb $1, %es:0
.ifdef PC286_AT_SYSTEM
    /* INT 41h points to the fixed disk table in the reserved EBDA.
     * Use the same CMOS type 47 geometry as INT 13h, including for
     * disks smaller than the full-system test image. */
    movw $0x3d, %di
    movw %di, 0x104
    movw %es, 0x106
    xorw %ax, %ax
    movw $8, %cx
    rep stosw
    call ata_geometry
    jc .Lno_fixed_table
    movw %ax, %es:0x3d
    movb %cl, %es:0x3f
    movw $0xffff, %es:0x42
    movw %ax, %es:0x49
    movb %dl, %es:0x4b
    cmpb $8, %cl
    jbe .Lno_fixed_table
    movb $8, %es:0x45
.Lno_fixed_table:
.endif
    pushw %ds
    popw %es
.else
    movw $640, 0x413
.endif
    movw $0x1e, 0x41a
    movw $0x1e, 0x41c
    movb $3, 0x449
    movw $80, 0x44a
    movw $0x3d4, 0x463
    movw $0x0058, 0x46c
    movw $0x000c, 0x46e
    movb $0x60, %al
    outb %al, $0x64
    movb $0x65, %al       /* Translate to set 1, IRQ1 enabled, aux disabled. */
    outb %al, $0x60
    /* Hand real-mode DOS a wrapped address space. Programs loaded
     * below 64 KiB can form a negative segment while unpacking. */
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdd, %al
    outb %al, $0x60
    movw $0x3f6, %dx
    movb $2, %al
    outb %al, %dx
    ret

/* AX = cylinders, CX = heads, DX = sectors per track, CF on bad geometry.
 * The AT RTC's user type 47 holds the same geometry used by the ATA device.
 * Reject values outside the BIOS CHS and ATA head fields. */
ata_geometry:
.ifdef PC286_ATA_FIXED
    cmos_read 0x19, %ah
    cmpb $47, %ah
    jne .Lchs_invalid
    xorw %cx, %cx
    xorw %dx, %dx
    cmos_read 0x1d, %cl
    cmos_read 0x23, %dl
    cmos_read 0x1c, %ah
    movb $0x1b, %al
    outb %al, $0x70
    inb $0x71, %al
    testw %ax, %ax
    jz .Lchs_invalid
    cmpw $1024, %ax
    ja .Lchs_invalid
    testw %cx, %cx
    jz .Lchs_invalid
    cmpw $16, %cx
    ja .Lchs_invalid
    testw %dx, %dx
    jz .Lchs_invalid
    cmpw $63, %dx
    ja .Lchs_invalid
.else
    movw $40, %ax
    movw $2, %cx
    movw $9, %dx
.endif
    clc
    ret
.ifdef PC286_ATA_FIXED
.Lchs_invalid:
    stc
    ret
.endif

ata_chs_transfer:
    pushw %es
    pusha
    movw %sp, %bp
    andw $0xff, %ax
    jz .Lchs_bad_request
    cmpw $128, %ax
    ja .Lchs_bad_request
    movw %ax, %si

    call ata_geometry
    jc .Lchs_bad_request
    movw %dx, %di        /* Sectors per track. */
    mulw %cx
    movw %ax, %bx        /* Total tracks, at most 1024 * 16. */
    movw 12(%bp), %ax    /* PUSHA saved CX. */
    xchgb %ah, %al
    shrb $6, %ah
    mulw %cx             /* Cylinder * heads fits AX, leaving DX zero. */
    movb 11(%bp), %dl    /* Saved DH. */
    cmpw %cx, %dx
    jae .Lchs_bad_request
    addw %dx, %ax
    cmpw %bx, %ax
    jae .Lchs_bad_request
    movw 12(%bp), %cx
    andw $0x3f, %cx
    jz .Lchs_bad_request
    cmpw %di, %cx
    ja .Lchs_bad_request
    decw %cx             /* Sector offset within the starting track. */

    /* Check the whole request before any ATA I/O. If 65536 sectors or more
     * remain from this track, even the largest offset + count fits. */
    subw %ax, %bx
    pushw %ax
    movw %bx, %ax
    mulw %di
    movw %ax, %bx
    popw %ax
    testw %dx, %dx
    jnz .Lchs_transfer
    subw %cx, %bx
    cmpw %si, %bx
    jb .Lchs_bad_request
.Lchs_transfer:
    mulw %di
    addw %cx, %ax
    adcw $0, %dx
    movw 8(%bp), %di     /* Saved BX. */
.ifdef PC286_ATA_FIXED
    /* Like the AT fixed-disk BIOS, move whole paragraphs from the
     * offset into ES. Keep the original pointer if rebasing would
     * wrap the segment word and alias high memory to low RAM. */
    movw %di, %bx
    shrw $4, %bx
    movw %es, %cx
    addw %bx, %cx
    jc .Lchs_buffer
    movw %cx, %es
    andw $15, %di
.Lchs_buffer:
.endif
    /* The last sector must fit in the transfer segment. */
    movw %si, %cx
    decw %cx
    shlw $9, %cx
    addw %di, %cx
    jc .Lchs_bad_request
    cmpw $0xfe00, %cx
    ja .Lchs_bad_request
    cld
.ifdef PC286_ATA_WRITE
    movb 15(%bp), %bl     /* Saved AH: INT 13h 02h/03h -> ATA 20h/30h. */
    shlb $4, %bl
.endif
.Lchs_next:
.ifdef PC286_ATA_WRITE
    call ata_transfer_sector
.else
    call ata_read_sector
.endif
    jc .Lchs_io_error
    addw $1, %ax
    adcw $0, %dx
    decw %si
    jnz .Lchs_next
    popa
    popw %es
    xorb %ah, %ah
    jmp .Ldisk_success
.Lchs_bad_request:
    popa
    popw %es
    movw $0x0400, %ax
    jmp .Ldisk_error
.Lchs_io_error:
    popa
    popw %es
    movw $0x2000, %ax
    jmp .Ldisk_error

.include "ata_pio_read.inc"

keyboard_irq:
    pushw %ax
    pushw %bx
    pushw %di
    pushw %ds
    movw $0x40, %ax
    movw %ax, %ds
    inb $0x60, %al
    /* A translated E0 prefix belongs to exactly one make or break.
     * Right Alt is E0 38h, left Alt is just 38h. */
    cmpb $0xe0, %al
    jne 1f
    orb $2, 0x96
    jmp .Lkeyboard_eoi
1:  movb 0x96, %ah
    andb $0xfd, 0x96
    cmpb $0x38, %al
    je .Lkeyboard_alt
    cmpb $0xb8, %al
    je .Lkeyboard_alt
    /* Modifier keys update the BIOS flags without queuing a key. */
    cmpb $0x1d, %al
    je .Lctrl_down
    cmpb $0x9d, %al
    je .Lctrl_up
    cmpb $0x2a, %al
    je .Lshift_down
    cmpb $0xaa, %al
    je .Lshift_up
    /* Function and cursor keys have a zero ASCII byte. */
    cmpb $0x3b, %al
    jb .Lkeyboard_ascii
    cmpb $0x44, %al
    ja .Lkeyboard_cursor
    testb $8, 0x17
    jz .Lkeyboard_scan
    addb $45, %al       /* Alt+F1..F10 use 68h..71h. */
    jmp .Lkeyboard_scan
.Lkeyboard_cursor:
    cmpb $0x47, %al
    jb .Lkeyboard_eoi
    cmpb $0x53, %al
    ja .Lkeyboard_eoi
.Lkeyboard_scan:
    movb %al, %ah
    xorb %al, %al
    jmp .Lkeyboard_insert
.Lkeyboard_ascii:
    cmpb $(keyboard_chars_end - keyboard_chars), %al
    jae .Lkeyboard_eoi
    movb %al, %ah
    xorw %bx, %bx
    movb %al, %bl
    /* Alt takes precedence over Ctrl and Shift. For menu shortcuts
     * use the physical letter scan, with no printable character. */
    testb $8, 0x17
    jz .Lkeyboard_normal
    cmpb $0x39, %al     /* Alt+Space still produces a space. */
    je .Lkeyboard_normal
    cmpb $2, %al
    jb .Lkeyboard_eoi
    cmpb $13, %al
    ja 1f
    addb $118, %al      /* Alt+1 through Alt+= use 78h..83h. */
    jmp .Lkeyboard_scan
1:  movb %cs:(keyboard_chars - rom_start)(%bx), %al
    cmpb $'a', %al
    jb .Lkeyboard_eoi
    cmpb $'z', %al
    ja .Lkeyboard_eoi
    xorb %al, %al
    jmp .Lkeyboard_insert
.Lkeyboard_normal:
.ifdef PC286_SCREEN
    testb $2, 0x17
    jz 1f
    movb %cs:(keyboard_shifted - rom_start)(%bx), %al
    jmp 2f
1:
.endif
    movb %cs:(keyboard_chars - rom_start)(%bx), %al
2:
    testb %al, %al
    jz .Lkeyboard_eoi
    cmpb $'a', %al
    jb .Lkeyboard_insert
    cmpb $'z', %al
    ja .Lkeyboard_insert
    testb $4, 0x17
    jz .Lkeyboard_case
    andb $0x1f, %al
    jmp .Lkeyboard_insert
.Lkeyboard_case:
    testb $2, 0x17
    jz .Lkeyboard_insert
    subb $32, %al
.Lkeyboard_insert:
    movw 0x1c, %bx
    leaw 2(%bx), %di
    cmpw $0x3e, %di
    jb .Lkeyboard_slot
    movw $0x1e, %di
.Lkeyboard_slot:
    cmpw 0x1a, %di
    je .Lkeyboard_eoi
    movw %ax, (%bx)
    movw %di, 0x1c
    jmp .Lkeyboard_eoi
.Lctrl_down:
    orb $4, 0x17
    jmp .Lkeyboard_eoi
.Lctrl_up:
    andb $0xfb, 0x17
    jmp .Lkeyboard_eoi
.Lshift_down:
    orb $2, 0x17
    jmp .Lkeyboard_eoi
.Lshift_up:
    andb $0xfd, 0x17
    jmp .Lkeyboard_eoi
.Lkeyboard_alt:
    /* Record each side independently. INT 16h/AH=02h reports their
     * union, so releasing one must not cancel the other. */
    testb $2, %ah
    movw $0x18, %bx
    movb $2, %ah
    jz 1f
    movw $0x96, %bx
    movb $8, %ah
1:  testb %al, %al
    js .Lalt_up
    orb %ah, (%bx)
    orb $8, 0x17
    jmp .Lkeyboard_eoi
.Lalt_up:
    notb %ah
    andb %ah, (%bx)
    testb $2, 0x18
    jnz .Lkeyboard_eoi
    testb $8, 0x96
    jnz .Lkeyboard_eoi
    andb $0xf7, 0x17
.Lkeyboard_eoi:
    movb $0x20, %al
    outb %al, $0x20
    popw %ds
    popw %di
    popw %bx
    popw %ax
    iret

/* BIOS ASCII for unshifted US set-1 make codes used at the DOS prompt. */
keyboard_chars:
    .byte 0, 27
    .ascii "1234567890-="
    .byte 8, 9
    .ascii "qwertyuiop[]"
    .byte 13, 0
    .ascii "asdfghjkl;'`"
    .byte 0, 92
    .ascii "zxcvbnm,./"
    .byte 0, '*', 0, ' '
keyboard_chars_end:
.ifdef PC286_XMS
.include "int15_loadall.inc"
.endif
.ifdef PC286_SCREEN
keyboard_shifted:
    .byte 0, 27
    .ascii "!@#$%^&*()_+"
    .byte 8, 9
    .ascii "qwertyuiop{}"
    .byte 13, 0
    .ascii "asdfghjkl:"
    .byte 34, '~', 0, '|'
    .ascii "zxcvbnm<>?"
    .byte 0, '*', 0, ' '
.if (. - keyboard_shifted) != (keyboard_chars_end - keyboard_chars)
.error "shifted key table differs in size"
.endif
no_boot:
    .asciz "No bootable disk. Select a bootable ATA image and restart."
.endif
.endif

.ifdef PC286_FES_BIOS
.include "post286.inc"
.endif

.ifdef PC286_PROTECTED_RETURN
/* AT shutdown 09h. The BIOS data area holds SP then SS for the
 * INT 15h block-move return. Do not use the stack or run cold POST
 * before checking CMOS. Consume the shutdown code exactly once. */
shutdown_check:
    cli
    cmos_read 0x0f, %ah
    cmpb $9, %ah
    jne boot
    xorb %al, %al
    outb %al, $0x71
    xorw %ax, %ax
    movw %ax, %ds
    movw 0x469, %ss
    movw 0x467, %sp
    popw %ds
    popw %es
    popa
    iret
.endif

.org 0xfff0, 0xf4
reset_vector:
.ifdef PC286_PROTECTED_RETURN
    ljmp $0xf000, $(shutdown_check - rom_start)
.else
    ljmp $0xf000, $(boot - rom_start)
.endif
.org 0xfffe, 0xf4
    .byte 0xfc                  /* AT model byte at FFFF:000E */
    hlt
