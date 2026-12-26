; SPDX-License-Identifier: GPL-3.0-or-later
; PA drives one column at a time. PB senses active-low switches. A host
; chord can arrive between columns. Read the matrix in both directions
; so the two samples of every column bracket one common point in time.
scnkey:
        ; $ff9f is callable with interrupts enabled. The mask counts
        ; bytes on the stack, so an IRQ must not reuse it mid-scan.
        php
        sei
        lda #0
        sta cia1
        sta modifiers
        lda #64
        sta key
        lda cia1+1
        cmp #$ff
        beq scanned              ; all columns selected, no keys down
        lda #$7f
        sta column_mask
snapshot:
        lda column_mask
        sta cia1
        lda cia1+1
        pha
        sec
        ror column_mask
        bcs snapshot

        lda #$fe
        sta column_mask
        ldx #0
next_column:
        lda column_mask
        sta cia1
        pla
        cmp cia1+1
        bne unstable
        sta switches
        ldy #8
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
scanned:
        lda #0
        sta cia1
        plp
        jmp (keyboard_vec)

; Drop a torn scan without repeating or releasing the previous key.
; The current column has been popped already. Leave PA ready for the
; joystick and let the next jiffy retry even if input keeps changing.
unstable:
        sec
        rol column_mask
        bcc deferred
        pla
        jmp unstable
deferred:
        lda last_key
        sta key
        lda prev_mod
        sta modifiers
        lda #0
        sta cia1
        plp
        rts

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
        ldx key
        cpx #64
        beq record_key
        ; Releasing Shift before the ordinary key is not a second press.
        ; In particular, a quote must not be followed by a stray 2.
        cpx last_key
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
