; SPDX-License-Identifier: GPL-3.0-or-later
; The two sides of an OPEN may be many seconds apart. Remember the name
; on LISTEN. LOAD looks it up on TALK while it holds CLK low. Other opens
; finish on UNLISTEN so channel 15 can report a missing file immediately.
; A fresh OPEN never reuses a previous disk's block across a live swap.
closed = 0
named = 1
reading = 2
finished = 3
direct = 4
listing = 5
raw_directory = 6
creating = 7

dos_init:
        ldx #15
        lda #0
clear_slots:
        sta state,x
        dex
        bpl clear_slots
        stx owner
        sta reply_len
        sta pending_read
        sta lookup_channel
        sta writer
        sta write_pending
        rts
dos_close:
        ldx channel
        cpx #15
        bne close_file_channel
        ; Closing the command channel closes every file. The writer
        ; owns the pending block and BAM until finish_write returns.
        lda writer
        beq dos_init
        jsr finish_write
        jmp dos_init
close_file_channel:
        lda state,x
        cmp #creating
        bne close_slot
        jsr finish_write
        ldx channel
close_slot:
        lda #closed
        sta state,x
        rts
dos_listen:
        ldx channel
        cpx #15
        bne file_open
        jmp command
file_open:
        lda writer
        beq open_idle
        lda #70
        sta error
        rts
open_idle:
        lda #0
        sta error
        sta reply_len
        sta write_mode
        sta mode_replace
        sta positions,x
        sta state,x
        lda #255
        sta owner
        lda rx
        cmp #35
        beq buffer
        cpx #1
        bne parse_name
        inc write_mode
        bne parse_name
buffer: jmp buffer_open

parse_name:
        jsr name_address
        lda #0
        sta file_type,x
        sta dir_mode
        lda #named
        sta state,x
        lda rx
        cmp #64
        bne check_directory
        inc mode_replace
check_directory:
        cmp #36
        bne check_prefix
        lda #raw_directory
        cpx #0
        bne dir_kind
        stx dir_len
        lda #listing
dir_kind:
        sta state,x
        inc dir_mode
check_prefix:
        ldy #0
test_prefix:
        lda rx,y
        cmp #58
        beq after_colon
        iny
        cpy length
        bcc test_prefix
        ldy #0
        lda dir_mode
        beq save_name
        ldy length
        bne save_name
after_colon:
        iny
save_name:
        tya
        tax
        ldy #0
copy_name:
        cpx length
        bcs pad_name
        lda rx,x
        cmp #44
        beq suffix
        cpy #16
        bcs name_too_long
        sta (name),y
        inx
        iny
        bne copy_name
suffix: inx
        cpx length
        bcs pad_name
        lda rx,x
        cmp #87
        beq writing_name
        cmp #65
        beq unsupported_mode
        cmp #83
        beq sequential
        cmp #80
        beq program
        cmp #85
        bne suffix
        lda #3
        bne save_type
sequential:
        lda #1
        bne save_type
program:
        lda #2
save_type:
        stx offset
        ldx channel
        sta file_type,x
        ldx offset
        jmp suffix
writing_name:
        inc write_mode
        bne suffix
unsupported_mode:
        lda #64
        bne reject_name
name_too_long:
        lda #33
reject_name:
        sta error
        ldx channel
        lda #closed
        sta state,x
        rts
pad_name:
        cpy #0
        bne padding
        lda #42
        sta (name),y
        iny
padding:
        cpy #16
        beq name_complete
        lda #160
        sta (name),y
        iny
        bne padding
name_complete:
        ldx channel
        lda write_mode
        beq read_name
        cpx #0
        beq unsupported_mode
        lda state,x
        cmp #named
        bne unsupported_mode
        lda #creating
        sta state,x
        stx lookup_channel
        rts
read_name:
        cpx #0
        beq no_lookup
        lda state,x
        cmp #named
        bne no_lookup
        stx lookup_channel
no_lookup:
        rts
pending_open:
        ldx lookup_channel
        beq no_lookup
        lda #0
        sta lookup_channel
        stx channel
        jsr name_address
        lda state,x
        cmp #creating
        bne lookup_read
        jmp prepare_write
lookup_read:
        lda #closed
        sta state,x
        jmp find
name_address:
        txa
        asl
        asl
        asl
        asl
        sta name
        lda #>names
        sta name+1
        rts

dos_talk:
        ldx channel
        cpx #15
        bne talk_file
        jmp command_reply
