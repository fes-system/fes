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
    /* AT software can time a delay by polling the diskette motor
     * timeout. Check three consecutive IRQ0 ticks and restore the
     * BDA bytes even on failure. A word decrement would also corrupt
     * the adjacent diskette status byte on wraparound. */
    pushw %es
    movw $0x40, %ax
    movw %ax, %es
    pushw %es:0x3f
    movb %es:0x41, %dh
    movw $0x02a7, %es:0x3f
    call .Lmotor_tick
    jne .Lmotor_done
    cmpw $0x01a7, %es:0x3f
    jne .Lmotor_done
    call .Lmotor_tick
    jne .Lmotor_done
    cmpw $0x00a0, %es:0x3f
    jne .Lmotor_done
    call .Lmotor_tick
    jne .Lmotor_done
    cmpw $0xffa0, %es:0x3f
    jne .Lmotor_done
    cmpb %dh, %es:0x41
.Lmotor_done:
    /* Preserve ZF from the last check while restoring the test bytes. */
    movb %dh, %es:0x41
    popw %es:0x3f
    popw %es
    jne fail
    sti
    jmp .Lmotor_pass
.Lmotor_tick:
    /* Return ZF set only if we saw the next tick within 65,536 polls. */
    movw %es:0x6c, %ax
    incw %ax
    xorw %cx, %cx
    sti
.Lmotor_poll:
    cmpw %ax, %es:0x6c
    loopne .Lmotor_poll
    cli
    ret
.Lmotor_pass:
