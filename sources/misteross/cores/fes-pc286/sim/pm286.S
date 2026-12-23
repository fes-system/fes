/* SPDX-License-Identifier: MIT */
/* Simulator-only FreeDOS .COM probe. A 286 needs reset to leave protected
 * mode, so finish at HLT and let the bench check the register signature. */
.code16
.arch i286
.global _start
_start:
    cli
    movw %cs, %ax
    movw $16, %bx
    mulw %bx
    movw %ax, code_desc+2
    movb %dl, code_desc+4
    movw %ax, data_desc+2
    movb %dl, data_desc+4
    addw $gdt, %ax
    adcb $0, %dl
    movw %ax, gdtr+2
    movb %dl, gdtr+4
    lgdt gdtr
    smsw %ax
    orw $1, %ax
    lmsw %ax
    ljmp $8, $protected

protected:
    movw $16, %ax
    movw %ax, %ss
    movw $stack_top, %sp
    movw %ax, %ds
    movw %ax, %es
    verw %ax
    jnz failed
    lsl %ax, %dx
    jnz failed
    cmpw $stack_top-1, %dx
    jne failed
    movw $source, %si
    movw $dest, %di
    movw $3, %cx
    cld
    rep movsw
    call checksum
    cmpw $0x286, %ax
    jne failed
    movw $0x3100, %bx
    hlt
failed:
    xorw %bx, %bx
    hlt

checksum:
    movw $dest, %si
    xorw %ax, %ax
    movw $3, %cx
1:  addw (%si), %ax
    addw $2, %si
    loop 1b
    ret

gdtr: .word gdt_end-gdt-1, 0, 0
gdt: .space 8
code_desc: .word gdtr-1, 0, 0x9a00, 0
data_desc: .word stack_top-1, 0, 0x9200, 0
gdt_end:
source: .word 0x200, 0x80, 6
dest: .space 6
.space 64
stack_top:
