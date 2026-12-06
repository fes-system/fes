    ! Fast simulator entry: install the exact disc executable in RAM.
    .section .text
    .little
    mova payload,r0
    mov r0,r1
    mov.l destination,r2
    mov.l words,r3
copy:
    mov.l @r1+,r0
    mov.l r0,@r2
    add #4,r2
    dt r3
    bf copy
    mov.l entry,r0
    jmp @r0
    nop
    .balign 4
destination: .long 0xac010000
entry:       .long 0x8c010000
words:       .long (end-payload)/4
payload:
    .incbin "gdrom_quad.bin"
end:
