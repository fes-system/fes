// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"encoding/binary"
	"errors"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/monoclock"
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

// unpackPictureRGB24 unpacks a 1280x720 picture that copyPicture fetched.
func unpackPictureRGB24(picture []uint32) []byte {
	rgb := make([]byte, OutWidth*OutHeight*3)
	last := OutWidth*OutHeight - 1
	for i, px := range picture[:last] {
		// The fourth byte is the next pixel's, which overwrites it.
		binary.BigEndian.PutUint32(rgb[i*3:], px<<8)
	}
	px := picture[last]
	rgb[last*3], rgb[last*3+1], rgb[last*3+2] = byte(px>>16), byte(px>>8), byte(px)
	return rgb
}

func directFrameRGB24(picture []uint32, seq uint32) CapturedFrame {
	return CapturedFrame{
		Source:        "raw",
		CaptureFormat: CaptureFormatName(FormatDirect),
		Width:         OutWidth,
		Height:        OutHeight,
		Stride:        OutWidth * 3,
		Sequence:      seq,
		MonotonicNS:   monoclock.NowNS(),
		RGB24:         unpackPictureRGB24(picture),
	}
}

// captureDirectFrameRGB24 reads a core's own picture where the core keeps it. It
// fails if the core changes the picture meanwhile.
func captureDirectFrameRGB24(b Backend, scaler *Scaler, frame capturedFrame) (CapturedFrame, bool) {
	picture, err := scaler.copyPicture(frame.pixels, frame.strideWords)
	if err != nil || b.ReadTrailerWord(frame.slotIndex, trailerSeqWord) != frame.sequence {
		return CapturedFrame{}, false
	}
	format, ok := CaptureFormatFromMagic(b.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
	if !ok || format != FormatDirect {
		return CapturedFrame{}, false
	}
	return directFrameRGB24(picture, frame.sequence), true
}

// unpackRowRGB24 fetches a row of BGRX8888 pixels in bulk before unpacking it:
// these buffers are not cached, and reading them pixel by pixel takes longer
// than a core leaves a 1280x720 picture in place.
func unpackRowRGB24(dst []byte, rowAddr uint64, w int) {
	var row [OutWidth]uint32
	copy(row[:w], unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(rowAddr)), w))
	for x, px := range row[:w] {
		dst[x*3+0] = byte(px >> 16)
		dst[x*3+1] = byte(px >> 8)
		dst[x*3+2] = byte(px)
	}
}

