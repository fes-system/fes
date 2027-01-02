// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"errors"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
	"runtime"
	"unsafe"
)

const CpuHdmiMaxSrcWidth = kernels.CpuHdmiMaxSrcWidth
const CpuHdmiMaxSrcHeight = kernels.CpuHdmiMaxSrcHeight
const CpuHdmiOutWidth = kernels.CpuHdmiOutWidth
const CpuHdmiOutHeight = kernels.CpuHdmiOutHeight
const CpuHdmiPictureLeft = kernels.CpuHdmiPictureLeft
const CpuHdmiPictureWidth = kernels.CpuHdmiPictureWidth
const CpuHdmiPictureHeight = kernels.CpuHdmiPictureHeight
const CpuHdmiBloomWidth = kernels.CpuHdmiBloomWidth
const CpuHdmiBloomRingRows = kernels.CpuHdmiBloomRingRows
const CpuHdmiBloomRadiusY = kernels.CpuHdmiBloomRadiusY
const CpuHdmiMaskedRingRows = kernels.CpuHdmiMaskedRingRows
const CpuHdmiScaleNearest = kernels.CpuHdmiScaleNearest
const CpuHdmiScaleBilinear = kernels.CpuHdmiScaleBilinear
const CpuHdmiCrtNone = kernels.CpuHdmiCrtNone
const CpuHdmiCrtScanlines = kernels.CpuHdmiCrtScanlines
const CpuHdmiCrtGrille = kernels.CpuHdmiCrtGrille
const CpuHdmiCrtShadowMask = kernels.CpuHdmiCrtShadowMask
const CpuHdmiCrtFull = kernels.CpuHdmiCrtFull
const CpuHdmiFormatBGRX8888 = kernels.CpuHdmiFormatBGRX8888
const CpuHdmiFormatRGB565 = kernels.CpuHdmiFormatRGB565
const CpuHdmiFormatIndex8 = kernels.CpuHdmiFormatIndex8
const CpuHdmiCompositeDoPillarboxes = kernels.CpuHdmiCompositeDoPillarboxes
const CpuHdmiCompositeLeftNonEmpty = kernels.CpuHdmiCompositeLeftNonEmpty
const CpuHdmiCompositeRightNonEmpty = kernels.CpuHdmiCompositeRightNonEmpty
const CpuHdmiCompositeOverBlack = kernels.CpuHdmiCompositeOverBlack
const CpuHdmiCompositeFillCroppedBlk = kernels.CpuHdmiCompositeFillCroppedBlk
const CpuHdmiOverlayHasOverlay = kernels.CpuHdmiOverlayHasOverlay
const CpuHdmiOverlayLeftNonEmpty = kernels.CpuHdmiOverlayLeftNonEmpty
const CpuHdmiOverlayRightNonEmpty = kernels.CpuHdmiOverlayRightNonEmpty
const CpuHdmiFullFrameLeftNonEmpty = kernels.CpuHdmiFullFrameLeftNonEmpty
const CpuHdmiFullFrameRightNonEmpty = kernels.CpuHdmiFullFrameRightNonEmpty
const CpuHdmiFullFrameCropped960 = kernels.CpuHdmiFullFrameCropped960
const CpuHdmiScratchBytes = kernels.CpuHdmiScratchBytes

type CpuHdmiOverlayConvertArgs = kernels.CpuHdmiOverlayConvertArgs
type CpuHdmiCompositeBandArgs = kernels.CpuHdmiCompositeBandArgs
type CpuHdmiScaleBandArgs = kernels.CpuHdmiScaleBandArgs
type CpuHdmiCompositeFullFrameArgs = kernels.CpuHdmiCompositeFullFrameArgs
type CpuHdmiCopyArgs = kernels.CpuHdmiCopyArgs

func ExecuteCpuHdmiCopyScalar(a *CpuHdmiCopyArgs) uint64 { return kernels.ExecuteCpuHdmiCopyScalar(a) }
func ExecuteCpuHdmiCompositeFullFrameScalar(a *CpuHdmiCompositeFullFrameArgs) uint64 {
	return kernels.ExecuteCpuHdmiCompositeFullFrameScalar(a)
}
func ExecuteCpuHdmiOverlayConvertScalar(a *CpuHdmiOverlayConvertArgs) uint64 {
	return kernels.ExecuteCpuHdmiOverlayConvertScalar(a)
}
func ExecuteCpuHdmiCompositeBandScalar(a *CpuHdmiCompositeBandArgs) uint64 {
	return kernels.ExecuteCpuHdmiCompositeBandScalar(a)
}
func ExecuteCpuHdmiScaleBandScalar(a *CpuHdmiScaleBandArgs) uint64 {
	return kernels.ExecuteCpuHdmiScaleBandScalar(a)
}

var ErrHDMISlotDisabled = kernels.ErrHDMISlotDisabled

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

// KernelCpuHdmiCompositeFullFrame returns a Kernel taking arg0 = uintptr(&CpuHdmiCompositeFullFrameArgs).
func KernelCpuHdmiCompositeFullFrame() Kernel {
	return Kernel{
		Name:     "cpu_hdmi_composite_full_frame",
		Entry:    cpuHdmiCompositeFullFrameEntry(),
		HostFunc: hostCpuHdmiCompositeFullFrame,
	}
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
func hostCpuHdmiScaleBand(arg0, _, _, _ uint64) uint64 {
	if arg0 == 0 {
		return 0
	}
	return ExecuteCpuHdmiScaleBandScalar((*CpuHdmiScaleBandArgs)(resolveHostPtr(arg0)))
}

func RegisterCpuHdmiHostBuffer(ptr unsafe.Pointer, n uintptr) {
	kernels.RegisterCpuHdmiHostBuffer(ptr, n)
}
func UnregisterCpuHdmiHostBuffer(ptr unsafe.Pointer) { kernels.UnregisterCpuHdmiHostBuffer(ptr) }
func registerCpuHdmiHostValue(ptr unsafe.Pointer, n uintptr) {
	kernels.RegisterCpuHdmiHostBuffer(ptr, n)
}
func resolveHostPtr(addr uint64) unsafe.Pointer        { return kernels.ResolveCpuHdmiPointer(addr) }
func ResolveCpuHdmiPointer(addr uint64) unsafe.Pointer { return kernels.ResolveCpuHdmiPointer(addr) }

const cpuHdmiOpaqueAlphaMask = 0xff000000
