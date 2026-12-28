; SPDX-License-Identifier: GPL-3.0-or-later
; Standard Commodore cassette program blocks on device 1. The 6510
; drives motor and WRITE. CIA1 FLAG sees falling READ edges. Timer B
; measures full periods and schedules both halves of a recorded wave.
tape_save:
        lda #1
        bne tape_enter
tape_load:
        lda #0
tape_enter:
        sta tape_write
        php
        sei
        tsx
        stx tape_stack
        lda 1
        sta tape_port
        lda vic+17
        and #$7f
        sta tape_video
        lda cia1+15
        sta tape_control
        lda cia1+6
        sta tape_clock
        lda cia1+7
        sta tape_clock+1
        lda fileptr
        sta tape_target
        lda fileptr+1
        sta tape_target+1
        lda 1
        and #16
        beq tape_start
        ldx #0
        lda tape_write
        bne tape_prompt
        ldx #11
tape_prompt:
        lda tape_text,x
        beq tape_key
        jsr $ffd2
        inx
        bne tape_prompt
tape_key:
        jsr tape_stop_key
        lda 1
        and #16
        bne tape_key
tape_start:
        lda tape_video
        and #$ef
        sta vic+17
        lda tape_port
        and #$df
        ora #8
        sta 1
        lda #0
        sta cia1+15
        lda #$80
        sta cia1+6
        sta tape_time
        lda #$ff
        sta cia1+7
        sta tape_time+1
        bit cia1+13
        lda #$11
        sta cia1+15
        lda tape_write
        beq tape_read_header
        jmp tape_record
tape_text:
        .byte 13,"RECORD AND PLAY ON TAPE",13,0
tape_stop_key:
        lda #$7f
        sta cia1
        bit cia1+1
        bpl tape_break
        rts
tape_break:
        lda #0
        sta key_count
        beq tape_error
tape_fault:
        lda #32
        sta status
        lda #4
tape_error:
        sta tape_bad
        jsr stop_tape
        ldx tape_stack
        txs
        plp
        lda tape_bad
        sec
        rts
stop_tape:
        lda tape_port
        ora #32
        sta 1
        lda #0
        sta cia1
        sta cia1+15
        lda tape_clock
        sta cia1+6
        lda tape_clock+1
        sta cia1+7
        lda tape_control
        sta cia1+15
        bit cia1+13
        lda tape_video
        sta vic+17
        rts
tape_ok:
        jsr stop_tape
        plp
        ldx fileptr
        ldy fileptr+1
        lda #0
        clc
        rts

tape_read_header:
        jsr header_range
        jsr read_record
        lda tape_buffer
        cmp #1
        beq test_tape_name
        cmp #3
        bne tape_fault
test_tape_name:
        ldy name_len
        cpy #17
        bcs tape_fault
match_tape:
        dey
        bmi tape_found
        lda (name_ptr),y
        cmp tape_name,y
        beq match_tape
        ; Skip a different program without writing its contents.
        lda #2
        sta tape_kind
        jsr data_range
        jsr read_record
        jmp tape_read_header
tape_found:
        lda #0
        sta tape_kind
        jsr data_range
        lda tape_base
        sta origin
        lda tape_base+1
        sta origin+1
        jsr read_record
        jmp tape_ok
data_range:
        lda second
        bne original_base
        lda tape_buffer
        cmp #3
        beq original_base
        lda tape_target
        ldx tape_target+1
        jmp calculate_end
original_base:
        lda tape_buffer+1
        ldx tape_buffer+2
calculate_end:
        sta tape_base
        stx tape_base+1
        sec
        lda tape_buffer+3
        sbc tape_buffer+1
        sta tape_end
        lda tape_buffer+4
        sbc tape_buffer+2
        bcc invalid_range
        sta tape_end+1
        ora tape_end
        beq invalid_range
        clc
        lda tape_end
        adc tape_base
        sta tape_end
        lda tape_end+1
        adc tape_base+1
        bcs invalid_range
        sta tape_end+1
        rts
