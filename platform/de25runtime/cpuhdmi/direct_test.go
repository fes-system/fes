// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"image"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

type directBackend struct {
	*fakeWorkerBackend
	frames []uint32
}

func (b *directBackend) Open() (Mapping, error) {
	m, err := b.fakeWorkerBackend.Open()
	m.DirectFrames = uintptr(unsafe.Pointer(&b.frames[0]))
	return m, err
}

func (b *directBackend) commit(slot int, seq, offset, stride, dims uint32) {
	tr := &b.capTrailers[slot]
	tr[trailerSeqWord].Store(0)
	for word, v := range map[int]uint32{trailerDimsWord: 0, progressLoWord: 0, progressHiWord: 0,
		trailerMagicWord: CaptureMagicDirect, directOffsetWord: offset, directStrideWord: stride, directDimsWord: dims} {
		tr[word].Store(v)
	}
	tr[trailerSeqWord].Store(seq)
}

// A core's own 1280x720 picture is copied as it is, whatever the scaling, and
// the core can go back and forth between it and its captured picture.
func TestWorkerDirectFrames(t *testing.T) {
	const stride = 1344
	const dims = OutHeight<<16 | OutWidth
	for _, mode := range []PresentMode{ModeFrame, ModeStripe, ModeBeam} {
		t.Run(mode.String(), func(t *testing.T) {
			b := &directBackend{newFakeWorkerBackend(t), make([]uint32, 2*0x400000/4)}
			for i := range b.frames {
				b.frames[i] = uint32(i) * 2654435761 // the top byte is not alpha
			}
			p := unsafe.Pointer(&b.frames[0])
			kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(b.frames))*4)
			t.Cleanup(func() { kernels.UnregisterCpuHdmiHostBuffer(p) })
			if mode == ModeBeam {
				b.capTrailers[0][beaconWord].Store(1<<10 | 730)
				b.capTrailers[0][beaconMagicWord].Store(RasterBeaconMagic)
			}
			w := NewWorker(nil, b)
			cfg := DefaultConfig()
			cfg.Mode, cfg.CRT = mode, CRTScanlines
			if err := w.Start(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			seq := uint32(0)
			shown := func(want image.Rectangle) {
				t.Helper()
				waitUntil(t, 5*time.Second, func() bool { return w.Status().LastSourceSequence == seq }, "the frame")
				if got := w.Picture(); got != want {
					t.Fatalf("picture %v, want %v", got, want)
				}
			}
			captured := func() {
				t.Helper()
				seq++
				b.publishCapturedFrame(int(seq%3), seq, 320, 240, CaptureMagicBGRX, 0x00102030)
				shown(image.Rect(160, 0, 1120, 720))
			}
			direct := func(offset uint32) {
				t.Helper()
				seq++
				b.commit(int(seq%3), seq, DirectWindowOffset+offset, stride*4, dims)
				shown(image.Rect(0, 0, 1280, 720))
				frame, err := w.CaptureFrame(context.Background(), "display")
				if err != nil {
					t.Fatal(err)
				}
				raw, err := w.CaptureFrame(context.Background(), "raw")
				if err != nil || raw.CaptureFormat != "fvd1" || raw.Width != OutWidth || raw.Height != OutHeight {
					t.Fatalf("raw frame %s %dx%d: %v", raw.CaptureFormat, raw.Width, raw.Height, err)
				}
				for i := range OutWidth * OutHeight {
					v := b.frames[int(offset/4)+i/OutWidth*stride+i%OutWidth]
					want := [3]byte{byte(v >> 16), byte(v >> 8), byte(v)}
					if [3]byte(frame.RGB24[3*i:]) != want || [3]byte(raw.RGB24[3*i:]) != want {
						t.Fatalf("pixel %d: display %x raw %x want %x", i, frame.RGB24[3*i:3*i+3], raw.RGB24[3*i:3*i+3], want)
					}
				}
			}
			captured()
			direct(0)
			direct(0x400000) // a page flip
			captured()
			direct(64)

			// The core has begun the next picture: the last one is still readable.
			b.capTrailers[seq%3][trailerSeqWord].Store(0)
			b.frames[16]++
			raw, err := w.CaptureFrame(context.Background(), "raw")
			if v := b.frames[16] - 1; err != nil || raw.Sequence != seq || [3]byte(raw.RGB24) != [3]byte{byte(v >> 16), byte(v >> 8), byte(v)} {
				t.Fatalf("raw frame during a change: sequence %d, want %d: %v", raw.Sequence, seq, err)
			}
			direct(0)

			// With the menu over it, raw is still the core's picture.
			menu := make([]uint32, OutWidth*OutHeight)
			menu[0] = 0xFFCC3344
			mp := unsafe.Pointer(&menu[0])
			kernels.RegisterCpuHdmiHostBuffer(mp, uintptr(len(menu))*4)
			defer kernels.UnregisterCpuHdmiHostBuffer(mp)
			w.SetOverlay(&OverlayView{Pixels: uintptr(mp), StrideWords: OutWidth, LeftNonEmpty: true})
			for source, v := range map[string]uint32{"raw": b.frames[0], "display": menu[0]} {
				waitUntil(t, 5*time.Second, func() bool {
					f, err := w.CaptureFrame(context.Background(), source)
					return err == nil && [3]byte(f.RGB24) == [3]byte{byte(v >> 16), byte(v >> 8), byte(v)}
				}, source+" under the menu")
			}
			w.SetOverlay(nil)

			presented := w.Status().FramesPresented
			for _, bad := range [][3]uint32{{0, 5120, dims}, {DirectWindowOffset + 4, 5120, dims}, {DirectWindowOffset, 5056, dims},
				{DirectWindowOffset, 5124, dims}, {0x10000000 - 5120*719, 5120, dims}, {DirectWindowOffset, 0xFFFFFFC0, dims},
				{0xFFFFFFC0, 5120, dims}, {DirectWindowOffset, 5120, 600<<16 | 800}} {
				b.commit(int((seq+1)%3), seq+1, bad[0], bad[1], bad[2])
				time.Sleep(5 * time.Millisecond)
			}
			if st := w.Status(); st.FramesPresented != presented || st.State != "running" {
				t.Fatalf("a refused description was shown: %+v", st)
			}
			if err := w.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDirectFrameOverlay(t *testing.T) {
	src, over, out := make([]uint32, OutWidth*OutHeight), make([]uint32, OutWidth*OutHeight), make([]uint32, OutWidth*OutHeight)
	for _, buf := range [][]uint32{src, over, out} {
		p := unsafe.Pointer(&buf[0])
		kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(buf))*4)
		defer kernels.UnregisterCpuHdmiHostBuffer(p)
	}
	for i := range src {
		src[i] = 0x55C08040
	}
	view := &OverlayView{Pixels: uintptr(unsafe.Pointer(&over[0])), StrideWords: OutWidth, LeftNonEmpty: true}
	view.RowCenterNonEmpty[100], view.RowCenterNonEmpty[500] = 1, 1
	over[100*OutWidth+640], over[500*OutWidth+640] = 0x80402010, 0x80402010 // half covered
	over[200*OutWidth+5] = 0xFF010203                                       // in the left side strip
	s := NewScaler(nil)
	defer s.Close()
	if err := s.CopyDirectFrame(uintptr(unsafe.Pointer(&src[0])), OutWidth, uintptr(unsafe.Pointer(&out[0])), view); err != nil {
		t.Fatal(err)
	}
	for i, got := range out {
		want := uint32(0xFFC08040)
		switch i {
		case 100*OutWidth + 640, 500*OutWidth + 640:
			// (256 - 128 - 1) / 256 of the picture under the overlay's colour
			want = 0xFF000000 | (0x40+0xC0*127>>8)<<16 | (0x20+0x80*127>>8)<<8 | (0x10 + 0x40*127>>8)
		case 200*OutWidth + 5:
			want = 0xFF010203
		}
		if got != want {
			t.Fatalf("pixel %d = %08x, want %08x", i, got, want)
		}
	}
}

func TestRacedDirectCapture(t *testing.T) {
	b := &racingBackend{fakeWorkerBackend: newFakeWorkerBackend(t), seqReads: 1}
	src := make([]uint32, OutWidth*OutHeight)
	src[0], src[len(src)-1] = 0xFF112233, 0xFF445566
	p := unsafe.Pointer(&src[0])
	kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(src))*4)
	defer kernels.UnregisterCpuHdmiHostBuffer(p)
	b.capTrailers[0][trailerSeqWord].Store(1)
	b.capTrailers[0][trailerMagicWord].Store(CaptureMagicDirect)
	s := NewScaler(nil)
	defer s.Close()
	frame := capturedFrame{sequence: 1, format: FormatDirect, pixels: uintptr(p), strideWords: OutWidth}
	if _, ok := captureDirectFrameRGB24(b, s, frame); ok {
		t.Fatal("a raced frame was taken")
	}
	got, ok := captureDirectFrameRGB24(b, s, frame)
	if !ok || string(got.RGB24[:3]) != "\x11\x22\x33" || string(got.RGB24[len(got.RGB24)-3:]) != "\x44\x55\x66" {
		t.Fatalf("the retry failed (ok=%v)", ok)
	}
}
