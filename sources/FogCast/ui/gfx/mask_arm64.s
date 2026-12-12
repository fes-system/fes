//go:build linux && !tamago && !race

#include "textflag.h"

// One eight-pixel block per iteration. V0-V3 broadcast the ink RGBA
// (A=255). V4 holds coverage and V5 its complement. For each channel
// x = ink*coverage + dst*(255-coverage), including premultiplied alpha.
// For 0 <= x <= 65025, y=x+1 gives floor(x/255) = (y + (y>>8)) >> 8.
// Go's arm64 assembler lacks UMULL, UMLAL and SHRN in vector form.
TEXT ·expandMaskNEON(SB), NOSPLIT, $0-56
	MOVD dst_base+0(FP), R0
	MOVD mask_base+24(FP), R1
	MOVD mask_len+32(FP), R2
	MOVD c+48(FP), R3
	VLD4R (R3), [V0.B8, V1.B8, V2.B8, V3.B8]
	MOVD $1, R3
	VDUP R3, V6.H8
loop:
	MOVD.P 8(R1), R3
	CBZ R3, skip
	VMOV R3, V4.D[0]
	VEOR V3.B16, V4.B16, V5.B16
	VLD4 (R0), [V16.B8, V17.B8, V18.B8, V19.B8]
	WORD $0x2e24c014 // umull v20.8h, v0.8b, v4.8b
	WORD $0x2e24c035 // umull v21.8h, v1.8b, v4.8b
	WORD $0x2e24c056 // umull v22.8h, v2.8b, v4.8b
	WORD $0x2e24c077 // umull v23.8h, v3.8b, v4.8b
	WORD $0x2e258214 // umlal v20.8h, v16.8b, v5.8b
	WORD $0x2e258235 // umlal v21.8h, v17.8b, v5.8b
	WORD $0x2e258256 // umlal v22.8h, v18.8b, v5.8b
	WORD $0x2e258277 // umlal v23.8h, v19.8b, v5.8b
	VADD V6.H8, V20.H8, V20.H8
	VADD V6.H8, V21.H8, V21.H8
	VADD V6.H8, V22.H8, V22.H8
	VADD V6.H8, V23.H8, V23.H8
	VUSRA $8, V20.H8, V20.H8
	VUSRA $8, V21.H8, V21.H8
	VUSRA $8, V22.H8, V22.H8
	VUSRA $8, V23.H8, V23.H8
	WORD $0x0f088690 // shrn v16.8b, v20.8h, #8
	WORD $0x0f0886b1 // shrn v17.8b, v21.8h, #8
	WORD $0x0f0886d2 // shrn v18.8b, v22.8h, #8
	WORD $0x0f0886f3 // shrn v19.8b, v23.8h, #8
	VST4 [V16.B8, V17.B8, V18.B8, V19.B8], (R0)
skip:
	ADD $32, R0
	SUBS $8, R2
	BNE loop
	RET
