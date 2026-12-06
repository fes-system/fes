; SPDX-License-Identifier: GPL-3.0-or-later
.setcpu "6502"

PPUCTRL   = $2000
PPUMASK   = $2001
PPUSTATUS = $2002
PPUSCROLL = $2005
PPUADDR   = $2006
PPUDATA   = $2007
BUTTONS   = $00
WRITE_TILE = $01
READ_TILE  = $02

.segment "CODE"
reset:
    sei
    cld
    ldx #$ff
    txs
    inx
    stx PPUCTRL
    stx PPUMASK
    stx $4010
    stx WRITE_TILE
    stx READ_TILE
    lda #$40
    sta $4017                   ; disable APU frame interrupts
    bit PPUSTATUS
    jsr vblank
    jsr vblank

.ifdef BATTERY
    lda #$80
    sta $8000                   ; MMC1 serial reset, high PRG bank fixed
    lda #0
    .repeat 5
        sta $e000               ; bank zero, PRG RAM enabled
    .endrepeat
.endif

    lda #$20
    sta PPUADDR
    lda #0
    sta PPUADDR
    ldx #4
    ldy #0
clear_page:
    sta PPUDATA
    iny
    bne clear_page
    dex
    bne clear_page

    lda #$3f
    sta PPUADDR
    lda #0
    sta PPUADDR
    ldx #0
set_palette:
    lda palette,x
    sta PPUDATA
    inx
    cpx #16
    bne set_palette

    ldx #0
band_row:
    lda band_addresses+1,x
    sta PPUADDR
    lda band_addresses,x
    sta PPUADDR
    ldy #0
band_column:
    lda band_tiles,y
    sta PPUDATA
    iny
    cpy #24
    bne band_column
    inx
    inx
    cpx #12
    bne band_row

    ; The attribute table supplies gray and white palettes for the pads.
    lda #$23
    sta PPUADDR
    lda #$d8
    sta PPUADDR
    lda #$55
    ldx #16
pad_attributes:
    sta PPUDATA
    dex
    bne pad_attributes

.ifdef BATTERY
    lda #$23
    sta PPUADDR
    lda #$eb
    sta PPUADDR
    lda #$aa
    sta PPUDATA                 ; write marker palette
    lda #$ff
    sta PPUDATA                 ; read marker palette
.endif

    lda #1
    sta $4015
    lda #$bf                    ; pulse 1, 50% duty, constant volume
    sta $4000
    lda #$df                    ; timer 223 gives about 500 Hz at NTSC clock
    sta $4002
    lda #0
    sta $4003

    jsr vblank
    jsr scroll_zero
    lda #$0a
    sta PPUMASK
next:
    lda #1
    sta $4016
    lsr a
    sta $4016
    sta BUTTONS
    ldx #8
read_pad:
    lda $4016
    lsr a
    ror BUTTONS
    dex
    bne read_pad

.ifdef BATTERY
    lda BUTTONS
    and #2                      ; B reads only
    beq check_write
    lda #2                      ; blue until all four bytes match
    sta READ_TILE
    lda $6010
    cmp #$6d
    bne check_write
    lda $6011
    cmp #$b3
    bne check_write
    lda $7ffe
    cmp #$29
    bne check_write
    lda $7fff
    cmp #$c5
    bne check_write
    lda #3                      ; green if the signature matched
    sta READ_TILE
check_write:
    lda BUTTONS
    and #1                      ; A writes
    beq update
    lda #$6d
    sta $6010
    lda #$b3
    sta $6011
    lda #$29
    sta $7ffe
    lda #$c5
    sta $7fff
    lda #2                      ; yellow write marker
    sta WRITE_TILE
update:
.endif

    jsr vblank
    ldx #0
paint_pad:
    lda button_addresses+1,x
    sta PPUADDR
    lda button_addresses,x
    sta PPUADDR
    lsr BUTTONS
    lda #1
    bcc released
    lda #2
released:
    sta PPUDATA
    inx
    inx
    cpx #16
    bne paint_pad

.ifdef BATTERY
    lda #$22
    sta PPUADDR
    lda #$cd                    ; row 22, column 13
    sta PPUADDR
    lda WRITE_TILE
    bne write_visible
    lda #1
write_visible:
    sta PPUDATA
    lda #$22
    sta PPUADDR
    lda #$d1                    ; row 22, column 17
    sta PPUADDR
    lda READ_TILE
    bne read_visible
    lda #1
read_visible:
    sta PPUDATA
.endif
    jsr scroll_zero
    jmp next

vblank:
    bit PPUSTATUS
    bpl vblank
    rts

scroll_zero:
    lda #0
    sta PPUSCROLL
    sta PPUSCROLL
    rts

interrupt:
    rti

palette:
    .byte $0f,$16,$2a,$12
    .byte $0f,$00,$30,$12
    .byte $0f,$00,$28,$2a
    .byte $0f,$00,$12,$2a

band_addresses:
    .repeat 6, I
        .word $2000+(5+I)*32+4
    .endrepeat
band_tiles:
    .repeat 8
        .byte 1
    .endrepeat
    .repeat 8
        .byte 2
    .endrepeat
    .repeat 8
        .byte 3
    .endrepeat
; Serial NES controller order A, B, Select, Start, Up, Down, Left, Right.
button_addresses:
    .word $2000+14*32+15, $2000+14*32+20, $2000+17*32+15, $2000+17*32+20
    .word $2000+14*32+5, $2000+17*32+5, $2000+14*32+10, $2000+17*32+10

.segment "VECTORS"
    .word interrupt, reset, interrupt
