; SPDX-License-Identifier: GPL-3.0-or-later
; PA drives one column at a time. PB senses active-low switches. First
; identify all modifiers, then translate the selected key, so either shift
; works regardless of where its switch sits relative to the ordinary key.
scnkey:
        lda #0
        sta modifiers
        lda #64
        sta key
        lda #$fe
        sta column_mask
        ldx #0
next_column:
        lda column_mask
        sta cia1
        ldy #8
        lda cia1+1
        sta switches
next_switch:
        lsr switches
        bcs released
        lda plain,x
        cmp #5
        bcs ordinary
        cmp #3
        beq ordinary
        ora modifiers
        sta modifiers
        jmp released
ordinary:
        stx key
released:
        inx
        dey
        bne next_switch
        sec
        rol column_mask
        bcs next_column
        lda #0
        sta cia1
        jmp (keyboard_vec)

translate:
        lda modifiers
        cmp #3
        bne select_table
        cmp prev_mod
        beq unchanged_mod
        bit case_lock
        bmi unchanged_mod
        lda vic+24
        eor #2
        sta vic+24
unchanged_mod:
        jmp record_key
select_table:
        ldy #0
        bit ctrl_mask
        bne select_control
        and #2
        bne select_logo
        lda modifiers
        beq table_found
        ldy #2
        bne table_found
select_logo:
        ldy #4
        bne table_found
select_control:
        ldy #6
table_found:
        lda tables,y
        sta key_table
        lda tables+1,y
        sta key_table+1
        lda modifiers
        ldx key
        cpx #64
        beq record_key
        cpx last_key
        bne new_key
        cmp prev_mod
        bne new_key
        bit repeat_mode
        bmi repeat
        bvs record_key
        cpx #0
        beq repeat
        cpx #2
        beq repeat
        cpx #7
        beq repeat
        cpx #60
        bne record_key
repeat:
        lda repeat_delay
        beq repeating
        dec repeat_delay
        jmp record_key
repeating:
        dec repeat_rate
        bne record_key
        lda #4
        sta repeat_rate
        lda key_count
        bne record_key
        beq produce_key
new_key:
        lda #20
        sta repeat_delay
        lda #1
        sta repeat_rate
produce_key:
        ldy key
        lda (key_table),y
        beq record_key
enqueue:
        ldy key_count
        cpy key_limit
        bcs record_key
        cpy #10
        bcs record_key
        sta keys,y
        inc key_count
record_key:
        lda modifiers
        sta prev_mod
        lda key
        sta last_key
        rts

ctrl_mask:
        .byte 4
tables: .word plain,shifted,logo,control_keys

; Screen editor queue, also available to programs at 198 and 631..640.
getin:  lda in_dev
        beq dequeue
        jmp $ffcf
dequeue:
        php
        sei
        lda #0
        ldy key_count
        beq key_empty
        cpy #11
        bcc count_ok
        ldy #10
count_ok:
        lda keys
        pha
        ldx #0
shift_queue:
        dey
        beq key_found
        lda keys+1,x
        sta keys,x
        inx
        bne shift_queue
key_found:
        ; A producer can refill as soon as it sees an empty queue, even
        ; with IRQs masked (e.g. pasted text in a simulator). Publish the
        ; new count only once we are finished moving the remaining keys.
        stx key_count
        pla
key_empty:
        plp
        clc
        ora #0
        rts
