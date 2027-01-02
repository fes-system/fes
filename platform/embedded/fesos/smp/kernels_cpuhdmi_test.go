// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
	"slices"
	"testing"
	"unsafe"
)

func TestCpuHdmiArgStructLayouts(t *testing.T) {
	var ov CpuHdmiOverlayConvertArgs
	ovChecks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Src", unsafe.Offsetof(ov.Src), 0x00},
		{"Dst", unsafe.Offsetof(ov.Dst), 0x08},
		{"SrcStride", unsafe.Offsetof(ov.SrcStride), 0x10},
		{"DstStride", unsafe.Offsetof(ov.DstStride), 0x18},
		{"RowMaskOut", unsafe.Offsetof(ov.RowMaskOut), 0x20},
		{"SummaryOut", unsafe.Offsetof(ov.SummaryOut), 0x28},
		{"Width", unsafe.Offsetof(ov.Width), 0x30},
		{"Height", unsafe.Offsetof(ov.Height), 0x38},
	}
	for _, c := range ovChecks {
		if c.got != c.want {
			t.Fatalf("CpuHdmiOverlayConvertArgs.%s offset=%#x, want %#x", c.name, c.got, c.want)
		}
	}
	if size := unsafe.Sizeof(ov); size != 0x40 {
		t.Fatalf("sizeof(CpuHdmiOverlayConvertArgs)=%#x, want 0x40", size)
	}

	var cb CpuHdmiCompositeBandArgs
	cbChecks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Game", unsafe.Offsetof(cb.Game), 0x00},
		{"Overlay", unsafe.Offsetof(cb.Overlay), 0x08},
		{"Dst", unsafe.Offsetof(cb.Dst), 0x10},
		{"RowMask", unsafe.Offsetof(cb.RowMask), 0x18},
		{"GameStrideWords", unsafe.Offsetof(cb.GameStrideWords), 0x20},
		{"OverlayStrideWords", unsafe.Offsetof(cb.OverlayStrideWords), 0x28},
		{"DstStrideWords", unsafe.Offsetof(cb.DstStrideWords), 0x30},
		{"DstXOffset", unsafe.Offsetof(cb.DstXOffset), 0x38},
		{"OyBegin", unsafe.Offsetof(cb.OyBegin), 0x40},
		{"OyEnd", unsafe.Offsetof(cb.OyEnd), 0x48},
		{"Flags", unsafe.Offsetof(cb.Flags), 0x50},
	}
	for _, c := range cbChecks {
		if c.got != c.want {
			t.Fatalf("CpuHdmiCompositeBandArgs.%s offset=%#x, want %#x", c.name, c.got, c.want)
		}
	}
	if size := unsafe.Sizeof(cb); size != 0x58 {
		t.Fatalf("sizeof(CpuHdmiCompositeBandArgs)=%#x, want 0x58", size)
	}

	var sb CpuHdmiScaleBandArgs
	sbChecks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Src", unsafe.Offsetof(sb.Src), 0x00},
		{"SrcStrideWords", unsafe.Offsetof(sb.SrcStrideWords), 0x08},
		{"SrcW", unsafe.Offsetof(sb.SrcW), 0x10},
		{"FastSrcW", unsafe.Offsetof(sb.FastSrcW), 0x18},
		{"Mode", unsafe.Offsetof(sb.Mode), 0x20},
		{"CRT", unsafe.Offsetof(sb.CRT), 0x28},
		{"Format", unsafe.Offsetof(sb.Format), 0x30},
		{"Palette", unsafe.Offsetof(sb.Palette), 0x38},
		{"Dst", unsafe.Offsetof(sb.Dst), 0x40},
		{"DstStrideWords", unsafe.Offsetof(sb.DstStrideWords), 0x48},
		{"DstXOffset", unsafe.Offsetof(sb.DstXOffset), 0x50},
		{"OyBegin", unsafe.Offsetof(sb.OyBegin), 0x58},
		{"OyEnd", unsafe.Offsetof(sb.OyEnd), 0x60},
		{"DoPillarboxes", unsafe.Offsetof(sb.DoPillarboxes), 0x68},
		{"OverlayPixels", unsafe.Offsetof(sb.OverlayPixels), 0x70},
		{"OverlayStrideWords", unsafe.Offsetof(sb.OverlayStrideWords), 0x78},
		{"OverlayRowMask", unsafe.Offsetof(sb.OverlayRowMask), 0x80},
		{"OverlayFlags", unsafe.Offsetof(sb.OverlayFlags), 0x88},
		{"XIdx0", unsafe.Offsetof(sb.XIdx0), 0x90},
		{"XIdx1", unsafe.Offsetof(sb.XIdx1), 0x98},
		{"XW", unsafe.Offsetof(sb.XW), 0xa0},
		{"YIdx0", unsafe.Offsetof(sb.YIdx0), 0xa8},
		{"YIdx1", unsafe.Offsetof(sb.YIdx1), 0xb0},
		{"YW", unsafe.Offsetof(sb.YW), 0xb8},
		{"ScanGain", unsafe.Offsetof(sb.ScanGain), 0xc0},
		{"Scratch", unsafe.Offsetof(sb.Scratch), 0xc8},
	}
	for _, c := range sbChecks {
		if c.got != c.want {
			t.Fatalf("CpuHdmiScaleBandArgs.%s offset=%#x, want %#x", c.name, c.got, c.want)
		}
	}
	if size := unsafe.Sizeof(sb); size != 0xd0 {
		t.Fatalf("sizeof(CpuHdmiScaleBandArgs)=%#x, want 0xd0", size)
	}
}

