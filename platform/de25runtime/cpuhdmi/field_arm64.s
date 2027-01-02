// SPDX-License-Identifier: GPL-3.0-or-later
#include "textflag.h"

// Expand eight 565 pixels. Extract the high eight bits of each
// left-aligned channel, then replicate high bits into the low end.
TEXT ·expandRow565(SB),NOSPLIT,$0-24
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD pixels+16(FP), R2
	VMOVI $0, V7.B16
expand:
	VLD1.P 16(R1), [V0.H8]
	VSHL $11, V0.H8, V1.H8
	VSHL $5, V0.H8, V2.H8
	VUSHR $8, V1.H8, V1.H8
	VUSHR $10, V2.H8, V2.H8
	VUSHR $11, V0.H8, V3.H8
	VSHL $2, V2.H8, V2.H8
	VSHL $3, V3.H8, V3.H8
	VUSHR $5, V1.H8, V4.H8
	VUSHR $6, V2.H8, V5.H8
	VUSHR $5, V3.H8, V6.H8
	VORR V1.B16, V4.B16, V4.B16
	VORR V2.B16, V5.B16, V5.B16
	VORR V3.B16, V6.B16, V6.B16
	VUZP1 V4.B16, V4.B16, V4.B16
	VUZP1 V5.B16, V5.B16, V5.B16
	VUZP1 V6.B16, V6.B16, V6.B16
	VST4.P [V4.B8, V5.B8, V6.B8, V7.B8], 32(R0)
	SUBS $8, R2
	BNE expand
	RET

// Four BGRX pixels per vector. Ignore the padding byte in both kernels.
TEXT ·lineSAD(SB),NOSPLIT,$0-32
	MOVD a+0(FP), R0
	MOVD b+8(FP), R1
	MOVD pixels+16(FP), R2
	MOVD $0, R3
	VMOVI $255, V2.B16
	VUSHR $8, V2.S4, V2.S4
sad:
	VLD1.P 16(R0), [V0.B16]
	VLD1.P 16(R1), [V1.B16]
	WORD $0x6e217400 // UABD V0.16B, V0.16B, V1.16B
	VAND V2.B16, V0.B16, V0.B16
	VUADDLV V0.B16, V0
	VMOV V0.D[0], R4
	ADD R4, R3
	SUBS $4, R2
	BNE sad
	MOVD R3, ret+24(FP)
	RET

TEXT ·averageRow(SB),NOSPLIT,$0-32
	MOVD dst+0(FP), R0
	MOVD a+8(FP), R1
	MOVD b+16(FP), R2
	MOVD pixels+24(FP), R3
	VMOVI $255, V2.B16
	VUSHR $8, V2.S4, V2.S4
avg:
	VLD1.P 16(R1), [V0.B16]
	VLD1.P 16(R2), [V1.B16]
	WORD $0x6e210400 // UHADD V0.16B, V0.16B, V1.16B
	VAND V2.B16, V0.B16, V0.B16
	VST1.P [V0.B16], 16(R0)
	SUBS $4, R3
	BNE avg
	RET

// A 4x4 transpose. Each pass reads four contiguous pixels from each
// source row, zips pairs then quads, and writes four destination rows.
TEXT ·transposeRows(SB),NOSPLIT,$0-40
	MOVD dst+0(FP), R0
	MOVD src+8(FP), R1
	MOVD srcStep+16(FP), R2
	MOVD dstStep+24(FP), R3
	MOVD width+32(FP), R4
	ADD R1, R2, R5
	ADD R5, R2, R6
	ADD R6, R2, R7
tile:
	VLD1.P 16(R1), [V0.S4]
	VLD1.P 16(R5), [V1.S4]
	VLD1.P 16(R6), [V2.S4]
	VLD1.P 16(R7), [V3.S4]
	VZIP1 V1.S4, V0.S4, V4.S4
	VZIP2 V1.S4, V0.S4, V5.S4
	VZIP1 V3.S4, V2.S4, V6.S4
	VZIP2 V3.S4, V2.S4, V7.S4
	VZIP1 V6.D2, V4.D2, V0.D2
	VZIP2 V6.D2, V4.D2, V1.D2
	VZIP1 V7.D2, V5.D2, V2.D2
	VZIP2 V7.D2, V5.D2, V3.D2
	VST1.P [V0.S4], (R0)(R3)
	VST1.P [V1.S4], (R0)(R3)
	VST1.P [V2.S4], (R0)(R3)
	VST1.P [V3.S4], (R0)(R3)
	SUBS $4, R4
	BNE tile
	RET
