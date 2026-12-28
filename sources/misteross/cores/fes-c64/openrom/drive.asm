; SPDX-License-Identifier: GPL-3.0-or-later
; FES 1541. VIA1 PB0/2 are low-true DATA/CLK inputs, PB1/3 pull the
; corresponding wires down. PB4 must follow ATN (PB7) to release DATA.
drive_reset:
        sei
        cld
        ldx #$ff
        txs
        lda #$7f
        sta bus+14
        sta disk+14
        lda #0
        sta bus
        sta bus+11
        sta disk+3
        sta disk
        tax
clear_ram:
        sta $00,x
        sta $0200,x
        dex
        bne clear_ram
        lda #$1a
        sta bus+2
        lda #$6f
        sta disk+2
        lda #1
        sta disk+11             ; latch the GCR byte on CA1
        lda #$ee
        sta disk+12             ; read mode, SO enabled
        lda #36
        sta head                ; FES reset position is track 18
        lda #73
        sta error
        jsr dos_init
idle:   ldx #$ff
        txs
        lda #0
        sta bus
        jsr motor_off
idle_wait:
        bit bus
        bpl idle_wait
attention:
        ldx #$ff
        txs
        lda #$12
        sta bus
        lda #16
        sta atn_bit
        lda #0
        sta action
cmd_wait:
        lda bus
        bpl command_done
        and #4
        bne cmd_wait
        jsr receive
        cmp #$3f
        beq release
        cmp #$5f
        beq release
        cmp #$60
        bcs secondary
        and #31
        cmp #8
        bne not_us
        lda serial_byte
        and #$60
        sta addressed
        jmp cmd_wait
release:
        lda #0
        sta addressed
        jmp cmd_wait
not_us: lda #0
        sta addressed
        sta bus
ignore: bit bus
        bmi ignore
        jmp idle
secondary:
        and #15
        sta channel
        lda serial_byte
        and #$f0
        sta action
        jmp cmd_wait

command_done:
        lda #0
        sta atn_bit
        lda addressed
        bne selected
        ; Complete block commands and non-LOAD opens once UNLISTEN is
        ; acknowledged. The 1541 ATN gate holds DATA for the next command
        ; even during a seek. Observe command order (U1 followed by B-P).
        sta bus
        jsr pending_block
        jsr pending_open
        jmp idle
selected:
        lda action
        bne take_action
        jmp idle
take_action:
        cmp #$e0
        bne transfer
        jsr dos_close
        jmp idle
transfer:
        lda addressed
        cmp #$40
        bne listen
        lda #8
        sta bus
        jmp dos_talk
listen: lda #2
        sta bus
        lda #0
        sta length
data_wait:
        lda bus
        bpl still_data
        jmp attention
still_data:
        and #4
        bne data_wait
        jsr receive
        ldx channel
        cpx #15
        beq collect
        ldy action
        cpy #$60
        bne collect
        jsr accept_byte
        lda final
        beq data_wait
        jmp idle
collect:
        ldx length
        cpx #48
        bcs too_long
        sta rx,x
        inc length
        lda final
        beq data_wait
        jsr dos_listen
        jmp idle
too_long:
        lda #32
        sta error
        jmp idle

; Entry with CLK released and DATA held. An extended ready interval
; means EOI. In that case pulse DATA for the sender before the first bit.
receive:
        lda #0
        sta final
        lda atn_bit
        sta bus
        ldx #16
rx_start:
        lda bus
        and #4
        bne rx_frame
        dex
        bne rx_start
        inc final
        lda atn_bit
        ora #2
        sta bus
        ldx #18
rx_delay:
        dex
        bne rx_delay
        lda atn_bit
        sta bus
        ldx #0
rx_eoi_wait:
        lda bus
        and #4
        bne rx_frame
        dex
        bne rx_eoi_wait
        jmp idle
rx_frame:
        ldy #8
rx_bit: ldx #0
rx_rise:
        lda bus
        and #4
        beq rx_sample
        dex
        bne rx_rise
        jmp idle
rx_sample:
        lda bus
        lsr
        ror serial_byte
        ldx #0
rx_fall:
        lda bus
        and #4
        bne rx_advance
        dex
        bne rx_fall
        jmp idle
rx_advance:
        dey
        bne rx_bit
        lda atn_bit
        ora #2
        sta bus
        lda serial_byte
        eor #255
        sta serial_byte
        rts

; Talker. Hold CLK low across disk access. Release it only when the
; next byte is available. The C64 can stall for ~40 cycles on a bad line.
send_last:
        inc final
        jmp transmit
send_more:
        pha
        lda #0
        sta final
        pla
transmit:
        sta serial_byte
        txa
        pha
        tya
        pha
        lda #0
        sta bus
tx_ready:
        lda bus
        bmi preempted
        and #1
        bne tx_ready
        lda final
        beq tx_frame
tx_eoi:
        lda bus
        bmi preempted
        and #1
        beq tx_eoi
tx_eoi_end:
        lda bus
        bmi preempted
        and #1
        bne tx_eoi_end
tx_frame:
        ldy #8
tx_bit: lda #8
        sta bus
        lsr serial_byte
        bcs tx_one
        ora #2
        sta bus
tx_one: ldx #12
tx_setup:
        dex
        bne tx_setup
        eor #8
        sta bus
        ldx #13
tx_valid:
        dex
        bne tx_valid
        dey
        bne tx_bit
        lda #8
        sta bus
tx_ack:
        lda bus
        bmi preempted
        and #1
        beq tx_ack
        pla
        tay
        pla
        tax
        rts
preempted:
        jmp attention
talk_end:
        jsr motor_off
talk_wait:
        bit bus
        bpl talk_wait
        jmp attention
talk_error:
        sta error
        lda #0
        sta bus
        jmp talk_end
