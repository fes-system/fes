// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"errors"
	"runtime"
	"unsafe"
)

const (
	CpuHdmiMaxSrcWidth    = 800
	CpuHdmiMaxSrcHeight   = 600
	CpuHdmiOutWidth       = 1280
	CpuHdmiOutHeight      = 720
	CpuHdmiPictureLeft    = 160
	CpuHdmiPictureWidth   = 960
	CpuHdmiPictureHeight  = 720
	CpuHdmiBloomWidth     = CpuHdmiPictureWidth / 4
	CpuHdmiBloomRingRows  = 9
	CpuHdmiBloomRadiusY   = 4
	CpuHdmiMaskedRingRows = CpuHdmiBloomRadiusY + 1

	CpuHdmiScaleNearest  uint64 = 0
	CpuHdmiScaleBilinear uint64 = 1

	CpuHdmiCrtNone       uint64 = 0
	CpuHdmiCrtScanlines  uint64 = 1
	CpuHdmiCrtGrille     uint64 = 2
	CpuHdmiCrtShadowMask uint64 = 3
	CpuHdmiCrtFull       uint64 = 4

	CpuHdmiFormatBGRX8888 uint64 = 0
	CpuHdmiFormatRGB565   uint64 = 1
	CpuHdmiFormatIndex8   uint64 = 2

	CpuHdmiCompositeDoPillarboxes  uint64 = 1 << 0
	CpuHdmiCompositeLeftNonEmpty   uint64 = 1 << 1
	CpuHdmiCompositeRightNonEmpty  uint64 = 1 << 2
	CpuHdmiCompositeOverBlack      uint64 = 1 << 3
	CpuHdmiCompositeFillCroppedBlk uint64 = 1 << 4

	CpuHdmiOverlayHasOverlay    uint64 = 1 << 0
	CpuHdmiOverlayLeftNonEmpty  uint64 = 1 << 1
	CpuHdmiOverlayRightNonEmpty uint64 = 1 << 2

	CpuHdmiFullFrameLeftNonEmpty  uint64 = 1 << 0
	CpuHdmiFullFrameRightNonEmpty uint64 = 1 << 1
	CpuHdmiFullFrameCropped960    uint64 = 1 << 2

	CpuHdmiScratchBytes = 64 << 10

	cpuHdmiOpaqueAlphaMask uint32 = 0xFF000000
	cpuHdmiBloomThreshold  uint32 = 152
	cpuHdmiBloomStrength   uint32 = 96

	// 64-byte aligned scratch offsets within a CpuHdmiScratchBytes buffer.
	scratchCompactRowOff  = 0x0000 // [400]uint32 (1600B)
	scratchSrcRowOff      = 0x0680 // [800]uint32 (3200B)
	scratchHRow0Off       = 0x1300 // [960]uint32 (3840B)
	scratchHRow1Off       = 0x2200 // [960]uint32 (3840B)
	scratchMaskedRingOff  = 0x3100 // [5][960]uint32 (19200B)
	scratchBloomBrightOff = 0x7c00 // [4 + 240 + 4]uint32 (992B)
	scratchBloomHRingOff  = 0x8000 // [9][240]uint32 (8640B)
	scratchOutRowOff      = 0xa1c0 // [960]uint32 (3840B)
)

// CpuHdmiOverlayConvertArgs holds flat pointer-free arguments for
// KernelCpuHdmiOverlayConvert. Struct offsets are fixed by kernels_cpuhdmi_tamago.s:
//
//	0x00 Src        0x20 RowMaskOut
//	0x08 Dst        0x28 SummaryOut ([4]uint32: left, right, center, reserved)
//	0x10 SrcStride  0x30 Width
//	0x18 DstStride  0x38 Height
type CpuHdmiOverlayConvertArgs struct {
	Src        uint64
	Dst        uint64
	SrcStride  uint64
	DstStride  uint64
	RowMaskOut uint64
	SummaryOut uint64
	Width      uint64
	Height     uint64
}

// CpuHdmiCompositeBandArgs holds flat pointer-free arguments for
// KernelCpuHdmiCompositeBand. Struct offsets are fixed by kernels_cpuhdmi_tamago.s:
//
//	0x00 Game               0x30 DstStrideWords
//	0x08 Overlay            0x38 DstXOffset
//	0x10 Dst                0x40 OyBegin
//	0x18 RowMask            0x48 OyEnd
//	0x20 GameStrideWords    0x50 Flags
//	0x28 OverlayStrideWords
type CpuHdmiCompositeBandArgs struct {
	Game               uint64
	Overlay            uint64
	Dst                uint64
	RowMask            uint64
	GameStrideWords    uint64
	OverlayStrideWords uint64
	DstStrideWords     uint64
	DstXOffset         uint64
	OyBegin            uint64
	OyEnd              uint64
	Flags              uint64
}

// CpuHdmiScaleBandArgs holds flat pointer-free arguments for
// KernelCpuHdmiScaleBand. Struct offsets are fixed by kernels_cpuhdmi_tamago.s:
//
//	0x00 Src                0x68 DoPillarboxes
//	0x08 SrcStrideWords     0x70 OverlayPixels
//	0x10 SrcW               0x78 OverlayStrideWords
//	0x18 FastSrcW           0x80 OverlayRowMask
//	0x20 Mode               0x88 OverlayFlags
//	0x28 CRT                0x90 XIdx0
//	0x30 Format             0x98 XIdx1
//	0x38 Palette            0xa0 XW
//	0x40 Dst                0xa8 YIdx0
//	0x48 DstStrideWords     0xb0 YIdx1
//	0x50 DstXOffset         0xb8 YW
//	0x58 OyBegin            0xc0 ScanGain
//	0x60 OyEnd              0xc8 Scratch
type CpuHdmiScaleBandArgs struct {
	Src                uint64
	SrcStrideWords     uint64
	SrcW               uint64
	FastSrcW           uint64 // SrcW for fixed 960-wide NEON scalers, zero to sample XIdx0/XIdx1/XW
	Mode               uint64
	CRT                uint64
	Format             uint64
	Palette            uint64
	Dst                uint64
	DstStrideWords     uint64
	DstXOffset         uint64
	OyBegin            uint64
	OyEnd              uint64
	DoPillarboxes      uint64
	OverlayPixels      uint64
	OverlayStrideWords uint64
	OverlayRowMask     uint64
	OverlayFlags       uint64
	XIdx0              uint64
	XIdx1              uint64
	XW                 uint64
	YIdx0              uint64
	YIdx1              uint64
	YW                 uint64
	ScanGain           uint64
	Scratch            uint64
}

