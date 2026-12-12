// SPDX-License-Identifier: GPL-3.0-or-later

// Package scanout copies private RGBA frames into a boot-owned XRGB8888
// scanout window. Publication completes CPU writes, never scanout or DMA drain.
// There is no release/revoke API: the entire window stays reserved until reboot.
package scanout

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math/bits"
	"runtime"
	"sync"
	"time"
	"unsafe"
)

// Memory must be dedicated, pinned, CPU-writable Normal noncacheable memory
// outside Go's heap. Write copies synchronously and must not retain src or
// expose it to DMA. Publish orders those stores; it is not a hardware fence.
type Memory interface {
	Size() uint64
	Write(offset uint64, src []byte) error
	Publish() error
}

// DirectMemory is an optional Memory extension exposing the backing physical/
// virtual address of the Normal Non-Cacheable scanout buffer so parallel
// bare-metal worker CPUs can convert bands directly into scanout RAM.
type DirectMemory interface {
	Memory
	DirectBuffer() (base uintptr, size uint64)
}

// RGBABandConverter converts an RGBA8888 sub-rectangle into little-endian
// opaque XRGB8888 rows across one or more worker CPUs.
type RGBABandConverter interface {
	ConvertRGBAToXRGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, width, height int) error
}

// DualRGBABandConverter converts an RGBA8888 sub-rectangle into opaque
// little-endian XRGB8888 rows in both dstBase and mirrorBase in one pass.
type DualRGBABandConverter interface {
	RGBABandConverter
	ConvertRGBAToXRGBDual(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, mirrorBase uintptr, mirrorStride int, width, height int) error
}

// SurfaceStats reports cumulative presentation and dirty-rectangle transfer activity.
// FramesPresented tracks full-frame Present calls; RectsPresented tracks non-empty
// PresentRect calls.
type SurfaceStats struct {
	FramesPresented    uint64
	RectsPresented     uint64
	EmptyRects         uint64
	BytesWritten       uint64
	RejectedValidation uint64
	Faulted            bool
}

type Surface struct {
	mu                    sync.Mutex
	memory                Memory
	converter             RGBABandConverter
	width, height, stride int
	scratch               []byte
	rowsPerWrite          int
	fault                 error
	stats                 SurfaceStats
}

// SetBandConverter configures an optional parallel band converter (such as an
// smp.Pool) used when s.memory also implements DirectMemory. Passing nil
// reverts to single-core buffered conversion via Memory.Write.
func (s *Surface) SetBandConverter(c RGBABandConverter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.converter = c
	s.mu.Unlock()
}

// CheckFrame validates dimensions and storage before a platform changes reader
// ownership. It performs no memory writes and does not consume the surface.
func (s *Surface) CheckFrame(frame *image.RGBA) error {
	if frame == nil || frame.Rect.Dx() != s.width || frame.Rect.Dy() != s.height || frame.Stride < s.width*4 || frame.Stride > 1<<30 || uint64(len(frame.Pix)) < uint64(s.height-1)*uint64(frame.Stride)+uint64(s.width*4) {
		return errors.New("scanout: frame does not match reserved geometry")
	}
	return nil
}

// New does not infer firmware identity, addresses or geometry. The board must
// admit those before constructing the memory window, and must keep it pinned
// on every failure, including a failure before this function returns.
func New(width, height, stride int, memory Memory) (*Surface, error) {
	return newSurface(width, height, stride, memory, 4)
}

func newSurface(width, height, stride int, memory Memory, rowsPerWrite int) (*Surface, error) {
	if memory == nil || width < 1 || width > 4096 || height < 1 || height > 2160 || stride < width*4 || stride > 16384 || stride%4 != 0 || uint64(stride)*uint64(height) > memory.Size() {
		return nil, errors.New("scanout: invalid geometry or reserved window")
	}
	return &Surface{memory: memory, width: width, height: height, stride: stride, rowsPerWrite: rowsPerWrite, scratch: make([]byte, width*4*rowsPerWrite)}, nil
}

// Stats returns a snapshot of cumulative presentation counters and fault state.
func (s *Surface) Stats() SurfaceStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats
	st.Faulted = s.fault != nil
	return st
}

// Present publishes B,G,R,0xff bytes, matching XRGB8888 in little-endian
// memory. The fixed firmware plane may read during this copy: tearing is
// permitted. Returning nil never authorizes FPGA replacement or memory reuse.
func (s *Surface) Present(frame *image.RGBA) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	if err := s.CheckFrame(frame); err != nil {
		s.stats.RejectedValidation++
		return err
	}
	if err := s.presentRegionLocked(frame, image.Rect(0, 0, s.width, s.height)); err != nil {
		return err
	}
	s.stats.FramesPresented++
	return nil
}

