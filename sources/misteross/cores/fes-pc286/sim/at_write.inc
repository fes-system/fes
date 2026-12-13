/* SPDX-License-Identifier: MIT */
/* ATVGA.COM on the disposable FAT16 fixture only. LBAs 61 and 62 are the last
 * zero sectors before the partition, outside the MBR and filesystem.
 * Use separate odd buffers so an omitted write or read cannot pass. */
    pushw %cs
    popw %es
    cld
    movw $0x0080, %dx
    movw $62, %cx
    movw $0x1401, %bx
    movw $0x0202, %ax
    int $0x13
    jc fail
    movw %bx, %di
    movw $512, %cx
    xorw %ax, %ax
    repe scasw
    jne fail

    /* Reject sector zero and a buffer one byte beyond the ES limit
     * after normalization before posting any command. Both report zero
     * sectors moved. */
    movw $0x1001, %bx
    xorw %cx, %cx
    movw $0x0301, %ax
    int $0x13
    jnc fail
    cmpw $0x0400, %ax
    jne fail
    movw $62, %cx
    movw $0x1001, %bx
    movw $0x0380, %ax
    int $0x13
    jnc fail
    cmpw $0x0400, %ax
    jne fail

    /* A two-sector transfer starting at the last CHS would wrap. */
    movw $0x1001, %bx
    movw $0x037f, %cx
    movw $0x0f80, %dx
    movw $0x0302, %ax
    int $0x13
    jnc fail
    cmpw $0x0400, %ax
    jne fail
    movw $0x0080, %dx
    movw $62, %cx
    movw $0x1001, %di
    movw $0xa500, %ax
.Lwrite_pattern:
    stosw
    incw %ax
    cmpw $0xa700, %ax
    jne .Lwrite_pattern
    /* The fixture loads ATVGA above segment 0ef0h. Write the same
     * contiguous pattern via an alias that crosses offset ffffh. */
    movw %cs, %ax
    subw $0x0ef0, %ax
    jc fail
    movw %ax, %es
    movw $0xff01, %bx     /* (CS - 0ef0h):ff01h == CS:1001h */
    movw %bx, %si
    movw $0x0302, %ax
    std
    int $0x13
    jc fail
    cmpw $2, %ax
    jne fail
    pushf
    popw %ax
    cld
    testw $0x0400, %ax
    jz fail
    cmpw $0xff01, %bx
    jne fail
    cmpw %bx, %si
    jne fail
    cmpw $0x1401, %di
    jne fail
    cmpw $62, %cx
    jne fail
    cmpw $0x0080, %dx
    jne fail
    movw %es, %ax
    addw $0x0ef0, %ax
    movw %cs, %bx
    cmpw %bx, %ax
    jne fail
    movw %cs, %ax
    subw $0x0eb0, %ax
    movw %ax, %es
    movw $0xff01, %bx     /* (CS - 0eb0h):ff01h == CS:1401h */
    movw $0x0202, %ax
    int $0x13
    jc fail
    cmpw $2, %ax
    jne fail
    cmpw $0xff01, %bx
    jne fail
    movw %es, %ax
    addw $0x0eb0, %ax
    movw %cs, %bx
    cmpw %bx, %ax
    jne fail
    pushw %cs
    popw %es
    movw $0x1001, %si
    movw $512, %cx
    repe cmpsw
    jne fail
