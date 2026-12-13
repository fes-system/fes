/* SPDX-License-Identifier: MIT */
/* Test BIOS only. INT 15h/AH=87h, 639 KiB conventional + 1 KiB EBDA
 * + 3 MiB extended. Entry via JMP with BP at system_service's pushed BP.
 * The 286 LOADALL image format is Intel's Undocumented iAPX 286 Test
 * Instruction, pp. 1-4. Keep IF clear while cached bases differ from
 * their visible real-mode selectors. */
.equ XMS_EBDA, 0x9fc0
.equ XMS_LAST, 0x10
.equ XMS_STACK, 0x20
.equ XMS_TABLE, 0x28
.equ XMS_SAVE, 0x100
.equ XMS_STATE, 0x200

int15_loadall:
    cli
    cld
    testw %cx, %cx
    jz .Lxms_ok
    cmpw $0x8000, %cx
    ja .Lxms_error
    cmpw $24, %bp
    jb .Lxms_error
    cmpw $0xfff8, %bp
    ja .Lxms_error
    pusha
    pushw %ds
    pushw %es
    movw $XMS_EBDA, %ax
    movw %ax, %ds

    /* Save inclusive bounds for the BIOS's own stack frame and the
     * caller's 48-byte descriptor table. Both must be in low RAM. */
    movw %ss, %ax
    movw %bp, %bx
    subw $24, %bx
    movw $31, %di
    call .Lxms_linear
    jc .Lxms_bad
    movw $XMS_STACK, %di
    call .Lxms_save_range
    cmpw $0xffd0, %si
    ja .Lxms_bad
    movw %es, %ax
    movw %si, %bx
    movw $47, %di
    call .Lxms_linear
    jc .Lxms_bad
    movw $XMS_STACK, %di
    call .Lxms_disjoint
    jc .Lxms_bad
    movw $XMS_TABLE, %di
    call .Lxms_save_range

    /* Stage the 51 words in the EBDA. Unused words, selectors DS/ES,
     * TR, LDTR and the descriptor table bases start at zero. */
    pushw %ds
    popw %es
    movw $XMS_STATE, %di
    movw $51, %cx
    xorw %ax, %ax
    rep stosw
    movw -20(%bp), %es
    movw -4(%bp), %ax
    movw %ax, XMS_STATE+0x32
    shlw $1, %ax
    decw %ax
    movw %ax, XMS_LAST
    addw $16, %si
    movw $XMS_STATE+0x48, %di
    call .Lxms_descriptor
    jc .Lxms_bad
    addw $8, %si
    testb $2, %es:5(%si)       /* Writable destination. */
    jz .Lxms_bad
    movw $XMS_STATE+0x36, %di
    call .Lxms_descriptor
    jc .Lxms_bad
    /* FreeCOM swaps out a region containing the INT 15h stack.
     * It can be read, but the destination must leave it intact. */
    movw $XMS_STACK, %di
    call .Lxms_disjoint
    jc .Lxms_bad
    jmp .Lxms_move
.Lxms_bad:
    popw %es
    popw %ds
    popa
.Lxms_error:
    movb $2, %ah
    jmp .Lsystem_error

.Lxms_move:
    movw $0xfff0, XMS_STATE+0x06
    movw $2, XMS_STATE+0x18
    movw $(.Lxms_copy - rom_start), XMS_STATE+0x1a
    movw %ss, XMS_STATE+0x20
    movw %cs, XMS_STATE+0x22
    movw %bp, XMS_STATE+0x2a
    movw %sp, XMS_STATE+0x2c
    movw $0x9b0f, XMS_STATE+0x3e   /* Execute at F000:IP. */
    movw $0xffff, XMS_STATE+0x40
    movw %ss, %ax
    movw %ax, %dx
    shlw $4, %ax
    shrw $12, %dx
    movb $0x93, %dh
    movw %ax, XMS_STATE+0x42
    movw %dx, XMS_STATE+0x44
    movw $0xffff, XMS_STATE+0x46
    movw $0xffff, XMS_STATE+0x52   /* GDTR limit. */
    movw $0x03ff, XMS_STATE+0x5e   /* IDTR limit. */

    /* When the destination starts above the source, walk backwards
     * so even a one-byte overlap preserves the original words. */
    movw XMS_STATE+0x38, %ax
    cmpw XMS_STATE+0x4a, %ax
    jb .Lxms_forward
    ja .Lxms_reverse
    movw XMS_STATE+0x36, %ax
    cmpw XMS_STATE+0x48, %ax
    jbe .Lxms_forward
.Lxms_reverse:
    movw XMS_LAST, %ax
    decw %ax
    movw %ax, XMS_STATE+0x26
    movw %ax, XMS_STATE+0x28
    movw $0x0402, XMS_STATE+0x18
