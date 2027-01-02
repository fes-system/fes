// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"errors"
	"image"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

const (
	crtScanlineDepth   = 135
	crtMinScanlineGain = 120
)

// ComputeAxisSample computes source sample indices and 8-bit blend weights (0..255)
// matching C++ CpuHdmiScaler::EnsureLuts bit-for-bit.
func ComputeAxisSample(o, srcLen, dstLen int, mode ScaleMode) (idx0, idx1, weight uint16) {
	if srcLen <= 1 {
		return 0, 0, 0
	}
	if mode == ScaleNearest {
		s := uint16((o * srcLen) / dstLen)
		return s, s, 0
	}
	maxPos := int64(srcLen-1) * 256
	denom := int64(2 * dstLen)
	num := int64(2*o+1) * int64(srcLen) * 256
	pos := num/denom - 128
	if pos < 0 {
		pos = 0
	}
	if pos > maxPos {
		pos = maxPos
	}
	i0 := uint16(pos >> 8)
	i1 := i0
	if int(i0)+1 < srcLen {
		i1 = i0 + 1
	}
	return i0, i1, uint16(pos & 255)
}

// SourceRowsForBand returns the half-open source row range [syBegin, syEnd)
// required to scale output lines [oyBegin, oyEnd).
func SourceRowsForBand(srcH, dstH int, mode ScaleMode, crt CRTMode, oyBegin, oyEnd int) (syBegin, syEnd int) {
	clampedEnd := oyEnd
	if clampedEnd > dstH {
		clampedEnd = dstH
	}
	if oyBegin >= clampedEnd {
		return 0, 0
	}
	halo := 0
	if crt == CRTFull {
		halo = kernels.CpuHdmiBloomRadiusY
	}
	effBegin := oyBegin - halo
	if effBegin < 0 {
		effBegin = 0
	}
	effEnd := clampedEnd + halo
	if effEnd > dstH {
		effEnd = dstH
	}
	h := srcH
	if h < 1 {
		h = 1
	} else if h > kernels.CpuHdmiMaxSrcHeight {
		h = kernels.CpuHdmiMaxSrcHeight
	}
	firstI0, _, _ := ComputeAxisSample(effBegin, h, dstH, mode)
	lastI0, lastI1, lastW := ComputeAxisSample(effEnd-1, h, dstH, mode)
	lastSrc := lastI0
	if lastW != 0 && lastI0 != lastI1 {
		lastSrc = lastI1
	}
	return int(firstI0), int(lastSrc) + 1
}

// ComputeScanlineGain computes per-output-row CRT scanline brightness gain (120..255).
func ComputeScanlineGain(oy, srcH, dstH int) uint8 {
	if srcH <= 0 || dstH <= 0 {
		return 255
	}
	denom := 2 * dstH
	rem := ((2*oy + 1) * srcH) % denom
	u := (rem*256 + dstH) / denom
	var d int
	if u >= 128 {
		d = u - 128
	} else {
		d = 128 - u
	}
	drop := (d * d * crtScanlineDepth) >> 14
	gain := 255 - drop
	if gain < crtMinScanlineGain {
		gain = crtMinScanlineGain
	}
	return uint8(gain)
}

// Scaler caches axis lookup tables and aligned per-worker scratch buffers
// to dispatch single- and dual-worker NEON CPU-HDMI scaling through kernels.Pool
// (or a leased kernels.SlotSession when [cpu] slot allocation is active).
type Scaler struct {
	pool     Pool
	slotSess SlotSession

	cachedW       int
	cachedH       int
	cachedPicture image.Rectangle
	cachedMode    ScaleMode
	cachedCRT     CRTMode
	cachedCRTH    int
	crtValid      bool

	xIdx0    [PictureWidth]uint16
	xIdx1    [PictureWidth]uint16
	xW       [PictureWidth]uint16
	yIdx0    [PictureHeight]uint16
	yIdx1    [PictureHeight]uint16
	yW       [PictureHeight]uint16
	scanGain [PictureHeight]uint8

	scratchRawA   [kernels.CpuHdmiScratchBytes + 64]byte
	scratchRawB   [kernels.CpuHdmiScratchBytes + 64]byte
	scratchA      uintptr
	scratchB      uintptr
	bgrx          []uint32
	overlayPixels []uint32
	overlayView   OverlayView

	// The workers read these by address, so they may not lie on the stack.
	directBands [2]kernels.CpuHdmiCompositeFullFrameArgs
	copyBands   [2]kernels.CpuHdmiCopyArgs
	picture     []uint32 // copyPicture's and copyWords's buffer
}

