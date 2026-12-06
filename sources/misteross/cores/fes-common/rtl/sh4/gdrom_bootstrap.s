    ! The stock license stage transfers here after loading DIAG.BIN.
    .section .text
    .little
    ! Applications may disable operand-cache RAM before saving PR.
    mov.l stack_top,r15
    mov.l entry,r0
    jmp @r0
    nop
    .balign 4
stack_top: .long 0x8d000000
entry: .long 0x8c010000