.Lxms_forward:
    pushw %ds
    popw %es
    xorw %ax, %ax
    movw %ax, %ds
    movw $0x800, %si
    movw $XMS_SAVE, %di
    movw $51, %cx
    rep movsw

    /* Probe the effective A20 gate with the already saved first word.
     * Avoid D0h and IN 60h, which could consume queued keyboard data.
     * This 8042 clears its input buffer before the next ISA access. */
    movw $0xffff, %ax
    movw %ax, %es
    movw %es:0x810, %ax
    notw %ax
    movw %ax, 0x800
    cmpw %ax, %es:0x810
    movw $XMS_EBDA, %ax
    movw %ax, %ds
    jne .Lxms_a20_on
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdf, %al
    outb %al, $0x60
    movw $1, XMS_STATE+0x2e        /* BX after LOADALL means restore A20. */
    /* A failed gate change must not let an XMS write alias low RAM. */
    movw %es:0x810, %ax
    notw %ax
    xorw %dx, %dx
    movw %dx, %es
    movw %ax, %es:0x800
    decw %dx
    movw %dx, %es
    cmpw %ax, %es:0x810
    jne .Lxms_a20_on
    movw $1, %bx
    jmp .Lxms_restore             /* DX is nonzero on failure. */
.Lxms_a20_on:
    xorw %ax, %ax
    movw %ax, %es
    movw $XMS_STATE, %si
    movw $0x800, %di
    movw $51, %cx
    rep movsw
    .byte 0x0f, 0x05               /* LOADALL (80286). */
.Lxms_copy:
    rep movsw
    cld
    xorw %dx, %dx
.Lxms_restore:
    movw $XMS_EBDA, %ax
    movw %ax, %ds
    xorw %ax, %ax
    movw %ax, %es
    movw $XMS_SAVE, %si
    movw $0x800, %di
    movw $51, %cx
    rep movsw
    testw %bx, %bx
    jz .Lxms_return
    movb $0xd1, %al
    outb %al, $0x64
    movb $0xdd, %al
    outb %al, $0x60
.Lxms_return:
    testw %dx, %dx
    popw %es
    popw %ds
    popa
    jz .Lxms_ok
    movb $3, %ah                   /* A20 enable failed. */
    jmp .Lsystem_error
.Lxms_ok:
    xorb %ah, %ah
    jmp .Lsystem_success

/* Convert AX:BX real-mode pointer to DX:AX physical start, then check
 * the inclusive end CX:BX. DI is the last byte's relative offset. */
.Lxms_linear:
    movw %ax, %dx
    shrw $12, %dx
    shlw $4, %ax
    addw %bx, %ax
    adcw $0, %dx
    cmpw $10, %dx
    jae .Lxms_invalid
.Lxms_range:
    movw %ax, %bx
    movw %dx, %cx
    addw %di, %bx
    adcw $0, %cx
    cmpw $0x10, %dx
    jb .Lxms_low
    cmpw $0x40, %cx
    jae .Lxms_invalid
    jmp .Lxms_valid
.Lxms_low:
    cmpw $9, %cx
    ja .Lxms_invalid
    jb .Lxms_buffer
    cmpw $0xfc00, %bx
    jae .Lxms_invalid
.Lxms_buffer:
    testw %dx, %dx
    jnz .Lxms_valid
    cmpw $0x866, %ax
    jae .Lxms_valid
    testw %cx, %cx
    jnz .Lxms_invalid
    cmpw $0x800, %bx
    jae .Lxms_invalid
.Lxms_valid:
    clc
    ret
.Lxms_invalid:
    stc
    ret

.Lxms_save_range:
    movw %ax, (%di)
    movw %dx, 2(%di)
    movw %bx, 4(%di)
    movw %cx, 6(%di)
    ret

/* Validate ES:SI and map the BIOS descriptor to a LOADALL cache entry.
 * FDXMS286 sets byte 6 to 0Fh. The 286 has a 16-bit segment limit. */
.Lxms_descriptor:
    movb %es:5(%si), %al
    andb $0xfc, %al
    cmpb $0x90, %al
    jne .Lxms_invalid
    cmpb $0, %es:7(%si)
    jne .Lxms_invalid
    movw %es:(%si), %ax
    cmpw XMS_LAST, %ax
    jb .Lxms_invalid
    movw $0xffff, 4(%di)
    movw %es:2(%si), %ax
    movw %ax, (%di)
    movb %es:4(%si), %dl
    movb $0x93, %dh
    movw %dx, 2(%di)
    xorb %dh, %dh
    movw XMS_LAST, %di
    call .Lxms_range
    jc .Lxms_invalid
    movw $XMS_TABLE, %di
.Lxms_disjoint:
    cmpw 6(%di), %dx
    ja .Lxms_valid
    jb .Lxms_before
    cmpw 4(%di), %ax
    ja .Lxms_valid
.Lxms_before:
    cmpw 2(%di), %cx
    jb .Lxms_valid
    ja .Lxms_invalid
    cmpw (%di), %bx
    jb .Lxms_valid
    jmp .Lxms_invalid