// KernelCpuHdmiOverlayConvert returns a Kernel taking arg0 = uintptr(&CpuHdmiOverlayConvertArgs).
func KernelCpuHdmiOverlayConvert() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_overlay_convert",
		Entry:    cpuHdmiOverlayConvertEntry(),
		HostFunc: hostCpuHdmiOverlayConvert,
	}
}

// KernelCpuHdmiCompositeBand returns a Kernel taking arg0 = uintptr(&CpuHdmiCompositeBandArgs).
func KernelCpuHdmiCompositeBand() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_composite_band",
		Entry:    cpuHdmiCompositeBandEntry(),
		HostFunc: hostCpuHdmiCompositeBand,
	}
}

// CpuHdmiCompositeFullFrameArgs holds flat pointer-free arguments for
// KernelCpuHdmiCompositeFullFrame. Struct offsets are fixed by kernels_cpuhdmi_tamago.s:
//
//	0x00 Src                0x28 DstStrideWords
//	0x08 Overlay            0x30 RowMask
//	0x10 Dst                0x38 Flags
//	0x18 SrcStrideWords     0x40 Height
//	0x20 OverlayStrideWords
type CpuHdmiCompositeFullFrameArgs struct {
	Src                uint64
	Overlay            uint64
	Dst                uint64
	SrcStrideWords     uint64
	OverlayStrideWords uint64
	DstStrideWords     uint64
	RowMask            uint64
	Flags              uint64
	Height             uint64
}

// KernelCpuHdmiCompositeFullFrame returns a Kernel taking arg0 = uintptr(&CpuHdmiCompositeFullFrameArgs).
func KernelCpuHdmiCompositeFullFrame() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_composite_full_frame",
		Entry:    cpuHdmiCompositeFullFrameEntry(),
		HostFunc: hostCpuHdmiCompositeFullFrame,
	}
}

// CpuHdmiCopyArgs holds KernelCpuHdmiCopy's arguments. Its offsets are fixed by
// kernels_cpuhdmi_tamago.s: 0x00 Dst, 0x08 Src, 0x10 Words.
type CpuHdmiCopyArgs struct {
	Dst   uint64
	Src   uint64
	Words uint64
}

// KernelCpuHdmiCopy returns a Kernel that copies words as they are, taking
// arg0 = uintptr(&CpuHdmiCopyArgs).
func KernelCpuHdmiCopy() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_copy",
		Entry:    cpuHdmiCopyEntry(),
		HostFunc: hostCpuHdmiCopy,
	}
}

// KernelCpuHdmiScaleBand returns a Kernel taking arg0 = uintptr(&CpuHdmiScaleBandArgs).
func KernelCpuHdmiScaleBand() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_scale_band",
		Entry:    cpuHdmiScaleBandEntry(),
		HostFunc: hostCpuHdmiScaleBand,
	}
}

// ConvertRGBAToPremultARGB converts a 1280x720 packed RGBA8888 framebuffer into
// little-endian premultiplied ARGB8888 (0xAARRGGBB) at dstBase while analyzing
// non-zero pillarbox/center regions on an online worker CPU (Cortex-A76 preferred).
func (p *Pool) ConvertRGBAToPremultARGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, rowMask *[CpuHdmiOutHeight]uint8) (leftNonEmpty, rightNonEmpty, centerNonEmpty bool, err error) {
	if p == nil {
		return false, false, false, ErrPoolClosed
	}
	if srcBase == 0 || dstBase == 0 || rowMask == nil || srcStride < CpuHdmiOutWidth*4 || dstStride < CpuHdmiOutWidth*4 {
		return false, false, false, errors.New("smp: invalid CPU HDMI overlay conversion geometry")
	}
	var summary [4]uint32
	p.mu.Lock()
	defer p.mu.Unlock()
	p.overlayConvArgs = CpuHdmiOverlayConvertArgs{
		Src:        uint64(srcBase),
		Dst:        uint64(dstBase),
		SrcStride:  uint64(srcStride),
		DstStride:  uint64(dstStride),
		RowMaskOut: uint64(uintptr(unsafe.Pointer(&rowMask[0]))),
		SummaryOut: uint64(uintptr(unsafe.Pointer(&summary[0]))),
		Width:      CpuHdmiOutWidth,
		Height:     CpuHdmiOutHeight,
	}
	registerCpuHdmiHostValue(unsafe.Pointer(&p.overlayConvArgs), unsafe.Sizeof(p.overlayConvArgs))
	registerCpuHdmiHostValue(unsafe.Pointer(&summary[0]), unsafe.Sizeof(summary))
	registerCpuHdmiHostValue(unsafe.Pointer(&rowMask[0]), uintptr(len(rowMask)))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&summary[0]))
	defer UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&rowMask[0]))
	err = p.runSingleWorkerLocked(KernelCpuHdmiOverlayConvert(), uint64(uintptr(unsafe.Pointer(&p.overlayConvArgs))))
	runtime.KeepAlive(p)
	runtime.KeepAlive(rowMask)
	runtime.KeepAlive(&summary)
	return summary[0] != 0, summary[1] != 0, summary[2] != 0, err
}

