; SPDX-License-Identifier: GPL-3.0-or-later
; The screen is the editor. RETURN converts the selected logical line back
; to PETSCII, so a listed line can be changed and entered in place. Each
; physical row has a flag in the high bit of links (clear = continuation).
blank:  ldy #39
blank_loop:
        lda #32
        sta (screen),y
        lda ink
        sta (colors),y
        dey
        bpl blank_loop
        rts

plot:   bcs read_pos
        cpx #25
        bcs bad_plot
        cpy #40
        bcs bad_plot
        stx row
        sty col
        jsr point
read_pos:
        ldx row
        ldy col
        clc
bad_plot:
        rts
point:  ldx row
        lda row_lo,x
        sta screen
        sta colors
        lda row_hi,x
        ora #$d8
        sta colors+1
        lda row_hi,x
        clc
        adc page
        sta screen+1
        rts
row_lo: .byte 0,40,80,120,160,200,240,24,64,104,144,184,224
        .byte 8,48,88,128,168,208,248,32,72,112,152,192
row_hi: .fill 7,0
        .fill 6,1
        .fill 7,2
        .fill 5,3

; Only the blocking editor enables the cursor. Remove it before moving
; screen RAM or reading the line back. IRQ routines own no BASIC scratch.
blink:  lda cursor_off
        bne blink_done
        dec flash
        bne blink_done
        lda #20
        sta flash
        lda cursor_on
        bne hide
        ldy col
        lda (screen),y
        sta under
        eor #128
        sta (screen),y
        lda (colors),y
        sta old_ink
        lda ink
        sta (colors),y
        inc cursor_on
blink_done:
        rts
hide:   lda cursor_on
        beq blink_done
        ldy col
        lda under
        sta (screen),y
        lda old_ink
        sta (colors),y
        dec cursor_on
        rts

; CHROUT preserves A, X and Y. File output goes through the active channel.
chrout: pha
        txa
        pha
        tya
        pha
        tsx
        lda $0103,x
        ldx out_dev
        cpx #3
        beq display
        jsr write_channel
        jmp leave_output
display:
        jsr put
        clc
leave_output:
        pla
        tay
        pla
        tax
        pla
        rts

put:    sta character
        cmp #13
        beq carriage
        cmp #141
        beq carriage
        cmp #20
        bne check_range
        jmp erase
carriage:
        jmp newline
check_range:
        cmp #32
        bcc special
        cmp #128
        bcc printable
        cmp #160
        bcs printable
special:
        ldx insert
        bne literal
        ldx quoted
        bne literal
        jmp control
literal:
        cmp #128
        bcc low_literal
        ora #$40
low_literal:
        ora #$80
        jmp draw
printable:
        cmp #34
        bne convert
        lda quoted
        eor #1
        sta quoted
        lda #34
convert:
        cmp #64
        bcc draw
        cmp #96
        bcc low_codes
        cmp #128
        bcc graphics
        cmp #192
        bcc blocks
        cmp #224
        bcc graphics
        cmp #255
        bne blocks
        lda #94
        bne draw
low_codes:
        and #31
        jmp draw
blocks: and #31
        ora #96
        bne draw
graphics:
        and #31
        ora #64
draw:   ora reverse
        ldy col
        sta (screen),y
        lda ink
        sta (colors),y
        lda insert
        beq advance
        dec insert
advance:
        inc col
        lda col
        cmp #40
        bcc put_done
        lda editing
        beq wrap
        ldx row
        lda links,x
        bmi wrap
        ; Keep RETURN on this logical line when its 80th cell is full.
        dec col
        lda #1
        sta full_line
        rts
wrap:   lda #0
        sta col
        jsr down
        ldx row
        lda links-1,x
        bpl start_fresh
        lda links,x
        and #127
        sta links,x
        rts
start_fresh:
        lda links,x
        ora #128
        sta links,x
put_done:
        rts

control:
        ldx #15
color_search:
        cmp color_keys,x
        beq set_color
        dex
        bpl color_search
        cmp #147
        bne not_clear
        jmp clear
not_clear:
        cmp #19
        bne not_home
        jmp home
not_home:
        cmp #29
        beq advance
        cmp #17
        beq down
        cmp #145
        beq up
        cmp #157
        beq left
        cmp #148
        bne not_insert
        jmp shift_right
not_insert:
        cmp #18
        beq reverse_on
        cmp #146
        beq reverse_off
        cmp #14
        beq lower
        cmp #142
        beq upper
        cmp #8
        beq lock_case
        cmp #9
        bne put_done
        lda #0
        beq set_lock
lock_case:
        lda #128
set_lock:
        sta case_lock
        rts
set_color:
        stx ink
        rts
reverse_on:
        lda #128
        sta reverse
        rts
reverse_off:
        lda #0
        sta reverse
        rts
lower:  lda vic+24
        ora #2
        bne change_case
upper:  lda vic+24
        and #$fd
change_case:
        sta vic+24
        rts
left:   lda col
        beq back_row
        dec col
        rts
back_row:
        lda row
        beq top_left
        lda #39
        sta col
up:     lda row
        beq top_left
        dec row
        jmp point

top_left:
        rts
newline:
        lda #0
        sta reverse
        sta quoted
        sta col
        sta insert