invalid_range:
        jmp tape_fault
header_range:
        lda #<tape_buffer
        sta tape_base
        lda #>tape_buffer
        sta tape_base+1
        lda #<tape_buffer+192
        sta tape_end
        lda #>tape_buffer+192
        sta tape_end+1
        lda #1
        sta tape_kind
        rts
rewind_record:
        lda #0
        sta tape_xor
        lda tape_base
        sta fileptr
        lda tape_base+1
        sta fileptr+1
        rts
advance_tape:
        inc fileptr
        bne compare_end
        inc fileptr+1
compare_end:
        lda fileptr
        cmp tape_end
        bne tape_more
        lda fileptr+1
        cmp tape_end+1
tape_more:
        rts

; A short-wave pilot precedes a nine-byte countdown. Accept the second
; copy only after a framing, parity or checksum failure in the first.
read_record:
        lda #$89
        sta tape_copy
seek_pilot:
        lda #0
        sta tape_lead
pilot_wave:
        jsr get_wave
        bne pilot_end
        inc tape_lead
        bne pilot_wave
        dec tape_lead
        bne pilot_wave
pilot_end:
        cmp #2
        bne seek_pilot
        lda tape_lead
        cmp #16
        bcc seek_pilot
        jsr after_long
        bcs seek_pilot
        cmp tape_copy
        bne seek_pilot
        sta tape_count
count_down:
        jsr get_tape_byte
        bcs retry_record
        dec tape_count
        cmp tape_count
        bne retry_record
        and #15
        cmp #1
        bne count_down
        jsr rewind_record
        lda #0
        sta status
read_payload:
        jsr get_tape_byte
        bcs retry_record
        ldy #0
        ldx tape_kind
        cpx #2
        beq next_tape_data
        cpx #1
        beq tape_store
        ldx verify
        beq tape_store
        cmp (fileptr),y
        beq next_tape_data
        ldx #16
        stx status
        bne next_tape_data
tape_store:
        sta (fileptr),y
next_tape_data:
        eor tape_xor
        sta tape_xor
        jsr advance_tape
        bne read_payload
        jsr get_tape_byte
        bcs retry_record
        cmp tape_xor
        beq record_ok
retry_record:
        lda tape_copy
        bmi try_duplicate
        jmp tape_fault
try_duplicate:
        lda #9
        sta tape_copy
        jmp seek_pilot
record_ok:
        rts

get_tape_byte:
        jsr get_wave
        cmp #2
        bne corrupt_symbol
after_long:
        jsr get_wave
        cmp #1
        bne corrupt_symbol
        lda #0
        sta tape_parity
        lda #9
        sta tape_bits
read_pair:
        jsr get_wave
        cmp #2
        bcs corrupt_symbol
        sta tape_first
        eor tape_parity
        sta tape_parity
        jsr get_wave
        eor tape_first
        cmp #1
        bne corrupt_symbol
        dec tape_bits
        beq check_parity
        lda tape_first
        lsr
        ror tape_byte
        jmp read_pair
check_parity:
        lda tape_parity
        beq corrupt_symbol
        lda tape_byte
        clc
        rts
corrupt_symbol:
        sec
        rts

; Restart the timer after a FLAG edge. The timer starts at $ff80 to
; keep all three nominal widths away from a low-byte rollover.
get_wave:
        jsr tape_stop_key
        lda #64
        sta tape_gap
wave_wait:
        lda cia1+13
        and #$12
        beq wave_wait
        and #$10
        bne edge_seen
        jsr tape_stop_key
        dec tape_gap
        bne wave_wait
        jmp tape_fault
