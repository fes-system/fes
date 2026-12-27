; SPDX-License-Identifier: GPL-3.0-or-later
; The file table retains up to ten logical numbers. Device 0 is the
; keyboard, 3 is the screen. Devices on the serial bus use their ordinary
; secondary addresses. LOAD reserves channel zero only for its duration.

find_file:
        ldx file_count
look:   dex
        bmi unknown_file
        cmp lfn_table,x
        bne look
        clc
        rts
unknown_file:
        sec
        rts

open_file:
        lda #0
        sta status
        lda lfn
        jsr find_file
        bcc duplicate
        ldx file_count
        cpx #10
        bcs full
        lda device
        beq register
        cmp #3
        bcc absent
        beq register
        lda second
        and #15
        jsr send_name
        bcs absent
register:
        ldx file_count
        lda lfn
        sta lfn_table,x
        lda device
        sta dev_table,x
        lda second
        sta sa_table,x
        inc file_count
        clc
        rts
full:   lda #1
        sec
        rts
duplicate:
        lda #2
        sec
        rts
missing:
        lda #3
        sec
        rts
absent: lda #128
        sta status
        lda #5
        sec
        rts

; LISTEN, OPEN, filename, UNLISTEN. Do not send dummy data for OPEN 15.
send_name:
        sta file_index
        lda device
        jsr listen
        bcs send_name_end
        lda file_index
        ora #$f0
        jsr listen_sa
        bcs send_name_end
        ldy #0
name_byte:
        cpy name_len
        bcs finish_name
        lda (name_ptr),y
        jsr ciout
        bcs finish_name
        iny
        bne name_byte
finish_name:
        jsr unlisten
send_name_end:
        rts

close_file:
        jsr find_file
        bcs already_closed
        stx file_index
        lda dev_table,x
        cmp #4
        bcc drop
        jsr listen
        bcs drop
        lda sa_table,x
        and #15
        jsr close_serial
drop:   ldx file_index
        dec file_count
        ldy file_count
        lda lfn_table,y
        sta lfn_table,x
        lda dev_table,y
        sta dev_table,x
        lda sa_table,y
        sta sa_table,x
already_closed:
        clc
        rts
close_serial:
        ora #$e0
        jsr listen_sa
        jmp unlisten
clall:  jsr clrchn
close_more:
        ldx file_count
        beq closed
        lda lfn_table-1,x
        jsr close_file
        jmp close_more
closed: clc
        rts

chkin:  txa
        sta requested
        jsr find_file
        bcs bad_lfn
        lda #0
        sta status
        lda dev_table,x
        sta in_dev
        cmp #4
        bcc selected
        jsr talk
        bcs chan_fail
        jsr data_sa
        jsr talk_sa
        bcs chan_fail
selected:
        ldx requested
        clc
        rts
bad_lfn:
        jmp missing
chan_fail:
        jsr clrchn
        jmp absent
data_sa:
        lda sa_table,x
        and #15
        ora #$60
        rts
chkout: txa
        sta requested
        jsr find_file
        bcs bad_lfn
        lda #0
        sta status
        lda dev_table,x
        beq no_output
        sta out_dev
        cmp #4
        bcc selected
        jsr listen
        bcs chan_fail
        jsr data_sa
        jsr listen_sa
        bcs chan_fail
        bcc selected
no_output:
        lda #7
        sec
        rts

clrchn: lda out_dev
        cmp #4
        bcc clear_input
        jsr unlisten
clear_input:
        lda in_dev
        cmp #4
        bcc default_channels
        jsr untalk
default_channels:
        lda #3
        sta out_dev
        lda #0
        sta in_dev
        clc
        rts
read_channel:
        lda status
        and #$42
        bne end_of_file
        jsr acptr
        bcc read_ok
end_of_file:
        lda #13
        clc
read_ok:
        rts
write_channel:
        jmp ciout

load_file:
        sta verify
        stx fileptr
        sty fileptr+1
        lda #0
        sta status
        lda device
        cmp #1
        bne load_other
        jmp tape_load
load_other:
        cmp #4
        bcs disk_load
        jmp absent
disk_load:
        lda name_len
        bne load_name
        lda #8
        sec
        rts
load_name:
        lda #0
        jsr send_name
        bcs load_absent
        lda device
        jsr talk
        bcs load_absent
        lda #$60
        jsr talk_sa
        bcs load_absent
        jsr acptr
        bcs load_missing
        tax
        jsr acptr
        bcs load_missing
        ldy second
        beq relocated
        stx fileptr
        sta fileptr+1
