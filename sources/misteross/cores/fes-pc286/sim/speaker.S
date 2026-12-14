/* SPDX-License-Identifier: MIT */
.code16
.arch i286
    cli
    xorw %ax, %ax
    movw %ax, %ds
    movw 0x0101, %ax      /* Odd word: two 16-bit bus cycles with opposite lanes. */
    cmpw $0x1234, %ax
    jne fail

    movb $0xb6, %al       /* PIT channel 2, lobyte/hibyte, mode 3. */
    outb %al, $0x43
    movb $0xa9, %al       /* 1193: nominal 1 kHz from the independent PIT. */
    outb %al, $0x42
    movb $0x04, %al
    outb %al, $0x42
    movb $3, %al
    outb %al, $0x61
    inb $0x61, %al        /* Odd port uses the high CPU data lane. */
    andb $3, %al
    cmpb $3, %al
    jne fail
    movw $6000, %cx
1:  loop 1b

    xorb %al, %al
    outb %al, $0x61      /* Mute and stop the PIT gate. */
    movw $6, %dx
2:  movw $800, %cx
3:  loop 3b
    inb $0x61, %al       /* Software-timed speaker, like the lute path. */
    andb $2, %al
    xorb $2, %al
    outb %al, $0x61
    decw %dx
    jne 2b
    hlt
fail:
    movb $0xff, %al
    outb %al, $0x61
    hlt

.org 0xfff0, 0xf4
    ljmp $0xf000, $0
.org 0xffff, 0xf4
    hlt