func pinSlice[T any](t *testing.T, s []T) uint64 {
	t.Helper()
	if len(s) == 0 {
		return 0
	}
	ptr := unsafe.Pointer(&s[0])
	var elem T
	RegisterCpuHdmiHostBuffer(ptr, uintptr(len(s))*unsafe.Sizeof(elem))
	t.Cleanup(func() { UnregisterCpuHdmiHostBuffer(ptr) })
	return uint64(uintptr(ptr))
}

func makeCpuHdmiFakePool(t *testing.T, workers []uint64) (*Pool, *fakeBackend) {
	t.Helper()
	kernels := map[uint64]Kernel{
		uint64(KernelCpuHdmiOverlayConvert().Entry):     KernelCpuHdmiOverlayConvert(),
		uint64(KernelCpuHdmiCompositeBand().Entry):      KernelCpuHdmiCompositeBand(),
		uint64(KernelCpuHdmiScaleBand().Entry):          KernelCpuHdmiScaleBand(),
		uint64(KernelCpuHdmiCompositeFullFrame().Entry): KernelCpuHdmiCompositeFullFrame(),
		uint64(KernelCpuHdmiCopy().Entry):               KernelCpuHdmiCopy(),
	}
	slots := len(workers)
	if slots == 0 {
		slots = 1
	}
	b := newFakeBackend(slots, kernels)
	pool, err := NewPool(b)
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	online, err := pool.Start(workers)
	if err != nil {
		t.Fatalf("Start(%v): %v", workers, err)
	}
	if online != len(workers) {
		t.Fatalf("online=%d, want %d", online, len(workers))
	}
	t.Cleanup(func() { _ = pool.Shutdown() })
	return pool, b
}

