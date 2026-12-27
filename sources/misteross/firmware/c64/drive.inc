; SPDX-License-Identifier: GPL-3.0-or-later
; The 1541 has a separate CPU and just 2 KiB RAM. Keep the conventional
; job slots and track/sector pairs free at $00..$0f for uploaded code.
bus = $1800
disk = $1c00
head = $12
cylinder = $13
sector = $14
density = $15
timeout = $16
symbols = $17
bits = $18
blockptr = $19
outptr = $1b
hi = $1d
retries = $1e
gcr_error = $1f
addressed = $20
action = $21
channel = $22
atn_bit = $23
serial_byte = $24
final = $25
length = $26
rx_kind = $27
error = $28
rx = $0200
raw = $0300
block = raw+1
header = $0450
stream = $29
phase = $2a
; One track/sector and byte cursor per logical channel. $0500..$06ff
; remain available for direct channel buffers or uploaded drive software.
name = $2b
entry = $2d
type = $2f
dir_track = $30
dir_sector = $31
slot = $32
count = $33
free = $34
offset = $36
owner = $37
mask = $38
message = $39
position = $3b
pattern = $3c
dir_mode = $3d
last_track = $3e
last_sector = $3f
source = $40
dest = $42
size = $44
reply_len = $45
reply = $46
state = $0280
tracks = $0290
sectors = $02a0
positions = $02b0
file_type = $02c0
visited = $0490
names = $0700
pending_read = $48
result = $49
operand = $4a
args = $4b
lookup_channel = $4f
; The formatted directory is exclusive to secondary address 0. Keep
; its current line just above the 48-byte command receive buffer.
dir_line = rx+48
dir_len = $50
dir_eof = $51
listed = $52
skip_lines = $54
saved_x = $56
result_text = $02d0

; A sequential writer owns both direct pages until CLOSE. The GCR
; stream in raw is reused for readback, not the source of the comparison.
write_ptr = $58
checksum_out = $5a
file_blocks = $5b
writer = $5c
write_pos = $5d
save_track = $5e
save_sector = $5f
first_track = $60
first_sector = $61
blocks_used = $62
save_dir = $64
save_slot = $65
write_mode = $66
write_failed = $67
write_id = $68
write_bit = $6a
write_limit = $6b
write_mask = $6c
write_index = $6d
write_pending = $6e
mode_replace = $6f
old_track = $70
old_sector = $71
extend_dir = $72
dir_tail = $73
next_track = $74
next_sector = $75
rename_from = $76
target_track = $77
old_blocks = $78
match_header = $0460
; Mutually exclusive with the directory reader's visited map. Byte
; offsets 4..143 mirror the 35 BAM rows, ending at $04ff.
retire_map = $0470
output = $0500
bam = $0600
