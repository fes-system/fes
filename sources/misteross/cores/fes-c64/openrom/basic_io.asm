; SPDX-License-Identifier: GPL-3.0-or-later
; File statements omitted from the original PET interpreter (the CQ
; callbacks). Reuse its expression parser, including string expressions.
CQOIN:  jsr $ffc6
        jmp file_result
CQOOUT: pha
        jsr $ffc9
        bcc selected_output
        jmp file_result
selected_output:
        pla
        rts

CQOPEN: jsr GETBYT
        stx lfn
        ldx #8
        stx device
        ldx #0
        stx second
        stx name_len
        jsr parse_unit
        beq do_open
        jsr CHKCOM
        jsr filename
do_open:
        jsr $ffc0
        jmp file_result
CQCLOS: jsr GETBYT
        txa
        jmp $ffc3

parse_unit:
        jsr CHRGOT
        beq parsed
        jsr COMBYT
        stx device
        jsr CHRGOT
        beq parsed
        jsr COMBYT
        stx second
        jmp CHRGOT
parsed: rts
filename:
        jsr FRMEVL
        jsr FRESTR
        jmp $ffbd

CQVERF: lda #1
        bne request
CQLOAD: lda #0
        beq request
CQSAVE: lda #2
request:
        sta io_operation
        lda #8
        sta device
        lda #0
        sta second
        jsr CHRGOT
        bne has_name
        lda #1
        sta device
        lda #0
        sta name_len
        beq arguments_ok
has_name:
        jsr filename
        jsr parse_unit
        beq arguments_ok
        jmp SNERR
arguments_ok:
        lda io_operation
        cmp #2
        beq save_program
        lda device
        cmp #1
        beq load_start
        lda #<searching
        ldy #>searching
        jsr STROUT
load_start:
        lda io_operation
        ldx TXTTAB
        ldy TXTTAB+1
        jsr $ffd5
        bcs file_result
        lda io_operation
        bne verified
        lda origin
        cmp TXTTAB
        bne file_ok
        lda origin+1
        cmp TXTTAB+1
        bne file_ok
        ; A relocated BASIC program has new link addresses. Do not walk
        ; unrelated machine-code files, or follow links outside the load.
        stx VARTAB
        sty VARTAB+1
        lda second
        beq relocate_links
        ; An absolute binary must remain byte-identical. Directories
        ; are the one case where the drive sends placeholder links.
        ldy #0
        lda (name_ptr),y
        cmp #36
        bne start_loaded
relocate_links:
        jsr fix_links
start_loaded:
        lda CURLIN+1
        cmp #255
        beq direct_load
        jmp RUNC
direct_load:
        jsr RUNC
        jmp READY
verified:
        lda status
        and #16
        bne mismatch
        lda #<match
        ldy #>match
        jmp STROUT
save_program:
        lda #TXTTAB
        ldx VARTAB
        ldy VARTAB+1
        jsr $ffd8
file_result:
        bcc file_ok
        cmp #0
        beq interrupted_load
        cmp #3
        beq unopened
        cmp #4
        beq not_found
        cmp #5
        beq no_device
        cmp #63
        beq exists_error
        cmp #72
        beq full_error
        cmp #28
        beq protected
        cmp #8
        beq no_name
        cmp #2
        beq already_open
        lda #<io_error
        ldy #>io_error
        jmp report
file_ok:
        rts
unopened:
        lda #<closed_text
        ldy #>closed_text
        jmp report
interrupted_load:
        lda #<BRKTXT
        ldy #>BRKTXT
        jmp report
mismatch:
        lda #<verify_error
        ldy #>verify_error
        jmp report
no_name:
        lda #<need_name
        ldy #>need_name
        jmp report
not_found:
        lda status
        and #32
        beq missing_program
        lda #<load_error
        ldy #>load_error
        jmp report
missing_program:
        lda #<not_found_text
        ldy #>not_found_text
        jmp report
no_device:
        lda #<device_text
        ldy #>device_text
        jmp report
exists_error:
        lda #<exists_text
        ldy #>exists_text
        jmp report
full_error:
        lda #<full_text
        ldy #>full_text
        jmp report
protected:
        lda #<write_protect
        ldy #>write_protect
        jmp report
already_open:
        lda #<open_text
        ldy #>open_text
report: jsr STROUT
        lda auto_run
        beq no_shortcut
        lda #0
        sta key_count
        sta auto_run
no_shortcut:
        jmp basic_warm
searching:
        .byte 13,"READING DISK",13,0
match:  .byte "OK",13,0
verify_error:
        .byte "?VERIFY ERROR",0
need_name:
        .byte "?MISSING FILE NAME ERROR",0
not_found_text:
        .byte "?FILE NOT FOUND ERROR",0
device_text:
        .byte "?DEVICE NOT PRESENT ERROR",0
exists_text:
        .byte "?FILE EXISTS ERROR",0
full_text:
        .byte "?DISK FULL ERROR",0
write_protect:
        .byte "?WRITE PROTECT ERROR",0
open_text:
        .byte "?FILE OPEN ERROR",0
load_error:
        .byte "?LOAD ERROR",0
closed_text:
        .byte "?FILE NOT OPEN ERROR",0
io_error:
        .byte "?FILE ERROR",0

; D64 directory entries carry placeholder links. Rebuild them exactly
; as for PRGs, with a bound on both line length and bytes received.
fix_links:
        lda TXTTAB
        sta INDEX
        lda TXTTAB+1
        sta INDEX+1
next_link:
        ldy #1
        jsr check_end
        bcs links_done
        lda (INDEX),y
        beq links_done
        ldy #4
scan_link:
        jsr check_end
        bcs links_done
        lda (INDEX),y
        beq set_link
        iny
        bne scan_link
links_done:
        rts
set_link:
        iny
        beq links_done
        tya
        clc
        adc INDEX
        tax
        ldy #0
        sta (INDEX),y
        lda INDEX+1
        adc #0
        iny
        sta (INDEX),y
        stx INDEX
        sta INDEX+1
        jmp next_link
check_end:
        tya
        clc
        adc INDEX
        tax
        lda INDEX+1
        adc #0
        cmp VARTAB+1
        bne end_tested
        cpx VARTAB
end_tested:
        rts