func testAxisTable(srcLen, dstLen int, bilinear bool) (i0, i1, w []uint16) {
	i0 = make([]uint16, dstLen)
	i1 = make([]uint16, dstLen)
	w = make([]uint16, dstLen)
	for o := 0; o < dstLen; o++ {
		if !bilinear {
			s := uint16((o * srcLen) / dstLen)
			i0[o], i1[o], w[o] = s, s, 0
			continue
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
		idx0 := uint16(pos >> 8)
		idx1 := idx0
		if int(idx0)+1 < srcLen {
			idx1 = idx0 + 1
		}
		i0[o] = idx0
		i1[o] = idx1
		w[o] = uint16(pos & 255)
	}
	return i0, i1, w
}

func TestPoolConvertRGBAToPremultARGB(t *testing.T) {
	pool, _ := makeCpuHdmiFakePool(t, []uint64{0x100, 0x200, 0x300})
	src := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dst := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	srcAddr := pinSlice(t, src)
	dstAddr := pinSlice(t, dst)
	var rowMask [CpuHdmiOutHeight]uint8

	src[5*CpuHdmiOutWidth+10] = 0x80332211
	src[42*CpuHdmiOutWidth+300] = 0x40ABCDEF
	src[700*CpuHdmiOutWidth+1200] = 0xFF010203

	left, right, center, err := pool.ConvertRGBAToPremultARGB(
		uintptr(srcAddr), CpuHdmiOutWidth*4,
		uintptr(dstAddr), CpuHdmiOutWidth*4,
		&rowMask,
	)
	if err != nil {
		t.Fatalf("ConvertRGBAToPremultARGB: %v", err)
	}
	if !left || !right || !center {
		t.Fatalf("summary = (%v,%v,%v), want all true", left, right, center)
	}
	if got := dst[5*CpuHdmiOutWidth+10]; got != 0x80112233 {
		t.Fatalf("left argb=%#x, want 0x80112233", got)
	}
	if got := dst[42*CpuHdmiOutWidth+300]; got != 0x40EFCDAB {
		t.Fatalf("center argb=%#x, want 0x40EFCDAB", got)
	}
	if got := dst[700*CpuHdmiOutWidth+1200]; got != 0xFF030201 {
		t.Fatalf("right argb=%#x, want 0xFF030201", got)
	}
	if rowMask[42] != 1 || rowMask[5] != 0 || rowMask[700] != 0 {
		t.Fatalf("rowMask[5,42,700]=(%d,%d,%d), want (0,1,0)", rowMask[5], rowMask[42], rowMask[700])
	}

	emptyPool, backend := makeCpuHdmiFakePool(t, nil)
	clear(dst)
	clear(rowMask[:])
	left, right, center, err = emptyPool.ConvertRGBAToPremultARGB(
		uintptr(srcAddr), CpuHdmiOutWidth*4,
		uintptr(dstAddr), CpuHdmiOutWidth*4,
		&rowMask,
	)
	if err != nil || !left || !right || !center {
		t.Fatalf("emptyPool ConvertRGBAToPremultARGB=(%v,%v,%v,%v)", left, right, center, err)
	}
	if backend.localCalls == 0 {
		t.Fatalf("expected ExecLocal fallback call")
	}
}

func TestPoolCompositeOverlayBand(t *testing.T) {
	pool, _ := makeCpuHdmiFakePool(t, []uint64{0x100, 0x200, 0x300})
	game := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	overlay := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dst := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	rowMask := make([]uint8, CpuHdmiOutHeight)
	gameAddr := pinSlice(t, game)
	ovAddr := pinSlice(t, overlay)
	dstAddr := pinSlice(t, dst)
	maskAddr := pinSlice(t, rowMask)

	for i := range game {
		game[i] = 0x004080C0
	}
	overlay[10*CpuHdmiOutWidth+160+5] = 0x80402010
	overlay[10*CpuHdmiOutWidth+3] = 0x11223344
	rowMask[10] = 1

	err := pool.CompositeOverlayBand(&CpuHdmiCompositeBandArgs{
		Game:               gameAddr,
		Overlay:            ovAddr,
		Dst:                dstAddr,
		RowMask:            maskAddr,
		GameStrideWords:    CpuHdmiOutWidth,
		OverlayStrideWords: CpuHdmiOutWidth,
		DstStrideWords:     CpuHdmiOutWidth,
		DstXOffset:         CpuHdmiPictureLeft,
		OyBegin:            0,
		OyEnd:              CpuHdmiPictureHeight,
		Flags:              CpuHdmiCompositeDoPillarboxes | CpuHdmiCompositeLeftNonEmpty,
	})
	if err != nil {
		t.Fatalf("CompositeOverlayBand: %v", err)
	}
	ws := pool.Workers()
	if ws[1].JobsCompleted != 1 || ws[2].JobsCompleted != 1 {
		t.Fatalf("expected dual A76 dispatch (1 job each), got jobs=(%d,%d,%d)", ws[0].JobsCompleted, ws[1].JobsCompleted, ws[2].JobsCompleted)
	}
	if got := dst[10*CpuHdmiOutWidth+3]; got != 0xFF223344 {
		t.Fatalf("left pillarbox=%#x, want 0xff223344", got)
	}
	if got := dst[10*CpuHdmiOutWidth+1200]; got != 0xFF000000 {
		t.Fatalf("right pillarbox=%#x, want 0xff000000", got)
	}
	wantPx := kernels.CompositeOverlayPixelScalar(0x004080C0, 0x80402010)
	if got := dst[10*CpuHdmiOutWidth+160+5]; got != wantPx {
		t.Fatalf("composited pixel=%#x, want %#x", got, wantPx)
	}
	if got := dst[20*CpuHdmiOutWidth+160+5]; got != 0xFF4080C0 {
		t.Fatalf("passthrough game pixel=%#x, want 0xff4080c0", got)
	}

	// OverBlack check
	clear(dst)
	err = pool.CompositeOverlayBand(&CpuHdmiCompositeBandArgs{
		Overlay:            ovAddr,
		Dst:                dstAddr,
		RowMask:            maskAddr,
		OverlayStrideWords: CpuHdmiOutWidth,
		DstStrideWords:     CpuHdmiOutWidth,
		DstXOffset:         CpuHdmiPictureLeft,
		OyBegin:            0,
		OyEnd:              CpuHdmiPictureHeight,
		Flags:              CpuHdmiCompositeDoPillarboxes | CpuHdmiCompositeLeftNonEmpty | CpuHdmiCompositeOverBlack,
	})
	if err != nil {
		t.Fatalf("OverBlack: %v", err)
	}
	if got := dst[10*CpuHdmiOutWidth+160+5]; got != (0x80402010 | 0xff000000) {
		t.Fatalf("overblack center=%#x, want 0xff402010", got)
	}
	if got := dst[12*CpuHdmiOutWidth+160+5]; got != 0xff000000 {
		t.Fatalf("overblack empty row=%#x, want 0xff000000", got)
	}

	// FillCroppedBlk check
	clear(dst)
	err = pool.CompositeOverlayBand(&CpuHdmiCompositeBandArgs{
		Dst:     dstAddr,
		OyBegin: 0,
		OyEnd:   8,
		Flags:   CpuHdmiCompositeFillCroppedBlk,
	})
	if err != nil {
		t.Fatalf("FillCroppedBlk: %v", err)
	}
	if got := dst[7*CpuHdmiPictureWidth+959]; got != 0xff000000 {
		t.Fatalf("cropped black=%#x, want 0xff000000", got)
	}
}

func TestPoolScaleCpuHdmiBands(t *testing.T) {
	pool, _ := makeCpuHdmiFakePool(t, []uint64{0x100, 0x200, 0x300})
	emptyPool, _ := makeCpuHdmiFakePool(t, nil)

	scratchA := make([]byte, CpuHdmiScratchBytes+64)
	scratchB := make([]byte, CpuHdmiScratchBytes+64)
	_ = pinSlice(t, scratchA)
	_ = pinSlice(t, scratchB)

	palette := make([]uint32, 256)
	for i := range palette {
		palette[i] = uint32(i) | (uint32(255-i) << 8) | (uint32((i*3)&0xFF) << 16)
	}
	palAddr := pinSlice(t, palette)

	overlay := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	ovMask := make([]uint8, CpuHdmiOutHeight)
	ovAddr := pinSlice(t, overlay)
	ovMaskAddr := pinSlice(t, ovMask)
	overlay[15*CpuHdmiOutWidth+160+10] = 0x80506070
	overlay[15*CpuHdmiOutWidth+12] = 0xFF102030
	ovMask[15] = 1

	sg := make([]uint8, CpuHdmiPictureHeight)
	for oy := range sg {
		sg[oy] = uint8(192 + (oy & 0x3F))
	}
	sgAddr := pinSlice(t, sg)

	dstDual := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dstSolo := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	dstDualAddr := pinSlice(t, dstDual)
	dstSoloAddr := pinSlice(t, dstSolo)

	cases := []struct {
		name   string
		w, h   int
		mode   uint64
		crt    uint64
		format uint64
		hasOv  bool
	}{
		{"320_bilinear_crtfull_bgrx", 320, 240, CpuHdmiScaleBilinear, CpuHdmiCrtFull, CpuHdmiFormatBGRX8888, true},
		{"640_nearest_scanlines_rgb565", 640, 400, CpuHdmiScaleNearest, CpuHdmiCrtScanlines, CpuHdmiFormatRGB565, false},
		{"256_bilinear_grille_index8", 256, 192, CpuHdmiScaleBilinear, CpuHdmiCrtGrille, CpuHdmiFormatIndex8, true},
		{"720_nearest_shadow_bgrx", 720, 400, CpuHdmiScaleNearest, CpuHdmiCrtShadowMask, CpuHdmiFormatBGRX8888, false},
		{"800_bilinear_none_rgb565", 800, 600, CpuHdmiScaleBilinear, CpuHdmiCrtNone, CpuHdmiFormatRGB565, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := make([]uint32, CpuHdmiMaxSrcWidth*tc.h)
			for y := 0; y < tc.h; y++ {
				for x := 0; x < CpuHdmiMaxSrcWidth; x++ {
					src[y*CpuHdmiMaxSrcWidth+x] = uint32((x*7+y)&0xFF) |
						(uint32((y*5+x)&0xFF) << 8) |
						(uint32(((x+y)*3)&0xFF) << 16) |
						(uint32((x^y)&0xFF) << 24)
				}
			}
			srcAddr := pinSlice(t, src)
			xi0, xi1, xw := testAxisTable(tc.w, CpuHdmiPictureWidth, tc.mode == CpuHdmiScaleBilinear)
			yi0, yi1, yw := testAxisTable(tc.h, CpuHdmiPictureHeight, tc.mode == CpuHdmiScaleBilinear)
			xi0A, xi1A, xwA := pinSlice(t, xi0), pinSlice(t, xi1), pinSlice(t, xw)
			yi0A, yi1A, ywA := pinSlice(t, yi0), pinSlice(t, yi1), pinSlice(t, yw)

			makeArgs := func(dstAddr uint64, scratch []byte, oyBegin, oyEnd uint64) *CpuHdmiScaleBandArgs {
				sPtr := uintptr(unsafe.Pointer(&scratch[0]))
				sPtr = (sPtr + 63) &^ 63
				a := &CpuHdmiScaleBandArgs{
					Src:            srcAddr,
					SrcStrideWords: CpuHdmiMaxSrcWidth,
					SrcW:           uint64(tc.w),
					FastSrcW:       uint64(tc.w),
					Mode:           tc.mode,
					CRT:            tc.crt,
					Format:         tc.format,
					Palette:        palAddr,
					Dst:            dstAddr,
					DstStrideWords: CpuHdmiOutWidth,
					DstXOffset:     CpuHdmiPictureLeft,
					OyBegin:        oyBegin,
					OyEnd:          oyEnd,
					DoPillarboxes:  1,
					XIdx0:          xi0A,
					XIdx1:          xi1A,
					XW:             xwA,
					YIdx0:          yi0A,
					YIdx1:          yi1A,
					YW:             ywA,
					ScanGain:       sgAddr,
					Scratch:        uint64(sPtr),
				}
				if tc.hasOv {
					a.OverlayPixels = ovAddr
					a.OverlayStrideWords = CpuHdmiOutWidth
					a.OverlayRowMask = ovMaskAddr
					a.OverlayFlags = CpuHdmiOverlayHasOverlay | CpuHdmiOverlayLeftNonEmpty
				}
				return a
			}

			clear(dstDual)
			clear(dstSolo)
			half := uint64(CpuHdmiPictureHeight / 2)
			if err := pool.ScaleCpuHdmiBands(
				makeArgs(dstDualAddr, scratchA, 0, half),
				makeArgs(dstDualAddr, scratchB, half, CpuHdmiPictureHeight),
			); err != nil {
				t.Fatalf("dual: %v", err)
			}
			if err := emptyPool.ScaleCpuHdmiBands(
				makeArgs(dstSoloAddr, scratchA, 0, half),
				makeArgs(dstSoloAddr, scratchB, half, CpuHdmiPictureHeight),
			); err != nil {
				t.Fatalf("solo: %v", err)
			}
			for i := range dstDual {
				if dstDual[i] != dstSolo[i] {
					t.Fatalf("pixel %d mismatch: dual=%#x solo=%#x", i, dstDual[i], dstSolo[i])
				}
			}
		})
	}
}

