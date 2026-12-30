// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"encoding/binary"
	"errors"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/monoclock"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

const (
	maxFrameCaptureWaiters = 16
	maxRawCaptureRetries   = 8
)

type frameCaptureResult struct {
	frame CapturedFrame
	err   error
}

// CaptureFrame requests a single read-only RGB24 snapshot from the running
// CPU-HDMI worker. Supported sources are ""/"auto", "raw", and "display".
func (w *Worker) CaptureFrame(ctx context.Context, source string) (CapturedFrame, error) {
	if w == nil {
		return CapturedFrame{}, ErrCaptureStopped
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if source == "" {
		source = "auto"
	}
	switch source {
	case "auto", "raw", "display":
	default:
		return CapturedFrame{}, ErrCaptureInvalidSource
	}

	ch := make(chan frameCaptureResult, 1)
	w.mu.Lock()
	if !w.running || w.stopReq.Load() {
		w.mu.Unlock()
		return CapturedFrame{}, ErrCaptureStopped
	}
	w.capMu.Lock()
	total := len(w.rawWaiters) + len(w.displayWaiters) + len(w.autoWaiters)
	if total >= maxFrameCaptureWaiters {
		w.capMu.Unlock()
		w.mu.Unlock()
		return CapturedFrame{}, ErrCaptureBusy
	}
	switch source {
	case "raw":
		w.rawWaiters = append(w.rawWaiters, ch)
	case "display":
		w.displayWaiters = append(w.displayWaiters, ch)
	default:
		w.autoWaiters = append(w.autoWaiters, ch)
	}
	w.capMu.Unlock()
	w.mu.Unlock()

	select {
	case res := <-ch:
		return res.frame, res.err
	case <-ctx.Done():
		w.removeWaiter(ch)
		return CapturedFrame{}, ctx.Err()
	}
}

func (w *Worker) removeWaiter(target chan frameCaptureResult) {
	remove := func(list []chan frameCaptureResult) []chan frameCaptureResult {
		for i, ch := range list {
			if ch == target {
				return append(list[:i], list[i+1:]...)
			}
		}
		return list
	}
	w.capMu.Lock()
	w.rawWaiters = remove(w.rawWaiters)
	w.displayWaiters = remove(w.displayWaiters)
	w.autoWaiters = remove(w.autoWaiters)
	w.capMu.Unlock()
}

func (w *Worker) takeFrameWaiters() (raw, display, auto []chan frameCaptureResult) {
	w.capMu.Lock()
	if len(w.rawWaiters) == 0 && len(w.displayWaiters) == 0 && len(w.autoWaiters) == 0 {
		w.capMu.Unlock()
		return nil, nil, nil
	}
	raw, w.rawWaiters = w.rawWaiters, nil
	display, w.displayWaiters = w.displayWaiters, nil
	auto, w.autoWaiters = w.autoWaiters, nil
	w.capMu.Unlock()
	return raw, display, auto
}

func (w *Worker) drainFrameWaiters(err error) {
	raw, display, auto := w.takeFrameWaiters()
	fulfillWaiters(raw, CapturedFrame{}, err)
	fulfillWaiters(display, CapturedFrame{}, err)
	fulfillWaiters(auto, CapturedFrame{}, err)
}

func fulfillWaiters(waiters []chan frameCaptureResult, frame CapturedFrame, err error) {
	if len(waiters) == 0 {
		return
	}
	for _, ch := range waiters {
		ch <- frameCaptureResult{frame: frame, err: err}
		close(ch)
	}
}

// CaptureNativeFrame copies the newest committed slot without starting a
// presenter. The caller holds the grant throughout this non-waiting read.
func CaptureNativeFrame(b Backend, mapping Mapping) (CapturedFrame, error) {
	var initial [CaptureSlotCount]uint32
	frame, ok := chooseNewestFrame(b, &initial, 0)
	if !ok {
		return CapturedFrame{}, errors.New("no committed native frame")
	}
	// Allocation can run GC. Select again afterwards so a late allocation
	// doesn't consume the entire time before the FPGA reuses a slot.
	buf := make([]byte, rawBufferSize(frame))
	frame, ok = chooseNewestFrame(b, &initial, 0)
	if !ok || rawBufferSize(frame) > len(buf) {
		return CapturedFrame{}, errors.New("native frame changed before copy")
	}
	if mapping.CaptureSlots[frame.slotIndex] == 0 {
		return CapturedFrame{}, errors.New("native capture slot is unmapped")
	}
	cf, ok := copyRawFrame(b, mapping, frame, nil, buf)
	if !ok {
		return CapturedFrame{}, errors.New("native frame changed during copy")
	}
	return cf, nil
}

func captureRawFrameRGB24(b Backend, mapping Mapping, frame capturedFrame, palette *[256]uint32) (CapturedFrame, bool) {
	if frame.slotIndex < 0 || frame.slotIndex >= CaptureSlotCount || mapping.CaptureSlots[frame.slotIndex] == 0 ||
		frame.width <= 0 || frame.width > smp.CpuHdmiMaxSrcWidth || frame.height <= 0 || frame.height > smp.CpuHdmiMaxSrcHeight {
		return CapturedFrame{}, false
	}
	return copyRawFrame(b, mapping, frame, palette, make([]byte, rawBufferSize(frame)))
}

func rawPixelBytes(format CaptureFormat) int {
	switch format {
	case FormatIndex8:
		return 1
	case FormatRGB565:
		return 2
	case FormatBGR888:
		return 3
	default:
		return 4
	}
}

func rawBufferSize(frame capturedFrame) int {
	return frame.width * frame.height * max(3, rawPixelBytes(frame.format))
}

func copyRawFrame(b Backend, mapping Mapping, frame capturedFrame, palette *[256]uint32, buf []byte) (CapturedFrame, bool) {
	base := mapping.CaptureSlots[frame.slotIndex]
	w, h := frame.width, frame.height
	stride := CaptureStrideWords(frame.format) * 4
	bpp := rawPixelBytes(frame.format)
	rowBytes := w * bpp
	dims := uint32(w) | uint32(h)<<16
	matches := func() bool {
		format, ok := CaptureFormatFromMagic(b.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
		return ok && format == frame.format && b.ReadTrailerWord(frame.slotIndex, trailerDimsWord) == dims &&
			b.ReadTrailerWord(frame.slotIndex, trailerSeqWord) == frame.sequence
	}
	if frame.sequence == 0 || !matches() {
		return CapturedFrame{}, false
	}
	var pal [256]uint32
	if frame.format == FormatIndex8 {
		if palette != nil {
			pal = *palette
		} else {
			b.ReadPalette(frame.slotIndex, &pal)
		}
	}

	// Copy packed rows in bulk from uncached DDR. Recheck the commit word
	// last, after the ordered header reads and before pixel conversion.
	src := buf[len(buf)-rowBytes*h:]
	for y := 0; y < h; y++ {
		rowAddr := uint64(base) + uint64(y)*stride
		copy(src[y*rowBytes:], unsafe.Slice((*byte)(smp.ResolveCpuHdmiPointer(rowAddr)), rowBytes))
	}
	if !matches() {
		return CapturedFrame{}, false
	}

	// Expand from the tail for FV56/FVI1 and shrink from the front for
	// FVC1. Forward writes never cover the next unread pixel.
	rgb := buf[: w*h*3 : w*h*3]
	switch frame.format {
	case FormatRGB565:
		for i, j := 0, 0; i < len(rgb); i, j = i+3, j+2 {
			v := binary.LittleEndian.Uint16(src[j:])
			r5, g6, b5 := byte(v>>11), byte(v>>5)&63, byte(v)&31
			rgb[i], rgb[i+1], rgb[i+2] = r5<<3|r5>>2, g6<<2|g6>>4, b5<<3|b5>>2
		}
	case FormatIndex8:
		for j, idx := range src {
			px := pal[idx]
			rgb[3*j], rgb[3*j+1], rgb[3*j+2] = byte(px>>16), byte(px>>8), byte(px)
		}
	default: // FV24 (BGR) or FVC1 (BGRX).
		for i, j := 0, 0; i < len(rgb); i, j = i+3, j+bpp {
			rgb[i], rgb[i+1], rgb[i+2] = src[j+2], src[j+1], src[j]
		}
	}
	return CapturedFrame{
		Source:        "raw",
		CaptureFormat: CaptureFormatName(frame.format),
		Width:         uint32(w),
		Height:        uint32(h),
		Stride:        uint32(w * 3),
		Sequence:      frame.sequence,
		MonotonicNS:   monoclock.NowNS(),
		RGB24:         rgb,
	}, true
}

func captureDisplayFrameRGB24(mapping Mapping, slot uint8, cropped bool, seq uint32) (CapturedFrame, error) {
	if int(slot) >= ScanoutSlotCount || mapping.ScanoutSlots[slot] == 0 {
		return CapturedFrame{}, errors.New("cpuhdmi: display scanout slot unavailable")
	}
	base := mapping.ScanoutSlots[slot]
	rgb := make([]byte, OutWidth*OutHeight*3)
	if cropped {
		for y := 0; y < PictureHeight; y++ {
			rowAddr := uint64(base) + uint64(y)*uint64(PictureWidth)*4
			words := unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(rowAddr)), PictureWidth)
			dst := rgb[(y*OutWidth+PictureLeft)*3 : (y*OutWidth+PictureLeft+PictureWidth)*3]
			for x := 0; x < PictureWidth; x++ {
				px := words[x]
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		}
	} else {
		for y := 0; y < OutHeight; y++ {
			rowAddr := uint64(base) + uint64(y)*uint64(OutWidth)*4
			words := unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(rowAddr)), OutWidth)
			dst := rgb[y*OutWidth*3 : (y+1)*OutWidth*3]
			for x := 0; x < OutWidth; x++ {
				px := words[x]
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		}
	}
	return CapturedFrame{
		Source:        "display",
		CaptureFormat: "bgrx8888",
		Width:         OutWidth,
		Height:        OutHeight,
		Stride:        OutWidth * 3,
		Sequence:      seq,
		MonotonicNS:   monoclock.NowNS(),
		RGB24:         rgb,
	}, nil
}
