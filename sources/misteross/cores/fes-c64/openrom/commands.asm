; SPDX-License-Identifier: GPL-3.0-or-later
; The command channel accepts text with or without a trailing RETURN.
; M-W, M-R and M-E use binary operands, including literal zeroes.
command:
        lda writer
        beq command_idle
        lda #70
        sta error
        rts
command_idle:
        lda #0
        sta reply_len
        sta error
        sta write_pending
        lda rx
        cmp #77
        bne text_command
        jmp memory
text_command:
        cmp #73
        beq initialize
        cmp #85
        beq user_command
        cmp #66
        beq block_command
        cmp #78
        beq write_error
        cmp #82
        beq modify
        cmp #67
        beq write_error
        cmp #83
        beq modify
        cmp #86
        beq write_error
        cmp #80
        beq write_error
        cmp #13
        beq return
        bne syntax
modify: jmp modify_file
syntax: lda #30
        bne set_error
write_error:
        lda disk
        and #16
        bne syntax
        lda #26
set_error:
        sta error
return: rts
initialize:
        jmp dos_init
user_command:
        lda rx+1
        cmp #49                ; U1 or UA
        beq user_read
        cmp #65
        beq user_read
        cmp #50
        beq user_write
        cmp #66
        beq user_write
        cmp #73
        beq restart
        cmp #74
        bne syntax
restart:
        lda #73
        sta error
        jmp dos_init
user_write:
        inc write_pending
user_read:
        ldx #2
        jmp parse_read
block_command:
        lda rx+1
        cmp #45
        bne syntax
        ldx #3
        lda rx+2
        cmp #82
        bne check_pointer
        jmp parse_read
check_pointer:
        cmp #87
        bne not_write
        inc write_pending
        jmp parse_read
not_write:
        cmp #80
        bne write_error
        jmp buffer_pointer

memory: lda length
        cmp #5
        bcc memory_syntax
        lda rx+1
        cmp #45
        bne memory_syntax
        lda rx+3
        ldy rx+4
        sta dest
        sty dest+1
        lda rx+2
        cmp #69
        beq execute
        cmp #82
        beq read_memory
        cmp #87
        bne memory_syntax
        lda length
        sec
        sbc #6
        bcc memory_syntax
        cmp rx+5
        bcc memory_syntax
        ldy #0
write_byte:
        cpy rx+5
        beq write_memory_done
        lda rx+6,y
        sta (dest),y
        iny
        bne write_byte
        rts
write_memory_done:
        rts
memory_syntax:
        jmp syntax
execute:
        jmp (dest)
read_memory:
        lda dest
        sta reply
        lda dest+1
        sta reply+1
        lda #1
        ldx length
        cpx #6
        bcc size_ready
        lda rx+5
        bne size_ready
        lda #1
size_ready:
        sta reply_len
        rts

; Two direct buffers at $0500 and $0600. Opening "#" returns its
; buffer number on the first read. A subsequent U1 addresses all 256
; bytes. B-R uses the byte count at offset zero instead.
buffer_open:
        lda #5
        ldy length
        cpy #1
        beq available_buffer
        lda rx+1
        cmp #50
        beq use_first
        cmp #51
        bne no_buffer
        lda #6
        bne available_buffer
use_first:
        lda #5
available_buffer:
        sta tracks,x
        ldy #14
check_buffer:
        lda state,y
        cmp #direct
        bne next_buffer
        lda tracks,y
        cmp tracks,x
        beq in_use
next_buffer:
        dey
        bpl check_buffer
        lda #direct
        sta state,x
        lda #0
        sta dest
        lda tracks,x
        sta dest+1
        sec
        sbc #3
        ldy #0
        sta (dest),y
        iny
        tya
        sta sectors,x          ; exclusive end (0 means 256)
        rts
in_use:
        lda length
        cmp #1
        bne no_buffer
        lda tracks,x
        cmp #5
        bne no_buffer
        lda #6
        bne available_buffer
no_buffer:
        lda #70
        jmp set_error

; Extract numeric parameters separated by colon, comma, space or the
; cursor-right control character. Accept values in the byte range only.
parse_numbers:
        ldy #0
skip_separator:
        cpx length
        bcs numbers_done
        lda rx,x
        inx
        cmp #58
        beq skip_separator
        cmp #44
        beq skip_separator
        cmp #32
        beq skip_separator
        cmp #29
        beq skip_separator
        cmp #13
        beq numbers_done
        cpy #4
        bcs bad_number
        dex
        lda #0
        sta args,y
parse_digit:
        lda rx,x
        cmp #48
        bcc bad_number
        cmp #58
        bcs bad_number
        sbc #47
        sta operand
        lda args,y
        cmp #26
        bcs bad_number
        asl
        sta result
        asl
        asl
        adc result
        adc operand
        bcs bad_number
        sta args,y
        inx
        cpx length
        bcs next_number
        lda rx,x
        cmp #48
        bcc next_number
        cmp #58
        bcc parse_digit
next_number:
        iny
        bne skip_separator
bad_number:
        ldy #255
numbers_done:
        rts
buffer_pointer:
        jsr parse_numbers
        cpy #2
        bne number_error
        jsr get_buffer
        bcs channel_error
        lda args+1
        sta positions,x
        lda #0
        sta sectors,x
        rts
