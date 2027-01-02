// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"errors"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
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

// copyPicture copies a 1280x720 picture from uncached memory to a buffer that
// the next copyPicture or copyWords reuses. The workers need about 6 ms; CPU 0
// would need more than 100, and nothing else in FesOS would run meanwhile.
func (s *Scaler) copyPicture(src uintptr, strideWords uint64) ([]uint32, error) {
	s.allocatePicture()
	err := s.CopyDirectFrame(src, strideWords, uintptr(unsafe.Pointer(&s.picture[0])), nil)
	return s.picture, err
}

// copyWords is copyPicture for other formats and sizes: it copies n words as
// they are.
func (s *Scaler) copyWords(src uintptr, n int) ([]uint32, error) {
	if n > OutWidth*OutHeight {
		return nil, errors.New("cpuhdmi: picture too large to copy")
	}
	s.allocatePicture()
	dst, half := uint64(uintptr(unsafe.Pointer(&s.picture[0]))), uint64(n/2)
	first, second := &s.copyBands[0], &s.copyBands[1]
	*first = kernels.CpuHdmiCopyArgs{Dst: dst, Src: uint64(src), Words: half}
	*second = kernels.CpuHdmiCopyArgs{Dst: dst + half*4, Src: uint64(src) + half*4, Words: uint64(n) - half}
	var err error
	switch {
	case s.slotSess != nil:
		err = s.slotSess.CopyCpuHdmiBands(first, second)
	case s.pool != nil:
		err = s.pool.CopyCpuHdmiBands(first, second)
	default:
		kernels.ExecuteCpuHdmiCopyScalar(first)
		kernels.ExecuteCpuHdmiCopyScalar(second)
	}
	return s.picture[:n], err
}

func (s *Scaler) allocatePicture() {
	if s.picture == nil {
		s.picture = make([]uint32, OutWidth*OutHeight)
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.picture[0]), uintptr(len(s.picture))*4)
	}
}

// CopyDirectFrame copies the picture to a 1280x720 scanout slot, with the
// overlay over it. The workers do it, because CPU 0 runs all of FesOS.
func (s *Scaler) CopyDirectFrame(src uintptr, strideWords uint64, dst uintptr, overlay *OverlayView) error {
	for i := range s.directBands {
		begin := i * OutHeight / 2
		args := &s.directBands[i]
		*args = kernels.CpuHdmiCompositeFullFrameArgs{
			Src:            uint64(src) + uint64(begin)*strideWords*4,
			SrcStrideWords: strideWords,
			Dst:            uint64(dst) + uint64(begin)*OutWidth*4,
			DstStrideWords: OutWidth,
			Height:         OutHeight / 2,
		}
		if overlay != nil && overlay.Pixels != 0 {
			args.OverlayStrideWords = uint64(overlay.StrideWords)
			if args.OverlayStrideWords == 0 {
				args.OverlayStrideWords = OutWidth
			}
			args.Overlay = uint64(overlay.Pixels) + uint64(begin)*args.OverlayStrideWords*4
			args.RowMask = uint64(uintptr(unsafe.Pointer(&overlay.RowCenterNonEmpty[begin])))
			if overlay.LeftNonEmpty {
				args.Flags |= kernels.CpuHdmiFullFrameLeftNonEmpty
			}
			if overlay.RightNonEmpty {
				args.Flags |= kernels.CpuHdmiFullFrameRightNonEmpty
			}
		}
	}
	if overlay != nil && overlay.Pixels != 0 {
		rows := unsafe.Pointer(&overlay.RowCenterNonEmpty[0])
		kernels.RegisterCpuHdmiHostBuffer(rows, uintptr(len(overlay.RowCenterNonEmpty)))
		defer kernels.UnregisterCpuHdmiHostBuffer(rows)
	}
	top, bottom := &s.directBands[0], &s.directBands[1]
	if s.slotSess != nil {
		return s.slotSess.CompositeFullFrameBands(top, bottom)
	}
	if s.pool == nil {
		kernels.ExecuteCpuHdmiCompositeFullFrameScalar(top)
		kernels.ExecuteCpuHdmiCompositeFullFrameScalar(bottom)
		return nil
	}
	return s.pool.CompositeFullFrameBands(top, bottom)
}
