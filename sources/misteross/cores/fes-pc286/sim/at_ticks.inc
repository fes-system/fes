/* SPDX-License-Identifier: MIT */
    /* ScanDisk queries the optional Microsoft compression ROM. An
     * unsupported INT 1Ah must set CF and leave the request intact. */
    movw $0xb001, %ax
    movw $0x4d52, %cx
    movw $0x4349, %dx
    clc
    int $0x1a
    jnc fail
    cmpw $0xb001, %ax
    jne fail
    cmpw $0x4d52, %cx
    jne fail
    cmpw $0x4349, %dx
    jne fail
    /* Call INT 1Ah with IF clear like CheckIt. Each call must restore
     * IF while still allowing IRQ0 to advance the BIOS tick count.
     * 8192 calls cover more than one 65536-count PIT period at 12 MHz. */
    cli
    xorw %ax, %ax
    int $0x1a
    jc fail
    movw %dx, %bx
    movw $8192, %si
.Ltick_wait:
    xorw %ax, %ax
    int $0x1a
    jc fail
    pushf
    popw %ax
    testw $0x200, %ax
    jnz fail
    cmpw %bx, %dx
    jne .Ltick_advanced
    decw %si
    jnz .Ltick_wait
    jmp fail
.Ltick_advanced:
    sti