edge_seen:
        ldx cia1+7
        lda cia1+6
        cpx cia1+7
        bne edge_seen
        ldy #$11
        sty cia1+15
        cpx #$fe
        bcs short_wave
        cpx #$fd
        bcc long_wave
        ; The edge-to-reload latency is about 30 cycles. Split
        ; 360/520/684 at 440/600 less this overhead.
        cmp #230
        bcs short_wave
        cmp #70
        bcc long_wave
        lda #1
        rts
short_wave:
        lda #0
        rts
long_wave:
        lda #2
        rts

tape_record:
        lda name_len
        cmp #17
        bcs tape_name_error
        lda #32
        ldy #191
fill_header:
        sta tape_buffer,y
        dey
        cpy #4
        bne fill_header
        ldy name_len
copy_tape_name:
        dey
        bmi set_header
        lda (name_ptr),y
        sta tape_name,y
        jmp copy_tape_name
set_header:
        lda second
        and #1
        asl
        ora #1
        sta tape_buffer
        lda tape_target
        sta tape_buffer+1
        lda tape_target+1
        sta tape_buffer+2
        lda limit
        sta tape_buffer+3
        lda limit+1
        sta tape_buffer+4
        jsr header_range
        lda #255
        sta cia1+6
        sta tape_time
        sta cia1+7
        sta tape_time+1
        lda #$11
        sta cia1+15
        lda #106
        jsr write_record
        lda tape_target
        sta tape_base
        lda tape_target+1
        sta tape_base+1
        lda limit
        sta tape_end
        lda limit+1
        sta tape_end+1
        lda #21
        jsr write_record
        jmp tape_ok
tape_name_error:
        lda #8
        jmp tape_error

; Header leader ~10 seconds, data leader ~2 seconds. For each copy,
; write the countdown, payload, XOR checksum and long/short end marker.
write_record:
        sta tape_lead
        ldy #0
record_pilot:
        ldx #0
        jsr put_wave
        dey
        bne record_pilot
        jsr tape_stop_key
        dec tape_lead
        bne record_pilot
        lda #$89
        sta tape_copy
write_copy:
        lda tape_copy
        sta tape_count
write_countdown:
        lda tape_count
        jsr put_tape_byte
        dec tape_count
        lda tape_count
        and #15
        bne write_countdown
        jsr rewind_record
write_payload:
        jsr tape_stop_key
        ldy #0
        lda (fileptr),y
        eor tape_xor
        sta tape_xor
        lda (fileptr),y
        jsr put_tape_byte
        jsr advance_tape
        bne write_payload
        lda tape_xor
        jsr put_tape_byte
        ldx #2
        jsr put_wave
        ldy #80
record_gap:
        ldx #0
        jsr put_wave
        dey
        bne record_gap
        lda tape_copy
        bpl copies_done
        lda #9
        sta tape_copy
        bne write_copy
copies_done:
        rts
put_tape_byte:
        sta tape_byte
        ldx #2
        jsr put_wave
        ldx #1
        jsr put_wave
        lda #1
        sta tape_parity
        lda #8
        sta tape_bits
write_pair:
        lda tape_byte
        and #1
        tax
        eor tape_parity
        sta tape_parity
        jsr put_pair
        lsr tape_byte
        dec tape_bits
        bne write_pair
        ldx tape_parity
put_pair:
        jsr put_wave
        txa
        eor #1
        tax
put_wave:
        jsr half_wave
half_wave:
        ; Schedule against the running timer, not the variable work
        ; between pulses. A deadline crossing zero wraps naturally.
        sec
        lda tape_time
        sbc wave_lo,x
        sta tape_time
        lda tape_time+1
        sbc wave_hi,x
        sta tape_time+1
wait_half:
        ; Read high first so a timer rollover between the reads
        ; cannot make an edge fire a whole page early.
        lda cia1+7
        sta tape_gap
        sec
        lda tape_time
        sbc cia1+6
        lda tape_time+1
        sbc tape_gap
        bmi wait_half
        lda 1
        eor #8
        sta 1
        rts
wave_lo:
        .byte 180,4,86
wave_hi:
        .byte 0,1,1
