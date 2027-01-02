// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

// Each side has a unique colour. A mirror, a reversed turn, and reusing a
// previous game's orientation produce different corner pixels.
func TestArcadeTurnPresentation(t *testing.T) {
	b := newFakeWorkerBackend(t)
	w := NewWorker(nil, b)
	cfg := DefaultConfig()
	cfg.Scale = ScaleNearest
	cfg.CRT = CRTNone
	cfg.Mode = ModeFrame
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer w.Stop(context.Background())
	for i, tc := range []struct {
		turn   uint8
		want   [4]byte
		aspect bool
	}{
		{1, [4]byte{1, 3, 4, 6}, false},
		{2, [4]byte{4, 1, 6, 3}, true},
		{3, [4]byte{3, 6, 1, 4}, true},
		{4, [4]byte{6, 4, 3, 1}, false},
		{0, [4]byte{1, 3, 4, 6}, false},
	} {
		w.SetArcadeTurn(tc.turn)
		seq := uint32(10 + i)
		slot := i % CaptureSlotCount
		publishFakeSlot(b, slot, seq, 3, 2, FormatBGRX8888, func(pixels []uint32) {
			for y := 0; y < 2; y++ {
				for x := 0; x < 3; x++ {
					pixels[CaptureStrideWordsBGRX*y+x] = uint32(y*3+x+1) << 16
				}
			}
		})
		waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == seq }, "arcade frame")
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		frame, err := w.CaptureFrame(ctx, "display")
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		x := PictureLeft
		if tc.aspect {
			x = (OutWidth - 540) / 2
		}
		pixel := func(x, y int) byte { return frame.RGB24[3*(y*int(frame.Width)+x)] }
		corners := [4]byte{pixel(x, 0), pixel(OutWidth-1-x, 0), pixel(x, OutHeight-1), pixel(OutWidth-1-x, OutHeight-1)}
		if corners != tc.want {
			t.Fatalf("turn %d: corners %v, want %v", tc.turn, corners, tc.want)
		}
		raw, err := w.CaptureFrame(context.Background(), "raw")
		if err != nil || raw.Width != 3 || raw.Height != 2 || !slices.Equal(raw.RGB24[:3], []byte{1, 0, 0}) {
			t.Fatalf("turn %d changed raw output: %v", tc.turn, err)
		}
	}
}

// A fast core may wrap the capture ring while the CPU scales a private
// copy. Invalidate the source at every scanout clean, before publication.
type recyclingArcadeBackend struct{ *fakeWorkerBackend }

func (b recyclingArcadeBackend) CleanScanoutRange(int, uintptr) {
	b.capTrailers[0][trailerMagicWord].Store(0)
}

func TestArcadeTurnSurvivesSlotReuseDuringScale(t *testing.T) {
	b := newFakeWorkerBackend(t)
	w := NewWorker(nil, recyclingArcadeBackend{b})
	w.SetArcadeTurn(3)
	cfg := DefaultConfig()
	cfg.Mode = ModeBeam
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer w.Stop(context.Background())
	publishFakeSlot(b, 0, 25, 3, 2, FormatBGRX8888, func(pixels []uint32) {
		pixels[2] = 0xff0000
	})
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 25 }, "rotated snapshot after capture slot reuse")
}

// A 3-pixel packed row ends in a partial word. The core can recycle
// the whole padded slot as soon as the worker accepts the snapshot.
func TestArcadePackedSnapshot(t *testing.T) {
	var src [8]uint32
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(&src[0])), len(src)*4)
	for i := 0; i < 6; i++ {
		bytes[(i/3)*16+(i%3)*3] = byte(i + 1)
	}
	kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&src[0]), uintptr(len(bytes)))
	defer kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&src[0]))
	var picture arcadePicture
	if !picture.snapshot(uintptr(unsafe.Pointer(&src[0])), 4, 3, 2, FormatBGR888) {
		t.Fatal("snapshot failed")
	}
	defer kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&picture.output[0]))
	clear(src[:])
	if !picture.orient(3, 2, 3, FormatBGR888, nil) || !slices.Equal(picture.output, []uint32{3, 6, 2, 5, 1, 4}) {
		t.Fatalf("counterclockwise packed picture after reuse: %v", picture.output)
	}
}

func TestPackedArcadeRotation(t *testing.T) {
	for _, width := range []int{3, 4, 383, 384} {
		height := 5
		if width == 384 {
			height = 224
		}
		stride := (width+1)/2 + 1
		data := make([]uint32, stride*height)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				data[y*stride+x/2] |= uint32(uint16((y*width+x)*37)) << ((x & 1) * 16)
			}
		}
		ptr := unsafe.Pointer(&data[0])
		kernels.RegisterCpuHdmiHostBuffer(ptr, uintptr(len(data))*4)
		ref := make([]uint32, width*height)
		if !decodeStridedCapture(uintptr(ptr), uint64(stride), FormatRGB565, width, height, nil, ref) {
			t.Fatal("decode")
		}
		var pic arcadePicture
		for _, turn := range []uint8{2, 3, 4} {
			if !pic.snapshot(uintptr(ptr), uint64(stride), width, height, FormatRGB565) || !pic.orient(width, height, turn, FormatRGB565, nil) {
				t.Fatal("orient")
			}
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					dst := x*height + height - 1 - y
					if turn == 3 {
						dst = (width-1-x)*height + y
					}
					if turn == 4 {
						dst = width*height - 1 - (y*width + x)
					}
					if ref[y*width+x] != pic.output[dst] {
						t.Fatalf("width=%d turn=%d x=%d y=%d", width, turn, x, y)
					}
				}
			}
		}
		pic.close()
		kernels.UnregisterCpuHdmiHostBuffer(ptr)
	}
}
