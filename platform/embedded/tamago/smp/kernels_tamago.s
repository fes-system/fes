//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

#include "textflag.h"

TEXT ·copyWordsEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·kernelCopyWords(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·fill32Entry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·kernelFill32(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·rgbaToXRGBEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·kernelRGBAToXRGB(SB), R0
	MOVD	R0, ret+0(FP)
	RET

TEXT ·rgbaToXRGBDualEntry(SB),NOSPLIT|NOFRAME,$0-8
	MOVD	$·kernelRGBAToXRGBDual(SB), R0
	MOVD	R0, ret+0(FP)
	RET

// kernelCopyWords(X0=dst, X1=src, X2=wordCount) -> X0=wordsCopied
TEXT ·kernelCopyWords(SB),NOSPLIT|NOFRAME,$0
	MOVD	R2, R9
	CBZ	R0, copy_done_zero
	CBZ	R1, copy_done_zero
	CBZ	R2, copy_done
copy_neon:
	CMP	$8, R2
	BLO	copy_vec
	WORD	$0xacc10420		// LDP Q0, Q1, [X1], #32
	WORD	$0xac810400		// STP Q0, Q1, [X0], #32
	SUB	$8, R2
	B	copy_neon
copy_vec:
	CMP	$4, R2
	BLO	copy_tail
	MOVD.P	8(R1), R3
	MOVD.P	8(R1), R4
	MOVD.P	R3, 8(R0)
	MOVD.P	R4, 8(R0)
	SUB	$4, R2
	B	copy_vec
copy_tail:
	CBZ	R2, copy_done
	MOVWU.P	4(R1), R3
	MOVW.P	R3, 4(R0)
	SUB	$1, R2
	B	copy_tail
copy_done:
	MOVD	R9, R0
	RET
copy_done_zero:
	MOVD	ZR, R0
	RET

// kernelFill32(X0=dst, X1=value, X2=wordCount) -> X0=wordsFilled
TEXT ·kernelFill32(SB),NOSPLIT|NOFRAME,$0
	MOVD	R2, R9
	CBZ	R0, fill_done_zero
	CBZ	R2, fill_done
	MOVWU	R1, R1
	ORR	R1<<32, R1, R3
fill_pair:
	CMP	$2, R2
	BLO	fill_tail
	MOVD.P	R3, 8(R0)
	SUB	$2, R2
	B	fill_pair
fill_tail:
	CBZ	R2, fill_done
	MOVW.P	R1, 4(R0)
fill_done:
	MOVD	R9, R0
	RET
fill_done_zero:
	MOVD	ZR, R0
	RET

// kernelRGBAToXRGB(X0=&RGBAToXRGBArgs) -> X0=pixelsConverted
// Converts packed RGBA8888 [R,G,B,A] to little-endian XRGB8888 [B,G,R,0xff]
// using NEON 8-pixel (32-byte) bursts with STNP non-temporal stores into DDR.
TEXT ·kernelRGBAToXRGB(SB),NOSPLIT|NOFRAME,$0
	CBZ	R0, rgba_zero
	MOVD	0(R0), R2		// srcRow
	MOVD	8(R0), R3		// dstRow
	MOVD	16(R0), R12		// srcStride
	MOVD	24(R0), R13		// dstStride
	MOVD	32(R0), R14		// width
	MOVD	40(R0), R15		// height
	CBZ	R2, rgba_zero
	CBZ	R3, rgba_zero
	CBZ	R14, rgba_zero
	CBZ	R15, rgba_zero

	MUL	R15, R14, R9		// return pixel count
	MOVW	$0xff000000, R4
	WORD	$0x4e040c87		// DUP V7.4S, W4

rgba_row:
	MOVD	R2, R10
	MOVD	R3, R11
	MOVD	R14, R5
rgba_vec:
	CMP	$8, R5
	BLO	rgba_tail
	WORD	$0xacc10540		// LDP Q0, Q1, [X10], #32
	WORD	$0x6e200800		// REV32 V0.16B, V0.16B
	WORD	$0x6e200821		// REV32 V1.16B, V1.16B
	WORD	$0x6f380400		// USHR V0.4S, V0.4S, #8
	WORD	$0x6f380421		// USHR V1.4S, V1.4S, #8
	WORD	$0x4ea71c00		// ORR V0.16B, V0.16B, V7.16B
	WORD	$0x4ea71c21		// ORR V1.16B, V1.16B, V7.16B
	WORD	$0xac000560		// STNP Q0, Q1, [X11]
	ADD	$32, R11
	SUB	$8, R5
	B	rgba_vec

rgba_tail:
	CBZ	R5, rgba_next_row
	MOVWU.P	4(R10), R6
	REVW	R6, R6
	LSR	$8, R6
	ORR	$0xff000000, R6
	MOVW.P	R6, 4(R11)
	SUB	$1, R5
	B	rgba_tail

rgba_next_row:
	ADD	R12, R2
	ADD	R13, R3
	SUB	$1, R15
	TST	$31, R15
	BNE	rgba_skip_dsb
	DSB	$15			// DSB SY every 32 rows (160 KiB) and band end for FPGA reader QoS
rgba_skip_dsb:
	CBNZ	R15, rgba_row

	MOVD	R9, R0
	RET
rgba_zero:
	MOVD	ZR, R0
	RET

// kernelRGBAToXRGBDual(X0=&RGBAToXRGBDualArgs) -> X0=pixelsConverted
// Converts packed RGBA8888 [R,G,B,A] to little-endian XRGB8888 [B,G,R,0xff]
// and stores both to Dst and Mirror with streaming STNP + per-row DSB SY
// to avoid LPDDR4 write-queue bursts starving FPGA HDMI scanout bursts.
TEXT ·kernelRGBAToXRGBDual(SB),NOSPLIT|NOFRAME,$0
	CBZ	R0, rgba_dual_zero
	MOVD	0(R0), R2		// srcRow
	MOVD	8(R0), R3		// dstRow
	MOVD	16(R0), R7		// mirrorRow
	MOVD	24(R0), R12		// srcStride
	MOVD	32(R0), R13		// dstStride
	MOVD	40(R0), R8		// mirrorStride
	MOVD	48(R0), R14		// width
	MOVD	56(R0), R15		// height
	CBZ	R2, rgba_dual_zero
	CBZ	R3, rgba_dual_zero
	CBZ	R7, rgba_dual_zero
	CBZ	R14, rgba_dual_zero
	CBZ	R15, rgba_dual_zero

	MUL	R15, R14, R9		// return pixel count
	MOVW	$0xff000000, R4
	WORD	$0x4e040c87		// DUP V7.4S, W4

rgba_dual_row:
	MOVD	R2, R10
	MOVD	R3, R11
	MOVD	R7, R1
	MOVD	R14, R5
rgba_dual_vec:
	CMP	$8, R5
	BLO	rgba_dual_tail
	WORD	$0xacc10540		// LDP Q0, Q1, [X10], #32
	WORD	$0x6e200800		// REV32 V0.16B, V0.16B
	WORD	$0x6e200821		// REV32 V1.16B, V1.16B
	WORD	$0x6f380400		// USHR V0.4S, V0.4S, #8
	WORD	$0x6f380421		// USHR V1.4S, V1.4S, #8
	WORD	$0x4ea71c00		// ORR V0.16B, V0.16B, V7.16B
	WORD	$0x4ea71c21		// ORR V1.16B, V1.16B, V7.16B
	WORD	$0xac000560		// STNP Q0, Q1, [X11]
	ADD	$32, R11
	WORD	$0xac000420		// STNP Q0, Q1, [X1]
	ADD	$32, R1
	SUB	$8, R5
	B	rgba_dual_vec

rgba_dual_tail:
	CBZ	R5, rgba_dual_next_row
	MOVWU.P	4(R10), R6
	REVW	R6, R6
	LSR	$8, R6
	ORR	$0xff000000, R6
	MOVW.P	R6, 4(R11)
	MOVW.P	R6, 4(R1)
	SUB	$1, R5
	B	rgba_dual_tail

rgba_dual_next_row:
	ADD	R12, R2
	ADD	R13, R3
	ADD	R8, R7
	SUB	$1, R15
	TST	$31, R15
	BNE	rgba_dual_skip_dsb
	DSB	$15			// DSB SY every 32 rows and band end for FPGA reader QoS
rgba_dual_skip_dsb:
	CBNZ	R15, rgba_dual_row

	MOVD	R9, R0
	RET
rgba_dual_zero:
	MOVD	ZR, R0
	RET