// NewScaler constructs a reusable Scaler bound to pool (which may be nil for scalar/local fallback).
func NewScaler(pool Pool) *Scaler {
	s := &Scaler{pool: pool}
	s.scratchA = align64(&s.scratchRawA[0])
	s.scratchB = align64(&s.scratchRawB[0])
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xIdx0[0]), uintptr(len(s.xIdx0))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xIdx1[0]), uintptr(len(s.xIdx1))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xW[0]), uintptr(len(s.xW))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yIdx0[0]), uintptr(len(s.yIdx0))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yIdx1[0]), uintptr(len(s.yIdx1))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yW[0]), uintptr(len(s.yW))*2)
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scanGain[0]), uintptr(len(s.scanGain)))
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scratchRawA[0]), uintptr(len(s.scratchRawA)))
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scratchRawB[0]), uintptr(len(s.scratchRawB)))
	return s
}

// SetSlotSession binds scaler band execution to a leased App Core SlotSession (ADR 0020).
func (s *Scaler) SetSlotSession(sess SlotSession) {
	if s != nil {
		s.slotSess = sess
	}
}

// Close releases host buffer registrations (no-op on bare-metal FesOS).
func (s *Scaler) Close() {
	if s == nil {
		return
	}
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xIdx0[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xIdx1[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.xW[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yIdx0[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yIdx1[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.yW[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scanGain[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scratchRawA[0]))
	kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.scratchRawB[0]))
	if s.overlayPixels != nil {
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.overlayPixels[0]))
	}
	if s.picture != nil {
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&s.picture[0]))
	}
}

func align64(p *byte) uintptr {
	addr := uintptr(unsafe.Pointer(p))
	return (addr + 63) &^ 63
}

// prepareOverlay snapshots each visible generation under the worker's
// overlay lock. The producer may reuse its previous buffer as soon as the
// next SetOverlay returns, even if a stripe is still waiting for capture.
func (s *Scaler) prepareOverlay(v *OverlayView) *OverlayView {
	if v == nil {
		return nil
	}
	if s.overlayPixels == nil {
		s.overlayPixels = make([]uint32, OutWidth*OutHeight)
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&s.overlayPixels[0]), uintptr(len(s.overlayPixels))*4)
	}
	s.overlayView = *v
	s.overlayView.Pixels = uintptr(unsafe.Pointer(&s.overlayPixels[0]))
	s.overlayView.StrideWords = OutWidth
	if v.Pixels == 0 {
		clear(s.overlayPixels)
		s.overlayView.LeftNonEmpty = false
		s.overlayView.RightNonEmpty = false
		s.overlayView.CenterNonEmpty = false
		clear(s.overlayView.RowCenterNonEmpty[:])
	} else if v.StrideWords == 0 || v.StrideWords == OutWidth {
		src := kernels.ResolveCpuHdmiPointer(uint64(v.Pixels))
		copy(s.overlayPixels, unsafe.Slice((*uint32)(src), len(s.overlayPixels)))
	} else {
		for y := range OutHeight {
			src := uint64(v.Pixels) + uint64(y)*uint64(v.StrideWords)*4
			copy(s.overlayPixels[y*OutWidth:], unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(src)), OutWidth))
		}
	}
	// The NEON kernel processes 960 pixels per row. Composite any extra
	// side strips over black so none of its clamped edge padding shows through.
	picture := s.overlayView.picture()
	if picture.Dx() < PictureWidth || picture.Dy() < PictureHeight {
		s.overlayView.CenterNonEmpty = true
		if picture.Dx() < PictureWidth {
			for y := picture.Min.Y; y < picture.Max.Y; y++ {
				row := s.overlayPixels[y*OutWidth:][:OutWidth]
				for x := PictureLeft; x < picture.Min.X; x++ {
					row[x] |= 0xff000000
				}
				for x := picture.Max.X; x < PictureLeft+PictureWidth; x++ {
					row[x] |= 0xff000000
				}
				s.overlayView.RowCenterNonEmpty[y] = 1
			}
		}
		if picture.Min.Y > 0 {
			for y := 0; y < picture.Min.Y; y++ {
				row := s.overlayPixels[y*OutWidth:][:OutWidth]
				for x := PictureLeft; x < PictureLeft+PictureWidth; x++ {
					row[x] |= 0xff000000
				}
				s.overlayView.RowCenterNonEmpty[y] = 1
			}
		}
		if picture.Max.Y < PictureHeight {
			for y := picture.Max.Y; y < PictureHeight; y++ {
				row := s.overlayPixels[y*OutWidth:][:OutWidth]
				for x := PictureLeft; x < PictureLeft+PictureWidth; x++ {
					row[x] |= 0xff000000
				}
				s.overlayView.RowCenterNonEmpty[y] = 1
			}
		}
	}
	return &s.overlayView
}

