; SPDX-License-Identifier: GPL-3.0-or-later
.setcpu "65816"
.segment "CODE"
.a8
.i16

reset:
    sei
    clc
    xce
    sep #$20
    rep #$10
    ldx #$1fff
    txs
    cld
    lda #$80
    sta $2100
    stz $4200
    stz $420b
    stz $420c

    stz $2105                   ; Mode 0, BG1 uses 2-bit tiles
    stz $2107                   ; BG1 tile map at VRAM word 0
    lda #$01
    sta $210b                   ; BG1 tiles at VRAM word $1000
    lda #$01
    sta $212c
    stz $212d
    stz $2130
    stz $2131
    stz $210d
    stz $210d
    stz $210e
    stz $210e
    lda #$80
    sta $2115                   ; increment VRAM after high-byte writes

    ldx #0
    stx $2116
    ldy #1024
clear_map:
    stz $2118
    stz $2119
    dey
    bne clear_map

    ldx #$1000
    stx $2116
    ldy #8
clear_tile:
    stz $2118
    stz $2119
    dey
    bne clear_tile
    ldy #8
solid_tile:
    lda #$ff
    sta $2118
    stz $2119
    dey
    bne solid_tile

    stz $2121
    ldx #0
set_palette:
    lda palette,x
    sta $2122
    inx
    cpx #palette_end-palette
    bne set_palette

    ldx #5*32+4
band_row:
    stx $2116
    ldy #0
band_tile:
    lda #1
    sta $2118
    lda band_palettes,y
    sta $2119
    iny
    cpy #24
    bne band_tile
    rep #$20
    .a16
    txa
    clc
    adc #32
    tax
    sep #$20
    .a8
    cpx #11*32+4
    bne band_row

    stz $04                     ; write marker
    stz $05                     ; read-result marker
    lda #$01
    sta $4200                   ; automatic controller reads
    lda #$0f
    sta $2100
    jsr start_audio

next_frame:
    bit $4212
    bmi next_frame
wait_vblank:
    bit $4212
    bpl wait_vblank
wait_joy:
    lda $4212
    and #1
    bne wait_joy
    rep #$20
    .a16
    lda $4218
    sta $00
    ldx #0
button_tile:
    lda button_position,x
    sta $2116
    lda button_mask,x
    bit $00
    beq button_released
    lda #$1001                  ; palette 4 = white
    bra paint_button
button_released:
    lda #$0001                  ; palette 0 = gray
paint_button:
    sta $2118
    inx
    inx
    cpx #button_position_end-button_position
    bne button_tile
    sep #$20
    .a8

.ifdef BATTERY
    lda $01
    and #$80                    ; B reads without writing
    beq check_write
    lda #$18                    ; palette 6 blue until all bytes match
    sta $05
    lda f:$700010
    cmp #$6d
    bne check_write
    lda f:$700011
    cmp #$b3
    bne check_write
    lda f:$701ffe
    cmp #$29
    bne check_write
    lda f:$701fff
    cmp #$c5
    bne check_write
    lda #$08                    ; palette 2 green
    sta $05
check_write:
    lda $00
    and #$80                    ; A writes the signature
    beq draw_save
    lda #$6d
    sta f:$700010
    lda #$b3
    sta f:$700011
    lda #$29
    sta f:$701ffe
    lda #$c5
    sta f:$701fff
    lda #$14                    ; palette 5 yellow
    sta $04
draw_save:
    ldx #22*32+13
    stx $2116
    lda #1
    sta $2118
    lda $04
    sta $2119
    ldx #22*32+17
    stx $2116
    lda #1
    sta $2118
    lda $05
    sta $2119
.endif
    jmp next_frame

; The SPC IPL copies a small program, sample directory and looping BRR
; sample into audio RAM, then enters the program at $0200.
start_audio:
    ldy #$ffff
wait_ipl:
    lda $2140
    cmp #$aa
    bne wait_ipl_tick
    lda $2141
    cmp #$bb
    beq upload_audio
wait_ipl_tick:
    dey
    bne wait_ipl
    rts
upload_audio:
    ldx #$0200
    stx $2142
    lda #1
    sta $2141
    lda #$cc
    sta $2140
    ldy #$ffff
wait_start:
    cmp $2140
    beq send_audio
    dey
    bne wait_start
    rts
send_audio:
    ldx #0
audio_byte:
    lda spc_program,x
    sta $2141
    txa
    sta $2140
    ldy #$ffff
wait_byte:
    cmp $2140
    beq byte_sent
    dey
    bne wait_byte
    rts
byte_sent:
    inx
    cpx #spc_end-spc_program
    bne audio_byte
    ldy #$0200
    sty $2142
    stz $2141
    txa
    inc a
    sta $2140
    rts

palette:
    .word $0802,$294a,0,0       ; dark backdrop and neutral gray
    .word 0,$001f,0,0
    .word 0,$03e0,0,0
    .word 0,$7c00,0,0
    .word 0,$7fff,0,0
    .word 0,$03ff,0,0
    .word 0,$7c00,0,0
palette_end:

band_palettes:
    .repeat 8
        .byte $04
    .endrepeat
    .repeat 8
        .byte $08
    .endrepeat
    .repeat 8
        .byte $0c
    .endrepeat

; Up, Left, A, B, X, L / Down, Right, Select, Start, Y, R.
button_position:
    .word 14*32+5, 14*32+9, 14*32+13, 14*32+17, 14*32+21, 14*32+25
    .word 17*32+5, 17*32+9, 17*32+13, 17*32+17, 17*32+21, 17*32+25
button_position_end:
button_mask:
    .word $0800,$0200,$0080,$8000,$0040,$0020
    .word $0400,$0100,$2000,$1000,$4000,$0010

.macro dsp reg, val
    .byte $8f, reg, $f2        ; MOV $F2, #register
    .byte $8f, val, $f3        ; MOV $F3, #value
.endmacro

spc_program:
    dsp $6c, $20                ; disable echo, release DSP reset and mute
    dsp $0c, $6c                ; main left volume
    dsp $1c, $6c                ; main right volume
    dsp $5d, $02                ; directory in page $02
    dsp $00, $6c                ; voice left volume
    dsp $01, $6c                ; voice right volume
    dsp $02, $00                ; pitch $0400 gives a 500 Hz repeating wave
    dsp $03, $04
    dsp $04, $30                ; entry $30 in the directory is at $02c0
    dsp $05, $00                ; direct GAIN
    dsp $07, $70
    dsp $5c, $00
    dsp $4c, $01
    .byte $2f,$fe                ; BRA to itself
    .res $c0-(*-spc_program),0
    .word $02c4,$02c4           ; start and loop addresses
    .byte $a3,$03,$67,$77,$63,$0d,$a8,$88,$ad
spc_end:

.segment "HEADER"
.ifdef BATTERY
    .byte "FES LOROM SRAM       "
    .byte $20,$02,$05,$03,$01,$00,$00
.else
    .byte "FES LOROM DIAGNOSTIC "
    .byte $20,$00,$05,$00,$01,$00,$00
.endif
    .word $ffff,$0000            ; filled by the ROM builder
    .word 0,0,reset,reset,reset,reset,0,reset
    .word 0,0,reset,reset,reset,reset,reset,reset
