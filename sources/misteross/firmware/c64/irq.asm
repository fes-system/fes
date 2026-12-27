; SPDX-License-Identifier: GPL-3.0-or-later
; cc65's C64 console calls $EA24 after PLOT. Keep the low ten bits of
; the screen address when mapping a character cell to color RAM.
color_address:
        lda screen+1
        and #3
        ora #$d8
        sta colors+1
        lda screen
        sta colors
        rts

; Entry points commonly chained from raster handlers.
        .fill $ea31-*, $ea
irq_default:
        jmp irq_service
        .fill $ea7e-*, $ea
irq_ack:
        bit cia1+13
irq_done:
        pla
        tay
        pla
        tax
        pla
        rti
        jmp scnkey