// captureRawFrameRGB24 unpacks a frame into *buf, which it replaces only if it
// is too small, so that a retry needs no second buffer.
func captureRawFrameRGB24(b Backend, mapping Mapping, frame capturedFrame, palette *[256]uint32, buf *[]byte) (CapturedFrame, bool) {
	if frame.slotIndex < 0 || frame.slotIndex >= CaptureSlotCount || frame.width <= 0 || frame.width > OutWidth || frame.height <= 0 {
		return CapturedFrame{}, false
	}
	base := mapping.CaptureSlots[frame.slotIndex]
	if base == 0 {
		return CapturedFrame{}, false
	}
	// Pre-check sequence and format magic before touching pixel rows.
	if b.ReadTrailerWord(frame.slotIndex, trailerSeqWord) != frame.sequence {
		return CapturedFrame{}, false
	}
	preFmt, ok := CaptureFormatFromMagic(b.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
	if !ok || preFmt != frame.format {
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

	strideWords := CaptureStrideWords(frame.format)
	w, h := frame.width, frame.height
	if len(*buf) < w*h*3 {
		*buf = make([]byte, w*h*3)
	}
	rgb := (*buf)[:w*h*3]

	for y := 0; y < h; y++ {
		rowAddr := uint64(base) + uint64(y)*strideWords*4
		dst := rgb[y*w*3 : (y+1)*w*3]
		switch frame.format {
		case FormatBGR888:
			copy(dst, unsafe.Slice((*byte)(smp.ResolveCpuHdmiPointer(rowAddr)), len(dst)))
			for i := 0; i < len(dst); i += 3 {
				dst[i], dst[i+2] = dst[i+2], dst[i]
			}
		case FormatIndex8:
			packedWords := (w + 3) >> 2
			words := unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(rowAddr)), packedWords)
			for x := 0; x < w; x++ {
				word := words[x>>2]
				idx := byte(word >> ((x & 3) * 8))
				px := pal[idx]
				dst[x*3+0] = byte(px >> 16)
				dst[x*3+1] = byte(px >> 8)
				dst[x*3+2] = byte(px)
			}
		case FormatRGB565:
			packedWords := (w + 1) >> 1
			words := unsafe.Slice((*uint32)(smp.ResolveCpuHdmiPointer(rowAddr)), packedWords)
			for x := 0; x < w; x++ {
				word := words[x>>1]
				v := uint16(word >> ((x & 1) * 16))
				r5 := (v >> 11) & 0x1F
				g6 := (v >> 5) & 0x3F
				b5 := v & 0x1F
				dst[x*3+0] = byte((r5 << 3) | (r5 >> 2))
				dst[x*3+1] = byte((g6 << 2) | (g6 >> 4))
				dst[x*3+2] = byte((b5 << 3) | (b5 >> 2))
			}
		default: // FormatBGRX8888 ("fvc1")
			unpackRowRGB24(dst, rowAddr, w)
		}
	}

	// Post-check sequence and format magic to guarantee a tear-free snapshot.
	if b.ReadTrailerWord(frame.slotIndex, trailerSeqWord) != frame.sequence {
		return CapturedFrame{}, false
	}
	postFmt, ok := CaptureFormatFromMagic(b.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
	if !ok || postFmt != frame.format {
		return CapturedFrame{}, false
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

func captureDisplayFrameRGB24(scaler *Scaler, mapping Mapping, slot uint8, cropped bool, seq uint32) (CapturedFrame, error) {
	if int(slot) >= ScanoutSlotCount || mapping.ScanoutSlots[slot] == 0 {
		return CapturedFrame{}, errors.New("cpuhdmi: display scanout slot unavailable")
	}
	base := mapping.ScanoutSlots[slot]
	var rgb []byte
	if cropped {
		rgb = make([]byte, OutWidth*OutHeight*3)
		for y := 0; y < PictureHeight; y++ {
			rowAddr := uint64(base) + uint64(y)*uint64(PictureWidth)*4
			unpackRowRGB24(rgb[(y*OutWidth+PictureLeft)*3:], rowAddr, PictureWidth)
		}
	} else {
		picture, err := scaler.copyPicture(base, OutWidth)
		if err != nil {
			return CapturedFrame{}, err
		}
		rgb = unpackPictureRGB24(picture)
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

// stackNDSPanelsRGB24 rearranges a 512x192 side-by-side DS capture into a 256x384 stacked frame.
func stackNDSPanelsRGB24(raw CapturedFrame) CapturedFrame {
	const panelRow = NDSWidth * 3
	srcStride := int(raw.Stride)
	if int(raw.Width) != 2*NDSWidth || int(raw.Height) != NDSHeight || len(raw.RGB24) < srcStride*NDSHeight {
		return raw
	}
	stacked := make([]byte, panelRow*2*NDSHeight)
	for y := 0; y < NDSHeight; y++ {
		copy(stacked[y*panelRow:(y+1)*panelRow], raw.RGB24[y*srcStride:y*srcStride+panelRow])
		copy(stacked[(y+NDSHeight)*panelRow:(y+NDSHeight+1)*panelRow], raw.RGB24[y*srcStride+panelRow:y*srcStride+2*panelRow])
	}
	out := raw
	out.Width = NDSWidth
	out.Height = 2 * NDSHeight
	out.Stride = panelRow
	out.RGB24 = stacked
	return out
}
