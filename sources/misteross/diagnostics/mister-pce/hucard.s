; SPDX-License-Identifier: GPL-3.0-or-later
; Original HuCard diagnostic for color, stereo audio and the standard pad.
.setcpu "HuC6280"

VDC = $0000
VDC_LO = $0002
VDC_HI = $0003
VCE = $0400
VCE_ADDR = $0402
VCE_DATA = $0404
PSG = $0800
JOY = $1000
IRQ_MASK = $1402
BRAM_CONTROL = $1807
BRAM = $6000

tile_x = $20
tile_y = $21
palette = $22
directions = $23
buttons = $24

.macro vdc_write reg, value
    st0 #reg
    st1 #<(value)
    st2 #>(value)
.endmacro

.macro palette_color slot, color
    lda #<slot
    sta VCE_ADDR
    lda #>slot
    sta VCE_ADDR+1
    lda #<color
    sta VCE_DATA
    lda #>color
    sta VCE_DATA+1
.endmacro

.segment "CODE"
reset:
    sei
    csh
    cld
    lda #$ff
    tam #$01
    lda #$f8
    tam #$02
    ldx #$ff
    txs
    lda #7
    sta IRQ_MASK
    stz VCE

    ; 256 x 224, 32 x 32 background map, 8 x 8 tiles.
    vdc_write $05, $0000
    vdc_write $06, $0000
    vdc_write $07, $0000
    vdc_write $08, $0000
    vdc_write $09, $0000
    vdc_write $0a, $0202
    vdc_write $0b, $041f
    vdc_write $0c, $0f02
    vdc_write $0d, $00df
    vdc_write $0e, $0003

    palette_color $0000, $0000
    palette_color $0011, $0038
    palette_color $0021, $01c0
    palette_color $0031, $0007
    palette_color $0041, $00db
    palette_color $0051, $01ff
.ifdef TEST_BRAM
    palette_color $0061, $01f8
.endif

    ; Tiles 64 and 65 sit after the 1 Kiword background table.
    vdc_write $00, $0400
    st0 #$02
    ldx #16
blank_tile:
    st1 #0
    st2 #0
    dex
    bne blank_tile
    ldx #8
solid_first_plane:
    st1 #$ff
    st2 #0
    dex
    bne solid_first_plane
    ldx #8
solid_second_plane:
    st1 #0
    st2 #0
    dex
    bne solid_second_plane

    vdc_write $00, $0000
    st0 #$02
    stz tile_y
map_row:
    stz tile_x
map_column:
    lda tile_y
    cmp #5
    bcc background
    cmp #11
    bcs background
    lda tile_x
    cmp #4
    bcc background
    cmp #28
    bcs background
    sec
    sbc #4
    lsr
    lsr
    lsr
    inc a
    asl
    asl
    asl
    asl
    tax
    st1 #65
    stx a:VDC_HI
    bra next_tile
background:
    st1 #64
    st2 #0
next_tile:
    inc tile_x
    lda tile_x
    cmp #32
    bne map_column
    inc tile_y
    lda tile_y
    cmp #32
    bne map_row

.ifdef TEST_BRAM
    vdc_write $00, 22*32+10
    vdc_write $02, $4041
    vdc_write $00, 22*32+14
    vdc_write $02, $4041
.endif
    vdc_write $05, $0088

    stz PSG
    lda #$ff
    sta PSG+1
    sta PSG+5
    stz PSG+4
    lda #224
    sta PSG+2
    stz PSG+3
    ldx #32
wave:
    lda #5
    cpx #17
    bcc wave_sample
    lda #27
wave_sample:
    sta PSG+6
    dex
    bne wave
    lda #$9f
    sta PSG+4

poll:
    lda a:VDC
    and #$20
    beq poll
    lda #1
    sta JOY
    lda #3
    sta JOY
    lda #1
    sta JOY
    nop
    nop
    lda JOY
    sta directions
    stz JOY
    nop
    nop
    lda JOY
    sta buttons

    ldx #0
marker:
    lda #$40
    sta palette
    ldy input_group,x
    beq direction_mask
    lda buttons
    bra test_mask
direction_mask:
    lda directions
test_mask:
    and input_mask,x
    bne draw_marker
    lda #$50
    sta palette
draw_marker:
    st0 #$00
    lda marker_addr_lo,x
    sta a:VDC_LO
    lda marker_addr_hi,x
    sta a:VDC_HI
    st0 #$02
    st1 #65
    lda palette
    sta a:VDC_HI
    inx
    cpx #8
    bne marker
.ifdef TEST_BRAM
    jsr backup_markers
.endif
    bra poll

.ifdef TEST_BRAM
; Button I writes four bytes in two different BRAM sectors.
; Button II checks them. The first read after relaunch needs no new write.
backup_markers:
    lda buttons
    and #1
    bne check_read
    jsr enable_bram
    lda #$6d
    sta BRAM+$10
    lda #$b3
    sta BRAM+$11
    lda #$29
    sta BRAM+$7fe
    lda #$c5
    sta BRAM+$7ff
    stz BRAM_CONTROL
    vdc_write $00, 22*32+10
    vdc_write $02, $6041
check_read:
    lda buttons
    and #2
    bne backup_done
    jsr enable_bram
    ldx #$30
    lda BRAM+$10
    cmp #$6d
    bne report_read
    lda BRAM+$11
    cmp #$b3
    bne report_read
    lda BRAM+$7fe
    cmp #$29
    bne report_read
    lda BRAM+$7ff
    cmp #$c5
    bne report_read
    ldx #$20
report_read:
    stz BRAM_CONTROL
    vdc_write $00, 22*32+14
    st0 #$02
    st1 #65
    stx a:VDC_HI
backup_done:
    rts

enable_bram:
    lda #$f7
    tam #$08
    lda #$80
    sta BRAM_CONTROL
    rts
.endif

interrupt:
    rti

input_group:
    .byte 0, 0, 1, 1, 0, 0, 1, 1
input_mask:
    .byte 1, 8, 1, 2, 4, 2, 4, 8
marker_addr_lo:
    .lobytes 14*32+5,14*32+10,14*32+15,14*32+20,17*32+5,17*32+10,17*32+15,17*32+20
marker_addr_hi:
    .hibytes 14*32+5,14*32+10,14*32+15,14*32+20,17*32+5,17*32+10,17*32+15,17*32+20

.ifndef TEST_CD
.segment "VECTORS"
    .word interrupt, interrupt, interrupt, interrupt, reset
.endif