// EnsureLUTs recomputes cached horizontal, vertical, and scanline LUTs on mode or dimension changes.
func (s *Scaler) EnsureLUTs(srcW, srcH int, mode ScaleMode, crt CRTMode, picture image.Rectangle) {
	if srcW < 1 {
		srcW = 1
	} else if srcW > kernels.CpuHdmiMaxSrcWidth {
		srcW = kernels.CpuHdmiMaxSrcWidth
	}
	if srcH < 1 {
		srcH = 1
	} else if srcH > kernels.CpuHdmiMaxSrcHeight {
		srcH = kernels.CpuHdmiMaxSrcHeight
	}
	layoutChanged := picture != s.cachedPicture
	if layoutChanged || s.cachedW != srcW || s.cachedH != srcH || s.cachedMode != mode {
		s.cachedPicture = picture
		s.cachedW = srcW
		s.cachedH = srcH
		s.cachedMode = mode
		// Extend edge samples into the masked padding and the bottom CRT
		// halo. The kernel's fixed-size LUTs must always hold valid indices.
		for o := 0; o < PictureWidth; o++ {
			x := min(max(o+PictureLeft-picture.Min.X, 0), picture.Dx()-1)
			s.xIdx0[o], s.xIdx1[o], s.xW[o] = ComputeAxisSample(x, srcW, picture.Dx(), mode)
		}
		for o := 0; o < PictureHeight; o++ {
			y := min(o, picture.Dy()-1)
			s.yIdx0[o], s.yIdx1[o], s.yW[o] = ComputeAxisSample(y, srcH, picture.Dy(), mode)
		}
	}
	if layoutChanged || !s.crtValid || s.cachedCRTH != srcH || s.cachedCRT != crt {
		s.crtValid = true
		s.cachedCRTH = srcH
		s.cachedCRT = crt
		if crt == CRTNone {
			return
		}
		for oy := 0; oy < PictureHeight; oy++ {
			s.scanGain[oy] = ComputeScanlineGain(min(oy, picture.Dy()-1), srcH, picture.Dy())
		}
	}
}

