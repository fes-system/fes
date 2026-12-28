; SPDX-License-Identifier: GPL-3.0-or-later
; Serial bus controller. PA3/4/5 *assert* ATN/CLK/DATA at 1, but PA6/7
; read the actual wire levels. Keep PA0..2 (including the VIC bank).
; Keep IRQs enabled between bytes. Only the handshake itself needs SEI.
listen: and #31
        ora #$20
        bne attention
talk:   and #31
        ora #$40
attention:
        pha
        lda cia2
        and #7
        ora #8
        sta ports
        ora #16
        sta cia2
        pla
        stx saved_x
        ldx #200
atn_delay:
        dex
        bne atn_delay
        ldx saved_x
        bit cia2
        bpl send_plain
        lda #128
        jmp wire_error

listen_sa:
        jsr send_plain
        bcs failed_sa
        lda ports
        and #7
        sta ports
        ora #16
        sta cia2
failed_sa:
        rts
talk_sa:
        jsr send_plain
        bcs failed_sa
        ; A cached drive byte can make CLK go low and high again within
        ; one keyboard scan. Do not lose that pulse to a jiffy interrupt.
        php
        sei
        lda ports
        and #7
        sta ports
        ora #32
        sta cia2
        ; Turnaround. We become the listener, holding DATA until the
        ; device is ready. It must take CLK before it looks for our ACK.
        stx saved_x
        ldx #0
turn_wait:
        bit cia2
        bvc turned
        dex
        bne turn_wait
        ldx saved_x
        plp
        lda #128
        jmp wire_error
turned: ldx saved_x
        plp
        clc
        rts

; CIOUT delays one byte so UNLISTEN can mark it as the last.
ciout:  pha
        lda pending
        beq queue_byte
        lda txbyte
        jsr send_plain
        bcs discard
queue_byte:
        pla
        sta txbyte
        lda #1
        sta pending
        clc
        rts
discard:
        pla
        rts
unlisten:
        lda pending
        beq unselect
        sta eoi
        lda #0
        sta pending
        lda txbyte
        jsr send
unselect:
        lda #$3f
        bne idle_after
untalk: lda #$5f
idle_after:
        jsr attention
        lda ports
        and #7
        sta ports
        sta cia2
        rts

send_plain:
        pha
        lda #0
        sta eoi
        pla
send:   php
        sei
        stx saved_x
        sty saved_y
        sta wire_byte
        ; Only the next ATN after a replace or scratch may have to
        ; wait for the drive to check a full 664-block chain.
        lda ports
        and #8
        beq normal_timeout
        lda wire_byte
        cmp #$28
        beq drive_timeout
        cmp #$48
        beq drive_timeout
        cmp #$3f
        bne normal_timeout
drive_timeout:
        lda #0
        beq send_timeout
normal_timeout:
        lda #16
send_timeout:
        sta watchdog
        lda ports
        sta cia2
        ldx #0
        ldy #0
ready_for_byte:
        bit cia2
        bmi ready_to_send
        dex
        bne ready_for_byte
        dey
        bne ready_for_byte
        dec watchdog
        bne ready_for_byte
        jmp send_fail
ready_to_send:
        lda eoi
        beq frame
        ; The listener signals EOI by pulsing DATA after about 200 us
        ; with CLK released. Wait for both edges before sending bit 0.
        ldx #0
eoi_reply:
        bit cia2
        bpl eoi_seen
        dex
        bne eoi_reply
        beq send_fail
eoi_seen:
        bit cia2
        bmi frame
        dex
        bne eoi_seen
        beq send_fail
frame:  ldy #8
send_bit:
        lda ports
        ora #16
        sta cia2
        lsr wire_byte
        bcs transmit_one
        ora #32
        sta cia2
transmit_one:
        ldx #7
bit_setup:
        dex
        bne bit_setup
        eor #16
        sta cia2
        ldx #8
bit_valid:
        dex
        bne bit_valid
        dey
        bne send_bit
        lda ports
        ora #16
        sta cia2
        ldx #0
wait_ack:
        bit cia2
        bpl sent
        dex
        bne wait_ack
send_fail:
        ldx saved_x
        ldy saved_y
        plp
        lda #1
wire_error:
        ora status
        sta status
        lda #0
        sta pending
        lda ports
        and #7
        sta cia2
        sec
        rts
sent:   ldx saved_x
        ldy saved_y
        plp
        clc
        rts

; ACPTR. A read may include a seek, rotation and GCR decode before
; readiness. Once ready, sample DATA on each rising edge, LSB first.
acptr:  stx saved_x
        sty saved_y
        lda #16
        sta watchdog
        ldy #0
        ldx #0
wait_ready:
        bit cia2
        bvs receive
        dex
        bne wait_ready
        dey
        bne wait_ready
        dec watchdog
        bne wait_ready
        php
        jmp no_byte
receive:
        php
        sei
        lda ports
        sta cia2
        ldx #24
check_eoi:
        bit cia2
        bvc first_bit
        dex
        bne check_eoi
        lda ports
        ora #32
        sta cia2
        ldx #17
eoi_ack:
        dex
        bne eoi_ack
        lda ports
        sta cia2
        lda status
        ora #64
        sta status
        ldx #0
after_eoi:
        bit cia2
        bvc first_bit
        dex
        bne after_eoi
        beq no_byte
first_bit:
        ldy #8
receive_bit:
        ldx #0
clock_rise:
        bit cia2
        bvs sample
        dex
        bne clock_rise
        beq no_byte
sample: ; Use the same sample for CLK and DATA across VIC bad lines.
        bmi sample_one
        clc
        bcc shift_wire
sample_one:
        sec
shift_wire:
        ror wire_byte
        ldx #0
clock_fall:
        bit cia2
        bvc bit_done
        dex
        bne clock_fall
no_byte:
        ldx saved_x
        ldy saved_y
        plp
        lda #2
        jmp wire_error
bit_done:
        dey
        bne receive_bit
        lda ports
        ora #32
        sta cia2
        lda wire_byte
        ldx saved_x
        ldy saved_y
        plp
        clc
        rts