// CompositeOverlayBand composites an ARGB8888 overlay band (or clears over black)
// using Cortex-A76 worker CPUs when available, falling back cleanly to CPU 0.
func (p *Pool) CompositeOverlayBand(args *CpuHdmiCompositeBandArgs) error {
	if p == nil {
		return ErrPoolClosed
	}
	if args == nil || args.OyBegin >= args.OyEnd {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	w0, w1 := p.pickWorkerPairLocked()
	rows := args.OyEnd - args.OyBegin
	if w0 >= 0 && w1 >= 0 && rows >= 48 {
		mid := args.OyBegin + rows/2
		p.compositeArgs = *args
		p.compositeArgs.OyEnd = mid
		p.compositeArgsB = *args
		p.compositeArgsB.OyBegin = mid
		registerCpuHdmiHostValue(unsafe.Pointer(&p.compositeArgs), unsafe.Sizeof(p.compositeArgs))
		registerCpuHdmiHostValue(unsafe.Pointer(&p.compositeArgsB), unsafe.Sizeof(p.compositeArgsB))
		if err := p.Dispatch(w0, KernelCpuHdmiCompositeBand(), uint64(uintptr(unsafe.Pointer(&p.compositeArgs))), 0, 0, 0); err != nil {
			return err
		}
		if err := p.Dispatch(w1, KernelCpuHdmiCompositeBand(), uint64(uintptr(unsafe.Pointer(&p.compositeArgsB))), 0, 0, 0); err != nil {
			_, _ = p.Wait(w0)
			return err
		}
		_, err0 := p.Wait(w0)
		_, err1 := p.Wait(w1)
		runtime.KeepAlive(p)
		if err0 != nil {
			return err0
		}
		return err1
	}
	p.compositeArgs = *args
	registerCpuHdmiHostValue(unsafe.Pointer(&p.compositeArgs), unsafe.Sizeof(p.compositeArgs))
	err := p.runSingleWorkerLocked(KernelCpuHdmiCompositeBand(), uint64(uintptr(unsafe.Pointer(&p.compositeArgs))))
	runtime.KeepAlive(p)
	return err
}

// ScaleCpuHdmiBands executes bandA (and optionally bandB concurrently across two
// online workers, preferring Cortex-A76) using KernelCpuHdmiScaleBand.
func (p *Pool) ScaleCpuHdmiBands(bandA, bandB *CpuHdmiScaleBandArgs) error {
	return p.runCpuHdmiBands(KernelCpuHdmiScaleBand(), unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

// CompositeFullFrameBands is ScaleCpuHdmiBands for KernelCpuHdmiCompositeFullFrame:
// each band is a full-width part of the picture.
func (p *Pool) CompositeFullFrameBands(bandA, bandB *CpuHdmiCompositeFullFrameArgs) error {
	return p.runCpuHdmiBands(KernelCpuHdmiCompositeFullFrame(), unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

// CopyCpuHdmiBands is ScaleCpuHdmiBands for KernelCpuHdmiCopy.
func (p *Pool) CopyCpuHdmiBands(bandA, bandB *CpuHdmiCopyArgs) error {
	return p.runCpuHdmiBands(KernelCpuHdmiCopy(), unsafe.Pointer(bandA), unsafe.Pointer(bandB), unsafe.Sizeof(*bandA))
}

func (p *Pool) runCpuHdmiBands(k Kernel, bandA, bandB unsafe.Pointer, argBytes uintptr) error {
	if p == nil {
		return ErrPoolClosed
	}
	if bandA == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	registerCpuHdmiHostValue(bandA, argBytes)
	defer UnregisterCpuHdmiHostBuffer(bandA)
	if bandB != nil {
		registerCpuHdmiHostValue(bandB, argBytes)
		defer UnregisterCpuHdmiHostBuffer(bandB)
	}
	w0, w1 := p.pickWorkerPairLocked()
	if bandB != nil && w0 >= 0 && w1 >= 0 {
		if err := p.Dispatch(w0, k, uint64(uintptr(bandA)), 0, 0, 0); err != nil {
			return err
		}
		if err := p.Dispatch(w1, k, uint64(uintptr(bandB)), 0, 0, 0); err != nil {
			_, _ = p.Wait(w0)
			return err
		}
		_, err0 := p.Wait(w0)
		_, err1 := p.Wait(w1)
		runtime.KeepAlive(bandA)
		runtime.KeepAlive(bandB)
		if err0 != nil {
			return err0
		}
		return err1
	}
	if w0 >= 0 {
		if err := p.Dispatch(w0, k, uint64(uintptr(bandA)), 0, 0, 0); err != nil {
			return err
		}
		if _, err := p.Wait(w0); err != nil {
			return err
		}
		if bandB != nil {
			if err := p.Dispatch(w0, k, uint64(uintptr(bandB)), 0, 0, 0); err != nil {
				return err
			}
			_, err := p.Wait(w0)
			runtime.KeepAlive(bandB)
			return err
		}
		runtime.KeepAlive(bandA)
		return nil
	}
	p.backend.ExecLocal(k, uint64(uintptr(bandA)), 0, 0, 0)
	if bandB != nil {
		p.backend.ExecLocal(k, uint64(uintptr(bandB)), 0, 0, 0)
	}
	p.backend.WindowWriteFence()
	runtime.KeepAlive(bandA)
	runtime.KeepAlive(bandB)
	return nil
}

// Scalar reference executors below run both in host tests and in on-chip
// SelfTestOnHardware comparisons against Cortex-A76 NEON assembly kernels.

func hostCpuHdmiOverlayConvert(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiOverlayConvertScalar((*CpuHdmiOverlayConvertArgs)(resolveHostPtr(arg0)))
}

func hostCpuHdmiCompositeBand(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiCompositeBandScalar((*CpuHdmiCompositeBandArgs)(resolveHostPtr(arg0)))
}

func hostCpuHdmiCompositeFullFrame(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiCompositeFullFrameScalar((*CpuHdmiCompositeFullFrameArgs)(resolveHostPtr(arg0)))
}

func hostCpuHdmiCopy(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiCopyScalar((*CpuHdmiCopyArgs)(resolveHostPtr(arg0)))
}

// ExecuteCpuHdmiCopyScalar is the Go reference for KernelCpuHdmiCopy.
func ExecuteCpuHdmiCopyScalar(a *CpuHdmiCopyArgs) uint64 {
	if a == nil || a.Dst == 0 || a.Src == 0 || a.Words == 0 {
		return 0
	}
	n := int(a.Words)
	return uint64(copy(unsafe.Slice((*uint32)(resolveHostPtr(a.Dst)), n), unsafe.Slice((*uint32)(resolveHostPtr(a.Src)), n)))
}

// ExecuteCpuHdmiCompositeFullFrameScalar is the bit-exact Go reference for
// KernelCpuHdmiCompositeFullFrame, compositing a full 1280x720 (or centered 960x720)
// guest frame with a premultiplied ARGB8888 OverlayView into Dst.
func ExecuteCpuHdmiCompositeFullFrameScalar(a *CpuHdmiCompositeFullFrameArgs) uint64 {
	if a == nil || a.Src == 0 || a.Dst == 0 || a.Height == 0 {
		return 0
	}
	h := int(a.Height)
	if h > CpuHdmiOutHeight {
		h = CpuHdmiOutHeight
	}
	cropped := a.Flags&CpuHdmiFullFrameCropped960 != 0
	leftNonEmpty := a.Flags&CpuHdmiFullFrameLeftNonEmpty != 0
	rightNonEmpty := a.Flags&CpuHdmiFullFrameRightNonEmpty != 0
	var rowMask []byte
	if a.RowMask != 0 {
		rowMask = unsafe.Slice((*byte)(resolveHostPtr(a.RowMask)), h)
	}
	const rightStart = CpuHdmiPictureLeft + CpuHdmiPictureWidth
	for oy := 0; oy < h; oy++ {
		dstRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(oy)*a.DstStrideWords*4)), CpuHdmiOutWidth)
		srcWidth := CpuHdmiOutWidth
		if cropped {
			srcWidth = CpuHdmiPictureWidth
		}
		srcRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Src+uint64(oy)*a.SrcStrideWords*4)), srcWidth)
		var ovRow []uint32
		if a.Overlay != 0 {
			ovRow = unsafe.Slice((*uint32)(resolveHostPtr(a.Overlay+uint64(oy)*a.OverlayStrideWords*4)), CpuHdmiOutWidth)
		}
		centerOn := ovRow != nil && (rowMask == nil || rowMask[oy] != 0)
		// Left pillarbox [0..160)
		if ovRow != nil && leftNonEmpty {
			if cropped {
				for x := 0; x < CpuHdmiPictureLeft; x++ {
					dstRow[x] = ovRow[x] | cpuHdmiOpaqueAlphaMask
				}
			} else {
				for x := 0; x < CpuHdmiPictureLeft; x++ {
					dstRow[x] = compositeOverlayPixelScalar(srcRow[x], ovRow[x])
				}
			}
		} else if cropped {
			for x := 0; x < CpuHdmiPictureLeft; x++ {
				dstRow[x] = cpuHdmiOpaqueAlphaMask
			}
		} else {
			for x := 0; x < CpuHdmiPictureLeft; x++ {
				dstRow[x] = srcRow[x] | cpuHdmiOpaqueAlphaMask
			}
		}
		// Center picture [160..1120)
		srcCenterOff := CpuHdmiPictureLeft
		if cropped {
			srcCenterOff = 0
		}
		if centerOn {
			for x := 0; x < CpuHdmiPictureWidth; x++ {
				dstRow[CpuHdmiPictureLeft+x] = compositeOverlayPixelScalar(srcRow[srcCenterOff+x], ovRow[CpuHdmiPictureLeft+x])
			}
		} else {
			for x := 0; x < CpuHdmiPictureWidth; x++ {
				dstRow[CpuHdmiPictureLeft+x] = srcRow[srcCenterOff+x] | cpuHdmiOpaqueAlphaMask
			}
		}
		// Right pillarbox [1120..1280)
		if ovRow != nil && rightNonEmpty {
			if cropped {
				for x := rightStart; x < CpuHdmiOutWidth; x++ {
					dstRow[x] = ovRow[x] | cpuHdmiOpaqueAlphaMask
				}
			} else {
				for x := rightStart; x < CpuHdmiOutWidth; x++ {
					dstRow[x] = compositeOverlayPixelScalar(srcRow[x], ovRow[x])
				}
			}
		} else if cropped {
			for x := rightStart; x < CpuHdmiOutWidth; x++ {
				dstRow[x] = cpuHdmiOpaqueAlphaMask
			}
		} else {
			for x := rightStart; x < CpuHdmiOutWidth; x++ {
				dstRow[x] = srcRow[x] | cpuHdmiOpaqueAlphaMask
			}
		}
	}
	return uint64(h)
}

