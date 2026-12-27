; SPDX-License-Identifier: GPL-3.0-or-later
; One sequential writer uses pages 5 and 6 for its data and a private
; BAM. Receive holds DATA low across disk access. EOI can terminate a
; single PRINT# so only CLOSE publishes the complete file.
accept_byte:
        lda state,x
        cmp #creating
        beq file_data
        cmp #direct
        bne reject_data
        lda tracks,x
        sta dest+1
        lda #0
        sta dest
        ldy positions,x
        lda serial_byte
        sta (dest),y
        inc positions,x
        rts
reject_data:
        lda error
        bne data_return
        lda #61
        sta error
data_return:
        rts
file_data:
        lda write_failed
        bne data_return
        ldy write_pos
        bne append_byte
        ; Only allocate another block when we have its first byte.
        ; An exact 254-byte payload ends with 00 ff, not an empty block.
        jsr allocate
        bcs failed_data
        lda next_track
        sta output
        lda next_sector
        sta output+1
        jsr flush_block
        bcs failed_data
        jsr start_block
        ldy #2
append_byte:
        lda serial_byte
        sta output,y
        inc write_pos
        rts
failed_data:
        sta write_failed
        sta error
        rts
remember_id:
        lda header+4
        sta write_id
        lda header+5
        sta write_id+1
        rts

prepare_write:
        jsr prepare
        bcc prepared_write
        sta error
        ldx channel
        lda #closed
        sta state,x
        rts
prepared_write:
        lda channel
        sta writer
        lda next_track
        sta first_track
        lda next_sector
        sta first_sector
start_block:
        lda next_track
        sta save_track
        lda next_sector
        sta save_sector
        inc blocks_used
        bne clear_output
        inc blocks_used+1
clear_output:
        lda #2
        sta write_pos
        lda #0
        tay
clear_page:
        sta output,y
        iny
        bne clear_page
        rts

prepare:
        ldy #15
check_name:
        lda (name),y
        cmp #42
        beq bad_name
        cmp #63
        beq bad_name
        dey
        bpl check_name
        lda file_type,x
        bne has_type
        lda #2
        cpx #1
        beq type_ready
        lda #1
type_ready:
        sta file_type,x
has_type:
        jsr reserve_pages
        bcs prepare_end
        jsr find_slot
        bcs prepare_end
        jsr validate_old
        bcs prepare_end
        lda #17
        sta target_track
        jmp allocate
prepare_end:
        rts
reserve_pages:
        ; Do not steal a direct buffer that is still in use.
        lda disk
        and #16
        bne writable_disk
        jmp read_only
writable_disk:
        ldx #14
check_direct:
        lda state,x
        cmp #direct
        beq no_pages
        dex
        bpl check_direct
        jmp load_bam
bad_name:
        lda #33
        sec
        rts
no_pages:
        lda #70
        sec
        rts
load_bam:
        lda #0
        sta sector
        sta write_failed
        sta blocks_used
        sta blocks_used+1
        sta old_track
        sta save_dir
        sta extend_dir
        lda #18
        sta cylinder
        jsr read_block
        bcs prepare_end
        jsr remember_id
        jsr check_medium
        bcs prepare_end
        lda block
        cmp #18
        bne bad_bam
        lda block+1
        cmp #1
        bne bad_bam
        lda block+2
        cmp #65
        bne bad_bam
        lda block+162
        cmp write_id+1
        bne bad_bam
        lda block+163
        cmp write_id
        bne bad_bam
        ldy #0
copy_bam:
        lda block,y
        sta bam,y
        iny
        bne copy_bam
        ; Every per-track counter must match the in-range free bits.
        ; Sectors 18/0 and 18/1 must be reserved.
        lda bam+73
        and #3
        bne bad_bam
        lda #35
validate_track:
        sta target_track
        jsr track_limit
        lda #0
        sta file_blocks
        ldy #0
validate_map:
        lda target_track
        jsr map_bit
        beq allocated
        inc file_blocks
allocated:
        iny
        cpy write_limit
        bne validate_map
        ldx write_bit
        lda bam,x
        cmp file_blocks
        bne bad_bam
        lda target_track
        sec
        sbc #1
        bne validate_track
        clc
        rts
bad_bam:
        lda #71
        sec
        rts

; A=track, Y=sector. X indexes its byte, Z means allocated.
map_bit:
        asl
        asl
        sta write_bit
        tya
        and #7
        tax
        lda bit_table,x
        sta write_mask
        tya
        lsr
        lsr
        lsr
        sec
        adc write_bit
        tax
        lda bam,x
        and write_mask
        rts
take_bit:
        lda bam,x
        eor write_mask
        sta bam,x
        ldx write_bit
        dec bam,x
        rts
track_limit:
        ldy #17
        cmp #31
        bcs have_limit
        iny
        cmp #25
        bcs have_limit
        iny
        cmp #18
        bcs have_limit
        ldy #21
have_limit:
        sty write_limit
        rts