func (s *Scaler) buildScaleArgs(
	srcBase uintptr, srcStrideWords uint64, srcW int,
	mode ScaleMode, crt CRTMode, format CaptureFormat, palettePtr uintptr,
	dstBase uintptr, dstStrideWords uint64, dstXOffset uint64,
	oyBegin, oyEnd int, pillarboxes bool,
	overlay *OverlayView, scratch uintptr,
) *kernels.CpuHdmiScaleBandArgs {
	args := &kernels.CpuHdmiScaleBandArgs{
		Src:            uint64(srcBase),
		SrcStrideWords: srcStrideWords,
		SrcW:           uint64(srcW),
		Mode:           uint64(mode),
		CRT:            uint64(crt),
		Format:         uint64(format),
		Palette:        uint64(palettePtr),
		Dst:            uint64(dstBase),
		DstStrideWords: dstStrideWords,
		DstXOffset:     dstXOffset,
		OyBegin:        uint64(oyBegin),
		OyEnd:          uint64(oyEnd),
		XIdx0:          uint64(uintptr(unsafe.Pointer(&s.xIdx0[0]))),
		XIdx1:          uint64(uintptr(unsafe.Pointer(&s.xIdx1[0]))),
		XW:             uint64(uintptr(unsafe.Pointer(&s.xW[0]))),
		YIdx0:          uint64(uintptr(unsafe.Pointer(&s.yIdx0[0]))),
		YIdx1:          uint64(uintptr(unsafe.Pointer(&s.yIdx1[0]))),
		YW:             uint64(uintptr(unsafe.Pointer(&s.yW[0]))),
		ScanGain:       uint64(uintptr(unsafe.Pointer(&s.scanGain[0]))),
		Scratch:        uint64(scratch),
	}
	// The NEON fast paths hardwire a 960-pixel output and skip the X
	// tables. Decoding still needs the actual capture width in either layout.
	if overlay.picture().Dx() == PictureWidth {
		args.FastSrcW = args.SrcW
	}
	if pillarboxes {
		args.DoPillarboxes = 1
	}
	if overlay != nil && overlay.Pixels != 0 {
		args.OverlayPixels = uint64(overlay.Pixels)
		stride := overlay.StrideWords
		if stride == 0 {
			stride = OutWidth
		}
		args.OverlayStrideWords = uint64(stride)
		args.OverlayRowMask = uint64(uintptr(unsafe.Pointer(&overlay.RowCenterNonEmpty[0])))
		var flags uint64 = kernels.CpuHdmiOverlayHasOverlay
		if overlay.LeftNonEmpty {
			flags |= kernels.CpuHdmiOverlayLeftNonEmpty
		}
		if overlay.RightNonEmpty {
			flags |= kernels.CpuHdmiOverlayRightNonEmpty
		}
		args.OverlayFlags = flags
	}
	return args
}