func hostCpuHdmiScaleBand(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiScaleBandScalar((*CpuHdmiScaleBandArgs)(resolveHostPtr(arg0)))
}

// ExecuteCpuHdmiOverlayConvertScalar is the bit-exact Go reference for KernelCpuHdmiOverlayConvert.
func ExecuteCpuHdmiOverlayConvertScalar(a *CpuHdmiOverlayConvertArgs) uint64 {
	if a == nil || a.Src == 0 || a.Dst == 0 || a.Width == 0 || a.Height == 0 {
		return 0
	}
	const rightStart = CpuHdmiPictureLeft + CpuHdmiPictureWidth
	w := int(a.Width)
	h := int(a.Height)
	var rowMask []byte
	if a.RowMaskOut != 0 {
		rowMask = unsafe.Slice((*byte)(resolveHostPtr(a.RowMaskOut)), h)
	}
	var leftNonZero, rightNonZero, centerNonZero uint32
	for y := 0; y < h; y++ {
		srcRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Src+uint64(y)*a.SrcStride)), w)
		dstRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(y)*a.DstStride)), w)
		var rowCenterNonZero uint32
		for x := 0; x < w; x++ {
			v := srcRow[x]
			r := v & 0xFF
			g := (v >> 8) & 0xFF
			b := (v >> 16) & 0xFF
			al := (v >> 24) & 0xFF
			argb := (al << 24) | (r << 16) | (g << 8) | b
			dstRow[x] = argb
			if argb != 0 {
				if x < CpuHdmiPictureLeft {
					leftNonZero = 1
				} else if x < rightStart {
					rowCenterNonZero = 1
				} else {
					rightNonZero = 1
				}
			}
		}
		if rowMask != nil {
			if rowCenterNonZero != 0 {
				rowMask[y] = 1
				centerNonZero = 1
			} else {
				rowMask[y] = 0
			}
		}
	}
	if a.SummaryOut != 0 {
		sum := unsafe.Slice((*uint32)(resolveHostPtr(a.SummaryOut)), 4)
		sum[0] = leftNonZero
		sum[1] = rightNonZero
		sum[2] = centerNonZero
		sum[3] = 0
	}
	return a.Height
}

