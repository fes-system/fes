/* SPDX-License-Identifier: MIT */
/* Real-mode DOS probe. Exercise a 286 XMS manager's actual move path,
 * including offsets which do not fit in a word and two 64 KiB crossings. */
.code16
.arch i286
.global _start
.equ bytes, 2048
.equ first, 0x0ff00
.equ second, 0x2fe00
_start:
    movw $0x4300, %ax
    int $0x2f
    cmpb $0x80, %al
    jne fail
    movw $0x4310, %ax
    int $0x2f
    movw %bx, entry
    movw %es, entry+2

    movb $'2', stage
    movw $256, %dx
    movb $0x09, %ah
    lcall *entry
    cmpw $1, %ax
    jne fail
    movw %dx, upload+10
    movw %dx, copy+4
    movw %dx, copy+10
    movw %dx, download+4
    movw %ds, upload+8
    movw %ds, download+14

    pushw %ds
    popw %es
    cld
    movw $0x73c1, %ax
    movw $pattern, %di
    movw $bytes/2, %cx
fill:
    rolw $3, %ax
    addw %cx, %ax
    stosw
    loop fill

    movb $'3', stage
    movw $upload, %si
    call move
    movb $'4', stage
    movw $copy, %si
    call move

    /* Changing the original must leave its copy intact. */
    movb $'5', stage
    call invert
    movw $upload, %si
    call move
    movb $'6', stage
    call verify
    movb $'7', stage
    call invert
    movw $(second & 0xffff), download+6
    movw $(second >> 16), download+8
    call verify

    movb $'8', stage
    call release
    cmpw $1, %ax
    jne fail
    movw $good, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c00, %ax
    int $0x21

invert:
    movw $pattern, %si
    movw $bytes/2, %cx
1:  notw (%si)
    addw $2, %si
    loop 1b
    ret
verify:
    movw $download, %si
    call move
    pushw %ds
    popw %es
    cld
    movw $pattern, %si
    movw $result, %di
    movw $bytes/2, %cx
    repe cmpsw
    jne cleanup
    ret
move:
    movb $0x0b, %ah
    lcall *entry
    cmpw $1, %ax
    jne cleanup
    ret
release:
    movw upload+10, %dx
    movb $0x0a, %ah
    lcall *entry
    ret
cleanup:
    call release
fail:
    movw $bad, %dx
    movb $9, %ah
    int $0x21
    movw $0x4c01, %ax
    int $0x21

good:  .ascii "XMS286 PASS 256K alloc move verify free\r\n$"
bad:   .ascii "XMS286 FAIL stage "
stage: .ascii "1\r\n$"
.align 2
entry: .long 0
/* XMS function 0Bh takes a byte count and two handle:offset pairs.
 * With handle zero the offset holds a conventional far pointer. */
upload:   .long bytes; .word 0, pattern, 0, 0; .long first
copy:     .long bytes; .word 0; .long first; .word 0; .long second
download: .long bytes; .word 0; .long first; .word 0, result, 0
pattern:  .space bytes
result:   .space bytes
