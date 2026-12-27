; SPDX-License-Identifier: MIT
; Copyright (c) Microsoft Corporation.
; Adapted for FES from Microsoft's BASIC-M6502, m6502.asm (REALIO=3).
; See LICENSE.microsoft and README.md for the source, conversion and changes.

; POLYNOMIAL EVALUATOR AND THE RANDOM NUMBER GENERATOR.
POLYX:    sta POLYPT             ; RETAIN POLYNOMIAL POINTER FOR LATER.
          sty POLYPT+1
          jsr MOV1F              ; SAVE FAC IN FACTMP.
          lda #TEMPF1
          jsr FMULT              ; COMPUTE X^2.
          jsr POLY1              ; COMPUTE P(X^2).
          lda #<TEMPF1
          ldy #>TEMPF1
          jmp FMULT              ; MULTIPLY BY FAC AGAIN.
POLY:     sta POLYPT
          sty POLYPT+1
POLY1:    jsr MOV2F              ; SAVE FAC.
          lda (POLYPT),y
          sta DEGREE
          ldy POLYPT
          iny
          tya
          bne POLY3
          inc POLYPT+1
POLY3:    sta POLYPT
          ldy POLYPT+1
POLY2:    jsr FMULT
          lda POLYPT             ; GET CURRENT POINTER.
          ldy POLYPT+1
          clc
          adc #4+ADDPRC
          bcc POLY4
          iny
POLY4:    sta POLYPT
          sty POLYPT+1
          jsr FADD               ; ADD IN CONSTANT.
          lda #<TEMPF2           ; MULTIPLY THE ORIGINAL FAC.
          ldy #>TEMPF2
          dec DEGREE             ; DONE?
          bne POLY2
RANDRT:   rts
RMULZC:   .byte 152
          .byte 53
          .byte 68
          .byte 122
RADDZC:   .byte 104
          .byte 40
          .byte 177
          .byte 70
RND:      jsr SIGN               ; GET SIGN INTO ACCX.
          bmi RND1               ; START NEW SEQUENCE IF NEGATIVE.
          bne QSETNR
          lda CQHTIM
          sta FACHO
          lda CQHTIM+4
          sta FACMOH
          lda CQHTIM+1
          sta FACMO
          lda CQHTIM+5
          sta FACLO
          jmp STRNEX
QSETNR:   lda #<RNDX             ; GET LAST ONE INTO FAC.
          ldy #>RNDX
          jsr MOVFM
          lda #<RMULZC           ; MULTIPLY BY RANDOM CONSTANT.
          ldy #>RMULZC
          jsr FMULT
          lda #<RADDZC
          ldy #>RADDZC
          jsr FADD               ; ADD RANDOM CONSTANT.
RND1:     ldx FACLO
          lda FACHO
          sta FACLO
          stx FACHO              ; REVERSE HO AND LO.
          ldx FACMOH
          lda FACMO
          sta FACMOH
          stx FACMO
STRNEX:   lda #0                 ; MAKE NUMBER POSITIVE.
          sta FACSGN
          lda FACEXP             ; PUT EXP WHERE IT WILL
          sta FACOV              ; BE SHIFTED IN BY NORMAL.
          lda #128
          sta FACEXP             ; MAKE RESULT BETWEEN 0 AND 1.
          jsr NORMAL             ; NORMALIZE.
          ldx #<RNDX
          ldy #>RNDX
GMOVMF:   jmp MOVMF              ; PUT NEW ONE INTO MEMORY.

; SINE, COSINE AND TANGENT FUNCTIONS.
COS:      lda #<PI2              ; PNTR TO PI/2.
          ldy #>PI2
          jsr FADD               ; ADD IT IN.
SIN:      jsr MOVAF
          lda #<TWOPI            ; GET PNTR TO DIVISOR.
          ldy #>TWOPI
          ldx ARGSGN             ; GET SIGN OF RESULT.
          jsr FDIVF
          jsr MOVAF              ; GET RESULT INTO ARG.
          jsr INT                ; INTEGERIZE FAC.
          lda #0
          sta ARISGN
          jsr FSUBT              ; KEEP ONLY THE FRACTIONAL PART.
          lda #<FR4              ; GET PNTR TO 1/4.
          ldy #>FR4
          jsr FSUB               ; COMPUTE 1/4-FAC.
          lda FACSGN             ; SAVE SIGN FOR LATER.
          pha
          bpl SIN1               ; FIRST QUADRANT.
          jsr FADDH              ; ADD 1/2 TO FAC.
          lda FACSGN             ; SIGN IS NEGATIVE?
          bmi SIN2
          lda TANSGN             ; QUADRANTS II AND III COME HERE.
          eor #255
          sta TANSGN
SIN1:     jsr NEGOP              ; IF POSITIVE, NEGATE IT.
SIN2:     lda #<FR4              ; POINTER TO 1/4.
          ldy #>FR4
          jsr FADD               ; ADD IT IN.
          pla                    ; GET ORIGINAL QUADRANT.
          bpl SIN3
          jsr NEGOP              ; IF NEGATIVE, NEGATE RESULT.
SIN3:     lda #<SINCON
          ldy #>SINCON