// ScaleBand scales a capture frame band [oyBegin, oyEnd) into dstBase, splitting across two
// Cortex-A76 workers when dual workers are available and height >= 48.
func (s *Scaler) ScaleBand(
	srcBase uintptr, srcStrideWords uint64, srcW, srcH int,
	mode ScaleMode, crt CRTMode, format CaptureFormat, palette *[256]uint32,
	dstBase uintptr, dstStrideWords uint64, dstXOffset uint64,
	oyBegin, oyEnd int, pillarboxes bool,
	overlay *OverlayView,
) error {
	if oyBegin >= oyEnd {
		return nil
	}
	picture := overlay.picture()
	if (picture.Dx() < PictureWidth || picture.Dy() < PictureHeight) && overlay != &s.overlayView {
		overlay = s.prepareOverlay(overlay)
	}
	if picture.Dy() < PictureHeight && oyEnd > picture.Dy() {
		// The keyboard, like the outer pillarboxes, is static until the next
		// overlay generation. Refresh it just once per scanout slot.
		if pillarboxes {
			if err := s.CompositeOverlayOverBlack(overlay, dstBase, dstStrideWords, max(oyBegin, picture.Dy()), oyEnd); err != nil {
				return err
			}
		}
		oyEnd = picture.Dy()
		if oyBegin >= oyEnd {
			return nil
		}
	}
	s.EnsureLUTs(srcW, srcH, mode, crt, picture)
	if format == FormatBGR888 {
		if srcBase == 0 || srcStrideWords != CaptureStrideWordsBGR888 ||
			srcW < 1 || srcW > kernels.CpuHdmiMaxSrcWidth || srcH < 1 || srcH > kernels.CpuHdmiMaxSrcHeight ||
			oyBegin < 0 || oyEnd > PictureHeight {
			return errors.New("CPU HDMI: invalid FV24 band")
		}
		// The SMP and local kernels take one of three word-packed formats.
		// Expand only the rows covered by this band, including its CRT halo.
		first, last := SourceRowsForBand(srcH, picture.Dy(), mode, crt, oyBegin, oyEnd)
		if s.bgrx == nil {
			s.bgrx = make([]uint32, kernels.CpuHdmiMaxSrcWidth*kernels.CpuHdmiMaxSrcHeight)
		}
		// The FPGA writes to Normal Non-Cacheable memory. Fetch a row
		// in bulk before unpacking it. Reading three separate bytes per
		// pixel from the window can outlast the capture slot.
		var row [3 * kernels.CpuHdmiMaxSrcWidth]byte
		for y := first; y < last; y++ {
			addr := uint64(srcBase) + uint64(y)*srcStrideWords*4
			copy(row[:], unsafe.Slice((*byte)(kernels.ResolveCpuHdmiPointer(addr)), srcW*3))
			dst := s.bgrx[y*CaptureStrideWordsBGRX:][:srcW]
			for x := range dst {
				i := 3 * x
				dst[x] = uint32(row[i]) | uint32(row[i+1])<<8 | uint32(row[i+2])<<16
			}
		}
		buf := unsafe.Pointer(&s.bgrx[0])
		kernels.RegisterCpuHdmiHostBuffer(buf, uintptr(len(s.bgrx))*4)
		defer kernels.UnregisterCpuHdmiHostBuffer(buf)
		srcBase, srcStrideWords, format = uintptr(buf), CaptureStrideWordsBGRX, FormatBGRX8888
	}
	var palPtr uintptr
	if format == FormatIndex8 && palette != nil {
		palPtr = uintptr(unsafe.Pointer(&palette[0]))
	}
	var ovPinned unsafe.Pointer
	if overlay != nil && overlay.Pixels != 0 {
		ovPinned = unsafe.Pointer(&overlay.RowCenterNonEmpty[0])
		kernels.RegisterCpuHdmiHostBuffer(ovPinned, uintptr(len(overlay.RowCenterNonEmpty)))
		defer kernels.UnregisterCpuHdmiHostBuffer(ovPinned)
	}
	var palPinned unsafe.Pointer
	if palPtr != 0 {
		palPinned = unsafe.Pointer(&palette[0])
		kernels.RegisterCpuHdmiHostBuffer(palPinned, uintptr(len(palette))*4)
		defer kernels.UnregisterCpuHdmiHostBuffer(palPinned)
	}

	if s.slotSess != nil {
		if !s.slotSess.HasHDMIScanout() {
			return kernels.ErrHDMISlotDisabled
		}
		rows := oyEnd - oyBegin
		if rows >= 48 && s.slotSess.HasHDMIHelper() {
			mid := oyBegin + rows/2
			bandA := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
				dstBase, dstStrideWords, dstXOffset, oyBegin, mid, pillarboxes, overlay, s.scratchA)
			bandB := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
				dstBase, dstStrideWords, dstXOffset, mid, oyEnd, pillarboxes, overlay, s.scratchB)
			return s.slotSess.ScaleCpuHdmiBands(bandA, bandB)
		}
		bandA := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
			dstBase, dstStrideWords, dstXOffset, oyBegin, oyEnd, pillarboxes, overlay, s.scratchA)
		return s.slotSess.ScaleCpuHdmiBands(bandA, nil)
	}

	if s.pool == nil {
		args := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
			dstBase, dstStrideWords, dstXOffset, oyBegin, oyEnd, pillarboxes, overlay, s.scratchA)
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(args), unsafe.Sizeof(*args))
		kernels.ExecuteCpuHdmiScaleBandScalar(args)
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(args))
		return nil
	}

	rows := oyEnd - oyBegin
	if rows >= 48 && len(s.pool.CortexA76Workers()) >= 2 {
		mid := oyBegin + rows/2
		bandA := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
			dstBase, dstStrideWords, dstXOffset, oyBegin, mid, pillarboxes, overlay, s.scratchA)
		bandB := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
			dstBase, dstStrideWords, dstXOffset, mid, oyEnd, pillarboxes, overlay, s.scratchB)
		return s.pool.ScaleCpuHdmiBands(bandA, bandB)
	}
	bandA := s.buildScaleArgs(srcBase, srcStrideWords, srcW, mode, crt, format, palPtr,
		dstBase, dstStrideWords, dstXOffset, oyBegin, oyEnd, pillarboxes, overlay, s.scratchA)
	return s.pool.ScaleCpuHdmiBands(bandA, nil)
}