; Use whole tracks from 17 down to 1, then 19 through 35. Never put
; file data on the directory track.
allocate:
        lda target_track
        jsr track_limit
        ldy #0
alloc_sector:
        lda target_track
        jsr map_bit
        bne take_sector
        iny
        cpy write_limit
        bne alloc_sector
        lda target_track
        cmp #19
        bcs upper_tracks
        dec target_track
        bne allocate
        lda #19
        sta target_track
        bne allocate
upper_tracks:
        inc target_track
        lda target_track
        cmp #36
        bcc allocate
full_disk:
        lda #72
        sec
        rts
take_sector:
        sty next_sector
        lda target_track
        sta next_track
        jsr take_bit
        clc
        rts

; Find an empty slot, but check *all* directory blocks for a duplicate.
; Never follow a directory pointer off track 18 or round a loop.
find_slot:
        jsr clear_seen
        lda #1
        sta sector
dir_search:
        lda sector
        beq broken_dir
        cmp #19
        bcs broken_dir
        tay
        lda #18
        sta cylinder
        jsr map_bit
        bne broken_dir
        ldx sector
        lda visited,x
        bne broken_dir
        inc visited,x
        jsr read_same
        bcc dir_received
        rts
broken_dir:
        jmp bad_bam
dir_received:
        lda #2
        sta slot
dir_scan:
        ldx slot
        lda block,x
        bne used_slot
        lda save_dir
        bne next_slot
        jsr remember_slot
        jmp next_slot
used_slot:
        ; A stale free bit must not let us reuse a listed file's head.
        lda block+1,x
        beq broken_dir
        cmp #36
        bcs broken_dir
        jsr track_limit
        ldy block+2,x
        cpy write_limit
        bcs broken_dir
        jsr map_bit
        bne broken_dir
        jsr entry_matches
        bcc next_slot
        lda mode_replace
        beq already_exists
        lda old_track
        bne already_exists
        ldx slot
        lda block,x
        eor #$80
        ldy channel
        cpy #15
        beq modifying
        cmp file_type,y
        bne incompatible
        beq check_old
modifying:
        cmp #1
        bcc incompatible
        cmp #4
        bcs incompatible
check_old:
        lda block+1,x
        beq invalid_directory
        sta old_track
        lda block+2,x
        sta old_sector
        lda block+28,x
        sta old_blocks
        lda block+29,x
        sta old_blocks+1
        jsr remember_slot
next_slot:
        lda slot
        clc
        adc #32
        sta slot
        bcc dir_scan
        lda block
        beq last_dir
        cmp #18
        bne invalid_directory
        lda block+1
        sta sector
        jmp dir_search
incompatible:
        lda #64
        sec
        rts
already_exists:
        lda #63
        sec
        rts
invalid_directory:
        jmp bad_bam
last_dir:
        lda channel
        cmp #15
        beq slot_ok
        lda save_dir
        bne slot_ok
        lda sector
        sta dir_tail
        ldy #2
find_extension:
        lda #18
        jsr map_bit
        bne extend
        iny
        cpy #19
        bne find_extension
        jmp full_disk
extend:
        jsr take_bit
        sty save_dir
        inc extend_dir
        lda #2
        sta save_slot
slot_ok:
        clc
        rts
remember_slot:
        lda sector
        sta save_dir
        lda slot
        sta save_slot
        rts
entry_matches:
        ldx slot
        ldy #0
compare_name:
        lda block+3,x
        cmp (name),y
        bne not_same
        inx
        iny
        cpy #16
        bne compare_name
        sec
        rts
not_same:
        clc
        rts
read_same:
        jsr read_block
        bcs same_return
        jmp check_medium
same_return:
        rts

flush_block:
        lda save_track
        sta cylinder
        lda save_sector
        sta sector
flush_page:
        lda #>output
        jmp write_sector
flush_bam:
        lda #18
        sta cylinder
        lda #0
        sta sector
        lda #>bam
        jmp write_sector
get_directory:
        lda #18
        sta cylinder
        jsr read_same
        bcs same_return
        ldy #0
copy_directory:
        lda block,y
        sta output,y
        iny
        bne copy_directory
        clc
        rts

finish_write:
        lda write_failed
        bne write_finished
        jsr commit_file
        bcs write_finished
        lda #0
write_finished:
        sta error
        lda #0
        sta writer
        sta reply_len
        rts

; Commit order matters. Until all data blocks verify, the old directory
; and BAM remain untouched. Reserve the new chain before publishing its
; name. Reclaim a replaced chain only after the new entry reads back.
commit_file:
        lda #0
        sta output
        lda write_pos
        sec
        sbc #1
        sta output+1
        jsr flush_block
        bcs commit_return
        jsr flush_bam
        bcs commit_return
        ldx writer
        jsr name_address
        lda save_dir
        sta sector
        lda extend_dir
        beq update_page
        jsr clear_output
        lda #255
        sta output+1
        bne fill_slot
