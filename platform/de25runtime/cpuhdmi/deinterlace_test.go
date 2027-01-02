// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"testing"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

func TestParseCaptureDimsLegacyProgressive(t *testing.T) {
	dims := uint32(320) | uint32(240)<<16
	w, h, interlaced, fieldOdd := ParseCaptureDims(dims)
	if w != 320 || h != 240 || interlaced || fieldOdd {
		t.Fatalf("legacy dims = (%d,%d,%v,%v)", w, h, interlaced, fieldOdd)
	}
	if PackCaptureDims(320, 240, false, false) != dims {
		t.Fatalf("progressive pack changed historical dims word")
	}
}

func TestParseCaptureDimsInterlacedFlags(t *testing.T) {
	even := PackCaptureDims(640, 240, true, false)
	odd := PackCaptureDims(640, 240, true, true)
	w, h, interlaced, fieldOdd := ParseCaptureDims(even)
	if w != 640 || h != 240 || !interlaced || fieldOdd {
		t.Fatalf("even field dims = (%d,%d,%v,%v)", w, h, interlaced, fieldOdd)
	}
	w, h, interlaced, fieldOdd = ParseCaptureDims(odd)
	if w != 640 || h != 240 || !interlaced || !fieldOdd {
		t.Fatalf("odd field dims = (%d,%d,%v,%v)", w, h, interlaced, fieldOdd)
	}
	if even == uint32(640)|uint32(240)<<16 {
		t.Fatalf("interlaced pack left flags clear")
	}
}

func fillField(width, height int, pixel uint32) []uint32 {
	out := make([]uint32, width*height)
	for i := range out {
		out[i] = pixel
	}
	return out
}

func TestDeinterlacePhaseAlignedBobNoBounce(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	const w, h = 8, 4
	even := fillField(w, h, 0x00000000)
	odd := fillField(w, h, 0x00000000)
	// A one-pixel bar on field line 1. Even field places it on woven row 2;
	// odd field places it on woven row 3. Scaling each 4-line field with the
	// same LUT would put both bars on the same output row and bounce.
	for x := 0; x < w; x++ {
		even[1*w+x] = 0x00FFFFFF
		odd[1*w+x] = 0x00FFFFFF
	}
	if _, ok := d.Process(1, w, h, false, even); !ok {
		t.Fatal("even field process failed")
	}
	evenWoven := append([]uint32(nil), d.woven[:w*h*2]...)
	if _, ok := d.Process(2, w, h, true, odd); !ok {
		t.Fatal("odd field process failed")
	}
	oddWoven := d.woven[:w*h*2]
	if evenWoven[2*w] != 0x00FFFFFF {
		t.Fatalf("even field bar landed on woven row 2? got %#x", evenWoven[2*w])
	}
	if oddWoven[3*w] != 0x00FFFFFF {
		t.Fatalf("odd field bar landed on woven row 3? got %#x", oddWoven[3*w])
	}
	if evenWoven[3*w] == 0x00FFFFFF && oddWoven[2*w] == 0x00FFFFFF {
		t.Fatalf("phase alignment collapsed both fields onto the same woven rows")
	}
}

func TestDeinterlaceStaticWeaveNoFlicker(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	const w, h = 8, 4
	even := fillField(w, h, 0x00000000)
	odd := fillField(w, h, 0x00000000)
	for x := 0; x < w; x++ {
		even[1*w+x] = 0x00FFFFFF // woven row 2
		odd[1*w+x] = 0x00FFFFFF  // woven row 3
	}
	if _, ok := d.Process(1, w, h, false, even); !ok {
		t.Fatal("first even")
	}
	if _, ok := d.Process(2, w, h, true, odd); !ok {
		t.Fatal("first odd")
	}
	// Second even field is identical: static weave must keep both bars.
	if _, ok := d.Process(3, w, h, false, even); !ok {
		t.Fatal("second even")
	}
	woven := d.woven[:w*h*2]
	if woven[2*w] != 0x00FFFFFF || woven[3*w] != 0x00FFFFFF {
		t.Fatalf("static weave lost a 1-px line: row2=%#x row3=%#x", woven[2*w], woven[3*w])
	}
}

func TestDeinterlaceOddFieldBobFillsBetweenOddLines(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	const w, h = 1, 3
	odd := []uint32{0x00000000, 0x00000064, 0x000000C8} // 0, 100, 200
	if _, ok := d.Process(1, w, h, true, odd); !ok {
		t.Fatal("odd field process failed")
	}
	woven := d.woven[:w*h*2]
	// Odd line i lands on woven row 2i+1. Missing even row 2 sits between
	// odd lines 0 and 1 (woven rows 1 and 3), so it must average 0 and 100.
	if woven[1] != 0 || woven[3] != 0x64 || woven[5] != 0xC8 {
		t.Fatalf("odd field lines misplaced: %#x %#x %#x", woven[1], woven[3], woven[5])
	}
	if woven[0] != 0 {
		t.Fatalf("odd field top fill = %#x, want first odd line", woven[0])
	}
	if woven[2] != 0x32 {
		t.Fatalf("odd field missing row 2 = %#x, want average of odd lines 0 and 1", woven[2])
	}
	if woven[4] != 0x96 {
		t.Fatalf("odd field missing row 4 = %#x, want average of odd lines 1 and 2", woven[4])
	}
}

