; SPDX-License-Identifier: GPL-3.0-or-later
; FES 64 system ROM. IRQ, vector and I/O interfaces are callable even
; while the BASIC bank is switched out.
; Start with both CIAs quiet and the IEC wires released. A subsequent
; IOINIT from a game should leave the jiffy clock running too.
ioinit:
        lda #$7f
        sta cia1+13
        sta cia2+13
        lda #0
        sta cia1+14
        sta cia1+15
        sta cia2+14
        sta cia2+15
        sta cia1+3
        sta cia2+3
        sta cia1
        sta vic+26
        sta vic+17
        ldx #24
silence:
        sta $d400,x
        dex
        bpl silence
        stx cia1+2
        lda #3
        sta cia2
        lda #$3f
        sta cia2+2
        bit cia1+13
        bit cia2+13
        ; Measure a frame with display DMA off. CIA B counts the exact
        ; duration. PAL-N has 312 lines but its Phi2 is closer to NTSC.
        lda #$ff
        sta cia1+6
        sta cia1+7
        jsr frame_start
        lda #$11
        sta cia1+15
        jsr frame_start
        lda #0
        sta cia1+15
        lda cia1+7
        cmp #$b2
        bcc fast_pal
        cmp #$b8
        bcs ntsc
        lda #<$4024
        ldx #>$4024
        bne timer
fast_pal:
        lda #<$42a0
        ldx #>$42a0
        bne timer
ntsc:   lda #<$4295
        ldx #>$4295
timer:  sta cia1+4
        stx cia1+5
        lda #$81
        sta cia1+13
        lda #$11
        sta cia1+14
        rts
frame_start:
        bit vic+17
        bpl frame_start
frame_low:
        bit vic+17
        bmi frame_low
        rts
ramtas:
        lda #0
        tax
clear_workspace:
        sta $0200,x
        sta $0300,x
        cpx #2
        bcc skip_port
        sta 0,x
skip_port:
        inx
        bne clear_workspace
        lda #4
        sta page
        sta bottom+1
        lda #$a0
        sta top+1
        lda cia1+7
        cmp #$b8
        bcs no_pal
        inc pal
no_pal: rts

default_vectors:
        .word irq_default, brk_default, nmi_default
        .word open_file, close_file, chkin, chkout, clrchn
        .word chrin, chrout, stop, getin, clall, brk_default
        .word load_file, save_file
restor: ldx #<default_vectors
        ldy #>default_vectors
        clc
vector: php
        sei
        stx vecptr
        sty vecptr+1
        ldy #31
copy_vector:
        bcs get_vector
        lda (vecptr),y
        sta irq_vec,y
        jmp next_vector
get_vector:
        lda irq_vec,y
        sta (vecptr),y
next_vector:
        dey
        bpl copy_vector
        plp
        rts

irq_service:
        jsr udtim
        jsr blink
        jsr scnkey
        jmp irq_ack

; TI is a 24-bit big-endian counter, 60 ticks/second. Wrap at midnight.
udtim:  inc jiffy+2
        bne sample_stop
        inc jiffy+1
        bne tick_day
        inc jiffy
tick_day:
        lda jiffy
        cmp #$4f
        bne sample_stop
        lda jiffy+1
        cmp #$1a
        bne sample_stop
        lda #0
        sta jiffy
        sta jiffy+1
sample_stop:
        lda #$7f
        sta cia1
        lda cia1+1
        sta stop_row
        lda #0
        sta cia1
        rts
settim: php
        sei
        sta jiffy+2
        stx jiffy+1
        sty jiffy
        plp
        rts
rdtim:  php
        sei
        lda jiffy+2
        ldx jiffy+1
        ldy jiffy
        plp
        rts
stop:   lda stop_row
        and #$80
        bne running
        sta key_count
running:
        rts

setmsg: sta messages
readst: lda status
        rts
settmo: sta timeout_mode
        rts
setlfs: sta lfn
        stx device
        sty second
        rts
setnam: sta name_len
        stx name_ptr
        sty name_ptr+1
        rts
membot: bcs get_bottom
        stx bottom
        sty bottom+1
get_bottom:
        ldx bottom
        ldy bottom+1
        rts
memtop: bcs get_top
        stx top
        sty top+1
get_top:
        ldx top
        ldy top+1
        rts
iobase: ldx #0
        ldy #$dc
        rts
screensize:
        ldx #40
        ldy #25
        rts
