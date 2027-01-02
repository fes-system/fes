// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"fmt"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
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
	rgba := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	argbHW := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	argbRef := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	var maskHW, maskRef [cpuhdmi.OutHeight]uint8
	rgba[3*cpuhdmi.OutWidth+12] = 0x80332211
	rgba[25*cpuhdmi.OutWidth+500] = 0x40ABCDEF
	rgba[700*cpuhdmi.OutWidth+1250] = 0xFF010203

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
		uintptr(rgbaPtr), cpuhdmi.OutWidth*4,
		uintptr(argbHWPtr), cpuhdmi.OutWidth*4,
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
		SrcStride:  cpuhdmi.OutWidth * 4,
		DstStride:  cpuhdmi.OutWidth * 4,
		RowMaskOut: uint64(uintptr(maskRefPtr)),
		SummaryOut: uint64(uintptr(sumRefPtr)),
		Width:      cpuhdmi.OutWidth,
		Height:     cpuhdmi.OutHeight,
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
	game := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	dstHW := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	dstRef := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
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
		GameStrideWords:    cpuhdmi.OutWidth,
		OverlayStrideWords: cpuhdmi.OutWidth,
		DstStrideWords:     cpuhdmi.OutWidth,
		DstXOffset:         cpuhdmi.PictureLeft,
		OyBegin:            0,
		OyEnd:              cpuhdmi.PictureHeight,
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
	scalerHW := cpuhdmi.NewScaler(pool)
	defer scalerHW.Close()
	scalerRef := cpuhdmi.NewScaler(nil)
	defer scalerRef.Close()

	palette := &[256]uint32{}
	for i := range palette {
		palette[i] = uint32((i*5)&0xFF) | (uint32((255-i)&0xFF) << 8) | (uint32((i*11)&0xFF) << 16)
	}

	matrix := []struct {
		name   string
		w, h   int
		mode   cpuhdmi.ScaleMode
		crt    cpuhdmi.CRTMode
		format cpuhdmi.CaptureFormat
		hasOv  bool
	}{
		{"320_bilinear_crtfull_bgrx_ov", 320, 240, cpuhdmi.ScaleBilinear, cpuhdmi.CRTFull, cpuhdmi.FormatBGRX8888, true},
		{"640_nearest_scanlines_bgrx", 640, 480, cpuhdmi.ScaleNearest, cpuhdmi.CRTScanlines, cpuhdmi.FormatBGRX8888, false},
		{"720_bilinear_grille_bgrx", 720, 400, cpuhdmi.ScaleBilinear, cpuhdmi.CRTGrille, cpuhdmi.FormatBGRX8888, false},
		{"800_bilinear_shadow_rgb565", 800, 600, cpuhdmi.ScaleBilinear, cpuhdmi.CRTShadowMask, cpuhdmi.FormatRGB565, false},
		{"256_bilinear_none_index8_ov", 256, 192, cpuhdmi.ScaleBilinear, cpuhdmi.CRTNone, cpuhdmi.FormatIndex8, true},
	}

	ovView := cpuhdmi.OverlayView{
		Pixels:            uintptr(argbHWPtr),
		StrideWords:       cpuhdmi.OutWidth,
		LeftNonEmpty:      lHW,
		RightNonEmpty:     rHW,
		CenterNonEmpty:    cHW,
		RowCenterNonEmpty: maskHW,
	}

	srcBuf := make([]uint32, cpuhdmi.CaptureStrideWordsBGRX*smp.CpuHdmiMaxSrcHeight)
	srcPtr := unsafe.Pointer(&srcBuf[0])
	smp.RegisterCpuHdmiHostBuffer(srcPtr, uintptr(len(srcBuf))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(srcPtr)
	for i := range srcBuf {
		srcBuf[i] = uint32((i*13)&0xFF) | (uint32((i*29)&0xFF) << 8) | (uint32((i*47)&0xFF) << 16)
	}

	for _, tc := range matrix {
		clear(dstHW)
		clear(dstRef)
		stride := cpuhdmi.CaptureStrideWords(tc.format)
		var ov *cpuhdmi.OverlayView
		if tc.hasOv {
			ov = &ovView
		}
		if err := scalerHW.ScaleBand(
			uintptr(srcPtr), stride, tc.w, tc.h,
			tc.mode, tc.crt, tc.format, palette,
			uintptr(dstHWPtr), cpuhdmi.OutWidth, cpuhdmi.PictureLeft,
			0, cpuhdmi.PictureHeight, true, ov,
		); err != nil {
			return res, fmt.Errorf("cpuhdmi selftest %s hw: %w", tc.name, err)
		}
		if err := scalerRef.ScaleBand(
			uintptr(srcPtr), stride, tc.w, tc.h,
			tc.mode, tc.crt, tc.format, palette,
			uintptr(dstRefPtr), cpuhdmi.OutWidth, cpuhdmi.PictureLeft,
			0, cpuhdmi.PictureHeight, true, ov,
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

	// 4. Phase 1 App Core SlotSession verification (ADR 0020):
	//    Verify ConvertRGBAToPremultARGB, CompositeOverlayBand, ScaleBand,
	//    eff0 usb_input seqlock + Ctrl+Alt+Esc chord, and single-HDMI override
	//    (perf0=off) all match reference bit-for-bit on secondary cores.
	sess, err := pool.AcquireSlotSession(smp.DefaultTopologyConfig())
	if err != nil {
		return res, fmt.Errorf("cpuhdmi selftest acquire default slot session: %w", err)
	}
	stopSess := func() { _ = sess.Stop() }

	clear(argbHW)
	clear(maskHW[:])
	lSlot, rSlot, cSlot, err := sess.ConvertRGBAToPremultARGB(
		uintptr(rgbaPtr), cpuhdmi.OutWidth*4,
		uintptr(argbHWPtr), cpuhdmi.OutWidth*4,
		&maskHW,
	)
	if err != nil {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot overlay convert: %w", err)
	}
	if lSlot != (sumRef[0] != 0) || rSlot != (sumRef[1] != 0) || cSlot != (sumRef[2] != 0) || maskHW != maskRef {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot overlay summary/mask mismatch")
	}
	for i := range argbHW {
		if argbHW[i] != argbRef[i] {
			stopSess()
			return res, fmt.Errorf("cpuhdmi selftest slot overlay pixel %d mismatch: hw=%#x ref=%#x", i, argbHW[i], argbRef[i])
		}
	}
	res.CasesPassed++ // 4a

	clear(dstHW)
	clear(dstRef)
	smp.ExecuteCpuHdmiCompositeBandScalar(&compArgsRef)
	if err := sess.CompositeOverlayBand(&compArgsHW); err != nil {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot composite: %w", err)
	}
	for i := range dstHW {
		if dstHW[i] != dstRef[i] {
			stopSess()
			return res, fmt.Errorf("cpuhdmi selftest slot composite pixel %d mismatch: hw=%#x ref=%#x", i, dstHW[i], dstRef[i])
		}
	}
	res.CasesPassed++ // 4b

	scalerSlot := cpuhdmi.NewScaler(pool)
	defer scalerSlot.Close()
	scalerSlot.SetSlotSession(sess)
	clear(dstHW)
	clear(dstRef)
	if err := scalerSlot.ScaleBand(
		uintptr(srcPtr), cpuhdmi.CaptureStrideWordsBGRX, 320, 240,
		cpuhdmi.ScaleBilinear, cpuhdmi.CRTFull, cpuhdmi.FormatBGRX8888, palette,
		uintptr(dstHWPtr), cpuhdmi.OutWidth, cpuhdmi.PictureLeft,
		0, cpuhdmi.PictureHeight, true, &ovView,
	); err != nil {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot scale default: %w", err)
	}
	if err := scalerRef.ScaleBand(
		uintptr(srcPtr), cpuhdmi.CaptureStrideWordsBGRX, 320, 240,
		cpuhdmi.ScaleBilinear, cpuhdmi.CRTFull, cpuhdmi.FormatBGRX8888, palette,
		uintptr(dstRefPtr), cpuhdmi.OutWidth, cpuhdmi.PictureLeft,
		0, cpuhdmi.PictureHeight, true, &ovView,
	); err != nil {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot scale ref: %w", err)
	}
	for i := range dstHW {
		if dstHW[i] != dstRef[i] {
			stopSess()
			return res, fmt.Errorf("cpuhdmi selftest slot scale pixel %d mismatch: hw=%#x ref=%#x", i, dstHW[i], dstRef[i])
		}
	}
	res.CasesPassed++ // 4c

	sess.InputFeed().PushPad(0, 0x15)
	sess.InputFeed().PushKeyboard([8]byte{0x00, 0x00, 0x04})
	sess.InputFeed().PushKeyboard([8]byte{0x05, 0x00, 0x29}) // LCtrl+LAlt+Esc
	deadline := time.Now().Add(200 * time.Millisecond)
	var snap smp.InputSnapshot
	for time.Now().Before(deadline) {
		snap = sess.InputSnapshot()
		if snap.PadButtons[0] == 0x15 && snap.Armed == 0 && snap.ChordFlags&smp.InputChordReturn != 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if snap.PadButtons[0] != 0x15 || snap.Armed != 0 || snap.ChordFlags&smp.InputChordReturn == 0 {
		stopSess()
		return res, fmt.Errorf("cpuhdmi selftest slot usb_input snapshot=%+v", snap)
	}
	if err := sess.Stop(); err != nil {
		return res, fmt.Errorf("cpuhdmi selftest slot stop default: %w", err)
	}
	res.CasesPassed++ // 4d

	singleTopo := smp.TopologyConfig{
		Perf1: smp.SlotConfig{Mode: smp.SlotModeExclusive, Routines: []string{smp.BuiltinHDMIScanout}},
		Perf0: smp.SlotConfig{Mode: smp.SlotModeOff},
		Eff0:  smp.SlotConfig{Mode: smp.SlotModeExclusive, Routines: []string{smp.BuiltinUSBInput}},
	}
	sess2, err := pool.AcquireSlotSession(singleTopo)
	if err != nil {
		return res, fmt.Errorf("cpuhdmi selftest acquire single slot session: %w", err)
	}
	if sess2.IsSlotActive(smp.SlotPerf0) {
		_ = sess2.Stop()
		return res, fmt.Errorf("cpuhdmi selftest single override unexpectedly activated perf0")
	}
	scalerSlot.SetSlotSession(sess2)
	clear(dstHW)
	if err := scalerSlot.ScaleBand(
		uintptr(srcPtr), cpuhdmi.CaptureStrideWordsBGRX, 320, 240,
		cpuhdmi.ScaleBilinear, cpuhdmi.CRTFull, cpuhdmi.FormatBGRX8888, palette,
		uintptr(dstHWPtr), cpuhdmi.OutWidth, cpuhdmi.PictureLeft,
		0, cpuhdmi.PictureHeight, true, &ovView,
	); err != nil {
		_ = sess2.Stop()
		return res, fmt.Errorf("cpuhdmi selftest slot scale single: %w", err)
	}
	for i := range dstHW {
		if dstHW[i] != dstRef[i] {
			_ = sess2.Stop()
			return res, fmt.Errorf("cpuhdmi selftest slot single pixel %d mismatch: hw=%#x ref=%#x", i, dstHW[i], dstRef[i])
		}
	}
	if err := sess2.Stop(); err != nil {
		return res, fmt.Errorf("cpuhdmi selftest slot stop single: %w", err)
	}
	res.CasesPassed++ // 4e

	res.DurationUS = time.Since(started).Microseconds()
	return res, nil
}
