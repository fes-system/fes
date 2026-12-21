/* SPDX-License-Identifier: MIT */
/* Transfer one ATA sector at LBA28 DX:AX to/from ES:DI. The writable
 * fixture passes the command in BL (20h read or 30h write). All other
 * fixtures read only. The caller clears DF and selects polling mode.
 * Advance DI by 512 on success, return CF on error. */
.ifdef PC286_ATA_WRITE
ata_transfer_sector:
.else
ata_read_sector:
.endif
    pushw %ax
    pushw %bx
    pushw %cx
    pushw %dx
    pushw %bp
.ifdef PC286_ATA_WRITE
    pushw %bx            /* Keep the command while programming the LBA. */
.endif
    movw %ax, %bx
    movw %dx, %cx
    movb %dh, %al
    andb $0x0f, %al
    orb $0xe0, %al
    movw $0x1f6, %dx
    outb %al, %dx
    movw $0x1f2, %dx
    movb $1, %al
    outb %al, %dx
    incw %dx
    movb %bl, %al
    outb %al, %dx
    incw %dx
    movb %bh, %al
    outb %al, %dx
    incw %dx
    movb %cl, %al
    outb %al, %dx
    movw $0x1f7, %dx
.ifdef PC286_ATA_WRITE
    popw %bx
    movb %bl, %al
.else
    movb $0x20, %al
.endif
    outb %al, %dx
    /* A paged disk can take longer than one 16-bit poll loop to respond.
     * Keep a finite wait for missing or failed devices, including both the
     * data phase and the completion of a write. */
    movw $16, %bp
.Lata_wait_batch:
    movw $0xffff, %cx
.Lata_wait:
    inb %dx, %al
    testb $0x80, %al
    jnz .Lata_retry
    testb $0x21, %al
    jnz .Lata_error
    testb $8, %al
    jnz .Lata_data
.Lata_retry:
    loop .Lata_wait
    decw %bp
    jnz .Lata_wait_batch
.Lata_error:
    stc
    jmp .Lata_return
.Lata_data:
    movw $256, %cx
    movw $0x1f0, %dx
.ifdef PC286_ATA_WRITE
    cmpb $0x30, %bl
    jne .Lata_read
.Lata_write:
    movw %es:(%di), %ax  /* A guest buffer may start on an odd byte. */
    outw %ax, %dx
    addw $2, %di
    loop .Lata_write
    /* The 256th word ends DRQ. Poll for DRDY with BSY and DRQ clear,
     * rejecting DF or ERR as soon as status is valid. The controller
     * drains its write buffer before accepting the next data phase. */
    movw $0x1f7, %dx
    movw $16, %bp
.Lata_wait_complete_batch:
    movw $0xffff, %cx
.Lata_wait_complete:
    inb %dx, %al
    testb $0x80, %al
    jnz .Lata_retry_complete
    testb $0x21, %al
    jnz .Lata_error
    andb $0x48, %al
    cmpb $0x40, %al
    je .Lata_done
.Lata_retry_complete:
    loop .Lata_wait_complete
    decw %bp
    jnz .Lata_wait_complete_batch
    jmp .Lata_error
.endif
.Lata_read:
    inw %dx, %ax
    stosw
    loop .Lata_read
.Lata_done:
    clc
.Lata_return:
    popw %bp
    popw %dx
    popw %cx
    popw %bx
    popw %ax
    ret