// PresentRect copies pixels inside rect (in surface coordinates [0, width) x [0, height))
// from frame into the scanout window and publishes the update. An empty rect validates the
// frame and returns nil without writing memory or calling Publish.
func (s *Surface) PresentRect(frame *image.RGBA, rect image.Rectangle) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fault != nil {
		return s.fault
	}
	if err := s.CheckFrame(frame); err != nil {
		s.stats.RejectedValidation++
		return err
	}
	if rect.Empty() {
		s.stats.EmptyRects++
		return nil
	}
	bounds := image.Rect(0, 0, s.width, s.height)
	if !rect.In(bounds) {
		s.stats.RejectedValidation++
		return errors.New("scanout: rect exceeds surface bounds")
	}
	if err := s.presentRegionLocked(frame, rect); err != nil {
		return err
	}
	s.stats.RectsPresented++
	return nil
}

func (s *Surface) presentRegionLocked(frame *image.RGBA, rect image.Rectangle) error {
	w := rect.Dx()
	h := rect.Dy()
	rowBytes := w * 4
	if s.converter != nil {
		if dm, ok := s.memory.(DirectMemory); ok {
			if dstBase, dstSize := dm.DirectBuffer(); dstBase != 0 && uint64(s.stride)*uint64(s.height) <= dstSize {
				srcPtr := uintptr(unsafe.Pointer(&frame.Pix[rect.Min.Y*frame.Stride+rect.Min.X*4]))
				dstPtr := dstBase + uintptr(rect.Min.Y*s.stride+rect.Min.X*4)
				err := s.converter.ConvertRGBAToXRGB(srcPtr, frame.Stride, dstPtr, s.stride, w, h)
				runtime.KeepAlive(frame.Pix)
				if err != nil {
					s.fault = fmt.Errorf("scanout: uncertain parallel copy; window retained until reboot: %w", err)
					s.stats.Faulted = true
					return s.fault
				}
				s.stats.BytesWritten += uint64(rowBytes) * uint64(h)
				if err := s.memory.Publish(); err != nil {
					s.fault = fmt.Errorf("scanout: uncertain publication; window retained until reboot: %w", err)
					s.stats.Faulted = true
					return s.fault
				}
				return nil
			}
		}
	}
	contiguous := w == s.width && s.stride == s.width*4
	// The scratch buffer bounds every write. Schedule other runnable workers by
	// elapsed time so an idle network poller cannot take a turn per write.
	nextYield := time.Now()
	for y := rect.Min.Y; y < rect.Max.Y; y += s.rowsPerWrite {
		if !time.Now().Before(nextYield) {
			runtime.Gosched()
			nextYield = time.Now().Add(time.Millisecond * 8)
		}
		rows := min(s.rowsPerWrite, rect.Max.Y-y)
		for row := 0; row < rows; row++ {
			src := frame.Pix[(y+row)*frame.Stride+rect.Min.X*4:]
			dest := s.scratch[row*rowBytes:]
			for x := 0; x < rowBytes; x += 4 {
				rgba := binary.LittleEndian.Uint32(src[x:])
				xrgb := bits.ReverseBytes32(rgba)>>8 | 0xff000000
				binary.LittleEndian.PutUint32(dest[x:], xrgb)
			}
		}
		// Contiguous full-width writes publish in one bounded chunk; partial-width
		// rectangles or padded strides preserve untouched columns/padding via
		// per-row bounded writes.
		if contiguous {
			chunk := s.scratch[:rows*rowBytes]
			if err := s.memory.Write(uint64(y*s.stride), chunk); err != nil {
				s.fault = fmt.Errorf("scanout: uncertain copy; window retained until reboot: %w", err)
				s.stats.Faulted = true
				return s.fault
			}
			s.stats.BytesWritten += uint64(len(chunk))
		} else {
			for row := 0; row < rows; row++ {
				chunk := s.scratch[row*rowBytes : (row+1)*rowBytes]
				offset := uint64((y+row)*s.stride + rect.Min.X*4)
				if err := s.memory.Write(offset, chunk); err != nil {
					s.fault = fmt.Errorf("scanout: uncertain copy; window retained until reboot: %w", err)
					s.stats.Faulted = true
					return s.fault
				}
				s.stats.BytesWritten += uint64(len(chunk))
			}
		}
	}
	if err := s.memory.Publish(); err != nil {
		s.fault = fmt.Errorf("scanout: uncertain publication; window retained until reboot: %w", err)
		s.stats.Faulted = true
		return s.fault
	}
	return nil
}