func TestDeinterlaceMotionFallsBackToBob(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	const w, h = 8, 4
	evenA := fillField(w, h, 0x00000010)
	oddA := fillField(w, h, 0x00000010)
	evenB := fillField(w, h, 0x00F00000)
	if _, ok := d.Process(1, w, h, false, evenA); !ok {
		t.Fatal("even A")
	}
	if _, ok := d.Process(2, w, h, true, oddA); !ok {
		t.Fatal("odd A")
	}
	if _, ok := d.Process(3, w, h, false, evenB); !ok {
		t.Fatal("even B")
	}
	woven := d.woven[:w*h*2]
	// Moving even field must not keep the previous even colour on even rows.
	if woven[0] != 0x00F00000 {
		t.Fatalf("motion weave left stale even pixels: %#x", woven[0])
	}
}

func TestDeinterlaceDropAndSameParityAndModeSwitch(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	const w, h = 4, 2
	even := fillField(w, h, 0x00000011)
	odd := fillField(w, h, 0x00000022)
	if _, ok := d.Process(1, w, h, false, even); !ok {
		t.Fatal("even")
	}
	// Drop the odd field and present another even field: bob, no weave.
	if _, ok := d.Process(3, w, h, false, even); !ok {
		t.Fatal("repeated even after drop")
	}
	if d.woven[0] != 0x00000011 {
		t.Fatalf("same-parity recovery lost current field")
	}
	// Sequence wrap: 0xFFFFFFFF then 1 is adjacent.
	d.reset()
	if _, ok := d.Process(0xFFFFFFFF, w, h, false, even); !ok {
		t.Fatal("wrap even")
	}
	if _, ok := d.Process(1, w, h, true, odd); !ok {
		t.Fatal("wrap odd")
	}
	if d.woven[0] != 0x00000011 || d.woven[w] != 0x00000022 {
		t.Fatalf("wrap weave failed: %#x %#x", d.woven[0], d.woven[w])
	}
	// Geometry change resets history and bobs the new field.
	wide := fillField(8, h, 0x00000033)
	if _, ok := d.Process(2, 8, h, false, wide); !ok {
		t.Fatal("mode switch")
	}
	if d.wovenW != 8 || d.woven[0] != 0x00000033 {
		t.Fatalf("mode switch did not rebuild woven frame")
	}
}

func TestProgressiveScaleUnchangedByZeroFlags(t *testing.T) {
	w, h, interlaced, _ := ParseCaptureDims(uint32(320) | uint32(240)<<16)
	if interlaced || w != 320 || h != 240 {
		t.Fatalf("zero flags must stay progressive")
	}
}

func TestParseCaptureDimsMasksReservedBits(t *testing.T) {
	dims := uint32(0xFC00) | uint32(640) | uint32(240)<<16 | uint32(0x3F)<<26
	w, h, interlaced, fieldOdd := ParseCaptureDims(dims)
	if w != 640 || h != 240 || !interlaced || !fieldOdd {
		t.Fatalf("masked dims = (%d,%d,%v,%v)", w, h, interlaced, fieldOdd)
	}
}

func TestDeinterlaceModeSwitch240pTo480i(t *testing.T) {
	d := newDeinterlacer()
	defer d.Close()
	prog := fillField(8, 8, 0x00000044)
	if _, ok := d.Process(1, 8, 8, false, prog); !ok {
		t.Fatal("progressive-sized field")
	}
	d.reset()
	even := fillField(8, 4, 0x00000011)
	odd := fillField(8, 4, 0x00000022)
	if _, ok := d.Process(2, 8, 4, false, even); !ok {
		t.Fatal("480i even after 240p")
	}
	if _, ok := d.Process(3, 8, 4, true, odd); !ok {
		t.Fatal("480i odd")
	}
	if d.woven[0] != 0x00000011 || d.woven[8] != 0x00000022 {
		t.Fatalf("mode switch weave failed: %#x %#x", d.woven[0], d.woven[8])
	}
}

func TestPackedFieldUsesCaptureStride(t *testing.T) {
	const stride = CaptureStrideWordsBGR888 * 4
	pixels := make([]byte, 2*stride)
	copy(pixels, []byte{3, 2, 1, 6, 5, 4})
	copy(pixels[stride:], []byte{9, 8, 7, 12, 11, 10})
	base := unsafe.Pointer(&pixels[0])
	kernels.RegisterCpuHdmiHostBuffer(base, uintptr(len(pixels)))
	defer kernels.UnregisterCpuHdmiHostBuffer(base)
	var dst [4]uint32
	if !decodeCaptureFieldBGRX(uintptr(base), FormatBGR888, 2, 2, nil, dst[:]) || dst != [4]uint32{0x010203, 0x040506, 0x070809, 0x0a0b0c} {
		t.Fatalf("unpacked field = %#x", dst)
	}
}
