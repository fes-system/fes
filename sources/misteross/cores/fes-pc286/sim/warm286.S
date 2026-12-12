/* SPDX-License-Identifier: MIT */
/* Small real-mode DOS probe for an AT with the normal BIOS timer rate.
 * Build at 100h. All counts come from the guest. The sound is a
 * synthetic timing control, independent of the game and its data.
 * Define LUTE286 to exercise a second envelope using the same timer,
 * alignment tests and calibration. Both variants run without game files. */
.code16
.arch i286
.global _start
_start:
    inb $0x61, %al
    testb $3, %al
    jz idle
    movw $busy, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c01, %ax
    int $0x21
idle:
    movw $0x351c, %ax
    int $0x21
    movw %bx, previous
    movw %es, previous+2
    movw $timer, %dx
    movw $0x251c, %ax
    int $0x21

    /* Count the calibration loop during one tick, starting at an odd IP. */
    call sync
    .balign 2,0x90
    nop
calibrate:
    incw count
    cmpw $0, ticks
    je calibrate

    /* Four ticks per test. Count complete blocks of 512 iterations.
     * Hold operand alignment constant and vary code parity independently. */
.macro blocks result, odd, compare
    call sync
.Lreload\@:
    movw $512, left
    .balign 2,0x90
.if \odd
    nop
.endif
.Linner\@:
.if \compare
    cmpw $0, ticks
.endif
    decw left
    jne .Linner\@
    incw \result
    cmpw $4, ticks
    jb .Lreload\@
.endm
    blocks even, 0, 0
    blocks odd, 1, 0
    blocks reverse, 0, 1

    /* floor(floor(18*C/750)/24) = floor(C/1000). */
    movw count, %ax
    xorw %dx, %dx
    movw $1000, %bx
    divw %bx
    movw %ax, delay
    testw %ax, %ax
    jz restore

    /* Leave silence between bursts to separate the notes on a recording. */
    movb $0xb6, %al
    outb %al, $0x43
.ifdef LUTE286
    movw $4, %si
.else
    movw $3, %si
.endif
burst:
    call sync
    movb $60, %al
    outb %al, $0x42
    xorb %al, %al
    outb %al, $0x42
.ifdef LUTE286
    /* FES U6CAL3 pass benchmark. Compare a wrapping 16-bit phase
     * against a falling threshold. SS and DS share the COM segment.
     * Use the same input sequence on every machine. */
    movw $args, %bp
    movw $2620, %ax
    testw $1, %si
    jz 2f
    movw $1558, %ax
2:  movw %ax, 14(%bp)
    xorw %dx, %dx
    movw $20000, %bx
    /* Both port reads and the memory delay loop start at even IPs. */
    .balign 2,0x90
    movw 10(%bp), %cx
.else
    movw $2000, %cx
.endif
pass:
.ifdef LUTE286
    movw 14(%bp), %ax
    addw %ax, %dx
    pushw %ax
    pushw %cx
    cmpw %bx, %dx
    ja high
.else
    testw $16, %cx
    jnz high
.endif
    inb $0x61, %al
    andb $0xfc, %al
    outb %al, $0x61
    jmp pause
high:
    inb $0x61, %al
    orb $3, %al
    outb %al, $0x61
pause:
.ifdef LUTE286
    addw 6(%bp), %bx
    /* Read the calibrated count from DS. It is not a stack parameter. */
.endif
    movw delay, %ax
.ifdef LUTE286
    orw %ax, %ax
    je nodelay
    movw 12(%bp), %cx
    movw %cx, outer
reload:
.endif
    movw %ax, left
.ifndef LUTE286
    .balign 2,0x90
.endif
wait_loop:
    decw left
    jne wait_loop
.ifdef LUTE286
    decw outer
    jne reload
nodelay:
    popw %cx
    popw %ax
.endif
    loop pass
    inb $0x61, %al
    andb $0xfc, %al
    outb %al, $0x61
    decw %si
    jz restore
1:  cmpw $8, ticks
    jb 1b
    jmp burst

restore:
    /* Restore the BIOS callback before doing any console I/O. */
    pushw %ds
    ldsw previous, %dx
    movw $0x251c, %ax
    int $0x21
    popw %ds
    movw $count, %si
    movw $first+4, %di
    movw $5, %cx
    movw $10, %bx
    cld
next:
    lodsw
    movw $5, %bp
digit:
    xorw %dx, %dx
    divw %bx
    addb $48, %dl
    movb %dl, (%di)
    decw %di
    decw %bp
    jne digit
    addw $13, %di
    loop next
    movw $report, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c00, %ax
    int $0x21

sync:
    movw $0, ticks
1:  cmpw $0, ticks
    je 1b
    movw $0, ticks
    ret

timer:
    pushfw
    incw %cs:ticks
    popfw
    ljmpw *%cs:previous

.balign 2
previous: .long 0
ticks:    .word 0
left:     .word 0
count:    .word 0
even:     .word 0
odd:      .word 0
reverse:  .word 0
delay:    .word 0
.ifdef LUTE286
    /* BP+6 threshold step, BP+10 pass count, BP+12 repeats,
     * BP+14 phase step. All words are aligned. */
args:     .word 0, 0, 0, -20, 0, 2000, 1, 0
outer:    .word 0
report:   .ascii "LUTE286 C="
.else
report:   .ascii "WARM286 C="
.endif
first:    .ascii "00000 E=00000 O=00000 Q=00000 N=00000\r\n$"
busy:
.ifdef LUTE286
    .ascii "LUTE286"
.else
    .ascii "WARM286"
.endif
    .ascii " requires an idle speaker and PIT2\r\n$"