func TestCpuHdmiCompositeFullFrame(t *testing.T) {
	var cf CpuHdmiCompositeFullFrameArgs
	if unsafe.Offsetof(cf.Src) != 0x00 || unsafe.Offsetof(cf.Overlay) != 0x08 ||
		unsafe.Offsetof(cf.Dst) != 0x10 || unsafe.Offsetof(cf.SrcStrideWords) != 0x18 ||
		unsafe.Offsetof(cf.OverlayStrideWords) != 0x20 || unsafe.Offsetof(cf.DstStrideWords) != 0x28 ||
		unsafe.Offsetof(cf.RowMask) != 0x30 || unsafe.Offsetof(cf.Flags) != 0x38 ||
		unsafe.Offsetof(cf.Height) != 0x40 || unsafe.Sizeof(cf) != 0x48 {
		t.Fatalf("CpuHdmiCompositeFullFrameArgs layout mismatch (size=%#x)", unsafe.Sizeof(cf))
	}

	const h = 4
	srcFull := make([]uint32, CpuHdmiOutWidth*h)
	ov := make([]uint32, CpuHdmiOutWidth*h)
	dst := make([]uint32, CpuHdmiOutWidth*h)
	var rowMask [CpuHdmiOutHeight]uint8
	for y := 0; y < h; y++ {
		for x := 0; x < CpuHdmiOutWidth; x++ {
			srcFull[y*CpuHdmiOutWidth+x] = 0x00102030
		}
	}
	// Overlay: solid opaque blue on left pillarbox row 0, 50% red in center row 1, transparent row 2.
	ov[0] = 0xFF0000FF
	ov[1*CpuHdmiOutWidth+CpuHdmiPictureLeft+5] = 0x80FF0000
	rowMask[1] = 1

	args := CpuHdmiCompositeFullFrameArgs{
		Src:                pinSlice(t, srcFull),
		Overlay:            pinSlice(t, ov),
		Dst:                pinSlice(t, dst),
		SrcStrideWords:     CpuHdmiOutWidth,
		OverlayStrideWords: CpuHdmiOutWidth,
		DstStrideWords:     CpuHdmiOutWidth,
		RowMask:            pinSlice(t, rowMask[:]),
		Flags:              CpuHdmiFullFrameLeftNonEmpty | CpuHdmiFullFrameRightNonEmpty,
		Height:             h,
	}
	if rows := ExecuteCpuHdmiCompositeFullFrameScalar(&args); rows != h {
		t.Fatalf("rows=%d, want %d", rows, h)
	}
	if dst[0] != 0xFF0000FF {
		t.Fatalf("left overlay pixel=%#x, want 0xff0000ff", dst[0])
	}
	if got := dst[1*CpuHdmiOutWidth+CpuHdmiPictureLeft+5]; got != kernels.CompositeOverlayPixelScalar(0x00102030, 0x80FF0000) {
		t.Fatalf("center blended pixel=%#x", got)
	}
	if got := dst[2*CpuHdmiOutWidth+CpuHdmiPictureLeft+5]; got != 0xFF102030 {
		t.Fatalf("unmodified center pixel=%#x, want 0xff102030", got)
	}
	// Cropped 960 mode clears pillarboxes where overlay is empty and copies overlay where non-empty.
	srcCrop := make([]uint32, CpuHdmiPictureWidth*h)
	for i := range srcCrop {
		srcCrop[i] = 0x00405060
	}
	args.Src = pinSlice(t, srcCrop)
	args.SrcStrideWords = CpuHdmiPictureWidth
	args.Flags = CpuHdmiFullFrameLeftNonEmpty | CpuHdmiFullFrameCropped960
	ExecuteCpuHdmiCompositeFullFrameScalar(&args)
	if dst[0] != 0xFF0000FF || dst[CpuHdmiPictureLeft+CpuHdmiPictureWidth] != 0xFF000000 {
		t.Fatalf("cropped pillarboxes wrong: left=%#x right=%#x", dst[0], dst[CpuHdmiPictureLeft+CpuHdmiPictureWidth])
	}
	if dst[CpuHdmiPictureLeft] != 0xFF405060 {
		t.Fatalf("cropped center=%#x, want 0xff405060", dst[CpuHdmiPictureLeft])
	}
}

