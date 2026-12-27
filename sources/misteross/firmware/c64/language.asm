; SPDX-License-Identifier: GPL-3.0-or-later
; FES BASIC board support. The interpreter lives at $a000, with the
; polynomial functions, random numbers and trig in the KERNAL bank.
basic_cold:
        ldx #$fb
        txs
        ldx #11
install_hooks:
        lda basic_hooks,x
        sta $0300,x
        dex
        bpl install_hooks
        lda #$4c
        sta JMPER
        sta USRPOK
        lda #<FCERR
        sta USRPOK+1
        lda #>FCERR
        sta USRPOK+2
        lda #<AYINT
        sta 3
        lda #>AYINT
        sta 4
        lda #<GIVAYF
        sta 5
        lda #>GIVAYF
        sta 6
        ldx #28
seed:   lda INITAT,x
        sta CHRGET,x
        dex
        bpl seed
        lda #STRSIZ
        sta FOUR6
        lda #0
        sta BITS
        sta CHANNL
        sta LASTPT+1
        sta CNTWFL
        sta $0800
        sta MEMSIZ
        sta FRETOP
        pha                     ; bottom marker for FOR
        lda #$a0
        sta MEMSIZ+1
        sta FRETOP+1
        lda #1
        sta TXTTAB
        sta BUF-3
        sta BUF-4
        lda #8
        sta TXTTAB+1
        jsr SCRTCH
        lda #<greeting
        ldy #>greeting
        jsr STROUT
        jmp READY
greeting:
        .byte 147,13,"          ",18," FES 64 ",146,"  OPEN BASIC",13,13
        .byte "         38911 BASIC BYTES FREE",13,0
; Expansion wedges chain the saved BASIC vectors. The interpreter
; internally addresses variable-length error messages by byte offset,
; whereas the public error vector takes an error number in X.
basic_hooks:
        .word handle_error,main_native,crunch_native,qplop_native,gone_native,eval_native
error_offsets:
        .byte ERRNF,ERRSN,ERRRG,ERROD,ERRFC,ERROV,ERROM,ERRUS,ERRBS
        .byte ERRDD,ERRDV0,ERRID,ERRTM,ERRLS,ERRBD,ERRST,ERRCN,ERRUF
basic_error:
        txa
        ldx #27
identify_error:
        cmp error_offsets-10,x
        beq error_hook
        dex
        cpx #10
        bcs identify_error
        ldx #11
        bne error_hook
basic_warm:
        ldx #128
error_hook:
        jmp ($0300)
handle_error:
        txa
        bmi warm_start
        cmp #10
        bcc io_failure
        cmp #28
        bcs warm_start
        lda error_offsets-10,x
        tax
        jmp error_native
io_failure:
        sec
        jmp file_result
warm_start:
        cld
        jsr CQCCHN
        lda #0
        sta CHANNL
        jsr STKINI
        jmp READY

; A break from inside a program returns to direct mode with CONT available.
ISCNTC:
        jsr $ffe1
        beq interrupted
        rts
interrupted:
        sec
        jmp STOPC

; SYS address. Programs may supply and read A,X,Y,P in $030c..$030f.
CQSYS:  jsr FRMNUM
        jsr GETADR
        lda #>sys_back-1
        pha
        lda #<sys_back-1
        pha
        lda $030f
        pha
        lda $030c
        ldx $030d
        ldy $030e
        plp
        jmp (POKER)
sys_back:
        php
        cld
        sta $030c
        stx $030d
        sty $030e
        pla
        sta $030f
        rts
