; SPDX-License-Identifier: GPL-3.0-or-later
; Entry points commonly chained from raster handlers.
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