// CompositeOverlayOverBlack renders overlay over solid opaque black in dstBase across [oyBegin, oyEnd).
func (s *Scaler) CompositeOverlayOverBlack(overlay *OverlayView, dstBase uintptr, dstStrideWords uint64, oyBegin, oyEnd int) error {
	if oyBegin >= oyEnd {
		return nil
	}
	args := &kernels.CpuHdmiCompositeBandArgs{
		Dst:            uint64(dstBase),
		DstStrideWords: dstStrideWords,
		DstXOffset:     PictureLeft,
		OyBegin:        uint64(oyBegin),
		OyEnd:          uint64(oyEnd),
		Flags:          kernels.CpuHdmiCompositeDoPillarboxes | kernels.CpuHdmiCompositeOverBlack,
	}
	if overlay != nil && overlay.Pixels != 0 {
		args.Overlay = uint64(overlay.Pixels)
		stride := overlay.StrideWords
		if stride == 0 {
			stride = OutWidth
		}
		args.OverlayStrideWords = uint64(stride)
		args.RowMask = uint64(uintptr(unsafe.Pointer(&overlay.RowCenterNonEmpty[0])))
		if overlay.LeftNonEmpty {
			args.Flags |= kernels.CpuHdmiCompositeLeftNonEmpty
		}
		if overlay.RightNonEmpty {
			args.Flags |= kernels.CpuHdmiCompositeRightNonEmpty
		}
		rowMaskPtr := unsafe.Pointer(&overlay.RowCenterNonEmpty[0])
		kernels.RegisterCpuHdmiHostBuffer(rowMaskPtr, uintptr(len(overlay.RowCenterNonEmpty)))
		defer kernels.UnregisterCpuHdmiHostBuffer(rowMaskPtr)
	}
	if s.slotSess != nil {
		return s.slotSess.CompositeOverlayBand(args)
	}
	if s.pool == nil {
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(args), unsafe.Sizeof(*args))
		kernels.ExecuteCpuHdmiCompositeBandScalar(args)
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(args))
		return nil
	}
	return s.pool.CompositeOverlayBand(args)
}

// FillCroppedBlack clears a packed 960x720 crop-mode scanout slot to opaque black.
func (s *Scaler) FillCroppedBlack(dstBase uintptr) error {
	args := &kernels.CpuHdmiCompositeBandArgs{
		Dst:     uint64(dstBase),
		OyBegin: 0,
		OyEnd:   PictureHeight,
		Flags:   kernels.CpuHdmiCompositeFillCroppedBlk,
	}
	if s.slotSess != nil {
		return s.slotSess.CompositeOverlayBand(args)
	}
	if s.pool == nil {
		kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(args), unsafe.Sizeof(*args))
		kernels.ExecuteCpuHdmiCompositeBandScalar(args)
		kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(args))
		return nil
	}
	return s.pool.CompositeOverlayBand(args)
}
