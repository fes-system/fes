/* SPDX-License-Identifier: MIT */
/* Test firmware only. The C++ fixture preloads the real boot sector and
 * installs the vectors and BDA memory size. Ports E0-E6 are a read-only
 * diagnostic disk endpoint, not an AT FDC or a BIOS replacement. */
.code16
.arch i286

.org 0x100, 0xf4
tty:
    outb %al, $0xe9
    iret

.org 0x200, 0xf4
disk:
    /* FreeDOS requests one sector with AH=02, AL=01. Record the request
     * type and CHS through the device interface before changing registers. */
    outb %al, $0xe5
    movb %ah, %al
    outb %al, $0xe6
    pushw %ax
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
    movw $512, %cx
1:
    inb $0xe4, %al
    movb %al, (%di)
    incw %di
    loop 1b
    popw %ds
    popw %di
    popw %cx
    popw %ax
    movw $1, %ax

    pushw %bp
    movw %sp, %bp
    andw $0xfffe, 6(%bp) /* clear CF in the interrupt return FLAGS */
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

.org 0xfff0, 0xf4
reset_vector:
    movw $0, %dx
    ljmp $0, $0x7c00
.org 0xffff, 0xf4
    hlt