func writePillarboxesRowScalar(dstRow []uint32, oy int, ovPixels uintptr, ovStrideWords uint64, leftNonEmpty, rightNonEmpty bool) {
	if ovPixels == 0 || (!leftNonEmpty && !rightNonEmpty) {
		for x := 0; x < CpuHdmiPictureLeft; x++ {
			dstRow[x] = cpuHdmiOpaqueAlphaMask
		}
		for x := CpuHdmiPictureLeft + CpuHdmiPictureWidth; x < CpuHdmiOutWidth; x++ {
			dstRow[x] = cpuHdmiOpaqueAlphaMask
		}
		return
	}
	ovRow := unsafe.Slice((*uint32)(resolveHostPtr(uint64(ovPixels)+uint64(oy)*ovStrideWords*4)), CpuHdmiOutWidth)
	if leftNonEmpty {
		for x := 0; x < CpuHdmiPictureLeft; x++ {
			dstRow[x] = ovRow[x] | cpuHdmiOpaqueAlphaMask
		}
	} else {
		for x := 0; x < CpuHdmiPictureLeft; x++ {
			dstRow[x] = cpuHdmiOpaqueAlphaMask
		}
	}
	const rightStart = CpuHdmiPictureLeft + CpuHdmiPictureWidth
	if rightNonEmpty {
		for x := rightStart; x < CpuHdmiOutWidth; x++ {
			dstRow[x] = ovRow[x] | cpuHdmiOpaqueAlphaMask
		}
	} else {
		for x := rightStart; x < CpuHdmiOutWidth; x++ {
			dstRow[x] = cpuHdmiOpaqueAlphaMask
		}
	}
}

func compositeOverlayPixelScalar(gamePx, ovPx uint32) uint32 {
	if ovPx == 0 {
		return gamePx | cpuHdmiOpaqueAlphaMask
	}
	a := (ovPx >> 24) & 0xFF
	mw := 256 - a - (a >> 7)
	c0 := (ovPx & 0xFF) + (((gamePx & 0xFF) * mw) >> 8)
	if c0 > 255 {
		c0 = 255
	}
	c1 := ((ovPx >> 8) & 0xFF) + ((((gamePx >> 8) & 0xFF) * mw) >> 8)
	if c1 > 255 {
		c1 = 255
	}
	c2 := ((ovPx >> 16) & 0xFF) + ((((gamePx >> 16) & 0xFF) * mw) >> 8)
	if c2 > 255 {
		c2 = 255
	}
	return cpuHdmiOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0
}

// ExecuteCpuHdmiCompositeBandScalar is the bit-exact Go reference for KernelCpuHdmiCompositeBand.
func ExecuteCpuHdmiCompositeBandScalar(a *CpuHdmiCompositeBandArgs) uint64 {
	if a == nil || a.Dst == 0 || a.OyBegin >= a.OyEnd {
		return 0
	}
	oyEnd := int(a.OyEnd)
	if oyEnd > CpuHdmiPictureHeight {
		oyEnd = CpuHdmiPictureHeight
	}
	oyBegin := int(a.OyBegin)
	if oyBegin >= oyEnd {
		return 0
	}

	if a.Flags&CpuHdmiCompositeFillCroppedBlk != 0 {
		count := CpuHdmiPictureWidth * (oyEnd - oyBegin)
		dst := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(oyBegin)*CpuHdmiPictureWidth*4)), count)
		for i := range dst {
			dst[i] = cpuHdmiOpaqueAlphaMask
		}
		return uint64(oyEnd - oyBegin)
	}

	doPillarboxes := (a.Flags&CpuHdmiCompositeDoPillarboxes != 0) && a.DstXOffset != 0
	leftNonEmpty := a.Flags&CpuHdmiCompositeLeftNonEmpty != 0
	rightNonEmpty := a.Flags&CpuHdmiCompositeRightNonEmpty != 0
	overBlack := a.Flags&CpuHdmiCompositeOverBlack != 0
	var rowMask []byte
	if a.RowMask != 0 {
		rowMask = unsafe.Slice((*byte)(resolveHostPtr(a.RowMask)), CpuHdmiOutHeight)
	}

	for oy := oyBegin; oy < oyEnd; oy++ {
		dstRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(oy)*a.DstStrideWords*4)), CpuHdmiOutWidth)
		if doPillarboxes {
			writePillarboxesRowScalar(dstRow, oy, uintptr(a.Overlay), a.OverlayStrideWords, leftNonEmpty, rightNonEmpty)
		}
		centerOn := a.Overlay != 0 && rowMask != nil && rowMask[oy] != 0
		dstActive := dstRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
		if overBlack {
			if centerOn {
				ovRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Overlay+uint64(oy)*a.OverlayStrideWords*4)), CpuHdmiOutWidth)
				for x := 0; x < CpuHdmiPictureWidth; x++ {
					dstActive[x] = ovRow[CpuHdmiPictureLeft+x] | cpuHdmiOpaqueAlphaMask
				}
			} else {
				for x := 0; x < CpuHdmiPictureWidth; x++ {
					dstActive[x] = cpuHdmiOpaqueAlphaMask
				}
			}
			continue
		}
		gameRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Game+uint64(oy)*a.GameStrideWords*4)), CpuHdmiOutWidth)
		gameActive := gameRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
		if centerOn {
			ovRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Overlay+uint64(oy)*a.OverlayStrideWords*4)), CpuHdmiOutWidth)
			for x := 0; x < CpuHdmiPictureWidth; x++ {
				dstActive[x] = compositeOverlayPixelScalar(gameActive[x], ovRow[CpuHdmiPictureLeft+x])
			}
		} else {
			for x := 0; x < CpuHdmiPictureWidth; x++ {
				dstActive[x] = gameActive[x] | cpuHdmiOpaqueAlphaMask
			}
		}
	}
	return uint64(oyEnd - oyBegin)
}

func blendPixelsScalar(a, b uint32, w uint16) uint32 {
	if w == 0 {
		return a | cpuHdmiOpaqueAlphaMask
	}
	ww := uint32(w)
	invW := 256 - ww
	c0 := (((a & 0xFF) * invW) + ((b & 0xFF) * ww) + 128) >> 8
	c1 := ((((a >> 8) & 0xFF) * invW) + (((b >> 8) & 0xFF) * ww) + 128) >> 8
	c2 := ((((a >> 16) & 0xFF) * invW) + (((b >> 16) & 0xFF) * ww) + 128) >> 8
	return cpuHdmiOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0
}

