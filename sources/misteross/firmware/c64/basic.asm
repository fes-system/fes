; SPDX-License-Identifier: MIT
; Copyright (c) Microsoft Corporation.
; Adapted for FES from Microsoft's BASIC-M6502, m6502.asm (REALIO=3).
; See LICENSE.microsoft and README.md for the source, conversion and changes.
          .word basic_cold, basic_warm
          .byte "FESBASIC"

STMDSP:   .word END-1
          .word FOR-1
          .word NEXT-1
          .word DATA-1
          .word INPUTN-1
          .word INPUT-1
          .word DIM-1
          .word READ-1
          .word LET-1
          .word GOTO-1
          .word RUN-1
          .word IF-1
          .word RESTOR-1
          .word GOSUB-1
          .word RETURN-1
          .word REM-1
          .word STOP-1
          .word ONGOTO-1
          .word FNWAIT-1
          .word CQLOAD-1
          .word CQSAVE-1
          .word CQVERF-1
          .word DEF-1
          .word POKE-1
          .word PRINTN-1
          .word PRINT-1
          .word CONT-1
          .word LIST-1
          .word CLEAR-1
          .word CMD-1
          .word CQSYS-1
          .word CQOPEN-1
          .word CQCLOS-1
          .word GET-1            ; FILL W/ GET ADDR.
          .word SCRATH-1
FUNDSP:   .word SGN
          .word INT
          .word ABS
USRLOC:   .word USRPOK
          .word FRE
          .word POS
          .word SQR
          .word RND
          .word LOG
          .word EXP
COSFIX:   .word COS
SINFIX:   .word SIN
TANFIX:   .word TAN
ATNFIX:   .word ATN
          .word PEEK
          .word LEN
          .word STR
          .word VAL
          .word ASC
          .word CHR
          .word LEFT
          .word RIGHT
          .word MID
OPTAB:    .byte 121
          .word FADDT-1
          .byte 121
          .word FSUBT-1
          .byte 123
          .word FMULTT-1
          .byte 123
          .word FDIVT-1
          .byte 127
          .word FPWRT-1
          .byte 80
          .word ANDOP-1
          .byte 70
          .word OROP-1
NEGTAB:   .byte 125
          .word NEGOP-1
NOTTAB:   .byte 90
          .word NOTOP-1
PTDORL:   .byte 100              ; PRECEDENCE.
          .word DOREL-1          ; OPERATOR ADDRESS.
RESLST:   .byte "EN", $c4     ; END
ENDTK = 128
          .byte "FO", $d2     ; FOR
FORTK = 129
          .byte "NEX", $d4     ; NEXT
          .byte "DAT", $c1     ; DATA
DATATK = 131
          .byte "INPUT", $a3     ; INPUT#
          .byte "INPU", $d4     ; INPUT
          .byte "DI", $cd     ; DIM
          .byte "REA", $c4     ; READ
          .byte "LE", $d4     ; LET
          .byte "GOT", $cf     ; GOTO
GOTOTK = 137
          .byte "RU", $ce     ; RUN
          .byte "I", $c6     ; IF
          .byte "RESTOR", $c5     ; RESTORE
          .byte "GOSU", $c2     ; GOSUB
GOSUTK = 141
          .byte "RETUR", $ce     ; RETURN
          .byte "RE", $cd     ; REM
REMTK = 143
          .byte "STO", $d0     ; STOP
          .byte "O", $ce     ; ON
          .byte "WAI", $d4     ; WAIT
          .byte "LOA", $c4     ; LOAD
          .byte "SAV", $c5     ; SAVE
          .byte "VERIF", $d9     ; VERIFY
          .byte "DE", $c6     ; DEF
          .byte "POK", $c5     ; POKE
          .byte "PRINT", $a3     ; PRINT#
          .byte "PRIN", $d4     ; PRINT
PRINTK = 153
          .byte "CON", $d4     ; CONT
          .byte "LIS", $d4     ; LIST
          .byte "CL", $d2     ; CLR
          .byte "CM", $c4     ; CMD
          .byte "SY", $d3     ; SYS
          .byte "OPE", $ce     ; OPEN
          .byte "CLOS", $c5     ; CLOSE
          .byte "GE", $d4     ; GET
          .byte "NE", $d7     ; NEW
SCRATK = 162
          .byte 84
          .byte 65
          .byte 66
          .byte 40+128
TABTK = 163
          .byte "T", $cf     ; TO
TOTK = 164
          .byte "F", $ce     ; FN
