; SPDX-License-Identifier: GPL-2.0-or-later
; Monitor of the DE25 reference computer. It sizes the RAM, echoes typed keys,
; and on ENTER obeys L (copy the medium to 4000h) or R (call it). Everything
; it finds out goes on the screen and into the work bytes at STATE. Character
; 0 is blank.
; reference_machine.sv has the memory map; cosim/wire.hpp mirrors this block.

SCREEN  equ $8000
LINE    equ SCREEN+60
STATUS  equ SCREEN+100
KEYS    equ $8300           ; last seen HID rows
CURSOR  equ $8320           ; low byte of the typing address
STATE   equ $83f0           ; RAM top, then the loads and runs so far
LOADS   equ STATE+2
RUNS    equ STATE+3
RESULT  equ STATE+4         ; a loaded program leaves its result here
RAM     equ $4000

        org 0
start:  di
        ld sp,STATE
        ld hl,SCREEN
.clear: ld (hl),0
        inc l
        jr nz,.clear
        inc h
        ld a,h
        cp (SCREEN>>8)+4
        jr nz,.clear
        ld hl,title
        ld de,SCREEN
        call print
        ; Base RAM repeats every 1 KiB, so the second KiB hides the first.
        ld hl,RAM
        ld (hl),$55
        ld a,$aa
        ld (RAM+$0400),a
        cp (hl)
        ld hl,RAM+$0400
        ld de,small
        jr z,.sized
        ld hl,RAM+$4000
        ld de,large
.sized: ld (STATE),hl
        ex de,hl
        ld de,SCREEN+20
        call print
        call newline

scan:   ld hl,KEYS
        ld c,0
.row:   in a,(c)
        ld d,a
        xor (hl)
        and d               ; keys pressed since the last scan
        ld (hl),d
        call nz,pressed
        inc hl
        inc c
        ld a,c
        cp $11
        jr nz,.row
        jr scan

; A = new bits of HID row C.
pressed:
        push hl
        push bc
        ld b,-1
.bit:   inc b
        rrca
        jr nc,.bit
        ld a,c
        add a,a
        add a,a
        add a,a
        add a,b
        call key
        pop bc
        pop hl
        ret

; A = HID usage.
key:    cp $28
        jr z,enter
        cp $04
        ret c
        cp $1e
        jr c,.letter
        cp $27
        jr z,.zero
        ret nc
        add a,'1'-$1e
        jr .show
.zero:  ld a,'0'
        jr .show
.letter:
        add a,'A'-4
.show:  ld hl,CURSOR
        ld l,(hl)
        ld h,SCREEN>>8
        ld (hl),a
        ld a,l
        cp (LINE+19)&255
        ret z
        inc a
        ld (CURSOR),a
        ret

enter:  ld a,(LINE)
        push af
        call newline
        pop af
        cp 'L'
        jr z,load
        cp 'R'
        ret nz
        ld a,(LOADS)
        or a
        ld de,empty
        jr z,report
        call RAM
        ld hl,RUNS
        inc (hl)
        ld de,done
        jr report

load:   in a,($20)
        rrca
        ld de,empty
        jr nc,report
        in a,($21)
        ld c,a
        in a,($22)
        ld b,a
        ld hl,(STATE)
        or a
        ld de,RAM
        sbc hl,de           ; room
        sbc hl,bc
        ld de,full
        jr c,report
        ld de,busy
        push bc
        call report
        pop bc
        ld a,1
        out ($20),a
        xor a
        out ($21),a
        out ($22),a
        ld hl,RAM
.byte:  in a,($23)
        ld (hl),a
        inc hl
        dec bc
        ld a,b
        or c
        jr nz,.byte
        out ($20),a
        ld hl,LOADS
        inc (hl)
        ld de,loaded
report: ex de,hl
        ld de,STATUS
print:  ld a,(hl)
        or a
        ret z
        ld (de),a
        inc hl
        inc de
        jr print

newline:
        ld hl,LINE
        ld a,l
        ld (CURSOR),a
        ld b,20
.blank: ld (hl),0
        inc hl
        djnz .blank
        ret

title:  db "FES REFERENCE",0
small:  db "RAM 1K",0
large:  db "RAM 16K",0
empty:  db "NO DATA",0
full:   db "NO ROOM",0
busy:   db "COPYING",0
loaded: db "LOADED ",0
done:   db "DONE   ",0