func packRGBGainScalar(r, g, b uint8) uint32 {
	return cpuHdmiOpaqueAlphaMask | (uint32(r) << 16) | (uint32(g) << 8) | uint32(b)
}

func scalePixelBytesScalar(px, gainWord uint32) uint32 {
	c0 := ((px & 0xFF) * ((gainWord & 0xFF) + 1)) >> 8
	c1 := (((px >> 8) & 0xFF) * (((gainWord >> 8) & 0xFF) + 1)) >> 8
	c2 := (((px >> 16) & 0xFF) * (((gainWord >> 16) & 0xFF) + 1)) >> 8
	return cpuHdmiOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0
}

func addPixelSaturatingScalar(a, b uint32) uint32 {
	c0 := (a & 0xFF) + (b & 0xFF)
	if c0 > 255 {
		c0 = 255
	}
	c1 := ((a >> 8) & 0xFF) + ((b >> 8) & 0xFF)
	if c1 > 255 {
		c1 = 255
	}
	c2 := ((a >> 16) & 0xFF) + ((b >> 16) & 0xFF)
	if c2 > 255 {
		c2 = 255
	}
	return cpuHdmiOpaqueAlphaMask | (c2 << 16) | (c1 << 8) | c0
}

var grilleTriad = [3]uint32{
	cpuHdmiOpaqueAlphaMask | (255 << 16) | (196 << 8) | 196,
	cpuHdmiOpaqueAlphaMask | (196 << 16) | (255 << 8) | 196,
	cpuHdmiOpaqueAlphaMask | (196 << 16) | (196 << 8) | 255,
}

var shadowEvenTriad = [3]uint32{
	cpuHdmiOpaqueAlphaMask | (255 << 16) | (192 << 8) | 192,
	cpuHdmiOpaqueAlphaMask | (192 << 16) | (255 << 8) | 192,
	cpuHdmiOpaqueAlphaMask | (192 << 16) | (192 << 8) | 255,
}

var shadowOddTriad = [3]uint32{
	cpuHdmiOpaqueAlphaMask | (240 << 16) | (180 << 8) | 180,
	cpuHdmiOpaqueAlphaMask | (180 << 16) | (240 << 8) | 180,
	cpuHdmiOpaqueAlphaMask | (180 << 16) | (180 << 8) | 240,
}