FNTK = 165
          .byte 83
          .byte 80
          .byte 67
          .byte 40+128           ; MACRO DOESNT LIKE ('S IN ARGUMENTS.
SPCTK = 166
          .byte "THE", $ce     ; THEN
THENTK = 167
          .byte "NO", $d4     ; NOT
NOTTK = 168
          .byte "STE", $d0     ; STEP
STEPTK = 169
          .byte $ab     ; +
PLUSTK = 170
          .byte $ad     ; -
MINUTK = 171
          .byte $aa     ; *
          .byte $af     ; /
          .byte $de     ; ^
          .byte "AN", $c4     ; AND
          .byte "O", $d2     ; OR
          .byte 190              ; A GREATER THAN SIGN
GREATK = 177
          .byte $bd     ; =
EQULTK = 178
          .byte 188
LESSTK = 179
          .byte "SG", $ce     ; SGN
ONEFUN = 180
          .byte "IN", $d4     ; INT
          .byte "AB", $d3     ; ABS
          .byte "US", $d2     ; USR
          .byte "FR", $c5     ; FRE
          .byte "PO", $d3     ; POS
          .byte "SQ", $d2     ; SQR
          .byte "RN", $c4     ; RND
          .byte "LO", $c7     ; LOG
          .byte "EX", $d0     ; EXP
          .byte "CO", $d3     ; COS
          .byte "SI", $ce     ; SIN
          .byte "TA", $ce     ; TAN
          .byte "AT", $ce     ; ATN
          .byte "PEE", $cb     ; PEEK
          .byte "LE", $ce     ; LEN
          .byte "STR", $a4     ; STR$
          .byte "VA", $cc     ; VAL
          .byte "AS", $c3     ; ASC
          .byte "CHR", $a4     ; CHR$
LASNUM = 199
          .byte "LEFT", $a4     ; LEFT$
          .byte "RIGHT", $a4     ; RIGHT$
          .byte "MID", $a4     ; MID$
          .byte "G", $cf     ; GO
GOTK = 203
          .byte 0                ; MARKS END OF RESERVED WORD LIST
ERRTAB:   .byte "NEXT WITHOUT FO", $d2     ; NEXT WITHOUT FOR
ERRNF = 0
          .byte "SYNTA", $d8     ; SYNTAX
ERRSN = 16
          .byte "RETURN WITHOUT GOSU", $c2     ; RETURN WITHOUT GOSUB
ERRRG = 22
          .byte "OUT OF DAT", $c1     ; OUT OF DATA
ERROD = 42
          .byte "ILLEGAL QUANTIT", $d9     ; ILLEGAL QUANTITY
ERRFC = 53
          .byte "OVERFLO", $d7     ; OVERFLOW
ERROV = 69
          .byte "OUT OF MEMOR", $d9     ; OUT OF MEMORY
ERROM = 77
          .byte "UNDEF'D STATEMEN", $d4     ; UNDEF'D STATEMENT
ERRUS = 90
          .byte "BAD SUBSCRIP", $d4     ; BAD SUBSCRIPT
ERRBS = 107
          .byte "REDIM'D ARRA", $d9     ; REDIM'D ARRAY
ERRDD = 120
          .byte "DIVISION BY ZER", $cf     ; DIVISION BY ZERO
ERRDV0 = 133
          .byte "ILLEGAL DIREC", $d4     ; ILLEGAL DIRECT
ERRID = 149
          .byte "TYPE MISMATC", $c8     ; TYPE MISMATCH
ERRTM = 163
          .byte "STRING TOO LON", $c7     ; STRING TOO LONG
ERRLS = 176
          .byte "FILE DAT", $c1     ; FILE DATA
ERRBD = 191
          .byte "FORMULA TOO COMPLE", $d8     ; FORMULA TOO COMPLEX
ERRST = 200
          .byte "CAN'T CONTINU", $c5     ; CAN'T CONTINUE
ERRCN = 219
          .byte "UNDEF'D FUNCTIO", $ce     ; UNDEF'D FUNCTION
ERRUF = 233
ERR:      .byte " ERROR"
          .byte 0
INTXT:    .byte " IN "
          .byte 0
REDDY:    .byte 13
          .byte "READY."
          .byte 13
          .byte 0
BRKTXT:   .byte 13
          .byte "BREAK"
          .byte 0

; GENERAL STORAGE MANAGEMENT ROUTINES.
FORSIZ = 18
FNDFOR:   tsx
          inx
          inx
          inx
          inx
FFLOOP:   lda 257,X              ; GET STACK ENTRY.
          cmp #FORTK             ; IS IT A "FOR" TOKEN?
          bne FFRTS              ; NO, NO "FOR" LOOPS WITH THIS PNTR.
          lda FORPNT+1           ; GET HIGH.
          bne CMPFOR
          lda 258,X
          sta FORPNT
          lda 259,X
          sta FORPNT+1
CMPFOR:   cmp 259,X
          bne ADDFRS             ; NOT THIS ONE.
          lda FORPNT             ; GET DOWN.
          cmp 258,X
          beq FFRTS              ; WE GOT IT! WE GOT IT!
ADDFRS:   txa
          clc                    ; ADD 16 TO X.
          adc #FORSIZ
          tax                    ; RESULT BACK INTO X.
          bne FFLOOP
FFRTS:    rts
BLTU:     jsr REASON             ; ASCERTAIN THAT STRING SPACE WON'T
          sta STREND
          sty STREND+1
BLTUC:    sec                    ; PREPARE TO SUBTRACT.
          lda HIGHTR
          sbc LOWTR              ; COMPUTE NUMBER OF THINGS TO MOVE.
          sta INDEX              ; SAVE FOR LATER.
          tay
          lda HIGHTR+1
          sbc LOWTR+1
          tax                    ; PUT IT IN A COUNTER REGISTER.
          inx                    ; SO THAT COUNTER ALGORITHM WORKS.
          tya                    ; SEE IF LOW PART OF COUNT IS ZERO.
          beq DECBLT             ; YES, GO START MOVING BLOCKS.
          lda HIGHTR             ; NO, MUST MODIFY BASE ADDR.
          sec
          sbc INDEX              ; BORROW IS OFF SINCE [HIGHTR].GT.[LOWTR].
          sta HIGHTR             ; SAVE MODIFIED BASE ADDR.
          bcs BLT1               ; IF NO BORROW, GO SHOVE IT.
          dec HIGHTR+1           ; BORROW IMPLIES SUB 1 FROM HIGH ORDER.
          sec
BLT1:     lda HIGHDS             ; MOD BASE OF DEST ADDR.
          sbc INDEX
          sta HIGHDS
          bcs MOREN1             ; NO BORROW.
          dec HIGHDS+1           ; DECREMENT HIGH ORDER BYTE.
          bcc MOREN1
BLTLP:    lda (HIGHTR),y         ; FETCH BYTE TO MOVE
          sta (HIGHDS),y         ; MOVE IT IN, MOVE IT OUT.
MOREN1:   dey
          bne BLTLP
          lda (HIGHTR),y         ; MOVE LAST OF THE BLOCK.
          sta (HIGHDS),y
DECBLT:   dec HIGHTR+1
          dec HIGHDS+1           ; START ON NEW BLOCKS.
          dex
          bne MOREN1
          rts
GETSTK:   asl A                  ; MULT [A] BY 2. NB, CLEARS C BIT.
          adc #46+3+13           ; MAKE SURE 2*NUMLEV+13 LOCS
          bcs OMERR              ; WILL REMAIN IN STACK.
          sta INDEX
          tsx                    ; GET STACKED.
          cpx INDEX              ; COMPARE.
          bcc OMERR              ; IF STACK.LE.INDEX1, OM.
          rts
REASON:   cpy FRETOP+1
          bcc REARTS
          bne TRYMOR             ; GO GARB COLLECT.
          cmp FRETOP
          bcc REARTS
TRYMOR:   pha
          ldx #8+ADDPRC          ; IF TEMPF2 HAS ZERO IN BETWEEN.
          tya
REASAV:   pha
          lda HIGHDS-1,X         ; SAVE HIGHDS ON STACK.
          dex
          bpl REASAV             ; PUT 8 OF THEM ON STK.
          jsr GARBA2             ; GO GARB COLLECT.
          ldx #256-8-ADDPRC
REASTO:   pla
          sta HIGHDS+8+ADDPRC,X  ; RESTORE AFTER GARB COLLECT.
          inx
          bmi REASTO
          pla
          tay
          pla                    ; RESTORE A AND Y.
          cpy FRETOP+1           ; COMPARE HIGHS
          bcc REARTS
          bne OMERR              ; HIGHER IS BAD.
          cmp FRETOP             ; AND THE LOWS.
          bcs OMERR
REARTS:   rts

; ERROR HANDLER, READY, TERMINAL INPUT, COMPACTIFY, NEW, REINIT.
OMERR:    ldx #ERROM
ERROR:    jmp basic_error
error_native:
        txa
        pha
          lsr CNTWFL             ; FORCE OUTPUT.
          lda CHANNL             ; CLOSE NON-TERMINAL CHANNEL.
          beq ERRCRD
          jsr CQCCHN             ; CLOSE IT.
          lda #0
          sta CHANNL
ERRCRD:   pla
          tax
          jsr CRDO
          jsr OUTQST             ; PRINT A QUESTION MARK
GETERR:   lda ERRTAB,X
          pha
          and #127               ; GET RID OF HIGH BIT.
          jsr OUTDO              ; OUTPUT IT.
          inx
          pla                    ; LAST CHAR OF MESSAGE?
          bpl GETERR
TYPERR:   jsr STKINI             ; RESET THE STACK AND FLAGS.
          lda #<ERR              ; GET PNTR TO " ERROR".
          ldy #>ERR
ERRFIN:   jsr STROUT             ; OUTPUT IT.
          ldy CURLIN+1
          iny
          beq READY              ; YES, DON'T TYPE LINE NUMBER.
          jsr INPRT
READY:
          lsr CNTWFL             ; TURN OUTPUT BACK ON IF SUPRESSED
          lda #<REDDY
          ldy #>REDDY
          jsr STROUT
MAIN:     jmp ($0302)
main_native:     jsr INLIN              ; GET A LINE FROM TERMINAL.
          stx TXTPTR
          sty TXTPTR+1
          jsr CHRGET
          tax                    ; SET ZERO FLAG BASED ON [A]
          beq MAIN               ; IF BLANK LINE, GET ANOTHER.
          ldx #255               ; SET DIRECT LINE NUMBER.
          stx CURLIN+1
          bcc MAIN1              ; IS A LINE NUMBER. NOT DIRECT.
          jsr CRUNCH             ; COMPACTIFY.
          jmp GONE               ; EXECUTE IT.
MAIN1:    jsr LINGET             ; READ LINE NUMBER INTO "LINNUM".
          jsr CRUNCH
          sty COUNT              ; RETAIN CHARACTER COUNT.
          jsr FNDLIN
          bcc NODEL              ; NO MATCH, SO DON'T DELETE.
          ldy #1
          lda (LOWTR),y
          sta INDEX1+1
          lda VARTAB
          sta INDEX1
          lda LOWTR+1            ; SET TRANSFER TO.
          sta INDEX2+1
          lda LOWTR
          dey
          sbc (LOWTR),y          ; COMPUTE NEGATIVE LENGTH.
          clc
          adc VARTAB             ; COMPUTE NEW VARTAB.
          sta VARTAB
          sta INDEX2             ; SET LOW OF TRANS TO.
          lda VARTAB+1
          adc #255
          sta VARTAB+1           ; COMPUTE HIGH OF VARTAB.
          sbc LOWTR+1            ; COMPUTE NUMBER OF BLOCKS TO MOVE.
          tax
          sec
          lda LOWTR
          sbc VARTAB             ; COMPUTE OFFSET.
          tay
          bcs QDECT1             ; IF VARTAB.LE.LOWTR,
          inx                    ; DECR DUE TO CARRY, AND
          dec INDEX2+1           ; DECREMENT STORE SO CARRY WORKS.
QDECT1:   clc
          adc INDEX1
          bcc MLOOP
          dec INDEX1+1
          clc                    ; FOR LATER ADCQ
MLOOP:    lda (INDEX1),y
          sta (INDEX2),y
          iny
          bne MLOOP              ; BLOCK DONE?
          inc INDEX1+1
          inc INDEX2+1
          dex
          bne MLOOP              ; DO ANOTHER BLOCK. ALWAYS.
NODEL:    jsr RUNC               ; RESET ALL VARIABLE INFO SO GARBAGE
          jsr LNKPRG             ; FIX UP THE LINKS
          lda BUF                ; SEE IF ANYTHNG THERE
          beq MAIN
          clc
          lda VARTAB
          sta HIGHTR             ; SETUP HIGHTR.
          adc COUNT              ; ADD LENGTH OF LINE TO INSERT.
          sta HIGHDS             ; THIS GIVES DEST ADDR.
          ldy VARTAB+1
          sty HIGHTR+1           ; SAME FOR HIGH ORDERS.
          bcc NODELC
          iny
NODELC:   sty HIGHDS+1
          jsr BLTU
          lda LINNUM             ; POSITION THE BINARY LINE NUMBER
          ldy LINNUM+1
          sta BUF-2              ; IN FRONT OF BUF
          sty BUF-2+1
          lda STREND
          ldy STREND+1
          sta VARTAB
          sty VARTAB+1
          ldy COUNT
          dey
STOLOP:   lda BUF-4,Y
          sta (LOWTR),y
          dey
          bpl STOLOP
FINI:     jsr RUNC               ; DO CLEAR & SET UP STACK.
          jsr LNKPRG             ; FIX UP PROGRAM LINKS
          jmp MAIN
LNKPRG:   lda TXTTAB             ; SET [INDEX] TO [TXTTAB].
          ldy TXTTAB+1
          sta INDEX
          sty INDEX+1
          clc
CHEAD:    ldy #1
          lda (INDEX),y          ; ARRIVED AT DOUBLE ZEROES?
          beq LNKRTS
          ldy #4
CZLOOP:   iny                    ; THERE IS AT LEAST ONE BYTE.
          lda (INDEX),y
          bne CZLOOP             ; NO, CONTINUE SEARCHING.
          iny                    ; GO ONE BEYOND.
          tya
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
          bcc CHEAD
LNKRTS:   rts
INLIN:    ldx #0
INLINC:   jsr INCHR              ; GET A CHARACTER.
          cmp #13                ; CARRIAGE RETURN?
          beq FININ1             ; YES, FINISH UP.
GOODCH:
          cpx #80                ; screen editor and file-input limit
          bcs INLINC
          sta BUF,X
          inx
          bne INLINC
FININ1:   jmp FININL             ; GO TO FININL FAR, FAR AWAY.
INCHR:
          jsr CQINCH
          ldy CHANNL             ; CNT-O HAS NO EFFECT IF NOT FROM TERM.
          bne INCRTS
          cmp #CONTW             ; SUPPRESS OUTPUT CHARACTER (^W).
          bne INCRTS             ; NO, RETURN.
          pha
          lda CNTWFL             ; COMPLEMENT ITS STATE.
          eor #255
          sta CNTWFL
          pla
INCRTS:   rts                    ; END OF INCHR.
BUFOFS = 512
CRUNCH:   jmp ($0304)
crunch_native:   ldx TXTPTR             ; SET SOURCE POINTER.
          ldy #4                 ; SET DESTINATION OFFSET.
          sty DORES              ; ALLOW CRUNCHING.
KLOOP:    lda BUFOFS,X
          bpl CMPSPC             ; GO LOOK AT SPACES.
          cmp #PI                ; PI??
          beq STUFFH             ; GO SAVE IT.
          inx                    ; SKIP NO PRINTING.
          bne KLOOP
CMPSPC:   cmp #32                ; IS IT A SPACE TO SAVE?
          beq STUFFH             ; YES, GO SAVE IT.
          sta ENDCHR             ; IF IT'S A QUOTE, THIS WILL
          cmp #34                ; QUOTE SIGN?
          beq STRNG              ; YES, DO SPECIAL STRING HANDLING.
          bit DORES              ; TEST FLAG.
          bvs STUFFH             ; NO CRUNCH, JUST STORE.
          cmp #63                ; A QMARK?
          bne KLOOP1
          lda #PRINTK            ; YES, STUFF A "PRINT" TOKEN.
          bne STUFFH
KLOOP1:   cmp #48                ; SKIP NUMERICS.
          bcc MUSTCR
          cmp #60                ; ":" AND 59 ARE ENTERED STRAIGHTAWAY.
          bcc STUFFH
MUSTCR:   sty BUFPTR             ; SAVE BUFFER POINTER.
          ldy #0                 ; LOAD RESLST POINTER.
          sty COUNT              ; ALSO CLEAR COUNT.
          dey
          stx TXTPTR             ; SAVE TEXT POINTER FOR LATER USE.
          dex
RESER:    iny
RESPUL:   inx
RESCON:   lda BUFOFS,X
          sec                    ; PREPARE TO SUBSTARCT.
          sbc RESLST,Y           ; CHARACTERS EQUAL?
          beq RESER              ; YES, CONTINUE SEARCH.
          cmp #128               ; NO BUT MAYBE THE END IS HERE.
          bne NTHIS              ; NO, TRULY UNEQUAL.
          ora COUNT
GETBPT:   ldy BUFPTR             ; GET BUFFER PNTR.
STUFFH:   inx
          iny
          sta BUF-5,Y
          lda BUF-5,Y
          beq CRDONE             ; NULL IMPLIES END OF LINE.
          sec                    ; PREPARE TO SUBSTARCT.
          sbc #58                ; IS IT A ":"?
          beq COLIS              ; YES, ALLOW CRUNCHING AGAIN.
          cmp #DATATK-58         ; IS IT A DATATK?
          bne NODATT             ; NO, SEE IF IT IS REM TOKEN.
COLIS:    sta DORES              ; SETUP FLAG.
NODATT:   sec                    ; PREP TO SBCQ
          sbc #REMTK-58          ; REM ONLY STOPS ON NULL.
          bne KLOOP              ; NO, CONTINUE CRUNCHING.
          sta ENDCHR             ; REM STOPS ONLY ON NULL, NOT : OR ".
STR1:     lda BUFOFS,X
          beq STUFFH             ; YES, END OF LINE, SO DONE.
          cmp ENDCHR             ; END OF GOBBLE?
          beq STUFFH             ; YES, DONE WITH STRING.
STRNG:    iny                    ; INCREMENT BUFFER POINTER.
          sta BUF-5,Y
          inx
          bne STR1               ; PROCESS NEXT CHARACTER.
NTHIS:    ldx TXTPTR             ; RESTORE TEXT POINTER.
          inc COUNT              ; INCREMENT RES WORD COUNT.
NTHIS1:   iny
          lda RESLST-1,Y         ; GET RES CHARACTER.
          bpl NTHIS1             ; END OF ENTRY?
          lda RESLST,Y
          bne RESCON             ; NO, TRY THE NEXT WORD.
          lda BUFOFS,X           ; YES, END OF TABLE. GET 1ST CHR.
          bpl GETBPT
CRDONE:   sta BUF-3,Y            ; SO THAT IF THIS IS A DIR STATEMENT
          dec TXTPTR+1
          lda #255               ; MAKE TXTPTR POINT TO
          sta TXTPTR             ; CRUNCHED LINE.
LISTRT:   rts
FNDLIN:   lda TXTTAB             ; LOAD [X,A] WITH [TXTTAB]
          ldx TXTTAB+1
FNDLNC:   ldy #1
          sta LOWTR              ; STORE [X,A] INTO LOWTR
          stx LOWTR+1
          lda (LOWTR),y          ; SEE IF LINK IS 0
          beq FLINRT
          iny
          iny
          lda LINNUM+1           ; COMP HIGH ORDERS OF LINE NUMBERS.
          cmp (LOWTR),y
          bcc FLNRTS             ; NO SUCH LINE NUMBER.
          beq FNDLO1
          dey
          bne AFFRTS
FNDLO1:   lda LINNUM
          dey
          cmp (LOWTR),y          ; COMPARE LOW ORDERS.
          bcc FLNRTS             ; NO SUCH NUMBER.
          beq FLNRTS
AFFRTS:   dey
          lda (LOWTR),y          ; FETCH LINK.
          tax
          dey
          lda (LOWTR),y
          bcs FNDLNC
FLINRT:   clc                    ; C MAY BE HIGH.
FLNRTS:   rts
SCRATH:   bne FLNRTS             ; MAKE SURE THERE IS A TERMINATOR.
SCRTCH:   lda #0                 ; GET A CLEARER.
          tay                    ; SET UP INDEX.
          sta (TXTTAB),y         ; CLEAR    FIRST LINK.
          iny
          sta (TXTTAB),y
          lda TXTTAB
          clc
          adc #2
          sta VARTAB             ; SETUP [VARTAB].
          lda TXTTAB+1
          adc #0
          sta VARTAB+1
RUNC:     jsr STXTPT
          lda #0                 ; SET ZERO FLAG
CLEAR:    bne STKRTS             ; SYNTAX ERROR IF NO TERMINATOR.
CLEARC:   lda MEMSIZ             ; FREE UP STRING SPACE.
          ldy MEMSIZ+1
          sta FRETOP
          sty FRETOP+1
          jsr CQCALL             ; CLOSE ALL OPEN FILES.
          lda VARTAB             ; LIBERATE THE
          ldy VARTAB+1
          sta ARYTAB             ; VARIABLES AND
          sty ARYTAB+1
          sta STREND             ; ARRAYS.
          sty STREND+1
FLOAD:    jsr RESTOR             ; RESTORE DATA.
STKINI:   ldx #TEMPST            ; INITIALIZE STRING TEMPORARIES.
          stx TEMPPT
          pla                    ; SETUP RETURN ADDRESS.
          tay
          pla
          ldx #STKEND-257
          txs
          pha
          tya
          pha
          lda #0
          sta OLDTXT+1           ; DISALLOWING CONTINUING
          sta SUBFLG             ; ALLOW SUBSCRIPTS.
STKRTS:   rts
STXTPT:   clc
          lda TXTTAB
          adc #255
          sta TXTPTR
          lda TXTTAB+1
          adc #255
          sta TXTPTR+1           ; SETUP TEXT POINTER.
          rts

; THE "LIST" COMMAND.
LIST:     bcc GOLST              ; IT IS A DIGIT.
          beq GOLST              ; IT IS A TERMINATOR.
          cmp #MINUTK            ; DASH PRECEDING?
          bne STKRTS             ; NO, SO SYNTAX ERROR.
GOLST:    jsr LINGET             ; GET LINE NUMBER INTO NUMLIN.
          jsr FNDLIN             ; FIND LINE .GE. [NUMLIN].
          jsr CHRGOT             ; GET LAST CHARACTER.
          beq LSTEND             ; IF END OF LINE, # IS THE END.
          cmp #MINUTK            ; DASH?
          bne FLNRTS             ; IF NOT, SYNTAX ERROR.
          jsr CHRGET             ; GET NEXT CHAR.
          jsr LINGET             ; GET END #.
          bne FLNRTS             ; IF NOT TERMINATOR, ERROR.
LSTEND:   pla
          pla                    ; GET RID OF "NEWSTT" RTS ADDR.
          lda LINNUM             ; SEE IF IT WAS EXISTENT.
          ora LINNUM+1
          bne LIST4              ; IT WAS TYPED.
          lda #255
          sta LINNUM
          sta LINNUM+1           ; MAKE IT HUGE.
LIST4:    ldy #1
          sty DORES
          lda (LOWTR),y          ; IS LINK ZERO?
          beq GRODY              ; YES, GO TO READY.
          jsr ISCNTC             ; LISTEN FOR CONT-C.
          jsr CRDO
          iny
          lda (LOWTR),y
          tax
          iny
          lda (LOWTR),y          ; GET LINE NUMBER.
          cmp LINNUM+1           ; SEE IF BEYOND LAST.
          bne TSTDUN             ; GO DETERMINE RELATION.
          cpx LINNUM
          beq TYPLIN             ; EQUAL, SO LIST IT.
TSTDUN:   bcs GRODY              ; IF LINE IS GR THAN LAST, THEN DUNE.
TYPLIN:   sty LSTPNT
          jsr LINPRT             ; PRINT AS INT WITHOUT LEADING SPACE.
          lda #32
PRIT4:    ldy LSTPNT             ; GET POINTER TO LINE BACK.
          and #127
PLOOP:    jsr OUTDO              ; PRINT CHAR.
          cmp #34
          bne PLOOP1
          lda DORES              ; IF QUOTE, COMPLEMENT FLAG.
          eor #255
          sta DORES
PLOOP1:   iny
          beq GRODY              ; IF WE HAVE PRINTED 256 CHARACTERS
          lda (LOWTR),y          ; GET NEXT CHAR. IS IT ZERO?
          bne QPLOP
          tay
          lda (LOWTR),y
          tax
          iny
          lda (LOWTR),y
          stx LOWTR
          sta LOWTR+1
          bne LIST4              ; BRANCH IF SOMETHING TO LIST.
GRODY:    jmp READY
QPLOP:    jmp ($0306)
qplop_native:    bpl PLOOP              ; NO, HEAD FOR PRINTER.
          cmp #PI
          beq PLOOP
          bit DORES              ; INSIDE QUOTE MARKS?
          bmi PLOOP              ; YES, JUST TYPE THE CHARACTER.
          sec
          sbc #127               ; GET RID OF SIGN BIT AND ADD 1.
          tax                    ; MAKE IT A COUNTER.
          sty LSTPNT             ; SAVE POINTER TO LINE.
          ldy #255               ; LOOK AT RES'D WORD LIST.
RESRCH:   dex                    ; IS THIS THE RES'D WORD?
          beq PRIT3              ; YES, GO TOSS IT UP..
RESCR1:   iny
          lda RESLST,Y           ; END OF ENTRY?
          bpl RESCR1             ; NO, CONTINUE PASSING.
          bmi RESRCH
PRIT3:    iny
          lda RESLST,Y
          bmi PRIT4              ; END OF RESERVED WORD.
          jsr OUTDO              ; PRINT IT.
          bne PRIT3              ; END OF ENTRY? NO, TYPE REST.

; THE "FOR" STATEMENT.
FOR:      lda #128               ; DON'T RECOGNIZE
          sta SUBFLG             ; SUBSCRIPTED VARIABLES.
          jsr LET                ; READ THE VARIABLE AND ASSIGN IT
          jsr FNDFOR             ; PNTR IS IN VARPNT, AND FORPNT.
          bne NOTOL              ; IF NO MATCH, DON'T ELIMINATE ANYTHING.
          txa                    ; MAKE IT ARITHMETICAL.
          adc #FORSIZ-3          ; ELIMINATE ALMOST ALL.
          tax                    ; NOTE C=1, THEN PLA, PLA.
          txs                    ; MANIFEST.
NOTOL:    pla                    ; GET RID OF NEWSTT RETURN ADDRESS
          pla                    ; IN CASE THIS IS A TOTALLY NEW ENTRY.
          lda #8+ADDPRC
          jsr GETSTK             ; MAKE SURE 16 BYTES ARE AVAILABLE.
          jsr DATAN              ; GET A COUNT IN [Y] OF THE NUMBER OF
          clc                    ; PREP TO ADD.
          tya                    ; SAVE IT FOR PUSHING.
          adc TXTPTR
          pha
          lda TXTPTR+1
          adc #0
          pha
          lda CURLIN+1           ; PUT LINE NUMBER ON STACK.
          pha
          lda CURLIN
          pha
          lda #TOTK              ; "TO" IS NECESSARY.
          jsr SYNCHR
          jsr CHKNUM             ; VALUE MUST BE A NUMBER.
          jsr FRMNUM             ; GET UPPER VALUE INTO FAC.
          lda FACSGN             ; PACK FAC.
          ora #127
          and FACHO
          sta FACHO              ; SET PACKED SIGN BIT.
          lda #<LDFONE
          ldy #>LDFONE
          sta INDEX1
          sty INDEX1+1
          jmp FORPSH             ; PUT FAC ONTO STACK, PACKED.
LDFONE:   lda #<FONE             ; PUT 1.0 INTO FAC.
          ldy #>FONE
          jsr MOVFM
          jsr CHRGOT
          cmp #STEPTK            ; A STEP IS GIVEN?
          bne ONEON
          jsr CHRGET
          jsr FRMNUM             ; READ THE STEP.
ONEON:    jsr SIGN               ; GET SIGN IN ACCA.
          jsr PUSHF              ; PUSH FAC ONTO STACK (THRU A).
          lda FORPNT+1           ; PUT PNTR TO VARIABLE ON STACK.
          pha
          lda FORPNT
          pha
NXTCON:   lda #FORTK             ; PUT A FORTK ONTO STACK.
          pha

; NEW STATEMENT FETCHER.
NEWSTT:
          jsr ISCNTC             ; LISTEN FOR CONTROL-C.
          lda TXTPTR             ; LOOK AT CURRENT CHARACTER.
          ldy TXTPTR+1
          cpy #BUFPAG            ; SEE IF IT WAS DIRECT BY CHECK FOR BUF'S PAGE NUMBER
          beq DIRCON
          sta OLDTXT             ; SAVE IN CASE OF RESTART BY INPUT.
          sty OLDTXT+1
DIRCON:
          ldy #0
          lda (TXTPTR),y
          bne MORSTS             ; NOT NULL -- CHECK WHAT IT IS
          ldy #2                 ; LOOK AT LINK.
          lda (TXTPTR),y         ; IS LINK 0?
          clc                    ; CLEAR CARRY FOR ENDCON AND MATH THAT FOLLOWS
          bne *+5
          jmp ENDCON
          iny                    ; PUT LINE NUMBER IN CURLIN.
          lda (TXTPTR),y
          sta CURLIN
          iny
          lda (TXTPTR),y
          sta CURLIN+1
          tya
          adc TXTPTR
          sta TXTPTR
          bcc GONE
          inc TXTPTR+1
GONE:     jmp ($0308)
gone_native:     jsr CHRGET             ; GET THE STATEMENT TYPE.
          jsr GONE3
          jmp NEWSTT
GONE3:    beq ISCRTS             ; IF TERMINATOR, TRY AGAIN.
GONE2:    sbc #ENDTK             ; " ON ... GOTO AND GOSUB" COME HERE.
          bcc GLET
          cmp #SCRATK-ENDTK+1
          bcs SNERRX             ; SOME RES'D WORD BUT NOT
          asl A                  ; MULTIPLY BY TWO.
          tay                    ; MAKE AN INDEX.
          lda STMDSP+1,Y
          pha
          lda STMDSP,Y
          pha                    ; PUT DISP ADDR ONTO STACK.
          jmp CHRGET
GLET:     jmp LET                ; MUST BE A LET
MORSTS:   cmp #58
          beq GONE               ; IF A ":" CONTINUE STATEMENT
SNERR1:   jmp SNERR              ; NEITHER 0 OR ":" SO SYNTAX ERROR
SNERRX:   cmp #GOTK-ENDTK
          bne SNERR1
          jsr CHRGET             ; READ IN THE CHARACTER AFTER "GO "
          lda #TOTK
          jsr SYNCHR
          jmp GOTO

; RESTORE,STOP,END,CONTINUE,NULL,CLEAR.
RESTOR:   sec
          lda TXTTAB
          sbc #1
          ldy TXTTAB+1
          bcs RESFIN
          dey
RESFIN:   sta DATPTR             ; READ FINISHES COME TO "RESFIN".
          sty DATPTR+1
ISCRTS:   rts
STOP:     bcs STOPC              ; MAKE [C] NONZERO AS A FLAG.
END:      clc
STOPC:    bne CONTRT             ; RETURN IF NOT CONT-C OR
          lda TXTPTR
          ldy TXTPTR+1
          ldx CURLIN+1
          inx
          beq DIRIS
          sta OLDTXT
          sty OLDTXT+1
STPEND:   lda CURLIN
          ldy CURLIN+1
          sta OLDLIN
          sty OLDLIN+1
DIRIS:    pla                    ; POP OFF NEWSTT ADDR.
          pla
ENDCON:   lda #<BRKTXT
          ldy #>BRKTXT
          ldx #0
          stx CNTWFL
          bcc GORDY              ; CARRY CLEAR SO DON'T PRINT "BREAK".
          jmp ERRFIN
GORDY:    jmp READY              ; TYPE "READY".
CONT:     bne CONTRT             ; MAKE SURE THERE IS A TERMINATOR.
          ldx #ERRCN             ; CONTINUE ERROR.
          ldy OLDTXT+1           ; A STORED TXTPTR OF ZERO IS SETUP
          bne *+5
          jmp ERROR
          lda OLDTXT
          sta TXTPTR
          sty TXTPTR+1
          lda OLDLIN
          ldy OLDLIN+1
          sta CURLIN
          sty CURLIN+1
CONTRT:   rts

; LOAD AND SAVE SUBROUTINES.

; RUN,GOTO,GOSUB,RETURN.
RUN:      bne *+5                ; IF NO LINE # ARGUMENT.
          jmp RUNC
          jsr CLEARC             ; CLEAN UP -- RESET THE STACK.
          jmp RUNC2              ; MUST REPLACE RTS ADDR.
GOSUB:    lda #3
          jsr GETSTK             ; MAKE SURE THERE IS ROOM.
          lda TXTPTR+1           ; PUSH ON THE TEXT POINTER.
          pha
          lda TXTPTR
          pha
          lda CURLIN+1           ; PUSH ON THE CURRENT LINE NUMBER.
          pha
          lda CURLIN
          pha
          lda #GOSUTK
          pha                    ; PUSH ON A GOSUB TOKEN.
RUNC2:    jsr CHRGOT             ; GET CHARACTER AND SET CODES FOR LINGET.
          jsr GOTO               ; USE RTS SCHEME TO "NEWSTT".
          jmp NEWSTT
GOTO:     jsr LINGET             ; PICK UP THE LINE NUMBER IN "LINNUM".
          jsr REMN               ; SKIP TO END OF LINE.
          lda CURLIN+1
          cmp LINNUM+1
          bcs LUK4IT
          tya
          sec
          adc TXTPTR
          ldx TXTPTR+1
          bcc LUKALL
          inx
          bcs LUKALL
LUK4IT:   lda TXTTAB
          ldx TXTTAB+1
LUKALL:   jsr FNDLNC             ; [X,A] ARE ALL SET UP.
QFOUND:   bcc USERR              ; GOTO LINE IS NONEXISTANT.
          lda LOWTR
          sbc #1
          sta TXTPTR
          lda LOWTR+1
          sbc #0
          sta TXTPTR+1
GORTS:    rts                    ; PROCESS THE STATEMENT.
RETURN:   bne GORTS              ; NO TERMINATOR=BLOW HIM UP.
          lda #255
          sta FORPNT+1           ; MAKE SURE THE VARIABLE'S PNTR
          jsr FNDFOR
          txs
          cmp #GOSUTK            ; RETURN WITHOUT GOSUB?
          beq RETU1
          ldx #ERRRG
          .byte $2c
USERR:    ldx #ERRUS             ; NO MATCH SO "US" ERROR.
          jmp ERROR
SNERR2:   jmp SNERR
RETU1:    pla                    ; REMOVE GOSUTK.
          pla                    ; GET LINE NUMBER "GOSUB" WAS FROM.
          sta CURLIN
          pla
          sta CURLIN+1
          pla                    ; GET TEXT PNTR FROM "GOSUB".
          sta TXTPTR
          pla
          sta TXTPTR+1
DATA:     jsr DATAN              ; SKIP TO END OF STATEMENT,
ADDON:    tya
          clc
          adc TXTPTR
          sta TXTPTR
          bcc REMRTS
          inc TXTPTR+1
REMRTS:   rts                    ; "NEWSTT" RTS ADDR IS STILL THERE.
DATAN:    ldx #58                ; "DATA" TERMINATES ON ":" AND NULL.
          .byte $2c
REMN:     ldx #0                 ; THE ONLY TERMINATOR IS NULL.
          stx CHARAC             ; PRESERVE IT.
          ldy #0                 ; THIS MAKES CHARAC=0 AFTER SWAP.
          sty ENDCHR
EXCHQT:   lda ENDCHR
          ldx CHARAC
          sta CHARAC
          stx ENDCHR
REMER:    lda (TXTPTR),y
          beq REMRTS             ; NULL ALWAYS TERMINATES.
          cmp ENDCHR             ; IS IT THE OTHER TERMINATOR?
          beq REMRTS             ; YES, IT'S FINISHED.
          iny                    ; PROGRESS TO NEXT CHARACTER.
          cmp #34                ; IS IT A QUOTE?
          bne REMER              ; NO, JUST CONTINUE.
          beq EXCHQT             ; YES, TIME TO TRADE.

; "IF ... THEN" CODE.
IF:       jsr FRMEVL             ; EVALUATE A FORMULA.
          jsr CHRGOT             ; GET CURRENT CHARACTER.
          cmp #GOTOTK            ; IS TERMINATING CHARACTER A GOTOTK?
          beq OKGOTO
          lda #THENTK            ; NO, IT MUST BE "THEN".
          jsr SYNCHR
OKGOTO:   lda FACEXP             ; 0=FALSE. ALL OTHERS TRUE.
          bne DOCOND             ; TRUE !
REM:      jsr REMN               ; SKIP REST OF STATEMENT.
          beq ADDON
DOCOND:   jsr CHRGOT             ; TEST CURRENT CHARACTER.
          bcs DOCO               ; IF A NUMBER, GOTO IT.
          jmp GOTO
DOCO:     jmp GONE3              ; INTERPRET NEW STATEMENT.

; "ON ... GO TO ..." CODE.
ONGOTO:   jsr GETBYT             ; GET VALUE IN FACLO.
          pha                    ; SAVE FOR LATER.
          cmp #GOSUTK            ; AN "ON ... GOSUB" PERHAPS?
          beq ONGLOP
SNERR3:   cmp #GOTOTK            ; MUST BE "GOTOTK".
          bne SNERR2
ONGLOP:   dec FACLO
          bne ONGLP1             ; SKIP ANOTHER LINE NUMBER.
          pla                    ; GET DISPATCH CHARACTER.
          jmp GONE2
ONGLP1:   jsr CHRGET             ; ADVANCE AND SET CODES.
          jsr LINGET
          cmp #44                ; IS IT A COMMA?
          beq ONGLOP
          pla                    ; REMOVE STACK ENTRY (TOKEN).
ONGRTS:   rts                    ; EITHER END-OF-LINE OR SYNTAX ERROR.

; LINGET -- READ A LINE NUMBER INTO LINNUM
LINGET:   ldx #0
          stx LINNUM             ; INITIALIZE LINE NUMBER TO ZERO.
          stx LINNUM+1
MORLIN:   bcs ONGRTS             ; IT IS NOT A DIGIT.
          sbc #48-1              ; -1 SINCE C=0.
          sta CHARAC             ; SAVE CHARACTER.
          lda LINNUM+1
          sta INDEX
          cmp #25                ; LINE NUMBER WILL BE .LT. 64000?
          bcs SNERR3
          lda LINNUM
          asl A                  ; MULTIPLY BY 10.
          rol INDEX
          asl A
          rol INDEX
          adc LINNUM
          sta LINNUM
          lda INDEX
          adc LINNUM+1
          sta LINNUM+1
          asl LINNUM
          rol LINNUM+1
          lda LINNUM
          adc CHARAC             ; ADD IN DIGIT.
          sta LINNUM
          bcc NXTLGC
          inc LINNUM+1
NXTLGC:   jsr CHRGET
          jmp MORLIN

; "LET" CODE.
LET:      jsr PTRGET             ; GET PNTR TO VARIABLE INTO "VARPNT".
          sta FORPNT             ; PRESERVE POINTER.
          sty FORPNT+1
          lda #EQULTK            ; "=" IS NECESSARY.
          jsr SYNCHR
          lda INTFLG             ; SAVE FOR LATER.
          pha
          lda VALTYP             ; RETAIN THE VARIABLE'S VALUE TYPE.
          pha
          jsr FRMEVL             ; GET VALUE OF FORMULA INTO "FAC".
          pla
          rol A                  ; CARRY SET FOR STRING, OFF FOR
          jsr CHKVAL             ; MAKE SURE "VALTYP" MATCHES CARRY.
          bne COPSTR             ; IF NUMERIC, COPY IT.
COPNUM:
          pla                    ; GET NUMBER TYPE.
QINTGR:   bpl COPFLT             ; STORE A FLTING NUMBER.
          jsr ROUND              ; ROUND INTEGER.
          jsr AYINT              ; MAKE 2-BYTE NUMBER.
          ldy #0
          lda FACMO              ; GET HIGH.
          sta (FORPNT),y         ; STORE IT.
          iny
          lda FACLO              ; GET LOW.
          sta (FORPNT),y
          rts
COPFLT:   jmp MOVVF              ; PUT NUMBER @FORPNT.
COPSTR:
          pla
INPCOM:
          ldy FORPNT+1           ; TI$?
          cpy #>ZERO             ; ONLY TI$ CAN BE THIS ON ASSIG.
          bne GETSPT
          jsr FREFAC             ; WE WONT NEEDIT.
          cmp #6                 ; LENGTH CORRECT?
          bne FCERR2
          ldy #0
          sty FACEXP             ; ZERO FAC TO START WITH.
          sty FACSGN
TIMELP:   sty FBUFPT
          jsr TIMNUM             ; GET A DIGIT.
          jsr MUL10              ; WHOLE QTY BY 10.
          inc FBUFPT
          ldy FBUFPT
          jsr TIMNUM
          jsr MOVAF
          tax                    ; IF NUM=0 THEN NO MULT.
          beq NOML6
          inx                    ; MULT BY TWO.
          txa
          jsr FINML6             ; ADD IN AND MULT BY 2 GIVES *6.
NOML6:    ldy FBUFPT
          iny
          cpy #6                 ; DONE ALL SIX?
          bne TIMELP
          jsr MUL10              ; ONE LAST TIME.
          jsr QINT               ; SHIFT IT OVER TO THE RIGHT.
          ldx #2
          sei                    ; DISALLOW INTERRUPTS.
TIMEST:   lda FACMOH,X
          sta CQTIMR,X
          dex
          bpl TIMEST             ; LOOP 3 TIMES.
          cli                    ; TURN ON INTS AGAIN.
          rts
TIMNUM:   lda (INDEX),y          ; INDEX SET UP BY FREFAC.
          jsr QNUM
          bcc GOTNUM
FCERR2:   jmp FCERR              ; MUST BE NUMERIC STRING.
GOTNUM:   sbc #48-1              ; C IS OFF.
          jmp FINLOG             ; ADD IN DIGIT TO FAC.
GETSPT:   ldy #2                 ; GET PNTR TO DESCRIPTOR.
          lda (FACMO),y
          cmp FRETOP+1           ; SEE IF IT POINTS INTO STRING SPACE.
          bcc DNTCPY             ; IF [FRETOP],GT.[2&3,FACMO], DON'T COPY.
          bne QVARIA             ; IT IS LESS.
          dey
          lda (FACMO),y
          cmp FRETOP             ; COMPARE LOW ORDERS.
          bcc DNTCPY
QVARIA:   ldy FACLO
          cpy VARTAB+1           ; IF [VARTAB].GT.[FACMO], DON'T COPY.
          bcc DNTCPY
          bne COPY               ; IT IS LESS.
          lda FACMO
          cmp VARTAB             ; COMPARE LOW ORDERS.
          bcs COPY
DNTCPY:   lda FACMO
          ldy FACMO+1
          jmp COPYZC
COPY:     ldy #0
          lda (FACMO),y
          jsr STRINI             ; GET ROOM TO COPY STRING INTO.
          lda DSCPNT             ; GET POINTER TO OLD DESCRIPTOR, SO
          ldy DSCPNT+1
          sta STRNG1             ; MOVINS CAN FIND STRING.
          sty STRNG1+1
          jsr MOVINS             ; COPY IT.
          lda #<DSCTMP           ; GET POINTER TO OLD DESCRIPTOR.
          ldy #>DSCTMP
COPYZC:   sta DSCPNT             ; REMEMBER POINTER TO DESCRIPTOR.
          sty DSCPNT+1
          jsr FRETMS             ; FREE UP THE TEMPORARY WITHOUT
          ldy #0
          lda (DSCPNT),y
          sta (FORPNT),y
          iny                    ; POINT TO STRING PNTR.
          lda (DSCPNT),y
          sta (FORPNT),y
          iny
          lda (DSCPNT),y
          sta (FORPNT),y
          rts

; PRINT CODE.
PRINTN:   jsr CMD                ; DOCMD
          jmp IODONE             ; RELEASE CHANNEL.
CMD:      jsr GETBYT
          beq SAVEIT
          lda #44                ; COMMA?
          jsr SYNCHR
SAVEIT:   php
          jsr CQOOUT             ; CHECK AND OPEN OUTPUT CHANNL.
          stx CHANNL             ; CHANNL TO OUTPUT ON.
          plp                    ; GET STATUS BACK.
          jmp PRINT
STRDON:   jsr STRPRT
NEWCHR:   jsr CHRGOT             ; REGET LAST CHARACTER.
PRINT:    beq CRDO
PRINTC:   beq PRTRTS             ; HERE AFTER SEEING TAB(X) OR , OR ;
          cmp #TABTK             ; TAB FUNCTION?
          beq TABER
          cmp #SPCTK             ; SPACE FUNCTION?
          clc
          beq TABER
          cmp #44                ; A COMMA?
          beq COMPRT
          cmp #59                ; A SEMICOLON?
          beq NOTABR
          jsr FRMEVL             ; EVALUATE THE FORMULA.
          bit VALTYP             ; A STRING?
          bmi STRDON
          jsr FOUT
          jsr STRLIT             ; BUILD DESCRIPTOR.
LINCHK:   jsr STRPRT             ; PRINT THE NUMBER.
          jsr OUTSPC             ; PRINT A SPACE
          bne NEWCHR
FININL:   lda #0
          sta BUF,X
          ldx #<BUF-1
          ldy #>BUF-1
          rts                    ; CHRIN has advanced past RETURN
CRDO:
GOCR:     lda #13                ; X AND Y MUST BE PRESERVED.
          jsr OUTDO
CRFIN:
          eor #255
PRTRTS:   rts
COMPRT:   lda TRMPOS
NCMPOS = 30
MORCOM:   sec
MORCO1:   sbc #CLMWID            ; GET [A] MODULUS CLMWID.
          bcs MORCO1
          eor #255               ; FILL PRINT POS OUT TO EVEN CLMWID SO
          adc #1
          bne ASPAC              ; PRINT [A] SPACES.
TABER:    php                    ; REMEMBER IF SPC OR TAB FUNCTION.
          jsr GTBYTC             ; GET VALUE INTO ACCX.
          cmp #41
          bne SNERR4
          plp
          bcc XSPAC              ; PRINT [X] SPACES.
          txa
          sbc TRMPOS
          bcc NOTABR             ; NEGATIVE, DON'T PRINT ANY.
ASPAC:    tax
XSPAC:    inx
XSPAC2:   dex                    ; DECREMENT THE COUNT.
          bne XSPAC1
NOTABR:   jsr CHRGET             ; REGET LAST CHARACTER.
          jmp PRINTC             ; DON'T CALL CRDO.
XSPAC1:   jsr OUTSPC
          bne XSPAC2
STROUT:   jsr STRLIT             ; GET A STRING LITERAL.
STRPRT:   jsr FREFAC             ; RETURN TEMP POINTER.
          tax                    ; PUT COUNT INTO COUNTER.
          ldy #0
          inx                    ; MOVE ONE AHEAD.
STRPR2:   dex
          beq PRTRTS             ; ALL DONE.
          lda (INDEX),y          ; PNTR TO ACT STRNG SET BY FREFAC.
          jsr OUTDO
          iny
          cmp #13
          bne STRPR2
          jsr CRFIN              ; TYPE REST OF CARRIAGE RETURN.
          jmp STRPR2             ; AND ON AND ON.
OUTSPC:
          lda CHANNL
          beq CRTSKP
          lda #32
          .byte $2c
CRTSKP:   lda #29
          .byte $2c
OUTQST:   lda #63
OUTDO:
          bit CNTWFL             ; SHOULDN'T AFFECT CHANNEL I/O!
          bmi OUTRTS
OUTLOC:   jsr OUTCH              ; OUTPUT THE CHARACTER.
OUTRTS:   and #255               ; SET Z=0.
GETRTS:   rts

; INPUT AND READ CODE.
TRMNOK:   lda INPFLG
          beq TRMNO1             ; IF INPUT TRY AGAIN.
          bmi GETDTL
          ldy #255               ; MAKE IT LOOK DIRECT.
          bne STCURL
GETDTL:
          lda DATLIN             ; GET DATA LINE NUMBER.
          ldy DATLIN+1
STCURL:   sta CURLIN             ; MAKE IT CURRENT LINE.
          sty CURLIN+1
SNERR4:   jmp SNERR
TRMNO1:
          lda CHANNL             ; IF NOT TERMINAL, GIVE BAD DATA.
          beq DOAGIN
          ldx #ERRBD
          jmp ERROR
DOAGIN:   lda #<TRYAGN
          ldy #>TRYAGN
          jsr STROUT             ; PRINT "?REDO FROM START".
          lda OLDTXT             ; POINT AT START
          ldy OLDTXT+1
          sta TXTPTR             ; OF THIS CURRENT LINE.
          sty TXTPTR+1
          rts                    ; GO TO "NEWSTT".
GET:      jsr ERRDIR             ; DIRECT IS NOT OK.
          cmp #35                ; SEE IF "GET#".
          bne GETTTY             ; NO, JUST GET TTY INPUT.
          jsr CHRGET             ; MOVE UP TO NEXT BYTE.
          jsr GETBYT             ; GET CHANNEL INTO X
          lda #44                ; COMMA?
          jsr SYNCHR
          jsr CQOIN              ; GET CHANNEL OPEN FOR INPUT.
          stx CHANNL
GETTTY:   ldx #<BUF+1            ; POINT TO 0.
          ldy #>BUF+1
          lda #0                 ; TO STUFF AND TO POINT.
          sta BUF+1
          lda #64                ; TURN ON V-BIT.
          jsr INPCO1             ; DO THE GET.
          ldx CHANNL
          bne IORELE             ; RELEASE.
          rts
INPUTN:   jsr GETBYT             ; GET CHANNEL NUMBER.
          lda #44                ; A COMMA?
          jsr SYNCHR
          jsr CQOIN              ; GO WHERE COMMODORE CHECKS IN OPEN.
          stx CHANNL
          jsr NOTQTI             ; DO INPUT TO VARIABLES.
IODONE:   lda CHANNL             ; RELEASE CHANNEL.
IORELE:   jsr CQCCHN
          ldx #0                 ; RESET CHANNEL TO TERMINAL.
          stx CHANNL
          rts
INPUT:
          lsr CNTWFL             ; BE TALKATIVE.
          cmp #34                ; A QUOTE?
          bne NOTQTI             ; NO MESSAGE.
          jsr STRTXT             ; LITERALIZE THE STRING IN TEXT
          lda #59                ; MUST END WITH SEMICOLON.
          jsr SYNCHR
          jsr STRPRT             ; PRINT IT OUT.
NOTQTI:   jsr ERRDIR             ; USE COMMON ROUTINE SINCE DEF DIRECT
          lda #44                ; GET COMMA.
          sta BUF-1
GETAGN:   jsr QINLIN             ; TYPE "?" AND INPUT A LINE OF TEXT.
          lda CHANNL
          beq BUFFUL
          lda CQSTAT             ; GET STATUS BYTE.
          and #2
          beq BUFFUL             ; A-OK.
          jsr IODONE             ; BAD. CLOSE CHANNEL.
          jmp DATA               ; SKIP REST OF INPUT.
BUFFUL:
          lda BUF                ; ANYTHING INPUT?
          bne INPCON             ; YES, CONTINUE.
          lda CHANNL             ; BLANK LINE MEANS GET ANOTHER.
          bne GETAGN             ; IF NOT TERMINAL.
          clc                    ; MAKE SURE DONT PRINT BREAK
          jmp STPEND             ; NO, STOP.
QINLIN:
          lda CHANNL
          bne GINLIN
          jsr OUTQST
          jsr OUTSPC
GINLIN:   jmp INLIN
READ:     ldx DATPTR             ; GET LAST DATA LOCATION.
          ldy DATPTR+1
          .byte $a9              ; LDAI TYA TO MAKE IT NONZERO.
          tya
          .byte $2c
INPCON:   lda #0                 ; SET FLAG THAT THIS IS INPUT
INPCO1:   sta INPFLG             ; STORE THE FLAG.
          stx INPPTR
          sty INPPTR+1
INLOOP:   jsr PTRGET             ; READ VARIABLE LIST.
          sta FORPNT             ; SAVE POINTER FOR "LET" STRING STUFFING.
          sty FORPNT+1
          lda TXTPTR             ; SAVE TEXT PNTR.
          ldy TXTPTR+1
          sta VARTXT
          sty VARTXT+1
          ldx INPPTR
          ldy INPPTR+1
          stx TXTPTR
          sty TXTPTR+1
          jsr CHRGOT             ; GET IT AND SET Z IF TERM.
          bne DATBK1
          bit INPFLG
          bvc QDATA
          jsr CZGETL             ; DON'T WANT INCHR. JUST ONE.
          sta BUF                ; MAKE IT FIRST CHARACTER.
          ldx #<BUF-1            ; POINT JUST BEFORE IT.
          ldy #>BUF-1
          bne DATBK              ; GO PROCESS.
QDATA:    bmi DATLOP             ; SEARCH FOR ANOTHER DATA STATEMENT.
          lda CHANNL
          bne GETNTH
          jsr OUTQST
GETNTH:   jsr QINLIN             ; GET ANOTHER LINE.
DATBK:    stx TXTPTR             ; SET FOR "CHRGET".
          sty TXTPTR+1
DATBK1:   jsr CHRGET
          bit VALTYP             ; GET VALUE TYPE.
          bpl NUMINS             ; INPUT A NUMBER IF NUMERIC.
          bit INPFLG             ; GET?
          bvc SETQUT             ; NO, GO SET QUOTE.
          inx
          stx TXTPTR
          lda #0                 ; ZERO TERMINATORS.
          sta CHARAC
          beq RESETC
SETQUT:   sta CHARAC
          cmp #34                ; TERMINATORS OK?
          beq NOWGET
          lda #58                ; SET TERMINATORS TO ":" AND
          sta CHARAC
          lda #44                ; COMMA.
RESETC:   clc
NOWGET:   sta ENDCHR
          lda TXTPTR
          ldy TXTPTR+1
          adc #0                 ; C IS SET PROPERLY ABOVE.
          bcc NOWGE1
          iny
NOWGE1:   jsr STRLT2             ; MAKE A STRING DESCRIPTOR FOR THE VALUE
          jsr ST2TXT             ; SET TEXT POINTER.
          jsr INPCOM             ; DO ASSIGNMENT.
          jmp STRDN2
NUMINS:   jsr FIN
          lda INTFLG             ; SET CODES ON FLAG.
          jsr QINTGR             ; GO DECIDE ON FLOAT.
STRDN2:   jsr CHRGOT             ; READ LAST CHARACTER.
          beq TRMOK              ; ":" OR EOL IS OK.
          cmp #44                ; A COMMA?
          beq *+5
          jmp TRMNOK
TRMOK:    lda TXTPTR
          ldy TXTPTR+1
          sta INPPTR             ; SAVE FOR MORE READS.
          sty INPPTR+1
          lda VARTXT
          ldy VARTXT+1
          sta TXTPTR             ; POINT TO VARIABLE LIST.
          sty TXTPTR+1
          jsr CHRGOT             ; LOOK AT LAST VARIABLE LIST CHARACTER.
          beq VAREND             ; THAT'S THE END OF THE LIST.
          jsr CHKCOM             ; NOT END. CHECK FOR COMMA.
          jmp INLOOP
DATLOP:   jsr DATAN              ; SKIP SOME TEXT.
          iny
          tax                    ; END OF LINE?
          bne NOWLIN             ; SHO AIN'T.
          ldx #ERROD             ; YES = "NO DATA" ERROR.
          iny
          lda (TXTPTR),y
          beq ERRGO5
          iny
          lda (TXTPTR),y         ; GET HIGH BYTE OF LINE NUMBER.
          sta DATLIN
          iny
          lda (TXTPTR),y         ; GET LOW BYTE.
          iny
          sta DATLIN+1
NOWLIN:   lda (TXTPTR),y         ; HOW IS IT?
          tax
          jsr ADDON              ; ADD [Y] TO [TXTPTR].
          cpx #DATATK            ; IS IT A "DATA" STATEMENT.
          bne DATLOP             ; NOT QUITE RIGHT. KEEP LOOKING.
          jmp DATBK1             ; THIS IS THE ONE !
VAREND:   lda INPPTR             ; PUT AWAY A NEW DATA PNTR MAYBE.
          ldy INPPTR+1
          ldx INPFLG
          bpl VARY0
          jmp RESFIN
VARY0:    ldy #0
          lda (INPPTR),y         ; LAST DATA CHR COULD HAVE BEEN
          beq INPRTS             ; IT IS NULL.
          lda CHANNL             ; IF NOT TERMINAL, NO TYPE.
          bne INPRTS
          lda #<EXIGNT
          ldy #>EXIGNT
          jmp STROUT             ; TYPE "?EXTRA IGNORED"
INPRTS:   rts                    ; DO NEXT STATEMENT.
EXIGNT:   .byte "?EXTRA IGNORED"
          .byte 13
          .byte 0
TRYAGN:   .byte "?REDO FROM START"
          .byte 13
          .byte 0

; THE NEXT CODE IS THE "NEXT CODE"
NEXT:     bne GETFOR
          ldy #0                 ; WITHOUT ARG CALL "FNDFOR" WITH
          beq STXFOR             ; [FORPNT]=0.
GETFOR:   jsr PTRGET             ; GET A POINTER TO LOOP VARIABLE
STXFOR:   sta FORPNT             ; INTO "FORPNT".
          sty FORPNT+1
          jsr FNDFOR             ; FIND THE MATCHING ENTRY IF ANY.
          beq HAVFOR
          ldx #ERRNF             ; "NEXT WITHOUT FOR".
ERRGO5:   beq ERRGO4
HAVFOR:   txs                    ; SETUP STACK. CHOP FIRST.
          txa
          clc
          adc #4                 ; POINT TO INCREMENT
          pha                    ; SAVE THIS POINTER TO RESTORE TO [A]
          adc #5+ADDPRC          ; POINT TO UPPER LIMIT
          sta INDEX2             ; SAVE AS INDEX
          pla                    ; RESTORE POINTER TO INCREMENT
          ldy #1                 ; SET HI ADDR OF THING TO MOVE.
          jsr MOVFM              ; GET QUANTITY INTO THE FAC.
          tsx
          lda 257+7+ADDPRC,X     ; SET SIGN CORRECTLY.
          sta FACSGN
          lda FORPNT
          ldy FORPNT+1
          jsr FADD               ; ADD INC TO LOOP VARIABLE.
          jsr MOVVF              ; PACK THE FAC INTO MEMORY.
          ldy #1
          jsr FCOMPN             ; COMPARE FAC WITH UPPER VALUE.
          tsx
          sec
          sbc 257+7+ADDPRC,X     ; SUBTRACT SIGN OF INC FROM SIGN OF
          beq LOOPDN             ; IF SIGN (FINAL-CURRENT)-SIGN STEP=0
          lda 2+12+257,X
          sta CURLIN             ; STORE LINE NUMBER OF "FOR" STATEMENT.
          lda 257+13+2,X
          sta CURLIN+1
          lda 2+15+257,X
          sta TXTPTR             ; STORE TEXT PNTR INTO "FOR" STATEMENT.
          lda 2+14+257,X
          sta TXTPTR+1
NEWSGO:   jmp NEWSTT             ; PROCESS NEXT STATEMENT.
LOOPDN:   txa
          adc #2+15              ; ADDS 16 WITH CARRY.
          tax
          txs                    ; NEW STACK PNTR.
          jsr CHRGOT
          cmp #44                ; COMMA AT END?
          bne NEWSGO
          jsr CHRGET
          jsr GETFOR             ; DO NEXT BUT DON'T ALLOW BLANK VARIABLE

; FORMULA EVALUATION CODE.
FRMNUM:   jsr FRMEVL
CHKNUM:   clc
          .byte $24
CHKSTR:   sec                    ; SET CARRY.
CHKVAL:   bit VALTYP             ; WILL NOT F UP "VALTYP".
          bmi DOCSTR
          bcs CHKERR
CHKOK:    rts
DOCSTR:   bcs CHKOK
CHKERR:   ldx #ERRTM
ERRGO4:   jmp ERROR
FRMEVL:   ldx TXTPTR
          bne FRMEV1
          dec TXTPTR+1
FRMEV1:   dec TXTPTR
          ldx #0                 ; INITIAL DUMMY PRECEDENCE IS 0.
          .byte $24
LPOPER:   pha                    ; SAVE LOW PRECEDENCE. (MASK.)
          txa
          pha                    ; SAVE HIGH PRECEDENCE.
          lda #1
          jsr GETSTK             ; MAKE SURE THERE IS ROOM FOR
          jsr EVAL               ; EVALUATE SOMETHING.
          lda #0                 ; PREPARE TO BUILD MASK MAYBE.
          sta OPMASK
TSTOP:    jsr CHRGOT             ; REGET LAST CHARACTER.
LOPREL:   sec                    ; PREP TO SUBTRACT.
          sbc #GREATK            ; IS CURRENT CHARACTER A RELATION?
          bcc ENDREL
          cmp #LESSTK-GREATK+1   ; REALLY RELATIONAL?
          bcs ENDREL             ; NO -- JUST BIG.
          cmp #1                 ; RESET CARRY FOR ZERO ONLY.
          rol A                  ; 0 TO 1, 1 TO 2, 2 TO 4.
          eor #1
          eor OPMASK             ; BRING IN THE OLD BITS.
          cmp OPMASK             ; MAKE SURE THE NEW MASK IS BIGGER.
          bcc SNERR5             ; SYNTAX ERROR. BECAUSE TWO OF THE SAME.
          sta OPMASK             ; SAVE MASK.
          jsr CHRGET
          jmp LOPREL             ; GET THE NEXT CANDIDATE.
ENDREL:   ldx OPMASK             ; WERE THERE ANY?
          bne FINREL             ; YES, HANDLE AS SPECIAL OP.
          bcs QOP                ; NOT AN OPERATOR.
          adc #GREATK-PLUSTK
          bcc QOP                ; NOT AN OPERATOR.
          adc VALTYP             ; [C]=1.
          bne *+5                ; ONLY IF [A]=0 AND [VALTYP]=-1 (A STR).
          jmp CAT
          adc #255               ; GET BACK ORIGINAL [A].
          sta INDEX1
          asl A                  ; MULTIPLY BY 2.
          adc INDEX1             ; BY THREE.
          tay                    ; SET UP FOR LATER.
QPREC:    pla                    ; GET PREVIOUS PRECEDENCE.
          cmp OPTAB,Y            ; IS OLD PRECEDENCE GREATER OR EQUAL?
          bcs QCHNUM             ; YES, GO OPERATE.
          jsr CHKNUM             ; CAN'T BE STRING HERE.
DOPREC:   pha                    ; SAVE OLD PRECEDENCE.
NEGPRC:   jsr DOPRE1             ; SET A RETURN ADDRESS FOR OP.
          pla                    ; PULL OFF PREVIOUS PRECEDENCE.
          ldy OPPTR              ; GET POINTER TO OP.
          bpl QPREC1             ; THAT'S A REAL OPERATOR.
          tax                    ; DONE ?
          beq QOPGO              ; DONE !
          bne PULSTK
FINREL:   lsr VALTYP             ; GET VALUE TYPE INTO "C".
          txa
          rol A                  ; PUT VALTYP INTO LOW ORDER BIT OF MASK.
          ldx TXTPTR             ; DECREMENT TEXT POINTER.
          bne FINRE2
          dec TXTPTR+1
FINRE2:   dec TXTPTR
          ldy #PTDORL-OPTAB      ; MAKE [YREG] POINT AT OPERATOR ENTRY.
          sta OPMASK             ; SAVE THE OPERATION MASK.
          bne QPREC              ; SAVE IT ALL. BR ALWAYS.
QPREC1:   cmp OPTAB,Y            ; LAST PRECEDENCE IS GREATER?
          bcs PULSTK             ; YES, GO OPERATE.
          bcc DOPREC             ; NO SAVE ARGUMENT AND GET OTHER OPERAND.
DOPRE1:   lda OPTAB+2,Y
          pha                    ; DISP ADDR GOES ONTO STACK.
          lda OPTAB+1,Y
          pha
          jsr PUSHF1             ; SAVE FAC ON STACK UNPACKED.
          lda OPMASK
          jmp LPOPER
SNERR5:   jmp SNERR              ; GO TO AN ERROR.
PUSHF1:   lda FACSGN
          ldx OPTAB,Y            ; GET HIGH PRECEDENCE.
PUSHF:    tay                    ; GET POINTER INTO STACK.
          pla
          sta INDEX1
          inc INDEX1
          pla
          sta INDEX1+1
          tya
          pha                    ; START WITH SIGN SET UP.
FORPSH:   jsr ROUND              ; PUT ROUNDED FAC ON STACK.
          lda FACLO              ; ENTRY POINT TO SKIP STORING SIGN.
          pha
          lda FACMO
          pha
          lda FACMOH
          pha
          lda FACHO
          pha
          lda FACEXP
          pha
          jmp (INDEX1)           ; RETURN.
QOP:      ldy #255
          pla                    ; GET HIGH PRECEDENCE OF LAST OP.
QOPGO:    beq QOPRTS             ; DONE !
QCHNUM:   cmp #100               ; RELATIONAL OPERATOR?
          beq UNPSTK             ; YES, DON'T CHECK OPERAND.
          jsr CHKNUM             ; MUST BE NUMBER.
UNPSTK:   sty OPPTR              ; SAVE OPERATOR'S POINTER FOR NEXT TIME.
PULSTK:   pla                    ; GET MASK FOR REL OP IF IT IS ONE.
          lsr A                  ; SETUP [C] FOR DOREL'S "CHKVAL".
          sta DOMASK             ; SAVE FOR "DOCMP".
          pla                    ; UNPACK STACK INTO ARG.
          sta ARGEXP
          pla
          sta ARGHO
          pla
          sta ARGMOH
          pla
          sta ARGMO
          pla
          sta ARGLO
          pla
          sta ARGSGN
          eor FACSGN             ; GET PROBABLE RESULT SIGN.
          sta ARISGN             ; ARITHMETIC SIGN. USED BY
QOPRTS:   lda FACEXP             ; GET IT AND SET CODES.
UNPRTS:   rts                    ; RETURN.
EVAL:     jmp ($030a)
eval_native:     lda #0
          sta VALTYP
EVAL0:    jsr CHRGET             ; GET A CHARACTER.
          bcs EVAL2
EVAL1:    jmp FIN                ; IT IS A NUMBER.
EVAL2:    jsr ISLETC             ; VARIABLE NAME?
          bcs ISVAR
          cmp #PI
          bne QDOT
          lda #<PIVAL
          ldy #>PIVAL
          jsr MOVFM              ; PUT VALUE IN FOR PI.
          jmp CHRGET
PIVAL:    .byte 130
          .byte 73
          .byte 15
          .byte 218
          .byte 161
QDOT:     cmp #46                ; LEADING CHARACTER OF CONSTANT?
          beq EVAL1
          cmp #MINUTK            ; NEGATION?
          beq DOMIN              ; SHO IS.
          cmp #PLUSTK
          beq EVAL0
          cmp #34                ; A QUOTE? A STRING?
          bne EVAL3
STRTXT:   lda TXTPTR
          ldy TXTPTR+1
          adc #0                 ; TO INC, ADD C=1.
          bcc STRTX2
          iny
STRTX2:   jsr STRLIT
          jmp ST2TXT
EVAL3:    cmp #NOTTK             ; CHECK FOR "NOT" OPERATOR.
          bne EVAL4
          ldy #NOTTAB-OPTAB      ; "NOT" HAS PRECEDENCE 90.
          bne GONPRC             ; GO DO ITS EVALUATION.
NOTOP:    jsr AYINT              ; INTEGERIZE.
          lda FACLO              ; GET THE ARGUMENT.
          eor #255
          tay
          lda FACMO
          eor #255
          jmp GIVAYF             ; FLOAT [Y,A] AS RESULT IN FAC.
EVAL4:    cmp #FNTK              ; USER-DEFINED FUNCTION?
          bne *+5
          jmp FNDOER
          cmp #ONEFUN            ; A FUNCTION NAME?
          bcc PARCHK             ; FUNCTIONS ARE THE HIGHEST NUMBERED
          jmp ISFUN              ; CHARACTERS SO NO NEED TO CHECK
PARCHK:   jsr CHKOPN             ; ONLY POSSIBILITY LEFT IS
          jsr FRMEVL             ; A FORMULA IN PARENTHESIS.
CHKCLS:   lda #41                ; CHECK FOR A RIGHT PARENTHESE
          .byte $2c
CHKOPN:   lda #40
          .byte $2c
CHKCOM:   lda #44
SYNCHR:   ldy #0
          cmp (TXTPTR),y         ; CHARACTERS EQUAL?
          bne SNERR
CHRGO5:   jmp CHRGET
SNERR:    ldx #ERRSN             ; "SYNTAX ERROR"
          jmp ERROR
DOMIN:    ldy #NEGTAB-OPTAB      ; A PRECEDENCE BELOW "^".
GONPRC:   pla                    ; GET RID OF RTS ADDR.
          pla
          jmp NEGPRC             ; EVALUTE FOR NEGATION.
ISVAR:    jsr PTRGET             ; GET A PNTR TO VARIABLE.
ISVRET:   sta FACMO
          sty FACMO+1
          lda VARNAM             ; CHECK TIME,TIME$,STATUS.
          ldy VARNAM+1
          ldx VALTYP
          beq GOOO               ; THE STRING IS SET UP.
          ldx #0
          stx FACOV
          bit FACLO              ; AN ARRAY?
          bpl STRRTS
          cmp #84                ; TI$?
          bne STRRTS
          cpy #73+128
          bne STRRTS
          jsr GETTIM
          sty TENEXP             ; Y=0.
          dey
          sty FBUFPT
          ldy #6                 ; SIX  DIGITS TO PRINT.
          sty DECCNT
          ldy #FDCEND-FOUTBL
          jsr FOUTIM             ; CONVERT TO ASCII.
          jmp TIMSTR
STRRTS:   rts
GOOO:
          ldx INTFLG
          bpl GOOOOO
          ldy #0
          lda (FACMO),y          ; FETCH HIGH.
          tax
          iny
          lda (FACMO),y
          tay                    ; PUT LOW IN Y.
          txa                    ; GET HIGH IN A.
          jmp GIVAYF             ; FLOAT AND RETURN.
GOOOOO:
          bit FACLO              ; AN ARRAY?
          bpl GOMOVF
          cmp #84
          bne QSTATV
          cpy #73
          bne GOMOVF
          jsr GETTIM
          tya                    ; FOR FLOATB.
          ldx #160               ; SET EXPONNENT.
          jmp FLOATB
GETTIM:   lda #<CQTIMR-2
          ldy #>CQTIMR-2
          sei                    ; TURN OF INT SYS.
          jsr MOVFM
          cli                    ; BACK ON.
          sty FACHO              ; ZERO HIGHEST.
          rts
QSTATV:
          cmp #83
          bne GOMOVF
          cpy #84
          bne GOMOVF
          lda CQSTAT
          jmp FLOAT
GOMOVF:
          lda FACMO
          ldy FACMO+1
          jmp MOVFM              ; MOVE ACTUAL VALUE IN.
ISFUN:    asl A                  ; MULTIPLY BY TWO.
          pha
          tax
          jsr CHRGET             ; SET UP FOR SYNCHK.
          cpx #398-256+1         ; IS IT PAST "LASNUM"?
          bcc OKNORM             ; NO, MUST BE NORMAL FUNCTION.
          jsr CHKOPN             ; CHECK FOR AN OPEN PARENTHESE
          jsr FRMEVL             ; EAT OPEN PAREN AND FIRST ARG.
          jsr CHKCOM             ; TWO ARGS SO COMMA MUST DELIMIT.
          jsr CHKSTR             ; MAKE SURE FIRST WAS STRING.
          pla                    ; GET FUNCTION NUMBER.
          tax
          lda FACMO+1            ; SAVE POINTER AT STRING DESCRIPTOR
          pha
          lda FACMO
          pha
          txa
          pha                    ; RESAVE FUNCTION NUMBER.
          jsr GETBYT             ; [X]=VALUE OF FORMULA.
          pla                    ; GET FUNCTION NUMBER.
          tay
          txa
          pha
          jmp FINGO              ; DISPATCH TO FUNCTION.
OKNORM:   jsr PARCHK             ; READ A FORMULA SURROUNDED BY PARENS.
          pla                    ; GET DISPATCH FUNCTION.
          tay
FINGO:    lda FUNDSP-360+256,Y   ; MODIFY DISPATCH ADDRESS.
          sta JMPER+1
          lda FUNDSP-360+257,Y
          sta JMPER+2
          jsr JMPER              ; DISPATCH!
          jmp CHKNUM             ; CHECK IT FOR NUMERICNESS AND RETURN.
OROP:     ldy #255               ; MUST ALWAYS COMPLEMENT..
          .byte $2c
ANDOP:    ldy #0
          sty COUNT              ; OPERATOR.
          jsr AYINT              ; [FACMO&LO]=INT VALUE AND CHECK SIZE.
          lda FACMO              ; USE DEMORGAN'S LAW ON HIGH
          eor COUNT
          sta INTEGR
          lda FACLO              ; AND LOW.
          eor COUNT
          sta INTEGR+1
          jsr MOVFA
          jsr AYINT              ; [FACMO&LO]=INT OF ARG.
          lda FACLO
          eor COUNT
          and INTEGR+1
          eor COUNT              ; FINISH OUT DEMORGAN.
          tay                    ; SAVE HIGH.
          lda FACMO
          eor COUNT
          and INTEGR
          eor COUNT
          jmp GIVAYF             ; FLOAT [A.Y] AND RET TO USER.
DOREL:    jsr CHKVAL             ; CHECK FOR MATCH.
          bcs STRCMP             ; IT IS A STRING.
          lda ARGSGN             ; PACK ARG FOR FCOMP.
          ora #127
          and ARGHO
          sta ARGHO
          lda #<ARGEXP
          ldy #>ARGEXP
          jsr FCOMP
          tax
          jmp QCOMP
STRCMP:   lda #0                 ; RESULT WILL BE NUMERIC.
          sta VALTYP
          dec OPMASK             ; TURN OFF VALTYP WHICH WAS STRING.
          jsr FREFAC             ; FREE THE FACLO STRING.
          sta DSCTMP             ; SAVE FOR LATER.
          stx DSCTMP+1
          sty DSCTMP+1+1
          lda ARGMO              ; GET POINTER TO OTHER STRING.
          ldy ARGMO+1
          jsr FRETMP             ; FREES FIRST DESC POINTER.
          stx ARGMO
          sty ARGMO+1
          tax                    ; COPY COUNT INTO X.
          sec
          sbc DSCTMP             ; WHICH IS GREATER. IF 0, ALL SET UP.
          beq STASGN             ; JUST PUT SIGN OF DIFFERENCE AWAY.
          lda #1
          bcc STASGN             ; SIGN IS POSITIVE.
          ldx DSCTMP             ; LENGTH OF FAC IS SHORTER.
          lda #255               ; GET A MINUS 1 FOR NEGATIVES.
STASGN:   sta FACSGN             ; KEEP FOR LATER.
          ldy #255               ; SET POINTER TO FIRST STRING. (ARG.)
          inx                    ; TO LOOP PROPERLY.
NXTCMP:   iny
          dex                    ; ANY CHARACTERS LEFT TO COMPARE?
          bne GETCMP             ; NOT DONE YET.
          ldx FACSGN             ; USE SIGN OF LENGTH DIFFERENCE
QCOMP:    bmi DOCMP              ; C IS ALWAYS SET THEN.
          clc
          bcc DOCMP
GETCMP:   lda (ARGMO),y          ; GET NEXT CHAR TO COMPARE.
          cmp (DSCTMP+1),y       ; SAME?
          beq NXTCMP             ; YEP. TRY FURTHER.
          ldx #255               ; SET A POSITIVE DIFFERENCE.
          bcs DOCMP              ; PUT STACK BACK TOGETHER.
          ldx #1                 ; SET A NEGATIVE DIFFERENCE.
DOCMP:    inx                    ; -1 TO 1, 0 TO 2, 1 TO 4.
          txa
          rol A
          and DOMASK
          beq GOFLOT
          lda #255               ; MAP 0 TO 0. ALL OTHERS TO -1.
GOFLOT:   jmp FLOAT              ; FLOAT THE ONE-BYTE RESULT INTO FAC.

; DIMENSION AND VARIABLE SEARCHING.
DIM3:     jsr CHKCOM             ; MUST BE A COMMA
DIM:      tax                    ; SET [ACCX] NONZERO.
DIM1:     jsr PTRGT1
DIMCON:   jsr CHRGOT             ; GET LAST CHARACTER.
          bne DIM3
          rts
PTRGET:   ldx #0                 ; MAKE [ACCX]=0.
          jsr CHRGOT             ; RETRIEVE LAST CHARACTER.
PTRGT1:   stx DIMFLG             ; STORE FLAG AWAY.
PTRGT2:   sta VARNAM
          jsr CHRGOT             ; GET CURRENT CHARACTER
          jsr ISLETC             ; CHECK FOR LETTER.
          bcs PTRGT3             ; MUST HAVE A LETTER.
INTERR:   jmp SNERR
PTRGT3:   ldx #0
          stx VALTYP             ; DEFAULT IS NUMERIC.
          stx INTFLG
          jsr CHRGET             ; GET FOLLOWING CHARACTER.
          bcc ISSEC              ; CARRY RESET BY CHRGET IF NUMERIC.
          jsr ISLETC             ; SET CARRY IF NOT ALPHABETIC.
          bcc NOSEC              ; ALLOW ALPHABETICS.
ISSEC:    tax                    ; IT IS A NUMBER -- SAVE IN ACCX.
EATEM:    jsr CHRGET             ; LOOK AT NEXT CHARACTER.
          bcc EATEM              ; SKIP NUMERICS.
          jsr ISLETC
          bcs EATEM              ; SKIP ALPHABETICS.
NOSEC:    cmp #36                ; IS IT A STRING?
          bne NOTSTR             ; IF NOT, [VALTYP]=0.
          lda #255               ; SET [VALTYP]=255 (STRING !).
          sta VALTYP
          bne TURNON
NOTSTR:   cmp #37                ; INTEGER VARIABLE?
          bne STRNAM
          lda SUBFLG
          bne INTERR
          lda #128
          sta INTFLG             ; SET FLAG.
          ora VARNAM             ; TURN ON BOTH HIGH BITS.
          sta VARNAM
TURNON:   txa
          ora #128               ; TURN ON MSB OF SECOND CHARACTER.
          tax
          jsr CHRGET             ; GET CHARACTER AFTER $.
STRNAM:   stx VARNAM+1           ; STORE AWAY SECOND CHARACTER.
          sec
          ora SUBFLG             ; ADD FLAG WHETHER TO ALLOW ARRAYS.
          sbc #40                ; (CHECK FOR "(") WON'T MATCH IF SUBFLG SET.
          bne *+5                ; IT IS!
          jmp ISARY
          lda #0                 ; ALLOW SUBSCRIPTS AGAIN.
          sta SUBFLG
          lda VARTAB             ; PLACE TO START SEARCH.
          ldx VARTAB+1
          ldy #0
STXFND:   stx LOWTR+1
LOPFND:   sta LOWTR
          cpx ARYTAB+1           ; AT END OF TABLE YET?
          bne LOPFN
          cmp ARYTAB
          beq NOTFNS
LOPFN:    lda VARNAM
          cmp (LOWTR),y          ; COMPARE HIGH ORDERS.
          bne NOTIT              ; NO COMPARISON.
          lda VARNAM+1
          iny
          cmp (LOWTR),y          ; AND THE LOW PART?
          beq FINPTR             ; THAT'S IT ! THAT'S IT !
          dey
NOTIT:    clc
          lda LOWTR
          adc #6+ADDPRC          ; MAKES NO DIF AMONG TYPES.
          bcc LOPFND
          inx
          bne STXFND
ISLETC:   cmp #65
          bcc ISLRTS             ; IF LESS THAN "A", RET.
          sbc #90+1
          sec
          sbc #256-90-1          ; RESET CARRY IF [A] .GT. "Z".
ISLRTS:   rts
NOTFNS:   pla                    ; CHECK WHO'S CALLING.
          pha                    ; RESTORE IT.
          cmp #<ISVRET-1         ; IS EVAL CALLING?
          bne NOTEVL
LDZR:     lda #<ZERO             ; SET UP PNTR TO SIMULATED ZERO.
          ldy #>ZERO
          rts                    ; FOR STRINGS OR NUMERIC.
NOTEVL:
          lda VARNAM
          ldy VARNAM+1
          cmp #84
          bne QSTAVR
          cpy #73+128
          beq LDZR
          cpy #73
          bne QSTAVR
GOBADV:   jmp SNERR
QSTAVR:
          cmp #83
          bne VAROK
          cpy #84
          beq GOBADV
VAROK:    lda ARYTAB
          ldy ARYTAB+1
          sta LOWTR              ; LOWEST THING TO MOVE.
          sty LOWTR+1
          lda STREND             ; GET HIGHEST ADDR TO MOVE.
          ldy STREND+1
          sta HIGHTR
          sty HIGHTR+1
          clc
          adc #6+ADDPRC
          bcc NOTEVE
          iny
NOTEVE:   sta HIGHDS             ; PLACE TO STUFF IT.
          sty HIGHDS+1
          jsr BLTU               ; MOVE IT ALL.
          lda HIGHDS             ; AND SET UP
          ldy HIGHDS+1
          iny
          sta ARYTAB             ; NEW START OF ARRAY TABLE.
          sty ARYTAB+1
          ldy #0                 ; GET ADDR OF VARIABLE ENTRY.
          lda VARNAM
          sta (LOWTR),y
          iny
          lda VARNAM+1
          sta (LOWTR),y          ; STORE NAME OF VARIABLE.
          lda #0
          iny
          sta (LOWTR),y
          iny
          sta (LOWTR),y
          iny
          sta (LOWTR),y
          iny
          sta (LOWTR),y          ; FOURTH ZERO FOR DEF FUNC.
          iny
          sta (LOWTR),y
FINPTR:   lda LOWTR
          clc
          adc #2
          ldy LOWTR+1
          bcc FINNOW
          iny
FINNOW:   sta VARPNT             ; THIS IS IT.
          sty VARPNT+1
          rts

; MULTIPLE DIMENSION CODE.
FMAPTR:   lda COUNT
          asl A
          adc #5                 ; POINT TO ENTRIES. C CLR'D BY ASL.
          adc LOWTR
          ldy LOWTR+1
          bcc JSRGM
          iny
JSRGM:    sta ARYPNT
          sty ARYPNT+1
          rts
N32768:   .byte 144,128,0,0      ; -32768.
INTIDX:   jsr CHRGET
          jsr FRMEVL             ; GET A NUMBER
POSINT:   jsr CHKNUM
          lda FACSGN
          bmi NONONO             ; IF NEGATIVE, BLOW HIM OUT.
AYINT:    lda FACEXP
          cmp #144               ; FAC .GT. 32767?
          bcc QINTGO
          lda #<N32768           ; GET ADDR OF -32768.
          ldy #>N32768
          jsr FCOMP              ; SEE IF FAC=[[Y,A]].
NONONO:   bne FCERR              ; NO, FAC IS TOO BIG.
QINTGO:   jmp QINT               ; GO TO QINT AND SHOVE IT.
ISARY:    lda DIMFLG
          ora INTFLG
          pha                    ; SAVE [DIMFLG] FOR RECURSION.
          lda VALTYP
          pha                    ; SAVE [VALTYP] FOR RECURSION.
          ldy #0                 ; SET NUMBER OF DIMENSIONS TO ZERO.
INDLOP:   tya                    ; SAVE NUMBER OF DIMS.
          pha
          lda VARNAM+1           ; SAVE LOOKS.
          pha
          lda VARNAM
          pha
          jsr INTIDX             ; EVALUATE INDICE INTO FACMO&LO.
          pla                    ; GET BACK ALL... WE'RE HOME.
          sta VARNAM
          pla
          sta VARNAM+1
          pla                    ; (# OF DIMS).
          tay
          tsx
          lda 258,X
          pha                    ; PUSH DIMFLG AND VALTYP FURTHER.
          lda 257,X
          pha
          lda INDICE             ; PUT INDICE ONTO STACK.
          sta 258,X              ; UNDER DIMFLG AND VALTYP.
          lda INDICE+1
          sta 257,X
          iny                    ; INCREMENT # OF DIMS.
          jsr CHRGOT             ; GET TERMINATING CHARACTER.
          cmp #44                ; A COMMA?
          beq INDLOP
          sty COUNT              ; SAVE COUNT OF DIMS.
          jsr CHKCLS             ; MUST BE CLOSED PAREN.
          pla
          sta VALTYP             ; GET VALTYP AND
          pla
          sta INTFLG
          and #127
          sta DIMFLG             ; DIMFLG OFF STACK.
          ldx ARYTAB             ; PLACE TO START SEARCH.
          lda ARYTAB+1
LOPFDA:   stx LOWTR
          sta LOWTR+1
          cmp STREND+1           ; END OF ARRAYS?
          bne LOPFDV
          cpx STREND
          beq NOTFDD             ; A FINE THING! NO ARRAY!.
LOPFDV:   ldy #0
          lda (LOWTR),y
          iny
          cmp VARNAM             ; COMPARE HIGH ORDERS.
          bne NMARY1             ; NO WAY IS IT THIS. GET OUT OF HERE.
          lda VARNAM+1
          cmp (LOWTR),y          ; LOW ORDERS?
          beq GOTARY             ; WELL, HERE IT IS !!
NMARY1:   iny
          lda (LOWTR),y          ; GET LENGTH.
          clc
          adc LOWTR
          tax
          iny
          lda (LOWTR),y
          adc LOWTR+1
          bcc LOPFDA
BSERR:    ldx #ERRBS             ; GET BAD SUB ERROR NUMBER.
          .byte $2c
FCERR:    ldx #ERRFC             ; TOO BIG. "FUNCTION CALL" ERROR.
ERRGO3:   jmp ERROR
GOTARY:   ldx #ERRDD             ; PERHAPS A "RE-DIMENSION" ERROR
          lda DIMFLG             ; TEST THE DIMFLG
          bne ERRGO3
          jsr FMAPTR
          lda COUNT              ; GET NUMBER OF DIMS INPUT.
          ldy #4
          cmp (LOWTR),y          ; # OF DIMS THE SAME?
          bne BSERR              ; SAME SO GO GET DEFINITION.
          jmp GETDEF
NOTFDD:   jsr FMAPTR             ; FORM ARYPNT.
          jsr REASON
          lda #0
          tay
          sta CURTOL+1
          ldx #5
          lda VARNAM             ; THIS CODE ONLY WORKS FOR INTPRC=1
          sta (LOWTR),y
          bpl NOTFLT
          dex
NOTFLT:   iny
          lda VARNAM+1
          sta (LOWTR),y
          bpl STOMLT
          dex
          dex
STOMLT:   stx CURTOL
          lda COUNT
          iny
          iny
          iny
          sta (LOWTR),y          ; SAVE NUMBER OF DIMENSIONS.
LOPPTA:   ldx #11                ; DEFAULT SIZE.
          lda #0
          bit DIMFLG
          bvc NOTDIM             ; NOT IN A DIM STATEMENT.
          pla                    ; GET LOW ORDER OF INDICE.
          clc
          adc #1
          tax
          pla                    ; GET HIGH PART OF INDICE.
          adc #0
NOTDIM:   iny
          sta (LOWTR),y          ; STORE HIGH PART OF INDICE.
          iny
          txa
          sta (LOWTR),y          ; STORE LOW ORDER OF INDICE.
          jsr UMULT              ; [X,A]=[CURTOL]*[LOWTR,Y]
          stx CURTOL             ; SAVE NEW TALLY.
          sta CURTOL+1
          ldy INDEX
          dec COUNT              ; ANY MORE INDICES LEFT?
          bne LOPPTA
          adc ARYPNT+1
          bcs OMERR1             ; OVERFLOW.
          sta ARYPNT+1           ; COMPUTE WHERE TO ZERO.
          tay
          txa
          adc ARYPNT
          bcc GREASE
          iny
          beq OMERR1
GREASE:   jsr REASON             ; GET ROOM.
          sta STREND             ; NEW END OF STORAGE.
          sty STREND+1
          lda #0
          inc CURTOL+1
          ldy CURTOL
          beq DECCUR
ZERITA:   dey
          sta (ARYPNT),y
          bne ZERITA
DECCUR:   dec ARYPNT+1
          dec CURTOL+1
          bne ZERITA             ; DO ANOTHER BLOCK.
          inc ARYPNT+1           ; BUMP BACK UP. WILL USE LATER.
          sec
          lda STREND
          sbc LOWTR              ; DETERMINE LENGTH.
          ldy #2
          sta (LOWTR),y          ; LOW.
          lda STREND+1
          iny
          sbc LOWTR+1
          sta (LOWTR),y          ; HIGH.
          lda DIMFLG
          bne DIMRTS             ; BYE.
          iny
GETDEF:   lda (LOWTR),y
          sta COUNT              ; SAVE A COUNTER.
          lda #0                 ; ZERO [CURTOL].
          sta CURTOL
INLPNM:   sta CURTOL+1
          iny
          pla                    ; GET LOW INDICE.
          tax
          sta INDICE
          pla                    ; AND THE HIGH PART
          sta INDICE+1
          cmp (LOWTR),y          ; COMPARE WITH MAX INDICE.
          bcc INLPN2
          bne BSERR7             ; IF GREATER, "BAD SUBSCRIPT" ERROR.
          iny
          txa
          cmp (LOWTR),y
          bcc INLPN1
BSERR7:   jmp BSERR
OMERR1:   jmp OMERR
INLPN2:   iny
INLPN1:   lda CURTOL+1           ; DON'T MULTIPLY IF CURTOL=0.
          ora CURTOL
          clc                    ; PREPARE TO GET INDICE BACK.
          beq ADDIND             ; GET HIGH PART OF INDICE BACK.
          jsr UMULT              ; MULTIPLY [CURTOL] BY [LOWTR,Y,Y+1].
          txa
          adc INDICE             ; ADD IN [INDICE].
          tax
          tya
          ldy INDEX1
ADDIND:   adc INDICE+1
          stx CURTOL
          dec COUNT              ; ANY MORE?
          bne INLPNM
          sta CURTOL+1           ; FIX ARRAY BUG ****
          ldx #5                 ; THIS CODE ONLY WORKS FOR INTPRC=1
          lda VARNAM
          bpl NOTFL1
          dex
NOTFL1:   lda VARNAM+1
          bpl STOML1
          dex
          dex
STOML1:   stx ADDEND
          lda #0
          jsr UMULTD             ; ON RTS, A&Y=HI . X=LO.
          txa
          adc ARYPNT
          sta VARPNT
          tya
          adc ARYPNT+1
          sta VARPNT+1
          tay
          lda VARPNT
DIMRTS:   rts

; INTEGER ARITHMETIC ROUTINES.
UMULT:    sty INDEX
          lda (LOWTR),y
          sta ADDEND             ; LOW, THEN HIGH.
          dey
          lda (LOWTR),y          ; PUT [LOWTR,Y,Y+1] IN FASTER MEMORY.
UMULTD:   sta ADDEND+1
          lda #16
          sta DECCNT
          ldx #0                 ; CLR THE ACCS.
          ldy #0                 ; RESULT INITIALLY ZERO.
UMULTC:   txa
          asl A                  ; MULTIPLY BY TWO.
          tax
          tya
          rol A
          tay
          bcs OMERR1             ; TWO MUCH !
          asl CURTOL
          rol CURTOL+1
          bcc UMLCNT             ; NOTHING IN THIS POSITION TO MULTIPLY.
          clc
          txa
          adc ADDEND
          tax
          tya
          adc ADDEND+1
          tay
          bcs OMERR1             ; MAN, JUST TOO MUCH !
UMLCNT:   dec DECCNT             ; DONE?
          bne UMULTC             ; KEEP IT UP.
UMLRTS:   rts                    ; YES, ALL DONE.

; FRE FUNCTION AND INTEGER TO FLOATING ROUTINES.
FRE:      lda VALTYP
          beq NOFREF
          jsr FREFAC
NOFREF:   jsr GARBA2
          sec
          lda FRETOP             ; WE WANT
          sbc STREND             ; [FRETOP]-[STREND].
          tay
          lda FRETOP+1
          sbc STREND+1
GIVAYF:   ldx #0
          stx VALTYP
          sta FACHO
          sty FACHO+1
          ldx #144               ; SET EXPONENT TO 2^16.
          jmp FLOATS             ; TURN IT TO A FLOATING PNT #.
POS:      ldy TRMPOS             ; GET POSITION.
SNGFLT:   lda #0
          beq GIVAYF             ; FLOAT IT.

; SIMPLE-USER-DEFINED-FUNCTION CODE.
ERRDIR:   ldx CURLIN+1           ; DIR MODE HAS [CURLIN]=0,255
          inx                    ; SO NOW, IS RESULT ZERO?
          bne DIMRTS
          ldx #ERRID             ; INPUT DIRECT ERROR CODE.
          .byte $2c
ERRGUF:   ldx #ERRUF             ; USER DEFINED FUNCTION NEVER DEFINED
ERRGO1:   jmp ERROR
DEF:      jsr GETFNM             ; GET A PNTR TO THE FUNCTION.
          jsr ERRDIR
          jsr CHKOPN             ; MUST HAVE "(".
          lda #128
          sta SUBFLG             ; PROHIBIT SUBSCRIPTED VARIABLES.
          jsr PTRGET             ; GET PNTR TO ARGUMENT.
          jsr CHKNUM             ; IS IT A NUMBER?
          jsr CHKCLS             ; MUST HAVE ")"
          lda #EQULTK            ; MUST HAVE "=".
          jsr SYNCHR
          pha                    ; PUT CRAZY BYTE ON.
          lda VARPNT+1
          pha
          lda VARPNT
          pha
          lda TXTPTR+1
          pha
          lda TXTPTR
          pha
          jsr DATA
          jmp DEFFIN
GETFNM:   lda #FNTK              ; MUST START WITH FN.
          jsr SYNCHR
          ora #128               ; PUT FUNCTION BIT ON.
          sta SUBFLG
          jsr PTRGT2             ; GET POINTER TO FUNCTION OR CREATE ANEW.
          sta DEFPNT
          sty DEFPNT+1
          jmp CHKNUM             ; MAKE SURE IT'S NOT A STRING AND RETURN.
FNDOER:   jsr GETFNM             ; GET THE FUNCTION'S NAME.
          lda DEFPNT+1
          pha
          lda DEFPNT
          pha
          jsr PARCHK             ; EVALUATE PARAMETER.
          jsr CHKNUM
          pla
          sta DEFPNT
          pla
          sta DEFPNT+1
          ldy #2
          lda (DEFPNT),y         ; GET POINTER TO VARIABLE.
          sta VARPNT             ; SAVE VARIABLE POINTER.
          tax
          iny
          lda (DEFPNT),y
          beq ERRGUF
          sta VARPNT+1
          iny                    ; SINCE DEF USES ONLY 4.
DEFSTF:   lda (VARPNT),y
          pha                    ; PUSH IT ALL ON STACK.
          dey                    ; SINCE WE ARE RECURSING MAYBE.
          bpl DEFSTF
          ldy VARPNT+1
          jsr MOVMF              ; PUT CURRENT FAC INTO OUR ARG VARIABLE.
          lda TXTPTR+1           ; SAVE TEXT POINTER.
          pha
          lda TXTPTR
          pha
          lda (DEFPNT),y         ; PNTR TO FUNCTION.
          sta TXTPTR
          iny
          lda (DEFPNT),y
          sta TXTPTR+1
          lda VARPNT+1           ; SAVE VARIABLE POINTER.
          pha
          lda VARPNT
          pha
          jsr FRMNUM             ; EVALUATE FORMULA AND CHECK NUMERIC.
          pla
          sta DEFPNT
          pla
          sta DEFPNT+1
          jsr CHRGOT
          beq *+5                ; IT DIDN'T TERMINATE. HUH?
          jmp SNERR
          pla                    ; RESTORE TEXT PNTR.
          sta TXTPTR
          pla
          sta TXTPTR+1
DEFFIN:   ldy #0
          pla                    ; GET OLD ARG VALUE OFF STACK
          sta (DEFPNT),y         ; AND PUT IT BACK IN VARIABLE.
          pla
          iny
          sta (DEFPNT),y
          pla
          iny
          sta (DEFPNT),y
          pla
          iny
          sta (DEFPNT),y
          pla
          iny
          sta (DEFPNT),y
DEFRTS:   rts

; STRING FUNCTIONS.
STR:      jsr CHKNUM             ; ARG HAS TO BE NUMERIC.
          ldy #0
          jsr FOUTC              ; DO ITS OUTPUT.
          pla
          pla
TIMSTR:   lda #<LOFBUF
          ldy #>LOFBUF
          beq STRLIT             ; SCAN IT AND TURN IT INTO A STRING.
STRINI:   ldx FACMO              ; GET FACMO TO STORE IN DSCPNT.
          ldy FACMO+1
          stx DSCPNT             ; RETAIN THE DESCRIPTOR POINTER.
          sty DSCPNT+1
STRSPA:   jsr GETSPA             ; GET STRING SPACE.
          stx DSCTMP+1           ; SAVE LOCATION.
          sty DSCTMP+1+1
          sta DSCTMP             ; SAVE LENGTH.
          rts                    ; ALL DONE.
STRLIT:   ldx #34
          stx CHARAC
          stx ENDCHR
STRLT2:   sta STRNG1             ; SAVE POINTER TO STRING.
          sty STRNG1+1
          sta DSCTMP+1           ; IN CASE NO STRCPY.
          sty DSCTMP+1+1
          ldy #255               ; INITIALIZE CHARACTER COUNT.
STRGET:   iny
          lda (STRNG1),y         ; GET CHARACTER.
          beq STRFI1             ; IF ZERO.
          cmp CHARAC             ; THIS TERMINATOR?
          beq STRFIN
          cmp ENDCHR
          bne STRGET             ; LOOK FURTHER.
STRFIN:   cmp #34                ; QUOTE?
          beq STRFI2
STRFI1:   clc                    ; NO, BACK UP.
STRFI2:   sty DSCTMP             ; RETAIN COUNT.
          tya
          adc STRNG1             ; WISHING TO SET [TXTPTR].
          sta STRNG2
          ldx STRNG1+1
          bcc STRST2
          inx
STRST2:   stx STRNG2+1
          lda STRNG1+1           ; IF PAGE 0, COPY SINCE IT IS EITHER
          beq STRCP
          cmp #BUFPAG
          bne PUTNEW
STRCP:    tya
          jsr STRINI
          ldx STRNG1
          ldy STRNG1+1
          jsr MOVSTR             ; MOVE STRING.
PUTNEW:   ldx TEMPPT             ; POINTER TO FIRST FREE TEMP.
          cpx #TEMPST+9
          bne PUTNW1
          ldx #ERRST             ; STRING TEMPORARY ERROR.
ERRGO2:   jmp ERROR              ; GO TELL HIM.
PUTNW1:   lda DSCTMP
          sta 0,X
          lda DSCTMP+1
          sta 1,X
          lda DSCTMP+2
          sta 2,X
          ldy #0
          stx FACMO
          sty FACMO+1
          sty FACOV
          dey
          sty VALTYP             ; TYPE IS "STRING".
          stx LASTPT             ; SET POINTER TO LAST-USED TEMP.
          inx
          inx
          inx                    ; POINT FURTHER.
          stx TEMPPT             ; SAVE POINTER TO NEXT TEMP IF ANY.
          rts                    ; ALL DONE.
GETSPA:   lsr GARBFL             ; SIGNAL NO GARBAGE COLLECTION YET.
TRYAG2:   pha                    ; SAVE FOR LATER.
          eor #255
          sec                    ; ADD ONE TO COMPLETE NEGATION.
          adc FRETOP
          ldy FRETOP+1
          bcs TRYAG3
          dey
TRYAG3:   cpy STREND+1           ; COMPARE HIGH ORDERS.
          bcc GARBAG             ; MAKE ROOM FOR MORE.
          bne STRFRE             ; SAVE NEW FRETOP.
          cmp STREND             ; COMPARE LOW ORDERS.
          bcc GARBAG             ; CLEAN UP.
STRFRE:   sta FRETOP             ; SAVE NEW [FRETOP].
          sty FRETOP+1
          sta FRESPC             ; PUT IT THERE OLD MAN.
          sty FRESPC+1
          tax                    ; PRESERVE A IN X.
          pla                    ; GET COUNT BACK IN ACCA.
          rts                    ; ALL DONE.
GARBAG:   ldx #ERROM             ; "OUT OF STRING SPACE"
          lda GARBFL
          bmi ERRGO2
          jsr GARBA2
          lda #128
          sta GARBFL
          pla                    ; GET BACK STRING LENGTH.
          bne TRYAG2
GARBA2:
          ldx MEMSIZ
          lda MEMSIZ+1
FNDVAR:   stx FRETOP             ; LIKE SO.
          sta FRETOP+1
          ldy #0
          sty GRBPNT+1
          sty GRBPNT             ; BOTH BYTES SET TO ZERO (FIX BUG)
          lda STREND
          ldx STREND+1
          sta GRBTOP
          stx GRBTOP+1
          lda #<TEMPST
          ldx #>TEMPST
          sta INDEX1
          stx INDEX1+1
TVAR:     cmp TEMPPT             ; DONE WITH TEMPS?
          beq SVARS              ; YEP.
          jsr DVAR
          beq TVAR               ; LOOP.
SVARS:    lda #6+ADDPRC
          sta FOUR6
          lda VARTAB             ; GET START OF SIMPLE VARIABLES.
          ldx VARTAB+1
          sta INDEX1
          stx INDEX1+1
SVAR:     cpx ARYTAB+1           ; DONE WITH SIMPLE VARIABLES?
          bne SVARGO
          cmp ARYTAB
          beq ARYVAR             ; YEP.
SVARGO:   jsr DVARS              ; DO IT , AGAIN.
          beq SVAR               ; LOOP.
ARYVAR:   sta ARYPNT             ; SAVE FOR ADDITION.
          stx ARYPNT+1
          lda #STRSIZ
          sta FOUR6
ARYVA2:   lda ARYPNT             ; GET THE POINTER TO VARIABLE.
          ldx ARYPNT+1
ARYVA3:   cpx STREND+1           ; DONE WITH ARRAYS?
          bne ARYVGO
          cmp STREND
          bne *+5                ; YES, GO FINISH UP.
          jmp GRBPAS
ARYVGO:   sta INDEX1
          stx INDEX1+1
          ldy #1-ADDPRC
          lda (INDEX1),y
          tax
          iny
          lda (INDEX1),y
          php
          iny
          lda (INDEX1),y
          adc ARYPNT
          sta ARYPNT             ; FORM POINTER TO NEXT ARRAY VAR.
          iny
          lda (INDEX1),y
          adc ARYPNT+1
          sta ARYPNT+1
          plp
          bpl ARYVA2
          txa
          bmi ARYVA2
          iny
          lda (INDEX1),y
          ldy #0                 ; RESET INDEX Y.
          asl A
          adc #5                 ; CARRY IS OFF AND OFF AFTER ADD.
          adc INDEX1
          sta INDEX1
          bcc ARYGET
          inc INDEX1+1
ARYGET:   ldx INDEX1+1
ARYSTR:   cpx ARYPNT+1           ; END OF THE ARRAY?
          bne GOGO
          cmp ARYPNT
          beq ARYVA3
GOGO:     jsr DVAR
          beq ARYSTR             ; CYCLE.
DVARS:
          lda (INDEX1),y
          bmi DVARTS
          iny
          lda (INDEX1),y
          bpl DVARTS
          iny
DVAR:     lda (INDEX1),y         ; IS LENGTH=0?
          beq DVARTS             ; YES, RETURN.
          iny
          lda (INDEX1),y         ; GET LOW(ADR).
          tax
          iny
          lda (INDEX1),y
          cmp FRETOP+1           ; COMPARE HIGHS.
          bcc DVAR2              ; IF THIS STRING'S PNTR .GE. [FRETOP]
          bne DVARTS             ; NO NEED TO MESS WITH IT FURTHER.
          cpx FRETOP             ; COMPARE LOWS.
          bcs DVARTS
DVAR2:    cmp GRBTOP+1
          bcc DVARTS             ; IF THIS STRING IS BELOW PREVIOUS,
          bne DVAR3
          cpx GRBTOP             ; COMPARE LOW ORDERS.
          bcc DVARTS             ; [X,A] .LE. [GRBTOP].
DVAR3:    stx GRBTOP
          sta GRBTOP+1
          lda INDEX1
          ldx INDEX1+1
          sta GRBPNT
          stx GRBPNT+1
          lda FOUR6
          sta SIZE
DVARTS:   lda FOUR6
          clc
          adc INDEX1
          sta INDEX1
          bcc GRBRTS
          inc INDEX1+1
GRBRTS:   ldx INDEX1+1
          ldy #0
          rts                    ; DONE.
GRBPAS:   lda GRBPNT+1           ; VARIABLE POINTER.
          ora GRBPNT
          beq GRBRTS             ; ALL DONE.
          lda SIZE
          and #4                 ; LEAVES C OFF.
          lsr A
          tay
          sta SIZE
          lda (GRBPNT),y
          adc LOWTR
          sta HIGHTR
          lda LOWTR+1
          adc #0
          sta HIGHTR+1
          lda FRETOP
          ldx FRETOP+1
          sta HIGHDS             ; WHERE IT ALL GOES.
          stx HIGHDS+1
          jsr BLTUC
          ldy SIZE
          iny
          lda HIGHDS             ; GET POSITION OF START OF RESULT.
          sta (GRBPNT),y
          tax
          inc HIGHDS+1
          lda HIGHDS+1
          iny
          sta (GRBPNT),y         ; CHANGE ADDR OF STRING IN VAR.
          jmp FNDVAR             ; GO TO FNDVAR WITH SOMETHING FOR
CAT:      lda FACLO              ; PSH HIGH ORDER ONTO STACK.
          pha
          lda FACMO              ; AND THE LOW.
          pha
          jsr EVAL               ; CAN COME BACK HERE SINCE
          jsr CHKSTR             ; RESULT MUST BE STRING.
          pla
          sta STRNG1             ; GET HIGH ORDER OF OLD DESC.
          pla
          sta STRNG1+1
          ldy #0
          lda (STRNG1),y         ; GET LENGTH OF OLD STRING.
          clc
          adc (FACMO),y
          bcc SIZEOK             ; RESULT IS LESS THAN 256.
          ldx #ERRLS             ; ERROR "LONG STRING".
          jmp ERROR
SIZEOK:   jsr STRINI             ; INITIALIZE STRING.
          jsr MOVINS             ; MOVE IT.
          lda DSCPNT             ; GET POINTER TO SECOND.
          ldy DSCPNT+1
          jsr FRETMP             ; FREE IT.
          jsr MOVDO
          lda STRNG1
          ldy STRNG1+1
          jsr FRETMP
          jsr PUTNEW
          jmp TSTOP              ; "CAT" REENTERS FORM EVAL AT TSTOP.
MOVINS:   ldy #0                 ; GET ADDR OF STRING.
          lda (STRNG1),y
          pha
          iny
          lda (STRNG1),y
          tax
          iny
          lda (STRNG1),y
          tay
          pla
MOVSTR:   stx INDEX
          sty INDEX+1
MOVDO:    tay
          beq MVDONE
          pha
MOVLP:    dey
          lda (INDEX),y
          sta (FRESPC),y
QMOVE:    tya
          bne MOVLP
          pla
MVDONE:   clc
          adc FRESPC
          sta FRESPC
          bcc MVSTRT
          inc FRESPC+1
MVSTRT:   rts
FRESTR:   jsr CHKSTR             ; MAKE SURE ITS A STRING.
FREFAC:   lda FACMO              ; FREE UP STR PNT'D TO BY FAC.
          ldy FACMO+1
FRETMP:   sta INDEX              ; GET LENGTH FOR LATER.
          sty INDEX+1
          jsr FRETMS             ; FREE UP THE TEMPORARY DESC.
          php                    ; SAVE CODES.
          ldy #0                 ; PREP TO GET STUFF.
          lda (INDEX),y          ; GET COUNT AND
          pha                    ; SAVE IT.
          iny
          lda (INDEX),y
          tax                    ; SAVE LOW ORDER.
          iny
          lda (INDEX),y
          tay                    ; SAVE HIGH ORDER.
          pla
          plp                    ; RETURN STATUS.
          bne FRETRT
          cpy FRETOP+1           ; STRING IS LAST ONE IN?
          bne FRETRT
          cpx FRETOP
          bne FRETRT
          pha
          clc
          adc FRETOP
          sta FRETOP
          bcc FREPLA
          inc FRETOP+1
FREPLA:   pla                    ; GET COUNT BACK.
FRETRT:   stx INDEX              ; SAVE FOR LATER USE.
          sty INDEX+1
          rts
FRETMS:   cpy LASTPT+1           ; LAST ENTRY TO TEMP?
          bne FRERTS
          cmp LASTPT
          bne FRERTS
          sta TEMPPT
          sbc #STRSIZ            ; POINT TO LAST ONE.
          sta LASTPT             ; UPDATE TEMP PNTR.
          ldy #0                 ; ALSO CLEARS ZFLG SO WE DO REST OF FRETMP.
FRERTS:   rts                    ; ALL DONE.
CHR:      jsr CONINT             ; GET INTEGER IN RANGE.
          txa
          pha
          lda #1                 ; ONE-CHARACTER STRING.
          jsr STRSPA             ; GET SPACE FOR STRING.
          pla
          ldy #0
          sta (DSCTMP+1),y
          pla                    ; GET RID OF "CHKNUM" RETURN ADDR.
          pla
RLZRET:   jmp PUTNEW             ; SETUP FAC TO POINT TO DESC.
LEFT:     jsr PREAM              ; TEST PARAMETERS.
          cmp (DSCPNT),y
          tya
RLEFT:    bcc RLEFT1
          lda (DSCPNT),y
          tax                    ; PUT LENGTH INTO X.
          tya                    ; ZERO A, THE OFFSET.
RLEFT1:   pha                    ; SAVE OFFSET.
RLEFT2:   txa
RLEFT3:   pha                    ; SAVE LENGTH.
          jsr STRSPA             ; GET SPACE.
          lda DSCPNT
          ldy DSCPNT+1
          jsr FRETMP
          pla
          tay
          pla
          clc
          adc INDEX              ; COMPUTE WHERE TO COPY.
          sta INDEX
          bcc PULMOR
          inc INDEX+1
PULMOR:   tya
          jsr MOVDO              ; GO MOVE IT.
          jmp PUTNEW
RIGHT:    jsr PREAM
          clc                    ; [LENGTH DES'D]-[LENGTH]-1.
          sbc (DSCPNT),y
          eor #255               ; NEGATE.
          jmp RLEFT
MID:      lda #255               ; DEFAULT.
          sta FACLO              ; SAVE FOR LATER COMPARE.
          jsr CHRGOT             ; GET CURRENT CHARACTER.
          cmp #41                ; IS IT A RIGHT PAREN )?
          beq MID2               ; NO THIRD PARAM.
          jsr CHKCOM             ; MUST HAVE COMMA.
          jsr GETBYT             ; GET THE LENGTH INTO "FACLO".
MID2:     jsr PREAM              ; CHECK IT OUT.
          beq GOFUC              ; THERE IS NO POSTION 0
          dex                    ; COMPUTE OFFSET.
          txa
          pha                    ; PRSERVE AWHILE.
          clc
          ldx #0
          sbc (DSCPNT),y         ; GET LENGTH OF WHAT'S LEFT.
          bcs RLEFT2             ; GIVE NULL STRING.
          eor #255               ; IN SUB C WAS 0 SO JUST COMPLEMENT.
          cmp FACLO              ; GREATER THAN WHAT'S DESIRED?
          bcc RLEFT3             ; NO, COPY THAT MUCH.
          lda FACLO              ; GET LENGTH OF WHAT'S DESIRED.
          bcs RLEFT3             ; COPY IT.
PREAM:    jsr CHKCLS             ; PARAM LIST SHOULD END.
          pla                    ; GET THE RETURN ADDRESS INTO
          tay                    ; [JMPER+1,Y]
          pla
          sta JMPER+1
          pla                    ; GET RID OF FINGO'S JSR RET ADDR.
          pla
          pla                    ; GET LENGTH.
          tax
          pla
          sta DSCPNT
          pla
          sta DSCPNT+1
          lda JMPER+1            ; PUT RETURN ADDRESS BACK ON
          pha
          tya
          pha
          ldy #0
          txa
          rts
LEN:      jsr LEN1
          jmp SNGFLT
LEN1:     jsr FRESTR             ; FREE UP STRING.
          ldx #0
          stx VALTYP             ; FORCE NUMERIC.
          tay                    ; SET CODES ON LENGTH.
          rts                    ; DONE.
ASC:      jsr LEN1
          beq GOFUC              ; NULL STRING, BAD ARG.
          ldy #0
          lda (INDEX1),y         ; GET CHARACTER.
          tay
          jmp SNGFLT
GOFUC:    jmp FCERR
GTBYTC:   jsr CHRGET
GETBYT:   jsr FRMNUM             ; READ FORMULA INTO FAC.
CONINT:   jsr POSINT             ; CONVERT THE FAC TO A SINGLE BYTE INT.
          ldx FACMO
          bne GOFUC              ; RESULT MUST BE .LE. 255.
          ldx FACLO
CHRGO2:   jmp CHRGOT             ; SET CONDITION CODES ON TERMINATOR.
VAL:      jsr LEN1               ; DO SETUP. SET RESULT=NUMERIC.
          bne *+5                ; ZERO THE FAC ON A NULL STRING
          jmp ZEROFC
          ldx TXTPTR
          ldy TXTPTR+1
          stx STRNG2             ; SAVE FOR LATER.
          sty STRNG2+1
          ldx INDEX1
          stx TXTPTR
          clc
          adc INDEX1
          sta INDEX2
          ldx INDEX1+1
          stx TXTPTR+1
          bcc VAL2               ; NO CARRY, NO INC.
          inx
VAL2:     stx INDEX2+1
          ldy #0
          lda (INDEX2),y         ; PRESERVE CHARACTER.
          pha
          lda #0                 ; SET A TERMINATOR.
          sta (INDEX2),y
          jsr CHRGOT             ; GET CHARACTER PNT'D TO AND SET FLAGS.
          jsr FIN
          pla                    ; GET PRES'D CHARACTER.
          ldy #0
          sta (INDEX2),y         ; STUFF IT BACK.
ST2TXT:   ldx STRNG2
          ldy STRNG2+1
          stx TXTPTR
          sty TXTPTR+1
VALRTS:   rts                    ; ALL DONE WITH STRINGS.

; PEEK, POKE, AND FNWAIT.
GETNUM:   jsr FRMNUM             ; GET ADDRESS.
          jsr GETADR             ; GET THAT LOCATION.
COMBYT:   jsr CHKCOM             ; CHECK FOR A COMMA.
          jmp GETBYT             ; GET SOMETHING TO STORE AND RETURN.
GETADR:   lda FACSGN             ; EXAMINE SIGN.
          bmi GOFUC              ; FUNCTION CALL ERROR.
          lda FACEXP             ; EXAMINE EXPONENT.
          cmp #145
          bcs GOFUC              ; FUNCTION CALL ERROR.
          jsr QINT               ; INTEGERIZE IT.
          lda FACMO
          ldy FACMO+1
          sty POKER
          sta POKER+1
          rts                    ; IT'S DONE !.
PEEK:     lda POKER+1
          pha
          lda POKER
          pha
          jsr GETADR
          ldy #0
GETCON:   lda (POKER),y          ; GET THAT BYTE.
          tay
DOSGFL:   pla
          sta POKER
          pla
          sta POKER+1
          jmp SNGFLT             ; FLOAT IT.
POKE:     jsr GETNUM
          txa
          ldy #0
          sta (POKER),y          ; STORE VALUE AWAY.
          rts                    ; SCANNED  EVERYTHING.
FNWAIT:   jsr GETNUM
          stx ANDMSK
          ldx #0
          jsr CHRGOT
          beq STORDO
          jsr COMBYT             ; GET MASK2.
STORDO:   stx EORMSK
          ldy #0
WAITER:   lda (POKER),y
          eor EORMSK
          and ANDMSK
          beq WAITER
ZERRTS:   rts                    ; GOT A NONZERO.

; FLOATING POINT MATH PACKAGE CONFIGURATION.

; FLOATING POINT ADDITION AND SUBTRACTION.
FADDH:    lda #<FHALF            ; ENTRY TO ADD 1/2.
          ldy #>FHALF
          jmp FADD               ; UNPACK AND GO ADD IT.
FSUB:     jsr CONUPK             ; UNPACK ARGUMENT INTO ARG.
FSUBT:    lda FACSGN
          eor #255               ; COMPLEMENT IT.
          sta FACSGN
          eor ARGSGN             ; COMPLEMENT ARISGN.
          sta ARISGN
          lda FACEXP             ; SET CODES ON FACEXP.
          jmp FADDT              ; [Y]=ARGEXP..
FADD5:    jsr SHIFTR             ; DO A LONG SHIFT.
          bcc FADD4              ; CONTINUE WITH ADDITION.
FADD:     jsr CONUPK
FADDT:    bne *+5                ; IF FAC=0, RESULT IS IN ARG.
          jmp MOVFA
          ldx FACOV
          stx OLDOV
          ldx #ARGEXP            ; DEFAULT IS SHIFT ARGUMENT.
          lda ARGEXP             ; IF ARG=0, FAC IS RESULT.
FADDC:    tay                    ; ALSO COPY ACCA INTO ACCY.
          beq ZERRTS             ; RETURN.
          sec
          sbc FACEXP
          beq FADD4              ; NO SHIFTING.
          bcc FADDA              ; BR IF ARGEXP.LT.FACEXP.
          sty FACEXP             ; RESULTING EXPONENT.
          ldy ARGSGN             ; SINCE ARG IS BIGGER, IT'S
          sty FACSGN             ; SIGN IS SIGN OF RESULT.
          eor #255               ; SHIFT A NEGATIVE NUMBER OF PLACES.
          adc #0                 ; COMPLETE NEGATION. W/ C=1.
          ldy #0                 ; ZERO OLDOV.
          sty OLDOV
          ldx #FAC               ; SHIFT THE FAC INSTEAD.
          bne FADD1
FADDA:    ldy #0
          sty FACOV
FADD1:    cmp #256-7             ; FOR SPEED AND NECESSITY.  GETS
          bmi FADD5              ; SHIFT BIG.
          tay
          lda FACOV              ; SET FACOV.
          lsr 1,X                ; GETS 0 IN MOST SIG BIT.
          jsr ROLSHF             ; DO THE ROLLING.
FADD4:    bit ARISGN             ; GET RESULTING SIGN.
          bpl FADD2              ; IF POSITIVE, ADD.
FADD3:    ldy #FACEXP
          cpx #ARGEXP            ; FAC IS BIGGER.
          beq SUBIT
          ldy #ARGEXP            ; ARG IS BIGGER.
SUBIT:    sec
          eor #255
          adc OLDOV
          sta FACOV
          lda 3+ADDPRC,Y
          sbc 3+ADDPRC,X
          sta FACLO
          lda 2+ADDPRC,Y
          sbc 2+ADDPRC,X
          sta FACMO
          lda 2,Y
          sbc 2,X
          sta FACMOH
          lda 1,Y
          sbc 1,X
          sta FACHO
FADFLT:   bcs NORMAL             ; HERE IF SIGNS DIFFER. IF CARRY,
          jsr NEGFAC             ; NEGATE [FAC].
NORMAL:   ldy #0
          tya
          clc
NORM3:    ldx FACHO
          bne NORM1
          ldx FACHO+1            ; SHIFT 8 BITS AT A TIME FOR SPEED.
          stx FACHO
          ldx FACMOH+1
          stx FACMOH
          ldx FACMO+1
          stx FACMO
          ldx FACOV
          stx FACLO
          sty FACOV
          adc #8
          cmp #8+24
          bne NORM3
ZEROFC:   lda #0                 ; NOT NEED BY NORMAL BUT BY OTHERS.
ZEROF1:   sta FACEXP             ; NUMBER MUST BE ZERO.
ZEROML:   sta FACSGN             ; MAKE SIGN POSITIVE.
          rts                    ; ALL DONE.
FADD2:    adc OLDOV
          sta FACOV
          lda FACLO
          adc ARGLO
          sta FACLO
          lda FACMO
          adc ARGMO
          sta FACMO
          lda FACMOH
          adc ARGMOH
          sta FACMOH
          lda FACHO
          adc ARGHO
          sta FACHO
          jmp SQUEEZ             ; GO ROUND IF SIGNS SAME.
NORM2:    adc #1                 ; DECREMENT SHIFT COUNT.
          asl FACOV              ; SHIFT ALL LEFT ONE BIT.
          rol FACLO
          rol FACMO
          rol FACMOH
          rol FACHO
NORM1:    bpl NORM2              ; IF MSB=0 SHIFT AGAIN.
          sec
          sbc FACEXP
          bcs ZEROFC
          eor #255
          adc #1                 ; COMPLEMENT.
          sta FACEXP
SQUEEZ:   bcc RNDRTS             ; BITS TO SHIFT?
RNDSHF:   inc FACEXP
          beq OVERR
          ror FACHO
          ror FACMOH
          ror FACMO
          ror FACLO
          ror FACOV
RNDRTS:   rts                    ; ALL DONE ADDING.
NEGFAC:   lda FACSGN             ; COMPLEMENT FAC    ENTIRELY.
          eor #255
          sta FACSGN
NEGFCH:   lda FACHO              ; COMPLEMENT JUST THE NUMBER.
          eor #255
          sta FACHO
          lda FACMOH
          eor #255
          sta FACMOH
          lda FACMO
          eor #255
          sta FACMO
          lda FACLO
          eor #255
          sta FACLO
          lda FACOV
          eor #255
          sta FACOV
          inc FACOV
          bne INCFRT
INCFAC:   inc FACLO
          bne INCFRT
          inc FACMO
          bne INCFRT             ; IF NO CARRY, RETURN.
          inc FACMOH
          bne INCFRT
          inc FACHO              ; CARRY INCREMENT.
INCFRT:   rts
OVERR:    ldx #ERROV
          jmp ERROR              ; TELL USER.
MULSHF:   ldx #RESHO-1           ; ENTRY POINT FOR MULTIPLIER.
SHFTR2:   ldy 3+ADDPRC,X         ; SHIFT BYTES FIRST.
          sty FACOV
          ldy 3,X
          sty 4,X
          ldy 2,X                ; GET MO.
          sty 3,X                ; STORE LO.
          ldy 1,X                ; GET HO.
          sty 2,X                ; STORE MO.
          ldy BITS
          sty 1,X                ; STORE HO.
SHIFTR:   adc #8
          bmi SHFTR2
          beq SHFTR2
          sbc #8                 ; C CAN BE EITHER 1,0 AND IT WORKS.
          tay
          lda FACOV
          bcs SHFTRT             ; EQUIV TO BEQ HERE.
SHFTR3:   asl 1,X
          bcc SHFTR4
          inc 1,X
SHFTR4:   ror 1,X
          ror 1,X                ; YES, TWO OF THEM.
ROLSHF:
          ror 2,X
          ror 3,X
          ror 4,X
          ror A                  ; ROTATE ARGUMENT 1 BIT RIGHT.
SHFTR7:   iny
          bne SHFTR3             ; $$$ ( MOST EXPENSIVE ! )
SHFTRT:   clc                    ; CLEAR OUTPUT OF FACOV.
          rts

; NATURAL LOG FUNCTION.
FONE:     .byte 129              ; 1.0
          .byte 0
          .byte 0
          .byte 0
          .byte 0
LOGCN2:   .byte 3                ; DEGREE-1
          .byte 127              ; .43425594188
          .byte 94
          .byte 86
          .byte 203
          .byte 121
          .byte 128              ; .57658454134
          .byte 19
          .byte 155
          .byte 11
          .byte 100
          .byte 128              ; .96180075921
          .byte 118
          .byte 56
          .byte 147
          .byte 22
          .byte 130              ; 2.8853900728
          .byte 56
          .byte 170
          .byte 59
          .byte 32
SQRHLF:   .byte 128              ; SQR(0.5)
          .byte 53
          .byte 4
          .byte 243
          .byte 52
SQRTWO:   .byte 129              ; SQR(2.0)
          .byte 53
          .byte 4
          .byte 243
          .byte 52
NEGHLF:   .byte 128              ; -1/2
          .byte 128
          .byte 0
          .byte 0
          .byte 0
LOG2:     .byte 128              ; LN(2)
          .byte 49
          .byte 114
          .byte 23
          .byte 248
LOG:      jsr SIGN               ; IS IT POSITIVE?
          beq LOGERR
          bpl LOG1
LOGERR:   jmp FCERR              ; CAN'T TOLERATE NEG OR ZERO.
LOG1:     lda FACEXP             ; GET EXPONENT INTO ACCA.
          sbc #127               ; REMOVE BIAS. (CARRY IS OFF)
          pha                    ; SAVE AWHILE.
          lda #128
          sta FACEXP             ; RESULT IS FAC IN RANGE [0.5,1].
          lda #<SQRHLF           ; GET POINTER TO SQR(0.5).
          ldy #>SQRHLF
          jsr FADD               ; ADD TO FAC.
          lda #<SQRTWO           ; GET SQR(2.).
          ldy #>SQRTWO
          jsr FDIV
          lda #<FONE
          ldy #>FONE
          jsr FSUB
          lda #<LOGCN2
          ldy #>LOGCN2
          jsr POLYX              ; EVALUATE APPROXIMATION POLYNOMIAL.
          lda #<NEGHLF           ; ADD IN LAST CONSTANT.
          ldy #>NEGHLF
          jsr FADD
          pla                    ; GET EXPONENT BACK.
          jsr FINLOG             ; ADD IT IN.
MULLN2:   lda #<LOG2             ; MULTIPLY RESULT BY LOG(2.0).
          ldy #>LOG2

; FLOATING MULTIPLICATION AND DIVISION.
FMULT:    jsr CONUPK             ; UNPACK THE CONSTANT INTO ARG FOR USE.
FMULTT:   bne *+5                ; IF FAC=0, RETURN. FAC IS SET.
          jmp MULTRT
          jsr MULDIV             ; FIX UP THE EXPONENTS.
          lda #0                 ; TO CLEAR RESULT.
          sta RESHO
          sta RESMOH
          sta RESMO
          sta RESLO
          lda FACOV
          jsr MLTPLY
          lda FACLO              ; MLTPLY ARG BY FACLO.
          jsr MLTPLY
          lda FACMO              ; MLTPLY ARG BY FACMO.
          jsr MLTPLY
          lda FACMOH
          jsr MLTPLY
          lda FACHO              ; MLTPLY ARG BY FACHO.
          jsr MLTPL1
          jmp MOVFR              ; MOVE RESULT INTO FAC,
MLTPLY:   bne *+5                ; SHIFT RESULT RIGHT 1 BYTE.
          jmp MULSHF
MLTPL1:   lsr A
          ora #128
MLTPL2:   tay
          bcc MLTPL3             ; IT MULT BIT=0, JUST SHIFT.
          clc
          lda RESLO
          adc ARGLO
          sta RESLO
          lda RESMO
          adc ARGMO
          sta RESMO
          lda RESMOH
          adc ARGMOH
          sta RESMOH
          lda RESHO
          adc ARGHO
          sta RESHO
MLTPL3:   ror RESHO
          ror RESMOH
          ror RESMO
          ror RESLO
          ror FACOV              ; SAVE FOR ROUNDING.
          tya
          lsr A                  ; CLEAR MSB SO WE GET A CLOSER TO 0.
          bne MLTPL2             ; SLOW AS A TURTLE !
MULTRT:   rts
CONUPK:   sta INDEX1
          sty INDEX1+1
          ldy #3+ADDPRC
          lda (INDEX1),y
          sta ARGLO
          dey
          lda (INDEX1),y
          sta ARGMO
          dey
          lda (INDEX1),y
          sta ARGMOH
          dey
          lda (INDEX1),y
          sta ARGSGN
          eor FACSGN
          sta ARISGN
          lda ARGSGN
          ora #128
          sta ARGHO
          dey
          lda (INDEX1),y
          sta ARGEXP
          lda FACEXP             ; SET CODES OF FACEXP.
          rts
MULDIV:   lda ARGEXP             ; EXP OF ARG=0?
MLDEXP:   beq ZEREMV             ; SO WE GET ZERO EXPONENT.
          clc
          adc FACEXP             ; RESULT IS IN ACCA.
          bcc TRYOFF             ; FIND [C] XOR [N].
          bmi GOOVER             ; OVERFLOW IF BITS MATCH.
          clc
          .byte $2c
TRYOFF:   bpl ZEREMV             ; UNDERFLOW.
          adc #128               ; ADD BIAS.
          sta FACEXP
          bne *+5                ; ZERO THE REST OF IT.
          jmp ZEROML
          lda ARISGN
          sta FACSGN             ; ARISGN IS RESULT'S SIGN.
          rts                    ; DONE.
MLDVEX:   lda FACSGN             ; GET SIGN.
          eor #255               ; COMPLEMENT IT.
          bmi GOOVER
ZEREMV:   pla                    ; GET ADDR OFF STACK.
          pla
          jmp ZEROFC             ; UNDERFLOW.
GOOVER:   jmp OVERR              ; OVERFLOW.
MUL10:    jsr MOVAF              ; COPY FAC INTO ARG.
          tax
          beq MUL10R             ; IF [FAC]=0, GOT ANSWER.
          clc
          adc #2                 ; AUGMENT EXP BY 2.
          bcs GOOVER             ; OVERFLOW.
FINML6:   ldx #0
          stx ARISGN             ; SIGNS ARE SAME.
          jsr FADDC              ; ADD TOGETHER.
          inc FACEXP             ; MULTIPLY BY TWO.
          beq GOOVER             ; OVERFLOW.
MUL10R:   rts
TENZC:    .byte 132
          .byte 32
          .byte 0
          .byte 0
          .byte 0
DIV10:    jsr MOVAF              ; MOVE FAC TO ARG.
          lda #<TENZC            ; POINT TO CONSTANT OF 10.0
          ldy #>TENZC
          ldx #0                 ; SIGNS ARE BOTH POSITIVE.
FDIVF:    stx ARISGN
          jsr MOVFM              ; PUT IT INTO FAC.
          jmp FDIVT              ; SKIP OVER NEXT TWO BYTES.
FDIV:     jsr CONUPK             ; UNPACK CONSTANT.
FDIVT:    beq DV0ERR             ; CAN'T DIVIDE BY ZERO !
          jsr ROUND              ; TAKE FACOV INTO ACCT IN FAC.
          lda #0                 ; NEGATE FACEXP.
          sec
          sbc FACEXP
          sta FACEXP
          jsr MULDIV             ; FIX UP EXPONENTS.
          inc FACEXP             ; SCALE IT RIGHT.
          beq GOOVER             ; OVERFLOW.
          ldx #256-3-ADDPRC      ; SETUP PROCEDURE.
          lda #1
DIVIDE:
          ldy ARGHO              ; SEE WHAT RELATION HOLDS.
          cpy FACHO
          bne SAVQUO             ; [C]=0,1. N(C=0)=0.
          ldy ARGMOH
          cpy FACMOH
          bne SAVQUO
          ldy ARGMO
          cpy FACMO
          bne SAVQUO
          ldy ARGLO
          cpy FACLO
SAVQUO:   php
          rol A                  ; SAVE RESULT.
          bcc QSHFT              ; IF NOT DONE, CONTINUE.
          inx
          sta RESLO,X
          beq LD100
          bpl DIVNRM             ; NOTE THIS REQ 1 MO RAM THEN NECESS.
          lda #1
QSHFT:    plp                    ; RETURN CONDITION CODES.
          bcs DIVSUB             ; FAC .LE. ARG.
SHFARG:   asl ARGLO              ; SHIFT ARG ONE PLACE LEFT.
          rol ARGMO
          rol ARGMOH
          rol ARGHO
          bcs SAVQUO             ; SAVE A RESULT OF ONE FOR THIS POSITION
          bmi DIVIDE             ; IF MSB ON, GO DECIDE WHETHER TO SUB.
          bpl SAVQUO
DIVSUB:   tay                    ; NOTICE C MUST BE ON HERE.
          lda ARGLO
          sbc FACLO
          sta ARGLO
          lda ARGMO
          sbc FACMO
          sta ARGMO
          lda ARGMOH
          sbc FACMOH
          sta ARGMOH
          lda ARGHO
          sbc FACHO
          sta ARGHO
          tya
          jmp SHFARG
LD100:    lda #64                ; ONLY WANT TWO MORE BITS.
          bne QSHFT
DIVNRM:   asl A                  ; GET LAST TWO BITS INTO MSB AND B6.
          asl A
          asl A
          asl A
          asl A
          asl A
          sta FACOV
          plp                    ; TO GET GARBAGE OFF STACK.
          jmp MOVFR              ; MOVE RESULT INTO FAC, THEN
DV0ERR:   ldx #ERRDV0
          jmp ERROR

; FLOATING POINT MOVEMENT ROUTINES.
MOVFR:    lda RESHO
          sta FACHO
          lda RESMOH
          sta FACMOH
          lda RESMO
          sta FACMO
          lda RESLO              ; MOVE LO AND SGN.
          sta FACLO
          jmp NORMAL             ; ALL DONE.
MOVFM:    sta INDEX1
          sty INDEX1+1
          ldy #3+ADDPRC
          lda (INDEX1),y
          sta FACLO
          dey
          lda (INDEX1),y
          sta FACMO
          dey
          lda (INDEX1),y
          sta FACMOH
          dey
          lda (INDEX1),y
          sta FACSGN
          ora #128
          sta FACHO
          dey
          lda (INDEX1),y
          sta FACEXP             ; LEAVE SWITCHES SET ON EXP.
          sty FACOV
          rts
MOV2F:    ldx #TEMPF2
          .byte $2c
MOV1F:    ldx #TEMPF1
MOVML:    ldy #0
          beq MOVMF
MOVVF:    ldx FORPNT
          ldy FORPNT+1
MOVMF:    jsr ROUND
          stx INDEX1
          sty INDEX1+1
          ldy #3+ADDPRC
          lda FACLO
          sta (INDEX),y
          dey
          lda FACMO
          sta (INDEX),y
          dey
          lda FACMOH
          sta (INDEX),y
          dey
          lda FACSGN             ; INCLUDE SIGN IN HO.
          ora #127
          and FACHO
          sta (INDEX),y
          dey
          lda FACEXP
          sta (INDEX),y
          sty FACOV              ; ZERO IT SINCE ROUNDED.
          rts                    ; [Y]=0.
MOVFA:    lda ARGSGN
MOVFA1:   sta FACSGN
          ldx #4+ADDPRC
MOVFAL:   lda ARGEXP-1,X
          sta FACEXP-1,X
          dex
          bne MOVFAL
          stx FACOV
          rts
MOVAF:    jsr ROUND
MOVEF:    ldx #5+ADDPRC
MOVAFL:   lda FACEXP-1,X
          sta ARGEXP-1,X
          dex
          bne MOVAFL
          stx FACOV              ; ZERO IT SINCE ROUNDED.
MOVRTS:   rts
ROUND:    lda FACEXP             ; ZERO?
          beq MOVRTS
          asl FACOV              ; ROUND?
          bcc MOVRTS
INCRND:   jsr INCFAC             ; YES, ADD ONE TO LSB(FAC).
          bne MOVRTS             ; NO CARRY MEANS DONE.
          jmp RNDSHF             ; SQUEEZ MSB IN AND RTS.

; SIGN, SGN, FLOAT, NEG, ABS.
SIGN:     lda FACEXP
          beq SIGNRT             ; IF NUMBER IS ZERO, SO IS RESULT.
FCSIGN:   lda FACSGN
FCOMPS:   rol A
          lda #255
          bcs SIGNRT
          lda #1                 ; GET +1.
SIGNRT:   rts
SGN:      jsr SIGN
FLOAT:    sta FACHO
          lda #0
          sta FACHO+1
          ldx #136               ; GET THE EXPONENT.
FLOATS:   lda FACHO
          eor #255
          rol A                  ; GET COMP OF SIGN IN CARRY.
FLOATC:   lda #0
          sta FACLO
          sta FACMO
FLOATB:   stx FACEXP
          sta FACOV
          sta FACSGN
          jmp FADFLT
ABS:      lsr FACSGN
          rts

; COMPARE TWO NUMBERS.
FCOMP:    sta INDEX2
FCOMPN:   sty INDEX2+1
          ldy #0
          lda (INDEX2),y         ; HAS ARGEXP.
          iny                    ; BUMP PNTR UP.
          tax                    ; SAVE A IN X AND RESET CODES.
          beq SIGN
          lda (INDEX2),y
          eor FACSGN             ; SIGNS THE SAME.
          bmi FCSIGN             ; SIGNS DIFFER SO RESULT IS
FOUTCP:   cpx FACEXP
          bne FCOMPC
          lda (INDEX2),y
          ora #128
          cmp FACHO
          bne FCOMPC
          iny
          lda (INDEX2),y
          cmp FACMOH
          bne FCOMPC
          iny
          lda (INDEX2),y
          cmp FACMO
          bne FCOMPC
          iny
          lda #127
          cmp FACOV
          lda (INDEX2),y
          sbc FACLO              ; GET ZERO IF EQUAL.
          beq QINTRT
FCOMPC:   lda FACSGN
          bcc FCOMPD
          eor #255
FCOMPD:   jmp FCOMPS             ; A PART OF SIGN SETS ACCA UP.

; GREATEST INTEGER FUNCTION.
QINT:     lda FACEXP
          beq CLRFAC
          sec
          sbc #8+152             ; GET NUMBER OF PLACES TO SHIFT.
          bit FACSGN
          bpl QISHFT
          tax
          lda #255
          sta BITS               ; PUT 377 IN WHEN SHFTR SHIFTS BYTES.
          jsr NEGFCH             ; TRULY NEGATE QUANTITY IN FAC.
          txa
QISHFT:   ldx #FAC
          cmp #256-7
          bpl QINT1              ; IF NUMBER OF PLACES .GE. 7
          jsr SHIFTR             ; START SHIFTING BYTES, THEN BITS.
          sty BITS               ; ZERO BITS SINCE ADDER WANTS ZERO.
QINTRT:   rts
QINT1:    tay                    ; PUT COUNT IN COUNTER.
          lda FACSGN
          and #128               ; GET SIGN BIT.
          lsr FACHO              ; SAVE FIRST SHIFTED BYTE.
          ora FACHO
          sta FACHO
          jsr ROLSHF             ; SHIFT THE REST.
          sty BITS               ; ZERO [BITS].
          rts
INT:      lda FACEXP
          cmp #8+152
          bcs INTRTS             ; FORGET IT.
          jsr QINT
          sty FACOV              ; CLR OVERFLOW BYTE.
          lda FACSGN
          sty FACSGN             ; MAKE FAC LOOK POSITIVE.
          eor #128               ; GET COMPLEMENT OF SIGN IN CARRY.
          rol A
          lda #8+152
          sta FACEXP
          lda FACLO
          sta INTEGR
          jmp FADFLT
CLRFAC:   sta FACHO              ; MAKE IT REALLY ZERO.
          sta FACMOH
          sta FACMO
          sta FACLO
          tay
INTRTS:   rts

; FLOATING POINT INPUT ROUTINE.
FIN:      ldy #0
          ldx #9+ADDPRC          ; ZERO EXP AND HO (AND MOH).
FINZLP:   sty DECCNT,X
          dex                    ; ZERO TENEXP AND EXPSGN
          bpl FINZLP
          bcc FINDGQ             ; FLAGS STILL SET FROM CHRGET.
          cmp #45                ; A NEGATIVE SIGN?
          bne QPLUS              ; NO, TRY PLUS SIGN.
          stx SGNFLG             ; IT'S NEGATIVE. (X=377).
          beq FINC
QPLUS:    cmp #43                ; PLUS SIGN?
          bne FIN1               ; YES, SKIP IT.
FINC:     jsr CHRGET
FINDGQ:   bcc FINDIG
FIN1:     cmp #46                ; THE DP?
          beq FINDP              ; NO KIDDING.
          cmp #69                ; EXPONENT FOLLOWS.
          bne FINE
          jsr CHRGET
          bcc FNEDG1             ; IT IS A DIGIT. (EASIER THAN
          cmp #MINUTK            ; MINUS?
          beq FINEC1             ; NEGATE.
          cmp #45                ; MINUS SIGN?
          beq FINEC1
          cmp #PLUSTK            ; PLUS?
          beq FINEC
          cmp #43                ; PLUS SIGN?
          beq FINEC
          bne FINEC2
FINEC1:   ror EXPSGN             ; TURN IT ON.
FINEC:    jsr CHRGET             ; GET ANOTHER.
FNEDG1:   bcc FINEDG             ; IT IS A DIGIT.
FINEC2:   bit EXPSGN
          bpl FINE
          lda #0
          sec
          sbc TENEXP
          jmp FINE1
FINDP:    ror DPTFLG
          bit DPTFLG
          bvc FINC
FINE:     lda TENEXP
FINE1:    sec
          sbc DECCNT             ; GET NUMBER OF PLACES TO SHIFT.
          sta TENEXP
          beq FINQNG             ; NEGATE?
          bpl FINMUL             ; POSITIVE SO MULTIPLY.
FINDIV:   jsr DIV10
          inc TENEXP             ; DONE?
          bne FINDIV
          beq FINQNG
FINMUL:   jsr MUL10
          dec TENEXP             ; DONE?
          bne FINMUL             ; NO
FINQNG:   lda SGNFLG
          bmi NEGXQS             ; IF POSITIVE, RETURN.
          rts
NEGXQS:   jmp NEGOP              ; OTHERWISE, NEGATE AND RETURN.
FINDIG:   pha
          bit DPTFLG
          bpl FINDG1
          inc DECCNT
FINDG1:   jsr MUL10
          pla                    ; GET IT BACK.
          sec
          sbc #48
          jsr FINLOG             ; ADD IT IN.
          jmp FINC
FINLOG:   pha
          jsr MOVAF              ; SAVE FAC FOR LATER.
          pla
          jsr FLOAT              ; FLOAT THE VALUE IN ACCA.
          lda ARGSGN
          eor FACSGN
          sta ARISGN             ; RESULTANT SIGN.
          ldx FACEXP             ; SET SIGNS ON THING TO ADD.
          jmp FADDT              ; ADD TOGETHER AND RETURN.
FINEDG:   lda TENEXP             ; GET EXP SO FAR.
          cmp #10                ; WILL RESULT BE .GE. 100?
          bcc MLEX10
          lda #100               ; GET 100.
          bit EXPSGN
          bmi MLEXMI             ; IF NEG EXP, NO CHK FOR OVERR.
          jmp OVERR
MLEX10:   asl A                  ; MULT BY 2 TWICE
          asl A
          clc                    ; POSSIBLE SHIFT OUT OF HIGH.
          adc TENEXP             ; LIKE MULTIPLYING BY FIVE.
          asl A                  ; AND NOW BY TEN.
          clc
          ldy #0
          adc (TXTPTR),y
          sec
          sbc #48
MLEXMI:   sta TENEXP             ; SAVE RESULT.
          jmp FINEC

; FLOATING POINT OUTPUT ROUTINE.
NZ0999:   .byte 155              ; 99999999.9499
          .byte 62
          .byte 188
          .byte 31
          .byte 253
NZ9999:   .byte 158              ; 999999999.499
          .byte 110
          .byte 107
          .byte 39
          .byte 253
NZMIL:    .byte 158              ; 10^9
          .byte 110
          .byte 107
          .byte 40
          .byte 0
INPRT:    lda #<INTXT
          ldy #>INTXT
          jsr STROU2
          lda CURLIN+1
          ldx CURLIN
LINPRT:   sta FACHO
          stx FACHO+1
          ldx #144               ; EXPONENT OF 16.
          sec                    ; NUMBER IS POSITIVE.
          jsr FLOATC
          jsr FOUT
STROU2:   jmp STROUT
FOUT:     ldy #1
FOUTC:    lda #32                ; PRINT SPACE IF POSITIVE.
          bit FACSGN
          bpl FOUT1
          lda #45
FOUT1:    sta FBUFFR-1,Y         ; STORE THE CHARACTER.
          sta FACSGN             ; MAKE FAC POS FOR QINT.
          sty FBUFPT             ; SAVE FOR LATER.
          iny
          lda #48                ; GET ZERO TO TYPE IF FAC=0.
          ldx FACEXP
          bne *+5
          jmp FOUT19
          lda #0
          cpx #128               ; IS NUMBER .LT. 1.0 ?
          beq FOUT37
          bcs FOUT7
FOUT37:   lda #<NZMIL            ; MULTIPLY BY 10^6.
          ldy #>NZMIL
          jsr FMULT
          lda #256-3-6
FOUT7:    sta DECCNT             ; SAVE COUNT OR ZERO IT.
FOUT4:    lda #<NZ9999
          ldy #>NZ9999
          jsr FCOMP              ; IS NUMBER .GT. 999999.499 ?
          beq BIGGES
          bpl FOUT9
FOUT3:    lda #<NZ0999
          ldy #>NZ0999
          jsr FCOMP              ; IS NUMBER .GT. 99999.9499 ?
          beq FOUT38
          bpl FOUT5
FOUT38:   jsr MUL10              ; MAKE IT BIGGER.
          dec DECCNT
          bne FOUT3              ; SEE IF THAT DOES IT.
FOUT9:    jsr DIV10              ; MAKE IT SMALLER.
          inc DECCNT
          bne FOUT4              ; SEE IF THAT DOES IT.
FOUT5:    jsr FADDH              ; ADD A HALF TO ROUND UP.
BIGGES:   jsr QINT
          ldx #1                 ; DECIMAL POINT COUNT.
          lda DECCNT
          clc
          adc #3+7               ; SHOULD NUMBER BE PRINTED IN E NOTATION?
          bmi FOUTPI
          cmp #3+8               ; IS IT .GT. 999999 (999999999)?
          bcs FOUT6
          adc #255               ; NUMBER OF PLACES BEFORE DECIMAL POINT.
          tax                    ; PUT INTO ACCX.
          lda #2                 ; NO E NOTATION.
FOUTPI:   sec
FOUT6:    sbc #2                 ; EFFECTIVELY ADD 5 TO ORIG EXP.
          sta TENEXP             ; THAT IS THE EXPONENT TO PRINT.
          stx DECCNT             ; NUMBER OF DECIMAL PLACES.
          txa
          beq FOUT39
          bpl FOUT8              ; SOME PLACES BEFORE DEC PNT.
FOUT39:   ldy FBUFPT             ; GET POINTER TO OUTPUT.
          lda #46                ; PUT IN "."
          iny
          sta FBUFFR-1,Y
          txa
          beq FOUT16
          lda #48                ; GET THE ENSUING ZERO.
          iny
          sta FBUFFR-1,Y
FOUT16:   sty FBUFPT             ; SAVE FOR LATER.
FOUT8:    ldy #0
FOUTIM:   ldx #128               ; FIRST PASS THRU, ACCX HAS MSB SET.
FOUT2:    lda FACLO
          clc
          adc FOUTBL+2+ADDPRC,Y
          sta FACLO
          lda FACMO
          adc FOUTBL+1+ADDPRC,Y
          sta FACMO
          lda FACMOH
          adc FOUTBL+1,Y
          sta FACMOH
          lda FACHO
          adc FOUTBL,Y
          sta FACHO
          inx                    ; IT WAS DONE YET ANOTHER TIME.
          bcs FOUT41
          bpl FOUT2
          bmi FOUT40
FOUT41:   bmi FOUT2
FOUT40:   txa
          bcc FOUTYP             ; CAN USE ACCA AS IS.
          eor #255               ; FIND 11.-[A].
          adc #10                ; C IS STILL ON TO COMPLETE NEGATION.
FOUTYP:   adc #48-1              ; GET A CHARACTER TO PRINT.
          iny                    ; BUMP POINTER UP.
          iny
          iny
          iny
          sty FDECPT
          ldy FBUFPT
          iny                    ; POINT TO PLACE TO STORE OUTPUT.
          tax
          and #127               ; GET RID OF MSB.
          sta FBUFFR-1,Y
          dec DECCNT
          bne STXBUF             ; NOT TIME FOR DP YET.
          lda #46
          iny
          sta FBUFFR-1,Y         ; STORE DP.
STXBUF:   sty FBUFPT             ; STORE PNTR FOR LATER.
          ldy FDECPT
FOUTCM:   txa                    ; COMPLEMENT ACCX
          eor #255               ; COMPLEMENT ACCA.
          and #128               ; SAVE ONLY MSB.
          tax
          cpy #FDCEND-FOUTBL
          beq FOULDY
          cpy #TIMEND-FOUTBL
          bne FOUT2              ; CONTINUE WITH OUTPUT.
FOULDY:   ldy FBUFPT             ; GET BACK OUTPUT PNTR.
FOUT11:   lda FBUFFR-1,Y         ; REMOVE TRAILING ZEROES.
          dey
          cmp #48
          beq FOUT11
          cmp #46
          beq FOUT12             ; RUN INTO DP. STOP.
          iny                    ; SOMETHING ELSE. SAVE IT.
FOUT12:   lda #43
          ldx TENEXP
          beq FOUT17             ; NO EXPONENT TO OUTPUT.
          bpl FOUT14
          lda #0
          sec
          sbc TENEXP
          tax
          lda #45                ; EXPONENT IS NEGATIVE.
FOUT14:   sta FBUFFR-1+2,Y       ; STORE SIGN OF EXP
          lda #69
          sta FBUFFR-1+1,Y
          txa
          ldx #48-1
          sec
FOUT15:   inx                    ; MOVE CLOSER TO OUTPUT VALUE.
          sbc #10                ; SUBTRACT 10.
          bcs FOUT15             ; NOT NEGATIVE YET.
          adc #48+10             ; GET SECOND OUTPUT CHARACTER.
          sta FBUFFR-1+4,Y       ; STORE HIGH DIGIT.
          txa
          sta FBUFFR-1+3,Y       ; STORE    LOW DIGIT.
          lda #0                 ; PUT IN TERMINATOR.
          sta FBUFFR-1+5,Y
          beq FOUT20
FOUT19:   sta FBUFFR-1,Y         ; STORE THE CHARACTER.
FOUT17:   lda #0                 ; A TERMINATOR.
          sta FBUFFR-1+1,Y
FOUT20:   lda #<FBUFFR
          ldy #>FBUFFR
FPWRRT:   rts                    ; ALL DONE.
FHALF:    .byte 128              ; 1/2
          .byte 0
ZERO:     .byte 0
          .byte 0
          .byte 0
FOUTBL:   .byte 250              ; -100,000,000
          .byte 10
          .byte 31
          .byte 0
          .byte 0                ; 10,000,000
          .byte 152
          .byte 150
          .byte 128
          .byte 255              ; -1,000,000
          .byte 240
          .byte 189
          .byte 192
          .byte 0                ; 100,000
          .byte 1
          .byte 134
          .byte 160
          .byte 255              ; -10,000
          .byte 255
          .byte 216
          .byte 240
          .byte 0                ; 1000
          .byte 0
          .byte 3
          .byte 232
          .byte 255              ; -100
          .byte 255
          .byte 255
          .byte 156
          .byte 0                ; 10
          .byte 0
          .byte 0
          .byte 10
          .byte 255              ; -1
          .byte 255
          .byte 255
          .byte 255
FDCEND:
          .byte 255              ; -2160000 FOR TIME CONVERTER.
          .byte 223
          .byte 10
          .byte 128
          .byte 0                ; 216000
          .byte 3
          .byte 75
          .byte 192
          .byte 255              ; -36000
          .byte 255
          .byte 115
          .byte 96
          .byte 0                ; 3600
          .byte 0
          .byte 14
          .byte 16
          .byte 255              ; -600
          .byte 255
          .byte 253
          .byte 168
          .byte 0                ; 60
          .byte 0
          .byte 0
          .byte 60
TIMEND:

; EXPONENTIATION AND SQUARE ROOT FUNCTION.
SQR:      jsr MOVAF              ; MOVE FAC INTO ARG.
          lda #<FHALF
          ldy #>FHALF
          jsr MOVFM              ; PUT MEMORY INTO FAC.
FPWRT:    beq EXP                ; IF FAC=0, JUST EXPONENTIATE THAT.
          lda ARGEXP             ; IS X=0?
          bne FPWRT1
          jmp ZEROF1             ; ZERO FAC.
FPWRT1:   ldx #<TEMPF3           ; SAVE FOR LATER IN A TEMP.
          ldy #>TEMPF3
          jsr MOVMF
          lda ARGSGN
          bpl FPWR1              ; NO PROBLEMS IF X.GT.0.
          jsr INT                ; INTEGERIZE THE FAC.
          lda #<TEMPF3           ; GET ADDR OF COMPERAND.
          ldy #>TEMPF3
          jsr FCOMP              ; EQUAL?
          bne FPWR1              ; LEAVE X NEG. LOG WILL BLOW HIM OUT.
          tya                    ; NEGATE X. MAKE POSITIVE.
          ldy INTEGR             ; GET EVENNESS.
FPWR1:    jsr MOVFA1             ; ALTERNATE ENTRY POINT.
          tya
          pha                    ; SAVE EVENNESS FOR LATER.
          jsr LOG                ; FIND LOG.
          lda #<TEMPF3           ; MULTIPLY FAC TIMES LOG(X).
          ldy #>TEMPF3
          jsr FMULT
          jsr EXP                ; EXPONENTIATE THE FAC.
          pla
          lsr A                  ; IS IT EVEN?
          bcc NEGRTS
NEGOP:    lda FACEXP
          beq NEGRTS
          lda FACSGN
          eor #255
          sta FACSGN
NEGRTS:   rts

; EXPONENTIATION FUNCTION.
LOGEB2:   .byte 129              ; LOG(E) BASE 2.
          .byte 56
          .byte 170
          .byte 59
          .byte 41
EXPCON:   .byte 7                ; DEGREE-1
          .byte 113              ; .000021498763697
          .byte 52
          .byte 88
          .byte 62
          .byte 86
          .byte 116              ; .00014352314036
          .byte 22
          .byte 126
          .byte 179
          .byte 27
          .byte 119              ; .0013422634824
          .byte 47
          .byte 238
          .byte 227
          .byte 133
          .byte 122              ; .0096140170119
          .byte 29
          .byte 132
          .byte 28
          .byte 42
          .byte 124              ; .055505126860
          .byte 99
          .byte 89
          .byte 88
          .byte 10
          .byte 126              ; .24022638462
          .byte 117
          .byte 253
          .byte 231
          .byte 198
          .byte 128              ; .69314718608
          .byte 49
          .byte 114
          .byte 24
          .byte 16
          .byte 129              ; 1.0
          .byte 0
          .byte 0
          .byte 0
          .byte 0
EXP:
          lda #<LOGEB2           ; MULTIPLY BY LOG(E) BASE 2.
          ldy #>LOGEB2
          jsr FMULT
          lda FACOV
          adc #80
          bcc STOLD
          jsr INCRND
STOLD:    sta OLDOV
          jsr MOVEF              ; TO SAVE IN ARG WITHOUT ROUND.
          lda FACEXP
          cmp #136               ; IF ABS(FAC) .GE. 128, TOO BIG.
          bcc EXP1
GOMLDV:   jsr MLDVEX             ; OVERFLOW OR OVERFLOW.
EXP1:     jsr INT
          lda INTEGR             ; GET LOW PART.
          clc
          adc #129
          beq GOMLDV             ; OVERFLOW OR OVERFLOW !!
          sec
          sbc #1                 ; SUBTRACT 1.
          pha                    ; SAVE A WHILE.
          ldx #4+ADDPRC          ; PREP TO SWAP FAC AND ARG.
SWAPLP:   lda ARGEXP,X
          ldy FACEXP,X
          sta FACEXP,X
          sty ARGEXP,X
          dex
          bpl SWAPLP
          lda OLDOV
          sta FACOV
          jsr FSUBT
          jsr NEGOP              ; NEGATE FAC.
          lda #<EXPCON
          ldy #>EXPCON
          jsr POLY
          lda #0                 ; MULTIPLY BY POSITIVE 1.0.
          sta ARISGN
          pla                    ; GET SCALE FACTOR.
          jsr MLDEXP             ; MODIFY FACEXP AND CHECK FOR OVERFLOW.
          rts                    ; HAS TO DO JSR DUE TO PULAS IN MULDIV.