// Both halves of a full picture run on the Cortex-A76 workers, or on the
// slots that a core has leased, and never on CPU 0.
func TestCompositeFullFrameBandsOnWorkers(t *testing.T) {
	const stride = CpuHdmiOutWidth + 64
	src := make([]uint32, stride*CpuHdmiOutHeight)
	for i := range src {
		src[i] = uint32(i) * 2654435761
	}
	dst := make([]uint32, CpuHdmiOutWidth*CpuHdmiOutHeight)
	srcAddr, dstAddr := pinSlice(t, src), pinSlice(t, dst)
	half := func(begin uint64) *CpuHdmiCompositeFullFrameArgs {
		return &CpuHdmiCompositeFullFrameArgs{
			Src: srcAddr + begin*stride*4, SrcStrideWords: stride,
			Dst: dstAddr + begin*CpuHdmiOutWidth*4, DstStrideWords: CpuHdmiOutWidth,
			Height: CpuHdmiOutHeight / 2,
		}
	}
	pool, backend := makeCpuHdmiFakePool(t, []uint64{0x100, 0x200, 0x300})
	check := func(run func(a, b *CpuHdmiCompositeFullFrameArgs) error) {
		t.Helper()
		clear(dst)
		if err := run(half(0), half(CpuHdmiOutHeight/2)); err != nil {
			t.Fatal(err)
		}
		for i, got := range dst {
			if want := src[i/CpuHdmiOutWidth*stride+i%CpuHdmiOutWidth] | 0xFF000000; got != want {
				t.Fatalf("pixel %d = %08x, want %08x", i, got, want)
			}
		}
		if backend.localCalls != 0 {
			t.Fatal("CPU 0 copied the picture")
		}
	}
	check(pool.CompositeFullFrameBands)
	if ws := pool.Workers(); ws[1].JobsCompleted != 1 || ws[2].JobsCompleted != 1 {
		t.Fatalf("the Cortex-A76 workers did %d and %d jobs, want 1 each", ws[1].JobsCompleted, ws[2].JobsCompleted)
	}
	sess, err := pool.AcquireSlotSession(DefaultTopologyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Stop()
	check(sess.CompositeFullFrameBands)
}

// Like the full picture, a copy never runs on CPU 0, and it changes no bit.
func TestCopyBandsOnWorkers(t *testing.T) {
	var a CpuHdmiCopyArgs
	if unsafe.Offsetof(a.Dst) != 0x00 || unsafe.Offsetof(a.Src) != 0x08 || unsafe.Offsetof(a.Words) != 0x10 {
		t.Fatal("CpuHdmiCopyArgs layout mismatch")
	}
	src, dst := make([]uint32, 1001), make([]uint32, 1002)
	for i := range src {
		src[i] = uint32(i) * 2654435761
	}
	srcAddr, dstAddr := pinSlice(t, src), pinSlice(t, dst)
	pool, backend := makeCpuHdmiFakePool(t, []uint64{0x100, 0x200, 0x300})
	check := func(run func(a, b *CpuHdmiCopyArgs) error) {
		t.Helper()
		clear(dst)
		if err := run(&CpuHdmiCopyArgs{Dst: dstAddr, Src: srcAddr, Words: 500},
			&CpuHdmiCopyArgs{Dst: dstAddr + 2000, Src: srcAddr + 2000, Words: 501}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(dst[:1001], src) || dst[1001] != 0 {
			t.Fatal("the copy differs")
		}
		if backend.localCalls != 0 {
			t.Fatal("CPU 0 made the copy")
		}
	}
	check(pool.CopyCpuHdmiBands)
	sess, err := pool.AcquireSlotSession(DefaultTopologyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Stop()
	check(sess.CopyCpuHdmiBands)
}
