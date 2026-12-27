; SPDX-License-Identifier: GPL-3.0-or-later
; Channel 0 presents a disk directory as a tokenized BASIC file. The
; computer rebuilds the two-byte line links for its actual load address.
; Other channels see the unmodified BAM and directory sector chain.
; GET# and directory readers such as cbm_readdir release the bus between
; reads. Keep one formatted line and advance its cursor only after ACK.
; An ATN before ACK unwinds the transmitter directly to attention.
directory:
        lda dir_len
        beq disk_header
send_line:
        ldx positions
        lda dir_line,x
        inx
        cpx dir_len
        bne line_byte
        ldy dir_eof
        beq line_byte
        jsr send_last
        lda #finished
        sta state
        jmp talk_end
line_byte:
        jsr send_more
        stx positions
        cpx dir_len
        bcc send_line
        lda #0
        sta positions
        sta dir_len
        jmp next_line

disk_header:
        sta dir_eof
        sta listed
        sta listed+1
        jsr clear_seen
        lda #18
        sta cylinder
        lda #0
        sta sector
        jsr checked_block
        lda #0
        sta free
        sta free+1
        ldx #4
bam_entry:
        cpx #72                ; exclude track 18 (directory)
        beq reserved
        clc
        lda block,x
        adc free
        sta free
        bcc reserved
        inc free+1
reserved:
        txa
        clc
        adc #4
        tax
        cpx #144
        bne bam_entry
        lda #1
        jsr append_char
        lda #8
        jsr append_char
        jsr start_line
        jsr zero
        jsr zero
        lda #18                ; reverse video in LIST
        jsr append_char
        jsr quote
        ldy #144
disk_name:
        lda block,y
        jsr printable
        iny
        cpy #160
        bne disk_name
        jsr quote
        jsr space
        ldy #162
disk_id:
        lda block,y
        jsr printable
        iny
        cpy #167
        bne disk_id
        jsr zero
        jmp send_line

; The normal path retains the directory sector and its cycle detector.
; If another file took the sector buffer, repeat the bounded walk from
; track 18 and skip the matching lines already delivered on channel 0.
next_line:
        lda owner
        beq list_next
        jsr first_directory
        lda #0
        sta owner
        lda listed
        sta skip_lines
        lda listed+1
        sta skip_lines+1
list_next:
        jsr dir_next
        bcc match_line
        jmp trailer
match_line:
        jsr matches
        bcc list_next
        lda skip_lines
        ora skip_lines+1
        beq add_line
        lda skip_lines
        bne skip_one
        dec skip_lines+1
skip_one:
        dec skip_lines
        jmp list_next
add_line:
        inc listed
        bne line_number
        inc listed+1
line_number:
        jsr start_line
        ldy #28
        lda (entry),y
        jsr append_char
        iny
        lda (entry),y
        jsr append_char
        lda (entry),y
        beq small_file
        jsr space
        jmp file_name
small_file:
        jsr space
        dey
        lda (entry),y
        cmp #100
        bcs file_name
        jsr space
        lda (entry),y
        cmp #10
        bcs file_name
        jsr space
file_name:
        jsr quote
        ldy #3
list_char:
        lda (entry),y
        cmp #160
        beq end_name
        jsr printable
        iny
        cpy #19
        bcc list_char
end_name:
        jsr quote
pad:    jsr space
        iny
        cpy #20
        bcc pad
        ldy #0
        lda (entry),y
        bmi complete
        lda #42
        jsr append_char
complete:
        lda type
        asl
        adc type
        tax
        ldy #3
list_type:
        lda types,x
        jsr append_char
        inx
        dey
        bne list_type
        lda (entry),y
        and #64
        beq unlocked
        lda #60
        jsr append_char
unlocked:
        jsr zero
        jmp send_line
trailer:
        jsr start_line
        lda free
        jsr append_char
        lda free+1
        jsr append_char
        ldx #0
list_free:
        lda free_text,x
        jsr append_char
        inx
        cpx #13
        bne list_free
        jsr zero
        jsr zero
        inc dir_eof
        jmp send_line

; Header including the load address and the longest file line each fit
; in 32 bytes. Keep X and Y intact for the name and file type loops.
append_char:
        stx saved_x
        ldx dir_len
        sta dir_line,x
        inc dir_len
        ldx saved_x
        rts
start_line:
        lda #1
        jsr append_char
        lda #1
        jmp append_char
zero:   lda #0
        jmp append_char
quote:  lda #34
        jmp append_char
; Keep a corrupt disk name from ending a string or the entire line.
printable:
        cmp #32
        bcc space
        cmp #34
        beq space
        cmp #128
        bcc emit_char
        cmp #161
        bcs emit_char
space:  lda #32
emit_char:
        jmp append_char
types:  .byte "DELSEQPRGUSRREL???DIR???"
free_text:
        .byte "BLOCKS FREE.",0
