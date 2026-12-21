// SPDX-License-Identifier: GPL-3.0-or-later

package gic

const (
	arm64VecLoadX18 = uint32(0x58000052) // ldr x18, #8
	arm64VecBrX18   = uint32(0xd61f0240) // br x18

	arm64IRQStackSize     = 4096
	arm64IRQStackMinBytes = 512
)

// arm64IRQVectorOffsets lists the EL1t and EL1h IRQ/FIQ slots in VBAR_EL1.
var arm64IRQVectorOffsets = [4]uint64{0x080, 0x100, 0x280, 0x300}

// alignedStackTop returns the highest 16-byte-aligned stack top within
// [base, base+size), or 0 when the region is invalid or smaller than
// arm64IRQStackMinBytes.
func alignedStackTop(base, size uint64) uint64 {
	if base == 0 || size < arm64IRQStackMinBytes || base+size < base {
		return 0
	}
	top := (base + size) &^ 0xf
	if top < base || top-base < arm64IRQStackMinBytes {
		return 0
	}
	return top
}

// patchARM64IRQVectors rewrites the literal handler pointers at offset +8 in
// TamaGo's EL1 IRQ/FIQ VBAR_EL1 jump trampolines after verifying every slot's
// ldr x18, #8 / br x18 prologue. Returns the count of patched slots (0 on error).
func patchARM64IRQVectors(vbar, handlerPC uint64, read32 func(uint64) uint32, write64 func(uint64, uint64)) int {
	if vbar == 0 || vbar&0x7ff != 0 || handlerPC == 0 || read32 == nil || write64 == nil {
		return 0
	}
	for _, off := range arm64IRQVectorOffsets {
		if read32(vbar+off) != arm64VecLoadX18 || read32(vbar+off+4) != arm64VecBrX18 {
			return 0
		}
	}
	for _, off := range arm64IRQVectorOffsets {
		write64(vbar+off+8, handlerPC)
	}
	return len(arm64IRQVectorOffsets)
}