talk_file:
        lda writer
        beq allow_read
        lda #70
        jmp talk_error
allow_read:
        jsr name_address
        lda state,x
        cmp #named
        beq find
        cmp #listing
        bne not_listing
        jmp directory
not_listing:
        cmp #raw_directory
        beq raw_dir
        cmp #reading
        beq resume
        cmp #direct
        bne unavailable
        jmp send_buffer
unavailable:
        lda error
        bne refused
        lda #61
refused:
        jmp talk_error

raw_dir:
        lda #18
        sta tracks,x
        lda #0
        sta sectors,x
        beq begin_file
find:   jsr first_directory
search:
        jsr dir_next
        bcs lost
        jsr matches
        bcc search
        ldx channel
        ldy #1
        lda (entry),y
        beq lost
        sta tracks,x
        iny
        lda (entry),y
        sta sectors,x
        lda tracks,x
        sta last_track
        lda sectors,x
        sta last_sector
begin_file:
        lda #reading
        sta state,x
        lda #2
        sta positions,x
        jsr clear_seen
        lda addressed
        beq prepared
        jmp read_next
prepared:
        rts
lost:   lda #62
        jmp talk_error

resume: cpx owner
        beq stream_file
        jsr clear_seen
read_next:
        ldx channel
        lda tracks,x
        sta cylinder
        lda sectors,x
        sta sector
        jsr checked_block
        ldx channel
        stx owner
stream_file:
        ldy positions,x
        lda block
        bne stream_full
        cpy block+1
        beq last_byte
        bcs broken
stream_tail:
        lda block,y
        jsr send_more
        iny
        tya
        sta positions,x
        cpy block+1
        bcc stream_tail
last_byte:
        lda block,y
        jsr send_last
        lda #finished
        sta state,x
        jmp talk_end
stream_full:
        lda block,y
        jsr send_more
        iny
        tya
        sta positions,x
        bne stream_full
        lda block
        sta tracks,x
        lda block+1
        sta sectors,x
        lda #2
        sta positions,x
        jmp read_next
broken: lda #66
        jmp talk_error

; Up to 21 sectors on each of 35 tracks. Mark each sector to bound
; malformed chains. A link pointing back to itself must not hang LOAD.
clear_seen:
        ldx #104
        lda #0
clear_bitset:
        sta visited,x
        dex
        bpl clear_bitset
        stx owner
        rts
checked_block:
        lda cylinder
        beq broken
        cmp #36
        bcs broken
        lda sector
        cmp #21
        bcs broken
        and #7
        tax
        lda bit_table,x
        sta mask
        lda sector
        lsr
        lsr
        lsr
        clc
        adc cylinder
        adc cylinder
        adc cylinder
        tax
        lda visited-3,x
        and mask
        bne broken
        lda visited-3,x
        ora mask
        sta visited-3,x
        jsr read_block
        bcc sector_ok
        jmp talk_error
sector_ok:
        rts
bit_table:
        .byte 1,2,4,8,16,32,64,128

first_directory:
        jsr clear_seen
        lda #18
        sta dir_track
        lda #1
        sta dir_sector
        lda #0
        sta slot
        rts
dir_next:
        lda slot
        bne entry_ready
        lda dir_track
        beq no_more
        sta cylinder
        lda dir_sector
        sta sector
        jsr checked_block
        lda block
        sta dir_track
        lda block+1
        sta dir_sector
entry_ready:
        lda slot
        clc
        adc #<block+2
        sta entry
        lda #>block
        sta entry+1
        lda slot
        clc
        adc #32
        sta slot
        ldy #0
        lda (entry),y
        and #7
        beq dir_next
        sta type
        clc
        rts
no_more:
        sec
        rts

; C set on match. The name is padded with shifted spaces, just like
; directory entries. * accepts the remaining suffix, ? one non-pad byte.
matches:
        ldx channel
        lda file_type,x
        bne type_test
        lda state,x
        cmp #listing
        beq name_test
        cpx #0
        bne name_test
        lda #2
type_test:
        cmp type
        bne miss
name_test:
        ldy #0
match_one:
        lda (name),y
        cmp #42
        beq match
        sta pattern
        iny
        iny
        iny
        lda (entry),y
        dey
        dey
        cmp pattern
        beq next_char
        cmp #160
        beq miss
        lda pattern
        cmp #63
        bne miss
next_char:
        cpy #16
        bne match_one
match:  sec
        rts
miss:   clc
        rts
