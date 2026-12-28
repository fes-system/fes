; SPDX-License-Identifier: GPL-3.0-or-later
; Native 1541 sector reader. No host sector calls. The disk electronics
; deliver a sync signal on PB7 and byte strobes on the CPU's SO pin.
motor_off:
        lda phase
        and #3
        sta disk
        rts

; cylinder is one-based. Refuse impossible links instead of seeking past
; the end of the image. Select the GCR bit clock appropriate to the track.
read_block:
        lda #2
        sta retries
retry:
        ldx cylinder
        beq bad_link
        cpx #36
        bcs bad_link
        lda #0
        ldy #17
        cpx #31
        bcs seek
        lda #32
        iny
        cpx #25
        bcs seek
        lda #64
        iny
        cpx #18
        bcs seek
        lda #96
        ldy #21
seek:   cpy sector
        beq bad_link
        bcc bad_link
        ora #12
        sta density
        txa
        asl
        tax
        jsr set_head
seek_step:
        cpx head
        beq spin
        bcc inward
        inc phase
        inc head
        bne moved
inward: dec phase
        dec head
moved:  jsr set_head
        ldy #0
settle: dey
        bne settle
        jmp seek_step
bad_link:
        lda #66
        sec
        rts
set_head:
        lda phase
        and #3
        ora density
        sta disk
        rts

spin:   lda #8
        sta timeout
        jsr arm_timer
scan:   jsr wait_sync
        ldx #0
        ldy #0
header_read:
        bvs header_read_byte
        dey
        bne header_read
        jmp no_strobe
header_read_byte:
        clv
        lda disk+1
        sta header,x
        ldy #0
        inx
        cpx #10
        bne header_read
        ; Header is 08, XOR, sector, track, ID2, ID1, 0f, 0f.
        ; Decode just the address within the nine byte gap. Validate the
        ; checksum after the following data block has been captured.
        lda header
        cmp #$52
        bne scan
        lda header+2
        and #15
        asl
        bit header+3
        bpl sec_low
        ora #1
sec_low:
        tax
        lda gcr,x
        asl
        asl
        asl
        asl
        sta hi
        lda header+3
        lsr
        lsr
        and #31
        tax
        lda gcr,x
        ora hi
        cmp sector
        bne scan
        lda header+3
        and #3
        sta hi
        lda header+4
        asl
        rol hi
        asl
        rol hi
        asl
        rol hi
        ldx hi
        lda gcr,x
        asl
        asl
        asl
        asl
        sta hi
        lda header+4
        and #31
        tax
        lda gcr,x
        ora hi
        cmp cylinder
        beq address_ok
        ; A 1541 without a track-zero sensor may wake on a different
        ; track. Use the actual header and step relative to that phase.
        cmp #36
        bcs scan
        cmp #0
        bne located
        jmp scan
located:
        dec retries
        bne realign
        jmp header_error
realign:
        asl
        sta head
        jmp retry
address_ok:
        jsr wait_sync
        ldx #0
        ldy #0
capture:
        bvs capture_byte
        dey
        bne capture
        jmp no_strobe
capture_byte:
        clv
        lda disk+1
        sta raw,x
        ldy #0
        inx
        bne capture
tail:
        bvs tail_byte
        dey
        bne tail
        jmp no_strobe
tail_byte:
        clv
        lda disk+1
        sta raw+256,x
        ldy #0
        inx
        cpx #69
        bne tail
        jmp decode

arm_timer:
        lda #255
        sta bus+4
        sta bus+5
        rts
wait_sync:
        bit disk
        bpl in_sync
        lda bus+13
        and #64
        beq wait_sync
        dec timeout
        beq no_disk
        jsr arm_timer
        jmp wait_sync
no_disk:
        pla                     ; discard return into the capture loop
        pla
no_strobe:
        lda #74
        sec
        rts
in_sync:
        ; A live eject may leave us without sync edges or SO strobes.
        ; Limit both waits without touching V while looking for a byte.
        ldy #0
sync_end:
        bit disk
        bmi sync_done
        dey
        bne sync_end
        jmp no_disk
sync_done:
        clv
        rts

; Expand two GCR symbols per byte in place. The source cursor always
; leads the destination, since each group of five bytes yields four.
gcr:
        .byte 255,255,255,255,255,255,255,255,255,8,0,1,255,12,4,5
        .byte 255,255,2,3,255,15,6,7,255,9,10,11,255,13,14,255
decode: lda #0
        sta gcr_error
        ; A write splices only after this exact GCR header has passed
        ; a complete read and the same ten bytes have rotated back.
        ldx #9
remember_header:
        lda header,x
        sta match_header,x
        dex
        bpl remember_header
        lda #<header
        ldy #>header
        ldx #8
        jsr unpack
        lda header
        cmp #8
        bne header_error
        lda header+1
        eor header+2
        eor header+3
        eor header+4
        eor header+5
        bne header_error
        lda #<raw
        ldy #>raw
        ldx #0
        jsr unpack
        ldx #4
        jsr unpack_more
        lda raw
        cmp #7
        bne data_error
        lda gcr_error
        bne data_error
        lda raw+257
        ldx #0
checksum:
        eor block,x
        inx
        bne checksum
        cmp #0
        bne data_error
        clc
        rts
header_error:
        lda #27
        sec
        rts
data_error:
        lda #23
        sec
        rts

unpack: sta blockptr
        sta outptr
        sty blockptr+1
        sty outptr+1
        ldy #0
        sty bits
unpack_more:
        stx symbols
unpack_byte:
        jsr nibble
        asl
        asl
        asl
        asl
        sta hi
        jsr nibble
        ora hi
        sta (outptr),y
        inc outptr
        bne inc_done
        inc outptr+1
inc_done:
        dec symbols
        bne unpack_byte
        rts
nibble: lda #0
        ldx #5
next_bit:
        dec bits
        bpl shift
        pha
        lda (blockptr),y
        sta stream
        inc blockptr
        bne available
        inc blockptr+1
available:
        lda #7
        sta bits
        pla
shift:  asl stream
        rol
        dex
        bne next_bit
        tax
        lda gcr,x
        bpl valid
        sta gcr_error
valid:  rts
