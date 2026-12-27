; SPDX-License-Identifier: GPL-3.0-or-later
; POKE 211,col : POKE 214,row : SYS 58640 repositions the cursor.
screen_position:
        ldx row
        ldy col
        clc
        jmp plot
cint:   jmp init_screen
        .fill $e544-*, $ff
clear:  lda #24
        sta row
clear_row:
        jsr point
        ldx row
        lda screen+1
        ora #128
        sta links,x
        jsr blank
        dec row
        bpl clear_row
        lda #$ff
        sta links+25
home:   lda #0
        sta row
        sta col
        sta reverse
        sta insert
        sta quoted
        lda #39
        sta width
        jmp point

init_screen:
        lda #0
        sta vic+21
        sta vic+26
        sta key_count
        sta line_size
        sta full_line
        sta editing
        sta auto_run
        sta cursor_on
        sta in_dev
        sta case_lock
        sta repeat_mode
        lda #3
        sta out_dev
        lda #$1b
        sta vic+17
        lda #8
        sta vic+22
        lda #$15
        sta vic+24
        lda #6
        sta vic+33
        lda #14
        sta vic+32
        sta ink
        lda #10
        sta key_limit
        lda #64
        sta last_key
        sta key
        lda #<translate
        sta keyboard_vec
        lda #>translate
        sta keyboard_vec+1
        lda #255
        sta stop_row
        lda #1
        sta cursor_off
        jmp clear
