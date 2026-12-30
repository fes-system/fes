// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

// A direct frame (FVD1) is a picture that already has the output's size. Its
// capture slot holds only the trailer; the pixels, BGRX8888, are read where the
// core keeps them, in the upper half of its window.
const (
	CaptureMagicDirect uint32 = 0x31445646 // "FVD1"

	DirectWindowOffset = 0x08000000
	DirectWindowBytes  = 0x08000000

	directOffsetWord = 12 // byte offset in the window
	directStrideWord = 13 // bytes
	directDimsWord   = 14 // height<<16 | width
)

// readDirectFrame fills in the picture's place and size, or refuses a trailer
// that asks for another size or for memory outside the region.
func readDirectFrame(b Backend, mapping *Mapping, slot int, frame *capturedFrame) bool {
	offset := b.ReadTrailerWord(slot, directOffsetWord)
	stride := b.ReadTrailerWord(slot, directStrideWord)
	if mapping.DirectFrames == 0 || b.ReadTrailerWord(slot, directDimsWord) != OutHeight<<16|OutWidth ||
		offset%64 != 0 || stride%64 != 0 || stride < OutWidth*4 || stride > DirectWindowBytes/OutHeight ||
		offset < DirectWindowOffset || offset-DirectWindowOffset > DirectWindowBytes-stride*OutHeight {
		return false
	}
	frame.width, frame.height, frame.writeLine = OutWidth, OutHeight, OutHeight
	frame.pixels = mapping.DirectFrames + uintptr(offset-DirectWindowOffset)
	frame.strideWords = uint64(stride / 4)
	return true
}

// copyDirectFrame copies the picture to a scanout slot, with the overlay over it.
func copyDirectFrame(src uintptr, strideWords uint64, dst uintptr, overlay *OverlayView) {
	var row [OutWidth]uint32
	for y := range OutHeight {
		// The window is not cached: fetch the row in bulk.
		from := smp.ResolveCpuHdmiPointer(uint64(src) + uint64(y)*strideWords*4)
		copy(row[:], unsafe.Slice((*uint32)(from), OutWidth))
		if overlay != nil && overlay.Pixels != 0 &&
			(overlay.RowCenterNonEmpty[y] != 0 || overlay.LeftNonEmpty || overlay.RightNonEmpty) {
			stride := uint64(overlay.StrideWords)
			if stride == 0 {
				stride = OutWidth
			}
			over := unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(uint64(overlay.Pixels)+uint64(y)*stride*4)), OutWidth)
			for x, o := range over {
				row[x] = overPixel(row[x], o)
			}
		} else {
			for x := range row {
				row[x] |= 0xFF000000
			}
		}
		to := smp.ResolveCpuHdmiPointer(uint64(dst) + uint64(y)*OutWidth*4)
		copy(unsafe.Slice((*uint32)(to), OutWidth), row[:])
	}
}

// overPixel lays one premultiplied overlay pixel over a pixel of the picture,
// with the weights of the CPU-HDMI kernels.
func overPixel(under, over uint32) uint32 {
	a := over >> 24
	if a == 0 && over == 0 {
		return under | 0xFF000000
	}
	weight := 256 - a - a>>7
	out := uint32(0xFF000000)
	for shift := 0; shift < 24; shift += 8 {
		c := over>>shift&0xFF + under>>shift&0xFF*weight>>8
		out |= min(c, 255) << shift
	}
	return out
}
