// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"fmt"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/smp"
)

// SelfTestResult summarizes an on-target verification comparing SMP Cortex-A76
// NEON kernels bit-for-bit against Go scalar reference executors.
type SelfTestResult struct {
	OnlineWorkers  int
	CortexA76Count int
	CasesPassed    int
	DurationUS     int64
}

// SelfTestOnHardware runs an end-to-end 0-LSB verification of OverlayConvert,
// CompositeOverlayBand, and ScaleCpuHdmiBands across dual Cortex-A76 workers
// (or the configured pool fallback) against ExecuteCpuHdmi*Scalar.
func SelfTestOnHardware(pool *smp.Pool) (SelfTestResult, error) {
	if pool == nil {
		return SelfTestResult{}, fmt.Errorf("cpuhdmi selftest: nil smp pool")
	}
	started := time.Now()
	res := SelfTestResult{
		OnlineWorkers:  pool.OnlineCount(),
		CortexA76Count: len(pool.CortexA76Workers()),
	}

	// 1. OverlayConvert RGBA->premult ARGB check.
	rgba := make([]uint32, OutWidth*OutHeight)
	argbHW := make([]uint32, OutWidth*OutHeight)
	argbRef := make([]uint32, OutWidth*OutHeight)
	var maskHW, maskRef [OutHeight]uint8
	rgba[3*OutWidth+12] = 0x80332211
	rgba[25*OutWidth+500] = 0x40ABCDEF
	rgba[700*OutWidth+1250] = 0xFF010203

	rgbaPtr := unsafe.Pointer(&rgba[0])
	argbHWPtr := unsafe.Pointer(&argbHW[0])
	argbRefPtr := unsafe.Pointer(&argbRef[0])
	maskRefPtr := unsafe.Pointer(&maskRef[0])
	smp.RegisterCpuHdmiHostBuffer(rgbaPtr, uintptr(len(rgba))*4)
	smp.RegisterCpuHdmiHostBuffer(argbHWPtr, uintptr(len(argbHW))*4)
	smp.RegisterCpuHdmiHostBuffer(argbRefPtr, uintptr(len(argbRef))*4)
	smp.RegisterCpuHdmiHostBuffer(maskRefPtr, uintptr(len(maskRef)))
	defer func() {
		smp.UnregisterCpuHdmiHostBuffer(rgbaPtr)
		smp.UnregisterCpuHdmiHostBuffer(argbHWPtr)
		smp.UnregisterCpuHdmiHostBuffer(argbRefPtr)
		smp.UnregisterCpuHdmiHostBuffer(maskRefPtr)
	}()

	lHW, rHW, cHW, err := pool.ConvertRGBAToPremultARGB(
		uintptr(rgbaPtr), OutWidth*4,
		uintptr(argbHWPtr), OutWidth*4,
		&maskHW,
	)
	if err != nil {
		return res, fmt.Errorf("cpuhdmi selftest overlay convert: %w", err)
	}
	var sumRef [4]uint32
	sumRefPtr := unsafe.Pointer(&sumRef[0])
	smp.RegisterCpuHdmiHostBuffer(sumRefPtr, unsafe.Sizeof(sumRef))
	defer smp.UnregisterCpuHdmiHostBuffer(sumRefPtr)
	convArgs := smp.CpuHdmiOverlayConvertArgs{
		Src:        uint64(uintptr(rgbaPtr)),
		Dst:        uint64(uintptr(argbRefPtr)),
		SrcStride:  OutWidth * 4,
		DstStride:  OutWidth * 4,
		RowMaskOut: uint64(uintptr(maskRefPtr)),
		SummaryOut: uint64(uintptr(sumRefPtr)),
		Width:      OutWidth,
		Height:     OutHeight,
	}
	smp.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&convArgs), unsafe.Sizeof(convArgs))
	defer smp.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&convArgs))
	smp.ExecuteCpuHdmiOverlayConvertScalar(&convArgs)

	if lHW != (sumRef[0] != 0) || rHW != (sumRef[1] != 0) || cHW != (sumRef[2] != 0) {
		return res, fmt.Errorf("cpuhdmi selftest overlay summary mismatch: hw=(%v,%v,%v) ref=(%v,%v,%v)",
			lHW, rHW, cHW, sumRef[0] != 0, sumRef[1] != 0, sumRef[2] != 0)
	}
	for i := range argbHW {
		if argbHW[i] != argbRef[i] {
			return res, fmt.Errorf("cpuhdmi selftest overlay pixel %d mismatch: hw=%#x ref=%#x", i, argbHW[i], argbRef[i])
		}
	}
	if maskHW != maskRef {
		return res, fmt.Errorf("cpuhdmi selftest overlay row mask mismatch")
	}
	res.CasesPassed++

	// 2. CompositeOverlayBand (over game + over black).
	game := make([]uint32, OutWidth*OutHeight)
	dstHW := make([]uint32, OutWidth*OutHeight)
	dstRef := make([]uint32, OutWidth*OutHeight)
	for i := range game {
		game[i] = uint32((i*17)&0xFF) | (uint32((i*31)&0xFF) << 8) | (uint32((i*7)&0xFF) << 16)
	}
	gamePtr := unsafe.Pointer(&game[0])
	dstHWPtr := unsafe.Pointer(&dstHW[0])
	dstRefPtr := unsafe.Pointer(&dstRef[0])
	maskHWPtr := unsafe.Pointer(&maskHW[0])
	smp.RegisterCpuHdmiHostBuffer(gamePtr, uintptr(len(game))*4)
	smp.RegisterCpuHdmiHostBuffer(dstHWPtr, uintptr(len(dstHW))*4)
	smp.RegisterCpuHdmiHostBuffer(dstRefPtr, uintptr(len(dstRef))*4)
	smp.RegisterCpuHdmiHostBuffer(maskHWPtr, uintptr(len(maskHW)))
	defer func() {
		smp.UnregisterCpuHdmiHostBuffer(gamePtr)
		smp.UnregisterCpuHdmiHostBuffer(dstHWPtr)
		smp.UnregisterCpuHdmiHostBuffer(dstRefPtr)
		smp.UnregisterCpuHdmiHostBuffer(maskHWPtr)
	}()

	compArgsHW := smp.CpuHdmiCompositeBandArgs{
		Game:               uint64(uintptr(gamePtr)),
		Overlay:            uint64(uintptr(argbHWPtr)),
		Dst:                uint64(uintptr(dstHWPtr)),
		RowMask:            uint64(uintptr(maskHWPtr)),
		GameStrideWords:    OutWidth,
		OverlayStrideWords: OutWidth,
		DstStrideWords:     OutWidth,
		DstXOffset:         PictureLeft,
		OyBegin:            0,
		OyEnd:              PictureHeight,
		Flags:              smp.CpuHdmiCompositeDoPillarboxes | smp.CpuHdmiCompositeLeftNonEmpty | smp.CpuHdmiCompositeRightNonEmpty,
	}
	if err := pool.CompositeOverlayBand(&compArgsHW); err != nil {
		return res, fmt.Errorf("cpuhdmi selftest composite over game: %w", err)
	}
	compArgsRef := compArgsHW
	compArgsRef.Dst = uint64(uintptr(dstRefPtr))
	smp.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&compArgsRef), unsafe.Sizeof(compArgsRef))
	defer smp.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&compArgsRef))
	smp.ExecuteCpuHdmiCompositeBandScalar(&compArgsRef)
	for i := range dstHW {
		if dstHW[i] != dstRef[i] {
			return res, fmt.Errorf("cpuhdmi selftest composite pixel %d mismatch: hw=%#x ref=%#x", i, dstHW[i], dstRef[i])
		}
	}
	res.CasesPassed++

	// 3. Matrix of scaling modes, formats, CRT pipelines, and overlays.
	scalerHW := NewScaler(pool)
	defer scalerHW.Close()
	scalerRef := NewScaler(nil)
	defer scalerRef.Close()

	palette := &[256]uint32{}
	for i := range palette {
		palette[i] = uint32((i*5)&0xFF) | (uint32((255-i)&0xFF) << 8) | (uint32((i*11)&0xFF) << 16)
	}

	matrix := []struct {
		name   string
		w, h   int
		mode   ScaleMode
		crt    CRTMode
		format CaptureFormat
		hasOv  bool
	}{
		{"320_bilinear_crtfull_bgrx_ov", 320, 240, ScaleBilinear, CRTFull, FormatBGRX8888, true},
		{"640_nearest_scanlines_bgrx", 640, 480, ScaleNearest, CRTScanlines, FormatBGRX8888, false},
		{"720_bilinear_grille_bgrx", 720, 400, ScaleBilinear, CRTGrille, FormatBGRX8888, false},
		{"800_bilinear_shadow_rgb565", 800, 600, ScaleBilinear, CRTShadowMask, FormatRGB565, false},
		{"256_bilinear_none_index8_ov", 256, 192, ScaleBilinear, CRTNone, FormatIndex8, true},
	}

	ovView := OverlayView{
		Pixels:            uintptr(argbHWPtr),
		StrideWords:       OutWidth,
		LeftNonEmpty:      lHW,
		RightNonEmpty:     rHW,
		CenterNonEmpty:    cHW,
		RowCenterNonEmpty: maskHW,
	}

	srcBuf := make([]uint32, CaptureStrideWordsBGRX*smp.CpuHdmiMaxSrcHeight)
	srcPtr := unsafe.Pointer(&srcBuf[0])
	smp.RegisterCpuHdmiHostBuffer(srcPtr, uintptr(len(srcBuf))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(srcPtr)
	for i := range srcBuf {
		srcBuf[i] = uint32((i*13)&0xFF) | (uint32((i*29)&0xFF) << 8) | (uint32((i*47)&0xFF) << 16)
	}

	for _, tc := range matrix {
		clear(dstHW)
		clear(dstRef)
		stride := CaptureStrideWords(tc.format)
		var ov *OverlayView
		if tc.hasOv {
			ov = &ovView
		}
		if err := scalerHW.ScaleBand(
			uintptr(srcPtr), stride, tc.w, tc.h,
			tc.mode, tc.crt, tc.format, palette,
			uintptr(dstHWPtr), OutWidth, PictureLeft,
			0, PictureHeight, true, ov,
		); err != nil {
			return res, fmt.Errorf("cpuhdmi selftest %s hw: %w", tc.name, err)
		}
		if err := scalerRef.ScaleBand(
			uintptr(srcPtr), stride, tc.w, tc.h,
			tc.mode, tc.crt, tc.format, palette,
			uintptr(dstRefPtr), OutWidth, PictureLeft,
			0, PictureHeight, true, ov,
		); err != nil {
			return res, fmt.Errorf("cpuhdmi selftest %s ref: %w", tc.name, err)
		}
		for i := range dstHW {
			if dstHW[i] != dstRef[i] {
				return res, fmt.Errorf("cpuhdmi selftest %s pixel %d mismatch: hw=%#x ref=%#x",
					tc.name, i, dstHW[i], dstRef[i])
			}
		}
		res.CasesPassed++
	}

	res.DurationUS = time.Since(started).Microseconds()
	return res, nil
}