relocated:
        lda fileptr
        sta origin
        lda fileptr+1
        sta origin+1
        ldy #0
load_next:
        bit status
        bvs load_done
        bit stop_row
        bmi read_byte
        jsr finish_load
        lda #0
        sta key_count
        sec
        rts
read_byte:
        jsr acptr
        bcs load_failed
        ldx verify
        beq store
        cmp (fileptr),y
        beq advance_file
        lda status
        ora #16
        sta status
        bne advance_file
store:  sta (fileptr),y
advance_file:
        inc fileptr
        bne load_next
        inc fileptr+1
        bne load_next
        ; No wrap from $ffff into the CPU port or OS workspace.
        bit status
        bvc load_failed
load_done:
        lda #0
        sta auto_run
        jsr finish_load
        ldx fileptr
        ldy fileptr+1
        lda #0
        clc
        rts
load_absent:
        jmp absent
load_failed:
        lda status
        and #$bf                ; timeout after the header is not EOF
        ora #32
        sta status
load_missing:
        jsr finish_load
        lda #4
        sec
        rts
finish_load:
        jsr untalk
        lda device
        jsr listen
        bcs finished
        lda #0
        jsr close_serial
finished:
        rts

; SAVE ($FFD8) takes the zero-page address of the start pointer in A
; and the exclusive end in X/Y. PRGs begin with a little-endian address.
save_file:
        ; Read both source bytes before changing the workspace. The
        ; caller may pass a pointer in the same zero-page range.
        stx save_end_low
        tax
        lda $00,x
        pha
        inx
        lda $00,x
        sta fileptr+1
        pla
        sta fileptr
        lda save_end_low
        sta limit
        sty limit+1
        lda #0
        sta status
        lda fileptr
        cmp limit
        lda fileptr+1
        sbc limit+1
        bcc save_range
        jmp save_fault
save_range:
        lda device
        cmp #1
        bne save_other
        jmp tape_save
save_other:
        cmp #4
        bcs save_disk
        jmp absent
save_disk:
        lda name_len
        bne save_named
        lda #8
        sec
        rts
save_named:
        lda #1
        jsr send_name
        bcs open_absent
        jsr drive_status
        bcc disk_output
        rts
open_absent:
        jmp absent
disk_output:
        lda device
        jsr listen
        bcs open_absent
        lda #$61
        jsr listen_sa
        bcs open_absent
        lda fileptr
        jsr ciout
        bcs output_failure
        lda fileptr+1
        jsr ciout
        bcs output_failure
        ldy #0
        jmp save_loop
output_failure:
        jmp save_fault
save_loop:
        lda (fileptr),y
        jsr ciout
        bcs output_failure
        inc fileptr
        bne save_check
        inc fileptr+1
save_check:
        lda fileptr
        cmp limit
        bne save_loop
        lda fileptr+1
        cmp limit+1
        bne save_loop
        jsr unlisten
        lda status
        bne save_fault
        lda device
        jsr listen
        bcs open_absent
        lda #1
        jsr close_serial
        bcs output_failure
        ; CLOSE includes the final data block and directory writes.
        ; An IEC ACK by itself cannot tell us whether the disk is full.
drive_status:
        lda #0
        sta status
        lda device
        jsr talk
        bcs save_absent
        lda #$6f
        jsr talk_sa
        bcs save_absent
        jsr acptr
        bcs bad_reply
        jsr status_digit
        bcs bad_reply
        asl
        sta file_index
        asl
        asl
        adc file_index
        sta file_index
        jsr acptr
        bcs bad_reply
        jsr status_digit
        bcs bad_reply
        adc file_index
        sta file_index
        ldx #48
drain_reply:
        bit status
        bvs reply_done
        jsr acptr
        bcs bad_reply
        dex
        bne drain_reply
bad_reply:
        jsr untalk
save_fault:
        lda #1
        sta status
        lda #25
        sec
        rts
save_absent:
        jmp absent
status_digit:
        sec
        sbc #48
        cmp #10
        rts
reply_done:
        jsr untalk
        bcs save_fault
        lda #0
        sta status
        lda file_index
        beq save_ok
        inc status
        cmp #26
        bne save_error
        lda #28
save_error:
        sec
        rts
save_ok:
        clc
        rts
