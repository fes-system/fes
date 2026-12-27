; SPDX-License-Identifier: GPL-3.0-or-later
; Channel 0 presents a disk directory as a tokenized BASIC file. The
; computer rebuilds the two-byte line links for its actual load address.
; Other channels see the unmodified BAM and directory sector chain.
directory:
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
        jsr send_more
        lda #8
        jsr send_more
        jsr start_line
        jsr zero
        jsr zero
        lda #18                ; reverse video in LIST
        jsr send_more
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
        jsr first_directory
list_next:
        jsr dir_next
        bcc match_line
        jmp trailer
match_line:
        jsr matches
        bcc list_next
        jsr start_line
        ldy #28
        lda (entry),y
        jsr send_more
        iny
        lda (entry),y
        jsr send_more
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
        jsr send_more
complete:
        lda type
        asl
        adc type
        tax
        ldy #3
list_type:
        lda types,x
        jsr send_more
        inx
        dey
        bne list_type
        lda (entry),y
        and #64
        beq unlocked
        lda #60
        jsr send_more
unlocked:
        jsr zero
        jmp list_next
trailer:
        jsr start_line
        lda free
        jsr send_more
        lda free+1
        jsr send_more
        ldx #0
list_free:
        lda free_text,x
        jsr send_more
        inx
        cpx #13
        bne list_free
        jsr zero
        lda #0
        jsr send_last
        jmp talk_end
start_line:
        lda #1
        jsr send_more
        lda #1
        jmp send_more
zero:   lda #0
        jmp send_more
quote:  lda #34
        jmp send_more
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
        jmp send_more
types:  .byte "DELSEQPRGUSRREL???DIR???"
free_text:
        .byte "BLOCKS FREE.",0