update_page:
        jsr get_directory
        bcs commit_return
fill_slot:
        ldx save_slot
        lda #0
        ldy #30
clear_record:
        sta output,x
        inx
        dey
        bne clear_record
        ldx save_slot
        ldy writer
        lda file_type,y
        ora #$80
        sta output,x
        lda first_track
        sta output+1,x
        lda first_sector
        sta output+2,x
        lda blocks_used
        sta output+28,x
        lda blocks_used+1
        sta output+29,x
        ldy #0
copy_filename:
        lda (name),y
        sta output+3,x
        inx
        iny
        cpy #16
        bne copy_filename
        jsr flush_page
        bcs commit_return
        lda extend_dir
        beq release_old
        lda dir_tail
        sta sector
        jsr get_directory
        bcs commit_return
        lda #18
        sta output
        lda save_dir
        sta output+1
        jmp flush_page
commit_return:
        rts
release_old:
        lda old_track
        beq released
        ldx #140
release_row:
        lda bam,x
        clc
        adc retire_map,x
        sta bam,x
        ldy #3
release_mask:
        inx
        lda bam,x
        ora retire_map,x
        sta bam,x
        dey
        bne release_mask
        txa
        sec
        sbc #7
        tax
        bne release_row
        jmp flush_bam
released:
        clc
        rts

; Refuse a damaged replacement before writing any data. Build a separate
; map of the original chain so it cannot be reused until after publication.
validate_old:
        lda old_track
        beq released
        sta cylinder
        lda old_sector
        sta sector
        ldx #143
        lda #0
clear_retired:
        sta retire_map,x
        dex
        cpx #3
        bne clear_retired
check_chain:
        lda cylinder
        cmp #18
        beq release_error
        jsr read_same
        bcs chain_end
        ldy sector
        lda cylinder
        jsr map_bit
        bne release_error
        lda retire_map,x
        and write_mask
        bne release_error
        lda retire_map,x
        ora write_mask
        sta retire_map,x
        ldx write_bit
        inc retire_map,x
        lda old_blocks
        bne decrement
        lda old_blocks+1
        beq release_error
        dec old_blocks+1
decrement:
        dec old_blocks
        lda block+1
        sta sector
        lda block
        sta cylinder
        bne check_chain
        lda old_blocks
        ora old_blocks+1
        bne release_error
        lda sector
        beq release_error
        clc
chain_end:
        rts
release_error:
        jmp bad_bam

; S:NAME and R:NEW=OLD operate on one exact, closed, unlocked name.
; Reject patterns and lists, including an empty target.
modify_file:
        jsr modify_entry
        bcc modified
        sta error
modified:
        rts
modify_entry:
        ldx #15
        jsr name_address
        ldx length
        lda rx-1,x
        cmp #13
        bne prefix
        dec length
prefix: ldx #1
        lda rx,x
        cmp #48
        bne colon
        inx
colon:  lda rx,x
        cmp #58
        bne malformed
        inx
        stx rename_from
        jsr command_name
        bcs modify_end
        lda rx
        cmp #82
        beq rename
        cpx length
        bne malformed
        jsr reserve_pages
        bcs modify_end
        jmp scratch
rename:
        cpx length
        bcs malformed
        inx
        stx offset
        jsr reserve_pages
        bcs modify_end
        ; Refuse a collision before looking up the source.
        lda #0
        sta mode_replace
        jsr find_slot
        bcs modify_end
        ldx offset
        jsr command_name
        bcs modify_end
        cpx length
        bne malformed
        jsr existing_file
        bcs modify_end
        ldx rename_from
        jsr command_name
        bcs modify_end
        ldx save_slot
        ldy #0
rename_byte:
        lda (name),y
        sta output+3,x
        inx
        iny
        cpy #16
        bne rename_byte
        jmp flush_page
malformed:
        jmp bad_name
modify_end:
        rts
scratch:
        jsr existing_file
        bcs modify_end
        ldx save_slot
        lda #0
        sta output,x
        jsr flush_page
        bcs modify_end
        jsr release_old
        bcs modify_end
        lda #1
        sta error
        clc
        rts
existing_file:
        lda #1
        sta mode_replace
        jsr find_slot
        bcs modify_end
        lda old_track
        bne found_old
        lda #62
        sec
        rts
found_old:
        jsr validate_old
        bcs modify_end
        lda save_dir
        sta sector
        jmp get_directory
command_name:
        ldy #0
command_char:
        cpx length
        bcs end_name_arg
        lda rx,x
        cmp #61
        beq end_name_arg
        cmp #42
        beq malformed
        cmp #63
        beq malformed
        cmp #44
        beq malformed
        cpy #16
        bcs malformed
        sta (name),y
        inx
        iny
        bne command_char
end_name_arg:
        cpy #0
        beq malformed
pad_arg:
        cpy #16
        beq arg_ready
        lda #160
        sta (name),y
        iny
        bne pad_arg
arg_ready:
        clc
        rts