get_buffer:
        ldx args
        cpx #15
        bcs invalid
        lda state,x
        cmp #direct
        bne invalid
        clc
        rts
invalid:
        sec
        rts
parse_read:
        jsr parse_numbers
        cpy #4
        bne number_error
        jsr get_buffer
        bcs channel_error
        lda args+1
        bne number_error
        ; A seek during LISTEN would delay UNLISTEN. Queue the read
        ; until the bus is released.
        inx
        stx pending_read
        lda args+2
        sta cylinder
        lda args+3
        sta sector
        lda rx
        sta size
        rts
number_error:
        jmp syntax
channel_error:
        lda #70
        jmp set_error
pending_block:
        ldx pending_read
        beq block_done
        dex
        txa
        pha
        lda #0
        sta pending_read
        lda #255
        sta owner
        jsr read_block
        bcc copy_block
        sta error
        pla
        rts
copy_block:
        pla
        tax
        lda write_pending
        bne store_block
        lda tracks,x
        sta dest+1
        lda #0
        sta dest
        sta positions,x
        sta sectors,x
        ldy #0
copy_sector:
        lda block,y
        sta (dest),y
        iny
        bne copy_sector
        lda size
        cmp #66
        bne block_done
        lda #1
        sta positions,x
        clc
        adc block
        sta sectors,x
block_done:
        rts
store_block:
        lda #0
        sta write_pending
        sta dest
        lda tracks,x
        sta dest+1
        lda size
        cmp #66
        bne write_buffer
        ldy #0
        lda positions,x
        sec
        sbc #1
        sta (dest),y
write_buffer:
        jsr remember_id
        lda dest+1
        jsr write_sector
        bcc block_done
        sta error
        rts
send_buffer:
        lda error
        beq buffer_ready
        jmp talk_error
buffer_ready:
        lda tracks,x
        sta source+1
        lda #0
        sta source
        ldy positions,x
buffer_byte:
        iny
        tya
        cmp sectors,x
        beq end_buffer
        dey
        lda (source),y
        iny
        jsr send_more
        tya
        sta positions,x
        jmp buffer_byte
end_buffer:
        dey
        lda (source),y
        iny
        jsr send_last
        tya
        sta positions,x
        jmp talk_end

; Replies keep a cursor so GET# works as well as a single INPUT#.
command_reply:
        lda reply_len
        bne reply_byte
        jsr make_reply
reply_byte:
        ldy #0
        lda (reply),y
        ldx reply_len
        cpx #1
        beq reply_last
        jsr send_more
        inc reply
        bne reply_next
        inc reply+1
reply_next:
        dec reply_len
        bne reply_byte
reply_last:
        jsr send_last
        lda #0
        sta reply_len
        sta error
        jmp talk_end

make_reply:
        ldx #0
lookup:
        lda codes,x
        beq found_message
        cmp error
        beq found_message
        inx
        bne lookup
found_message:
        txa
        asl
        tax
        lda messages,x
        sta message
        lda messages+1,x
        sta message+1
        ldx #0
        lda error
        jsr decimal
        jsr comma
        ldy #0
text:   lda (message),y
        beq location
        sta result_text,x
        inx
        iny
        bne text
location:
        jsr comma
        lda error
        cmp #23
        beq disk_location
        cmp #27
        beq disk_location
        cmp #66
        beq disk_location
        lda #0
        jsr decimal
        jsr comma
        lda #0
        beq end_message
disk_location:
        lda cylinder
        jsr decimal
        jsr comma
        lda sector
end_message:
        jsr decimal
        lda #13
        sta result_text,x
        inx
        stx reply_len
        lda #<result_text
        sta reply
        lda #>result_text
        sta reply+1
        rts
decimal:
        ldy #48
tens:   cmp #10
        bcc ones
        sbc #10
        iny
        bne tens
ones:   pha
        tya
        sta result_text,x
        inx
        pla
        clc
        adc #48
        bne save_digit
comma:  lda #44
save_digit:
        sta result_text,x
        inx
        rts

codes:  .byte 1,23,25,26,27,29,30,32,33,61,62,63,64,66,70,71,72,73,74,0
messages:
        .word scratched,read_error,write_error_text,protected,read_error,id_error,unknown,unknown,unknown
        .word not_open,not_found,exists,wrong_type,bad_address,channels
        .word dir_error,disk_full,banner,not_ready,ok
scratched:
        .byte "FILES SCRATCHED",0
write_error_text:
        .byte "WRITE ERROR",0
id_error:
        .byte "DISK ID MISMATCH",0
exists: .byte "FILE EXISTS",0
wrong_type:
        .byte "FILE TYPE MISMATCH",0
dir_error:
        .byte "DIR ERROR",0
disk_full:
        .byte "DISK FULL",0
read_error:
        .byte "READ ERROR",0
protected:
        .byte "WRITE PROTECT ON",0
unknown:
        .byte "SYNTAX ERROR",0
not_open:
        .byte "FILE NOT OPEN",0
not_found:
        .byte "FILE NOT FOUND",0
bad_address:
        .byte "ILLEGAL TRACK OR SECTOR",0
channels:
        .byte "NO CHANNEL",0
banner: .byte "FES DOS 1.0",0
not_ready:
        .byte "DRIVE NOT READY",0
ok:     .byte " OK",0