GPOLYX:   jmp POLYX              ; DO APPROXIMATION POLYNOMIAL.
TAN:      jsr MOV1F              ; MOVE FAC INTO TEMPORARY.
          lda #0                 ; REMEMBER WHETHER TO NEGATE.
          sta TANSGN
          jsr SIN                ; COMPUTE THE SIN.
          ldx #<TEMPF3
          ldy #>TEMPF3
          jsr GMOVMF             ; PUT SIGN INTO OTHER TEMP.
          lda #<TEMPF1
          ldy #>TEMPF1
          jsr MOVFM              ; PUT THIS MEMORY LOC INTO FAC.
          lda #0                 ; START OFF POSITIVE.
          sta FACSGN
          lda TANSGN
          jsr COSC               ; COMPUTE COSINE.
          lda #<TEMPF3           ; ADDRESS OF SINE VALUE.
          ldy #>TEMPF3
GFDIV:    jmp FDIV               ; DIVIDE SINE BY COSINE AND RETURN.
COSC:     pha
          jmp SIN1
PI2:      .byte 129              ; PI/2
          .byte 73
          .byte 15
          .byte 219-ADDPRC
          .byte 162
TWOPI:    .byte 131              ; 2*PI.
          .byte 73
          .byte 15
          .byte 219-ADDPRC
          .byte 162
FR4:      .byte 127              ; 1/4
          .byte 0
          .byte 0
          .byte 0
          .byte 0
SINCON:   .byte 5                ; DEGREE-1.
          .byte 132              ; -14.381383816
          .byte 230
          .byte 26
          .byte 45
          .byte 27
          .byte 134              ; 42.07777095
          .byte 40
          .byte 7
          .byte 251
          .byte 248
          .byte 135              ; -76.704133676
          .byte 153
          .byte 104
          .byte 137
          .byte 1
          .byte 135              ; 81.605223690
          .byte 35
          .byte 53
          .byte 223
          .byte 225
          .byte 134              ; -41.34170209
          .byte 165
          .byte 93
          .byte 231
          .byte 40
          .byte 131              ; 6.2831853070
          .byte 73
          .byte 15
          .byte 218
          .byte 162
          .byte 161              ; 7.2362932E7
          .byte 84
          .byte 70
          .byte 143
          .byte 19
          .byte 143              ; 73276.2515
          .byte 82
          .byte 67
          .byte 137
          .byte 205

; ARCTANGENT FUNCTION.
ATN:      lda FACSGN             ; WHAT IS SIGN?
          pha                    ; (MEANWHILE SAVE FOR LATER.)
          bpl ATN1
          jsr NEGOP              ; IF NEGATIVE, NEGATE FAC.
ATN1:     lda FACEXP
          pha                    ; SAVE THIS TOO FOR LATER.
          cmp #129               ; SEE IF FAC .GE. 1.0 .
          bcc ATN2               ; IT IS LESS THAN 1.
          lda #<FONE             ; GET PNTR TO 1.0 .
          ldy #>FONE
          jsr FDIV               ; COMPUTE RECIPROCAL.
ATN2:     lda #<ATNCON           ; PNTR TO ARCTAN CONSTANTS.
          ldy #>ATNCON
          jsr POLYX
          pla
          cmp #129
          bcc ATN3
          lda #<PI2
          ldy #>PI2
          jsr FSUB               ; SUBTRACT ARCTAGN FROM PI/2.
ATN3:     pla
          bpl ATN4
          jmp NEGOP              ; IF NEGATIVE, NEGATE RESULT.
ATN4:     rts                    ; ALL DONE.
ATNCON:   .byte 11               ; DEGREE-1.
          .byte 118              ; -.0006847939119
          .byte 179
          .byte 131
          .byte 189
          .byte 211
          .byte 121              ; .004850942156
          .byte 30
          .byte 244
          .byte 166
          .byte 245
          .byte 123              ; -.01611170184
          .byte 131
          .byte 252
          .byte 176
          .byte 16
          .byte 124              ; .03420963805
          .byte 12
          .byte 31
          .byte 103
          .byte 202
          .byte 124              ; -.05427913276
          .byte 222
          .byte 83
          .byte 203
          .byte 193
          .byte 125              ; .07245719654
          .byte 20
          .byte 100
          .byte 112
          .byte 76
          .byte 125              ; -.08980239538
          .byte 183
          .byte 234
          .byte 81
          .byte 122
          .byte 125              ; .1109324134
          .byte 99
          .byte 48
          .byte 136
          .byte 126
          .byte 126              ; -.1428398077
          .byte 146
          .byte 68
          .byte 153
          .byte 58
          .byte 126              ; .1999991205
          .byte 76
          .byte 204
          .byte 145
          .byte 199
          .byte 127              ; -.3333333157
          .byte 170
          .byte 170
          .byte 170
          .byte 19
          .byte 129              ; 1.0
          .byte 0
          .byte 0
          .byte 0
          .byte 0

; SYSTEM INITIALIZATION CODE.
INITAT:   inc CHRGET+7           ; INCREMENT THE WHOLE TXTPTR.
          bne CHZGOT
          inc CHRGET+8
CHZGOT:   lda 60000              ; A LOAD WITH AN EXT ADDR.
          cmp #58                ; IS IT A ":"?
          bcs CHZRTS             ; IT IS .GE. ":"
          cmp #32                ; SKIP SPACES.
          beq INITAT
          sec
          sbc #48                ; ALL CHARS .GT. "9" HAVE RET'D SO
          sec
          sbc #256-48            ; SEE IF NUMERIC.
CHZRTS:   rts
          .byte 128              ; LOADED OR FROM ROM.
          .byte 79               ; THE INITIAL RANDOM NUMBER.
          .byte 199
          .byte 82
          .byte 88
