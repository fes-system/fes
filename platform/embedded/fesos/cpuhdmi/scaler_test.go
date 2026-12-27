// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"testing"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

func TestParsersAndStrings(t *testing.T) {
	for _, s := range []string{"", "bilinear", "nearest"} {
		m, err := ParseScaleMode(s)
		if err != nil {
			t.Fatalf("ParseScaleMode(%q): %v", s, err)
		}
		if s != "" && m.String() != s {
			t.Fatalf("ScaleMode(%q).String()=%q", s, m.String())
		}
	}
	if _, err := ParseScaleMode("cubic"); err == nil {
		t.Fatalf("expected error for invalid scale mode")
	}

	for _, s := range []string{"", "none", "scanlines", "grille", "shadow_mask", "crt_full"} {
		c, err := ParseCRTMode(s)
		if err != nil {
			t.Fatalf("ParseCRTMode(%q): %v", s, err)
		}
		if s != "" && c.String() != s {
			t.Fatalf("CRTMode(%q).String()=%q", s, c.String())
		}
	}
	if _, err := ParseCRTMode("phosphor"); err == nil {
		t.Fatalf("expected error for invalid CRT mode")
	}

	for _, s := range []string{"", "frame", "stripe", "beam"} {
		p, err := ParsePresentMode(s)
		if err != nil {
			t.Fatalf("ParsePresentMode(%q): %v", s, err)
		}
		if s != "" && p.String() != s {
			t.Fatalf("PresentMode(%q).String()=%q", s, p.String())
		}
	}
	if _, err := ParsePresentMode("vsync"); err == nil {
		t.Fatalf("expected error for invalid present mode")
	}
}

func TestComputeAxisSampleAndSourceRows(t *testing.T) {
	i0, i1, w := ComputeAxisSample(0, 320, 960, ScaleBilinear)
	if i0 != 0 || i1 != 1 || w != 0 {
		t.Fatalf("o=0 320->960 = (%d,%d,%d), want (0,1,0)", i0, i1, w)
	}
	i0, i1, w = ComputeAxisSample(2, 320, 960, ScaleBilinear)
	if i0 != 0 || i1 != 1 || w != 85 {
		t.Fatalf("o=2 320->960 = (%d,%d,%d), want (0,1,85)", i0, i1, w)
	}

	sy0, sy1 := SourceRowsForBand(240, PictureHeight, ScaleBilinear, CRTNone, 0, 90)
	if sy0 != 0 || sy1 <= sy0 || sy1 > 32 {
		t.Fatalf("SourceRowsForBand(none 0..90) = [%d,%d)", sy0, sy1)
	}
	syFull0, syFull1 := SourceRowsForBand(240, PictureHeight, ScaleBilinear, CRTFull, 0, 90)
	if syFull0 != 0 || syFull1 <= sy1 {
		t.Fatalf("SourceRowsForBand(crt_full 0..90) = [%d,%d), expected larger halo than [%d,%d)",
			syFull0, syFull1, sy0, sy1)
	}

	if g := ComputeScanlineGain(0, 240, PictureHeight); g < 120 {
		t.Fatalf("scanline gain=%d < 120", g)
	}
}

func TestSelfTestOnHardwareWithScalarPool(t *testing.T) {
	// nil pool returns explicit error
	if _, err := SelfTestOnHardware(nil); err == nil {
		t.Fatalf("expected error on nil pool")
	}
}

func TestScalerOverlayOverBlackAndCrop(t *testing.T) {
	s := NewScaler(nil)
	defer s.Close()

	dst := make([]uint32, OutWidth*OutHeight)
	dstPtr := unsafe.Pointer(&dst[0])
	smp.RegisterCpuHdmiHostBuffer(dstPtr, uintptr(len(dst))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(dstPtr)

	if err := s.FillCroppedBlack(uintptr(dstPtr)); err != nil {
		t.Fatalf("FillCroppedBlack: %v", err)
	}
	if dst[PictureWidth*PictureHeight-1] != 0xFF000000 {
		t.Fatalf("cropped pixel=%#x, want 0xff000000", dst[PictureWidth*PictureHeight-1])
	}

	ov := make([]uint32, OutWidth*OutHeight)
	ovPtr := unsafe.Pointer(&ov[0])
	smp.RegisterCpuHdmiHostBuffer(ovPtr, uintptr(len(ov))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(ovPtr)

	ov[5*OutWidth+4] = 0x11223344
	ov[5*OutWidth+PictureLeft+7] = 0xFF556677
	view := &OverlayView{
		Pixels:            uintptr(ovPtr),
		StrideWords:       OutWidth,
		LeftNonEmpty:      true,
		CenterNonEmpty:    true,
		RowCenterNonEmpty: [OutHeight]uint8{5: 1},
	}
	clear(dst)
	if err := s.CompositeOverlayOverBlack(view, uintptr(dstPtr), OutWidth, 0, PictureHeight); err != nil {
		t.Fatalf("CompositeOverlayOverBlack: %v", err)
	}
	if dst[5*OutWidth+4] != 0xFF223344 {
		t.Fatalf("left pill=%#x, want 0xff223344", dst[5*OutWidth+4])
	}
	if dst[5*OutWidth+PictureLeft+7] != 0xFF556677 {
		t.Fatalf("center=%#x, want 0xff556677", dst[5*OutWidth+PictureLeft+7])
	}
}
