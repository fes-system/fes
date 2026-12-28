; SPDX-License-Identifier: GPL-3.0-or-later
; The hardware vectors point to their conventional entry addresses.
; SYS 64738 also enters here.
reset:
        sei
        cld
        ldx #$ff
        txs
        lda #$37
        sta 1
        lda #$2f
        sta 0
        ldx #4
cart_id:
        lda $8004,x
        cmp signature,x
        bne no_cart
        dex
        bpl cart_id
        jmp ($8000)
signature:
        .byte $c3,$c2,$cd,$38,$30
no_cart:
        jsr ioinit
        jsr ramtas
        jsr restor
        jsr cint
        cli
        jmp ($a000)

        .fill $fe43-*, $ff
nmi:    jmp (nmi_vec)
nmi_default:
        pha
        txa
        pha
        tya
        pha
        ; An NMI from CIA2 is acknowledged by reading its interrupt
        ; register. An expansion cartridge may provide a warm entry.
        bit cia2+13
        bmi return_nmi
        ldx #4
nmi_cart:
        lda $8004,x
        cmp signature,x
        bne nmi_stop
        dex
        bpl nmi_cart
        jmp ($8002)
nmi_stop:
        bit stop_row
        bpl brk_default
return_nmi:
        jmp irq_done
brk_default:
        lda #$37
        sta 1
        jsr restor
        jsr ioinit
        jsr cint
        cli
        jmp ($a002)
        .fill $ff48-*, $ff
irq:    pha
        txa
        pha
        tya
        pha
        cld
        tsx
        lda $0104,x
        and #$10
        bne break_irq
        jmp (irq_vec)
break_irq:
        jmp (brk_vec)
