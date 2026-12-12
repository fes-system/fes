//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
#include "textflag.h"

// Agilex 5 DesignWare APB UART (16550-compatible, 32-bit word-aligned):
//   0x00 RBR/THR, 0x04 IER (bit 0 = ERBFI), 0x08 IIR, 0x14 LSR, 0x7c USR.

TEXT ·readReg(SB),NOSPLIT|NOFRAME,$0-10
	MOVD base+0(FP), R0
	MOVWU 0x14(R0), R1
	TBZ $0, R1, empty
	MOVWU (R0), R2
	MOVB R2, ret+8(FP)
	MOVB R1, ret1+9(FP)
	RET
empty:
	MOVB ZR, ret+8(FP)
	MOVB R1, ret1+9(FP)
	RET

TEXT ·dwEnableRXIRQ(SB),NOSPLIT|NOFRAME,$0-8
	MOVD base+0(FP), R0
	// Mask all non-RX sources (e.g. THRE/ELSI/EDSSI) so handleRXIRQ
	// only receives ERBFI (bit 0) interrupts it can acknowledge.
	MOVD $1, R1
	MOVW R1, 0x04(R0)
	DSB $15
	RET

TEXT ·dwDisableRXIRQ(SB),NOSPLIT|NOFRAME,$0-8
	MOVD base+0(FP), R0
	MOVW ZR, 0x04(R0)
	DSB $15
	RET

TEXT ·dwClearRXIRQ(SB),NOSPLIT|NOFRAME,$0-8
	MOVD base+0(FP), R0
	MOVWU 0x08(R0), R1
	AND $0x0f, R1, R1
	CMP $7, R1
	BNE done
	// DW APB busy-detect interrupt is cleared by reading USR (0x7c).
	// Do not read LSR here so read() still sees per-byte RX error flags.
	MOVWU 0x7c(R0), R2
done:
	RET

TEXT ·dwWriteTX(SB),NOSPLIT|NOFRAME,$0-17
	MOVD base+0(FP), R0
	// Check USR (0x7c) bit 1 (TFNF: TX FIFO Not Full) so DrainTX fills the
	// DW APB TX FIFO per burst instead of stopping after 1 byte on LSR.THRE.
	MOVWU 0x7c(R0), R1
	TBZ $1, R1, busy
	MOVBU c+8(FP), R2
	MOVW R2, (R0)
	DSB $15
	MOVD $1, R1
	MOVB R1, ret+16(FP)
	RET
busy:
	MOVB ZR, ret+16(FP)
	RET

TEXT ·dwSetTXIRQ(SB),NOSPLIT|NOFRAME,$0-9
	MOVD base+0(FP), R0
	MOVBU enable+8(FP), R1
	MOVD $1, R2
	CMP $0, R1
	BEQ set_ier
	MOVD $3, R2
set_ier:
	MOVW R2, 0x04(R0)
	DSB $15
	RET

TEXT ·dwPutBlocking(SB),NOSPLIT|NOFRAME,$0-9
	MOVD base+0(FP), R1
	MOVBU c+8(FP), R0
	MOVD $100000, R3
put_wait:
	MOVWU 0x14(R1), R2
	TBNZ $5, R2, put_send
	SUB $1, R3
	CBNZ R3, put_wait
	RET
put_send:
	MOVW R0, (R1)
	DSB $15
	RET
