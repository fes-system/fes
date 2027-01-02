// SPDX-License-Identifier: GPL-3.0-or-later
#include "textflag.h"

TEXT ·ScaleBand(SB), NOSPLIT, $0-16
	MOVD	arg+0(FP), R0
	CALL	fesCpuHdmiScaleBand(SB)
	MOVD	R0, ret+8(FP)
	RET

TEXT ·CompositeBand(SB), NOSPLIT, $0-16
	MOVD	arg+0(FP), R0
	CALL	fesCpuHdmiCompositeBand(SB)
	MOVD	R0, ret+8(FP)
	RET

TEXT ·Copy(SB), NOSPLIT, $0-16
	MOVD	arg+0(FP), R0
	CALL	fesCpuHdmiCopy(SB)
	MOVD	R0, ret+8(FP)
	RET

TEXT ·CompositeFullFrame(SB), NOSPLIT, $0-16
	MOVD	arg+0(FP), R0
	CALL	fesCpuHdmiCompositeFullFrame(SB)
	MOVD	R0, ret+8(FP)
	RET

TEXT ·OverlayConvert(SB), NOSPLIT, $0-16
	MOVD	arg+0(FP), R0
	CALL	fesCpuHdmiOverlayConvert(SB)
	MOVD	R0, ret+8(FP)
	RET