down:   inc row
        lda row
        cmp #25
        bcs scroll
        jmp point
scroll: lda start_row
        beq scroll_top
        dec start_row
scroll_top:
        lda #0
        sta row
scroll_row:
        jsr point
        lda links+1,x
        and #128
        ora screen+1
        sta links,x
        ldy #0
scroll_cell:
        tya
        clc
        adc #40
        tay
        lda (screen),y
        tax
        lda (colors),y
        pha
        tya
        sbc #39                 ; carry was clear
        tay
        txa
        sta (screen),y
        pla
        sta (colors),y
        iny
        cpy #40
        bne scroll_cell
        inc row
        lda row
        cmp #24
        bne scroll_row
        lda links
        ora #128
        sta links
        jsr point
        lda screen+1
        ora #128
        sta links+24
        jmp blank

; Editing commands move characters and their colors as a pair.
edit_limit:
        ldx row
        lda links+1,x
        bmi physical_line
        lda #79
        bne set_limit
physical_line:
        lda #39
set_limit:
        sta line_limit
        rts
erase:  lda col
        ora row
        beq edit_done
        jsr left
        jsr edit_limit
        ldy col
erase_loop:
        cpy line_limit
        bcs clear_cell
        iny
        lda (colors),y
        tax
        lda (screen),y
        dey
        sta (screen),y
        txa
        sta (colors),y
        iny
        bne erase_loop
shift_right:
        jsr edit_limit
        ldy line_limit
        lda (screen),y
        cmp #32
        bne edit_done
        inc insert
insert_loop:
        cpy col
        beq clear_cell
        dey
        lda (colors),y
        tax
        lda (screen),y
        iny
        sta (screen),y
        txa
        sta (colors),y
        dey
        jmp insert_loop
clear_cell:
        lda #32
        sta (screen),y
        lda ink
        sta (colors),y
edit_done:
        rts

chrin:  txa
        pha
        tya
        pha
        lda in_dev
        beq keyboard_in
        cmp #3
        beq screen_in
        jsr read_channel
        jmp leave_input
keyboard_in:
        lda line_size
        bne read_line
        lda row
        sta start_row
        lda col
        sta start_col
        lda #1
        sta editing
        jsr edit_line
read_line:
        dec line_size
        beq end_line
        ldx line_next
        lda line_buffer,x
        inc line_next
        jmp input_ok
end_line:
        lda #13
        bne input_ok
screen_in:
        ldy col
        lda (screen),y
        jsr to_pet
        pha
        jsr advance
        pla
input_ok:
        clc
leave_input:
        sta character
        pla
        tay
        pla
        tax
        lda character
        rts

edit_line:
        lda #1
        sta flash
        lda #0
        sta cursor_off
wait_key:
        jsr dequeue
        beq wait_key
        pha
        inc cursor_off
        jsr hide
        pla
        cmp #13
        beq accept
        cmp #131
        beq shortcut
        cmp #3
        bne echo
        lda #0
        sta editing
        sta full_line
        jmp basic_warm
echo:   ldx full_line
        beq key_echo
        dec full_line
        cmp #20
        bne key_echo
        ldy col
        jsr clear_cell
        jmp edit_line
key_echo:
        jsr put
        jmp edit_line
shortcut:
        ldx #0
shortcut_char:
        lda disk_command,x
        beq queue_run
        inx
        txa
        pha
        lda disk_command-1,x
        jsr put
        pla
        tax
        jmp shortcut_char
queue_run:
        ; UDTIM can sample STOP before SCNKEY sees the shortcut in
        ; the same IRQ. Read the hardware again until STOP comes up.
        ; Keep the IRQ scanner off the CIA ports during each sample.
        php
        sei
        jsr sample_stop
        plp
        bit stop_row
        bpl queue_run
        ldx #3
run_key:
        lda run_command,x
        sta keys,x
        dex
        bpl run_key
        lda #4
        sta key_count
        sta auto_run
accept: lda #0
        sta editing
        sta full_line
        ldx row
        beq first_row
        lda links,x
        bmi first_row
        dec row
        jsr point
first_row:
        lda #0
        sta line_next
        tay
        ldx row
        cpx start_row
        bne from_start
        ldy start_col
from_start:
        lda links+1,x
        bmi short_line
        lda #80
        bne one_row
short_line:
        lda #40
one_row:
        sta line_size
        ldx #0
collect:
        lda (screen),y
        jsr to_pet
        sta line_buffer,x
        inx
        iny
        cpy line_size
        bcc collect
        cpy #80
        bne trim
        inc row
trim:   cpx #0
        beq finish_line
        lda line_buffer-1,x
        cmp #32
        bne finish_line
        dex
        jmp trim
finish_line:
        inx
        stx line_size
        jmp newline
disk_command:
        .byte "LOAD",34,42,34,",8,1",0
run_command:
        .byte "RUN",13

to_pet: cmp #32
        bcc letters
        cmp #64
        bcc unchanged
        cmp #94
        beq pi_key
        cmp #96
        bcc high_graphics
        cmp #128
        bcc to_blocks
        cmp #192
        bcc low_control
        and #31
high_graphics:
        ora #128
        rts
low_control:
        and #31
        rts
to_blocks:
        adc #64
        rts
letters:
        ora #64
        rts
pi_key: lda #255
unchanged:
        rts