// ExecuteCpuHdmiScaleBandScalar is the bit-exact Go reference for KernelCpuHdmiScaleBand.
func ExecuteCpuHdmiScaleBandScalar(a *CpuHdmiScaleBandArgs) uint64 {
	if a == nil || a.Src == 0 || a.Dst == 0 || a.Scratch == 0 || a.OyBegin >= a.OyEnd {
		return 0
	}
	oyBegin := int(a.OyBegin)
	oyEnd := int(a.OyEnd)
	if oyEnd > CpuHdmiPictureHeight {
		oyEnd = CpuHdmiPictureHeight
	}
	if oyBegin >= oyEnd {
		return 0
	}

	w := int(a.SrcW)
	if w < 1 {
		w = 1
	} else if w > CpuHdmiMaxSrcWidth {
		w = CpuHdmiMaxSrcWidth
	}

	scratchBase := a.Scratch
	compactRow := unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchCompactRowOff)), 400)
	srcRow := unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchSrcRowOff)), CpuHdmiMaxSrcWidth)
	hRow := [2][]uint32{
		unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchHRow0Off)), CpuHdmiPictureWidth),
		unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchHRow1Off)), CpuHdmiPictureWidth),
	}
	var maskedRing [CpuHdmiMaskedRingRows][]uint32
	for i := range maskedRing {
		maskedRing[i] = unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchMaskedRingOff+uint64(i)*CpuHdmiPictureWidth*4)), CpuHdmiPictureWidth)
	}
	bloomBrightPadded := unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchBloomBrightOff)), 4+CpuHdmiBloomWidth+4)
	var bloomHRing [CpuHdmiBloomRingRows][]uint32
	for i := range bloomHRing {
		bloomHRing[i] = unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchBloomHRingOff+uint64(i)*CpuHdmiBloomWidth*4)), CpuHdmiBloomWidth)
	}
	outRowScratch := unsafe.Slice((*uint32)(resolveHostPtr(scratchBase+scratchOutRowOff)), CpuHdmiPictureWidth)
	clear(bloomBrightPadded)

	xIdx0 := unsafe.Slice((*uint16)(resolveHostPtr(a.XIdx0)), CpuHdmiPictureWidth)
	xIdx1 := unsafe.Slice((*uint16)(resolveHostPtr(a.XIdx1)), CpuHdmiPictureWidth)
	xW := unsafe.Slice((*uint16)(resolveHostPtr(a.XW)), CpuHdmiPictureWidth)
	yIdx0 := unsafe.Slice((*uint16)(resolveHostPtr(a.YIdx0)), CpuHdmiPictureHeight)
	yIdx1 := unsafe.Slice((*uint16)(resolveHostPtr(a.YIdx1)), CpuHdmiPictureHeight)
	yW := unsafe.Slice((*uint16)(resolveHostPtr(a.YW)), CpuHdmiPictureHeight)
	var scanGain []uint8
	if a.ScanGain != 0 {
		scanGain = unsafe.Slice((*uint8)(resolveHostPtr(a.ScanGain)), CpuHdmiPictureHeight)
	}

	var palette []uint32
	if a.Palette != 0 {
		palette = unsafe.Slice((*uint32)(resolveHostPtr(a.Palette)), 256)
	}

	hSlotSY := [2]int{-1, -1}
	ensureHorizRow := func(sy int) []uint32 {
		slot := sy & 1
		if hSlotSY[slot] != sy {
			rowPtr := a.Src + uint64(sy)*a.SrcStrideWords*4
			switch a.Format {
			case CpuHdmiFormatIndex8:
				packedWords := (w + 3) >> 2
				inWords := unsafe.Slice((*uint32)(resolveHostPtr(rowPtr)), packedWords)
				copy(compactRow[:packedWords], inWords)
				if palette != nil {
					idxBytes := unsafe.Slice((*uint8)(unsafe.Pointer(&compactRow[0])), w)
					for x := 0; x < w; x++ {
						srcRow[x] = palette[idxBytes[x]]
					}
				} else {
					clear(srcRow[:w])
				}
			case CpuHdmiFormatRGB565:
				packedWords := (w + 1) >> 1
				inWords := unsafe.Slice((*uint32)(resolveHostPtr(rowPtr)), packedWords)
				copy(compactRow[:packedWords], inWords)
				px16 := unsafe.Slice((*uint16)(unsafe.Pointer(&compactRow[0])), w)
				for x := 0; x < w; x++ {
					v := uint32(px16[x])
					r5 := (v >> 11) & 0x1F
					g6 := (v >> 5) & 0x3F
					b5 := v & 0x1F
					r := (r5 << 3) | (r5 >> 2)
					g := (g6 << 2) | (g6 >> 4)
					b := (b5 << 3) | (b5 >> 2)
					srcRow[x] = (r << 16) | (g << 8) | b
				}
			default:
				inWords := unsafe.Slice((*uint32)(resolveHostPtr(rowPtr)), w)
				copy(srcRow[:w], inWords)
			}
			dstH := hRow[slot]
			if a.Mode == CpuHdmiScaleNearest {
				for ox := 0; ox < CpuHdmiPictureWidth; ox++ {
					dstH[ox] = srcRow[xIdx0[ox]] | cpuHdmiOpaqueAlphaMask
				}
			} else {
				for ox := 0; ox < CpuHdmiPictureWidth; ox++ {
					dstH[ox] = blendPixelsScalar(srcRow[xIdx0[ox]], srcRow[xIdx1[ox]], xW[ox])
				}
			}
			hSlotSY[slot] = sy
		}
		return hRow[slot]
	}

	hasOverlayStruct := a.OverlayPixels != 0 && (a.OverlayFlags&CpuHdmiOverlayHasOverlay != 0)
	leftNonEmpty := a.OverlayFlags&CpuHdmiOverlayLeftNonEmpty != 0
	rightNonEmpty := a.OverlayFlags&CpuHdmiOverlayRightNonEmpty != 0
	doPillarboxes := a.DoPillarboxes != 0 && a.DstXOffset != 0
	var ovRowMask []byte
	if a.OverlayRowMask != 0 {
		ovRowMask = unsafe.Slice((*byte)(resolveHostPtr(a.OverlayRowMask)), CpuHdmiOutHeight)
	}

	if a.CRT == CpuHdmiCrtFull {
		nextR := 0
		if oyBegin >= CpuHdmiBloomRadiusY {
			nextR = oyBegin - CpuHdmiBloomRadiusY
		}
		lastBloomSY := -1
		lastBloomRing := 0
		for oy := oyBegin; oy < oyEnd; oy++ {
			needR := oy + CpuHdmiBloomRadiusY
			if needR > CpuHdmiPictureHeight-1 {
				needR = CpuHdmiPictureHeight - 1
			}
			for nextR <= needR {
				bloomRing := nextR % CpuHdmiBloomRingRows
				maskedIdx := nextR % CpuHdmiMaskedRingRows
				y0 := int(yIdx0[nextR])
				y1 := int(yIdx1[nextR])
				yw := yW[nextR]
				singleRow := yw == 0 || y0 == y1
				sg := uint8(255)
				if scanGain != nil {
					sg = scanGain[nextR]
				}
				scanWord := packRGBGainScalar(sg, sg, sg)
				if bloomRing == lastBloomRing {
					lastBloomSY = -1
				}
				if singleRow && y0 == lastBloomSY {
					h0 := ensureHorizRow(y0)
					md := maskedRing[maskedIdx]
					for x := 0; x < CpuHdmiPictureWidth; x++ {
						mpx := scalePixelBytesScalar(h0[x], grilleTriad[x%3])
						if sg != 255 {
							mpx = scalePixelBytesScalar(mpx, scanWord)
						}
						md[x] = mpx
					}
					copy(bloomHRing[bloomRing], bloomHRing[lastBloomRing])
				} else {
					h0 := ensureHorizRow(y0)
					h1 := h0
					effYW := uint16(0)
					if !singleRow {
						h1 = ensureHorizRow(y1)
						effYW = yw
					}
					md := maskedRing[maskedIdx]
					for bx := 0; bx < CpuHdmiBloomWidth; bx++ {
						x0 := bx * 4
						var raw4 [4]uint32
						for k := 0; k < 4; k++ {
							x := x0 + k
							var px uint32
							if effYW == 0 {
								px = h0[x] | cpuHdmiOpaqueAlphaMask
							} else {
								px = blendPixelsScalar(h0[x], h1[x], effYW)
							}
							raw4[k] = px
							mpx := scalePixelBytesScalar(px, grilleTriad[x%3])
							if sg != 255 {
								mpx = scalePixelBytesScalar(mpx, scanWord)
							}
							md[x] = mpx
						}
						var packed uint32
						for shift := uint(0); shift <= 16; shift += 8 {
							avg := (((raw4[0] >> shift) & 0xFF) + ((raw4[1] >> shift) & 0xFF) +
								((raw4[2] >> shift) & 0xFF) + ((raw4[3] >> shift) & 0xFF)) >> 2
							var diff uint32
							if avg > cpuHdmiBloomThreshold {
								diff = avg - cpuHdmiBloomThreshold
							}
							val := diff + (diff >> 1)
							if val > 255 {
								val = 255
							}
							packed |= val << shift
						}
						bloomBrightPadded[4+bx] = packed
					}
					bloomBrightPadded[2] = bloomBrightPadded[4]
					bloomBrightPadded[3] = bloomBrightPadded[4]
					bloomBrightPadded[4+CpuHdmiBloomWidth] = bloomBrightPadded[4+CpuHdmiBloomWidth-1]
					bloomBrightPadded[4+CpuHdmiBloomWidth+1] = bloomBrightPadded[4+CpuHdmiBloomWidth-1]
					outH := bloomHRing[bloomRing]
					for bx := 0; bx < CpuHdmiBloomWidth; bx++ {
						p := 4 + bx
						b0, b1, b2, b3, b4 := bloomBrightPadded[p-2], bloomBrightPadded[p-1], bloomBrightPadded[p], bloomBrightPadded[p+1], bloomBrightPadded[p+2]
						var packed uint32
						for s := uint(0); s <= 16; s += 8 {
							sum := ((b0 >> s) & 0xFF) + 4*((b1 >> s) & 0xFF) + 6*((b2 >> s) & 0xFF) + 4*((b3 >> s) & 0xFF) + ((b4 >> s) & 0xFF)
							packed |= ((sum + 8) >> 4) << s
						}
						outH[bx] = packed
					}
				}
				if singleRow {
					lastBloomSY = y0
				} else {
					lastBloomSY = -1
				}
				lastBloomRing = bloomRing
				nextR++
			}

			r0 := 0
			if oy >= 4 {
				r0 = oy - 4
			}
			r1 := 0
			if oy >= 2 {
				r1 = oy - 2
			}
			r2 := oy
			r3 := oy + 2
			if r3 > CpuHdmiPictureHeight-1 {
				r3 = CpuHdmiPictureHeight - 1
			}
			r4 := oy + 4
			if r4 > CpuHdmiPictureHeight-1 {
				r4 = CpuHdmiPictureHeight - 1
			}
			dstRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(oy)*a.DstStrideWords*4)), CpuHdmiOutWidth)
			if doPillarboxes {
				writePillarboxesRowScalar(dstRow, oy, uintptr(a.OverlayPixels), a.OverlayStrideWords, leftNonEmpty, rightNonEmpty)
			}
			hasOv := hasOverlayStruct && ovRowMask != nil && ovRowMask[oy] != 0
			activeDst := dstRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
			if hasOv {
				activeDst = outRowScratch
			}
			bh0, bh1, bh2, bh3, bh4 := bloomHRing[r0%CpuHdmiBloomRingRows], bloomHRing[r1%CpuHdmiBloomRingRows], bloomHRing[r2%CpuHdmiBloomRingRows], bloomHRing[r3%CpuHdmiBloomRingRows], bloomHRing[r4%CpuHdmiBloomRingRows]
			mrow := maskedRing[oy%CpuHdmiMaskedRingRows]
			for bx := 0; bx < CpuHdmiBloomWidth; bx++ {
				t0, t1, t2, t3, t4 := bh0[bx], bh1[bx], bh2[bx], bh3[bx], bh4[bx]
				var halo uint32
				for s := uint(0); s <= 16; s += 8 {
					sum := ((t0 >> s) & 0xFF) + 4*((t1 >> s) & 0xFF) + 6*((t2 >> s) & 0xFF) + 4*((t3 >> s) & 0xFF) + ((t4 >> s) & 0xFF)
					vblur := (sum + 8) >> 4
					hval := (vblur*cpuHdmiBloomStrength + 128) >> 8
					halo |= hval << s
				}
				x := bx * 4
				for k := 0; k < 4; k++ {
					activeDst[x+k] = addPixelSaturatingScalar(mrow[x+k], halo)
				}
			}
			if hasOv {
				ovRow := unsafe.Slice((*uint32)(resolveHostPtr(a.OverlayPixels+uint64(oy)*a.OverlayStrideWords*4)), CpuHdmiOutWidth)
				finalDst := dstRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
				for x := 0; x < CpuHdmiPictureWidth; x++ {
					finalDst[x] = compositeOverlayPixelScalar(outRowScratch[x], ovRow[CpuHdmiPictureLeft+x])
				}
			}
		}
		return uint64(oyEnd - oyBegin)
	}

	for oy := oyBegin; oy < oyEnd; oy++ {
		y0 := int(yIdx0[oy])
		y1 := int(yIdx1[oy])
		yw := yW[oy]
		singleRow := yw == 0 || y0 == y1
		h0 := ensureHorizRow(y0)
		h1 := h0
		effYW := uint16(0)
		if !singleRow {
			h1 = ensureHorizRow(y1)
			effYW = yw
		}
		dstRow := unsafe.Slice((*uint32)(resolveHostPtr(a.Dst+uint64(oy)*a.DstStrideWords*4)), CpuHdmiOutWidth)
		if doPillarboxes {
			writePillarboxesRowScalar(dstRow, oy, uintptr(a.OverlayPixels), a.OverlayStrideWords, leftNonEmpty, rightNonEmpty)
		}
		hasOv := hasOverlayStruct && ovRowMask != nil && ovRowMask[oy] != 0
		activeDst := dstRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
		if hasOv {
			activeDst = outRowScratch
		}
		if a.CRT == CpuHdmiCrtNone {
			if effYW == 0 {
				for ox := 0; ox < CpuHdmiPictureWidth; ox++ {
					activeDst[ox] = h0[ox] | cpuHdmiOpaqueAlphaMask
				}
			} else {
				for ox := 0; ox < CpuHdmiPictureWidth; ox++ {
					activeDst[ox] = blendPixelsScalar(h0[ox], h1[ox], effYW)
				}
			}
		} else {
			sg := uint8(255)
			if scanGain != nil {
				sg = scanGain[oy]
			}
			scanWord := packRGBGainScalar(sg, sg, sg)
			for ox := 0; ox < CpuHdmiPictureWidth; ox++ {
				var px uint32
				if effYW == 0 {
					px = h0[ox] | cpuHdmiOpaqueAlphaMask
				} else {
					px = blendPixelsScalar(h0[ox], h1[ox], effYW)
				}
				switch a.CRT {
				case CpuHdmiCrtGrille:
					px = scalePixelBytesScalar(px, grilleTriad[ox%3])
				case CpuHdmiCrtShadowMask:
					if oy&1 != 0 {
						px = scalePixelBytesScalar(px, shadowOddTriad[(ox+1)%3])
					} else {
						px = scalePixelBytesScalar(px, shadowEvenTriad[ox%3])
					}
				}
				if sg != 255 {
					px = scalePixelBytesScalar(px, scanWord)
				}
				activeDst[ox] = px
			}
		}
		if hasOv {
			ovRow := unsafe.Slice((*uint32)(resolveHostPtr(a.OverlayPixels+uint64(oy)*a.OverlayStrideWords*4)), CpuHdmiOutWidth)
			finalDst := dstRow[int(a.DstXOffset) : int(a.DstXOffset)+CpuHdmiPictureWidth]
			for x := 0; x < CpuHdmiPictureWidth; x++ {
				finalDst[x] = compositeOverlayPixelScalar(outRowScratch[x], ovRow[CpuHdmiPictureLeft+x])
			}
		}
	}
	return uint64(oyEnd - oyBegin)
}
