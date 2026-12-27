; SPDX-License-Identifier: GPL-3.0-or-later
; 1541 data-field writer. A is the source page. Keep the track header,
; disk ID and sector gaps intact. Re-read through the GCR decoder before
; acknowledging a write, including a write of the directory or BAM.
write_sector:
        sta write_ptr+1
        lda #0
        sta write_ptr
        jsr read_block
        bcs write_return
        jsr check_medium
        bcs write_return
        jsr encode
        jsr splice
        bcs write_return
        jsr read_block
        bcs write_return
        ldy #0
compare_data:
        lda (write_ptr),y
        cmp block,y
        bne verify_error
        iny
        bne compare_data
check_medium:
        lda disk
        and #16
        beq read_only
        lda header+4
        cmp write_id
        bne changed_disk
        lda header+5
        cmp write_id+1
        bne changed_disk
        clc
write_return:
        rts
read_only:
        lda #26
        sec
        rts
changed_disk:
        lda #29
        sec
        rts
verify_error:
        lda #25
        sec
        rts

; Convert 07, payload, XOR and the two pad bytes to 325 GCR bytes.
; Rotate the five bits of each symbol into the output MSB first.
encode:
        lda #<raw
        sta outptr
        lda #>raw
        sta outptr+1
        lda #8
        sta bits
        lda #0
        sta checksum_out
        tay
        lda #7
        jsr encode_byte
encode_body:
        lda (write_ptr),y
        eor checksum_out
        sta checksum_out
        lda (write_ptr),y
        jsr encode_byte
        iny
        bne encode_body
        lda checksum_out
        jsr encode_byte
        lda #0
        jsr encode_byte
        lda #0
encode_byte:
        pha
        lsr
        lsr
        lsr
        lsr
        jsr encode_half
        pla
        and #15
encode_half:
        tax
        lda symbol_codes,x
        asl
        asl
        asl
        sta stream
        sty write_index
        ldy #0
        ldx #5
put_bit:
        asl stream
        lda (outptr),y
        rol
        sta (outptr),y
        dec bits
        bne more_bits
        lda #8
        sta bits
        inc outptr
        bne more_bits
        inc outptr+1
more_bits:
        dex
        bne put_bit
        ldy write_index
        rts
symbol_codes:
        .byte 10,11,18,19,14,15,22,23,9,25,26,27,13,29,30,21

splice:
        lda #8
        sta timeout
        jsr arm_timer
scan_write:
        jsr wait_sync
        ldx #0
        ldy #0
next_header:
        bvs got_header
        dey
        bne next_header
        jmp no_strobe
got_header:
        clv
        lda disk+1
        sta header,x
        ldy #0
        inx
        cpx #10
        bne next_header
        ; Compare in the header gap. At the fastest density this takes
        ; about six byte periods, within the nine-byte 55 run.
compare_header:
        dex
        lda header,x
        cmp match_header,x
        bne scan_write
        cpx #0
        bne compare_header
        lda disk
        and #16
        beq read_only_late
        lda #255
        sta disk+1
        sta disk+3
        lda #$ce
        sta disk+12
        clv
        ldx #4
sync_byte:
        ldy #0
sync_byte_wait:
        bvs counted
        dey
        bne sync_byte_wait
        beq write_timeout
counted:
        clv
        dex
        bne sync_byte
        ; Preload A *before* each strobe. The shift register must have
        ; the next byte within 26 cycles of SO even after a taken branch.
write_body:
        lda raw,x
        ldy #0
write_wait:
        bvs advance_body
        dey
        bne write_wait
        beq write_timeout
advance_body:
        clv
        sta disk+1
        inx
        bne write_body
        ldx #187
write_tail:
        lda raw+69,x
        ldy #0
tail_wait:
        bvs advance_tail
        dey
        bne tail_wait
        beq write_timeout
advance_tail:
        clv
        sta disk+1
        inx
        bne write_tail
        ldy #0
pad_wait:
        bvs pad_byte
        dey
        bne pad_wait
        beq write_timeout
pad_byte:
        clv
        lda #$55
        sta disk+1
        ldy #0
flush_wait:
        bvs flushed
        dey
        bne flush_wait
write_timeout:
        jsr read_mode
        lda #25
        sec
        rts
read_only_late:
        jmp read_only
flushed:
        clc
read_mode:
        lda #$ee
        sta disk+12
        lda #0
        sta disk+3
        rts
