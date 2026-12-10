// SPDX-License-Identifier: GPL-3.0-or-later
package smp

// Kernel identifies a freestanding leaf routine executable on either a
// secondary worker CPU (via Entry) or locally on CPU 0 (via Entry on ARM64
// hardware, or HostFunc in host tests).
type Kernel struct {
	Name     string
	Entry    uintptr
	HostFunc func(arg0, arg1, arg2, arg3 uint64) uint64
}

// RGBAToXRGBArgs holds scalar arguments for KernelRGBAToXRGB so all 6 fields fit
// into a single pointer-sized register without Go heap pointers.
type RGBAToXRGBArgs struct {
	Src       uint64
	Dst       uint64
	SrcStride uint64
	DstStride uint64
	Width     uint64
	Height    uint64
}

// RGBAToXRGBDualArgs holds scalar arguments for KernelRGBAToXRGBDual, writing
// opaque XRGB8888 rows to both Dst (e.g. Normal-NC scanout RAM via STNP) and
// Mirror (e.g. a cached shadow/expected buffer via STP) in one pass.
type RGBAToXRGBDualArgs struct {
	Src          uint64
	Dst          uint64
	Mirror       uint64
	SrcStride    uint64
	DstStride    uint64
	MirrorStride uint64
	Width        uint64
	Height       uint64
}

// KernelCopyWords returns a Kernel that copies arg2 uint32 words from arg1 to arg0.
func KernelCopyWords() Kernel {
	return Kernel{
		Name:  "copy_words",
		Entry: copyWordsEntry(),
	}
}

// KernelFill32 returns a Kernel that fills arg2 uint32 words at arg0 with uint32(arg1).
func KernelFill32() Kernel {
	return Kernel{
		Name:  "fill32",
		Entry: fill32Entry(),
	}
}

// KernelRGBAToXRGB returns a Kernel taking arg0 = uintptr(&RGBAToXRGBArgs) and
// converting packed RGBA8888 rows to little-endian opaque XRGB8888 rows
// (0xff<<24 | R<<16 | G<<8 | B).
func KernelRGBAToXRGB() Kernel {
	return Kernel{
		Name:  "rgba_to_xrgb",
		Entry: rgbaToXRGBEntry(),
	}
}

// KernelRGBAToXRGBDual returns a Kernel taking arg0 = uintptr(&RGBAToXRGBDualArgs)
// and writing converted opaque XRGB8888 rows to both Dst (STNP) and Mirror (STP).
func KernelRGBAToXRGBDual() Kernel {
	return Kernel{
		Name:  "rgba_to_xrgb_dual",
		Entry: rgbaToXRGBDualEntry(),
	}
}
