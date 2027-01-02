// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"bytes"
	"context"
	"image"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

func TestProgrammingPicture(t *testing.T) {
	for _, tc := range []struct {
		id            string
		mode          PresentMode
		scale         ScaleMode
		width, height int
	}{
		{"fes.spectrum", ModeFrame, ScaleBilinear, 320, 240},
		{"fes.zx81", ModeStripe, ScaleNearest, 360, 270},
		{"fes.c64", ModeBeam, ScaleBilinear, 384, 272},
		{"fes.c64", ModeStripe, ScaleNearest, 384, 247},
	} {
		t.Run(tc.id+"/"+tc.mode.String(), func(t *testing.T) {
			fb := newFakeWorkerBackend(t)
			if tc.mode == ModeBeam {
				fb.capTrailers[0][beaconMagicWord].Store(RasterBeaconMagic)
				fb.capTrailers[0][beaconWord].Store((1 << 10) | 120)
			}
			w := NewWorker(nil, fb)
			p := ProgrammingPicture(tc.id)
			if p.Empty() {
				t.Fatal("missing programming picture")
			}
			ov := make([]uint32, OutWidth*OutHeight)
			ov[7*OutWidth+4] = 0xff224466
			ov[7*OutWidth+p.Min.X-1] = 0x80332211
			ov[7*OutWidth+600] = 0xffaa9955
			ov[p.Max.Y*OutWidth+640] = 0xff336699
			ptr := unsafe.Pointer(&ov[0])
			kernels.RegisterCpuHdmiHostBuffer(ptr, uintptr(len(ov))*4)
			defer kernels.UnregisterCpuHdmiHostBuffer(ptr)
			view := &OverlayView{Pixels: uintptr(ptr), Picture: p, LeftNonEmpty: true, CenterNonEmpty: true}
			view.RowCenterNonEmpty[7], view.RowCenterNonEmpty[p.Max.Y] = 1, 1
			cfg := DefaultConfig()
			cfg.Mode, cfg.Scale = tc.mode, tc.scale
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := w.Start(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			defer w.Stop(context.Background())

			publish := func(seq uint32) {
				publishFakeSlot(fb, int(seq-1), seq, tc.width, tc.height, FormatIndex8, func(s []uint32) {
					// Mark the four corners of each full capture, including borders.
					right := tc.width/4 - 1
					bottom := (tc.height - 1) * CaptureStrideWordsIndex8
					s[0], s[right] = 1, 2<<24
					s[bottom], s[bottom+right] = 3, 4<<24
					copy(s[CapturePaletteWordOffset+1:], []uint32{0xff0000, 0x00ff00, 0x0000ff, 0xffffff})
				})
				waitPresented(t, w, uint64(seq))
			}
			setOverlay := func(v *OverlayView) {
				before := fb.publishCount.Load()
				w.SetOverlay(v)
				waitUntil(t, 2*time.Second, func() bool {
					return fb.publishCount.Load() > before
				}, "idle overlay refresh")
			}
			capture := func(source string) CapturedFrame {
				f, err := w.CaptureFrame(ctx, source)
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			check := func(f CapturedFrame, x, y int, rgb uint32) {
				t.Helper()
				i := 3 * (y*OutWidth + x)
				got := uint32(f.RGB24[i])<<16 | uint32(f.RGB24[i+1])<<8 | uint32(f.RGB24[i+2])
				if got != rgb {
					t.Fatalf("display seq %d (%d,%d) = %06x, want %06x", f.Sequence, x, y, got, rgb)
				}
			}

			publish(1)
			raw := capture("raw")
			setOverlay(view)
			for seq := uint32(1); seq <= 3; seq++ {
				if seq > 1 {
					publish(seq) // reuse the active slot in beam mode, alternate otherwise
				}
				f := capture("display")
				check(f, p.Min.X, 0, 0xff0000)
				check(f, p.Max.X-1, 0, 0x00ff00)
				check(f, p.Min.X, p.Max.Y-1, 0x0000ff)
				check(f, p.Max.X-1, p.Max.Y-1, 0xffffff)
				check(f, p.Min.X-1, 0, 0)
				check(f, p.Max.X, 7, 0)
				check(f, 4, 7, 0x224466)
				check(f, p.Min.X-1, 7, 0x332211)
				check(f, 600, 7, 0xaa9955)
				check(f, 640, p.Max.Y, 0x336699)
				check(f, 640, p.Max.Y+1, 0)
			}
			if got := capture("raw"); got.Width != uint32(tc.width) || got.Height != uint32(tc.height) || !bytes.Equal(raw.RGB24, got.RGB24) {
				t.Fatal("dock changed the raw frame")
			}
			// A key animation updates the keyboard even if BASIC is idle.
			ov[p.Max.Y*OutWidth+640] = 0xff443322
			setOverlay(view)
			check(capture("display"), 640, p.Max.Y, 0x443322)
			if ov[7*OutWidth+p.Min.X-1] != 0x80332211 {
				t.Fatal("worker modified UI buffer")
			}
			setOverlay(nil)
			f := capture("display")
			check(f, PictureLeft, 0, 0xff0000)
			check(f, PictureLeft+PictureWidth-1, PictureHeight-1, 0xffffff)
			check(f, 4, 7, 0)
		})
	}
}

func TestProgrammingGeometryAndStripeReadiness(t *testing.T) {
	if ProgrammingPicture("fes.spectrum") != image.Rect(320, 0, 960, 480) ||
		ProgrammingPicture("fes.zx81") != image.Rect(280, 0, 1000, 540) ||
		ProgrammingPicture("fes.c64") != image.Rect(256, 0, 1024, 544) ||
		ProgrammingPicture("mister.c64") != (image.Rectangle{}) {
		t.Fatal("unexpected core programming layout")
	}
	normal := image.Rect(PictureLeft, 0, PictureLeft+PictureWidth, PictureHeight)
	for _, invalid := range []image.Rectangle{{}, image.Rect(0, 0, 640, 480), image.Rect(280, 0, 1000, 720)} {
		v := OverlayView{Pixels: 1, Picture: invalid}
		if got := v.picture(); got != normal {
			t.Fatalf("unsupported picture %v selected %v", invalid, got)
		}
	}
	for _, h := range []int{480, 540, 544} {
		_, last := SourceRowsForBand(240, h, ScaleNearest, CRTNone, 0, h/2)
		if last != 120 {
			t.Fatalf("%d-line picture: half-frame requires %d source rows, want 120", h, last)
		}
		first, last := SourceRowsForBand(240, h, ScaleBilinear, CRTFull, h/2, h)
		if first >= 119 || last != 240 {
			t.Fatalf("%d-line picture: CRT lower half with halo needs [%d,%d)", h, first, last)
		}
	}
}

func TestProgrammingCRTBottomEdge(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	m, err := fb.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer fb.Close()
	s := NewScaler(nil)
	defer s.Close()
	// A bright pixel at the final source position must remain visible with
	// every filter. In particular full CRT samples beyond the last output row.
	const w, h = 320, 240
	fb.capSlots[0][(h-1)*CaptureStrideWordsBGRX+w-1] = 0xffffff
	for _, id := range []string{"fes.spectrum", "fes.zx81", "fes.c64"} {
		p := ProgrammingPicture(id)
		v := s.prepareOverlay(&OverlayView{Pixels: m.ScanoutSlots[1], Picture: p})
		for _, crt := range []CRTMode{CRTScanlines, CRTGrille, CRTShadowMask, CRTFull} {
			clear(fb.scanSlots[0])
			if err := s.ScaleBand(m.CaptureSlots[0], CaptureStrideWordsBGRX, w, h, ScaleBilinear, crt, FormatBGRX8888, nil,
				m.ScanoutSlots[0], OutWidth, PictureLeft, p.Max.Y-8, p.Max.Y+1, true, v); err != nil {
				t.Fatal(err)
			}
			last := (p.Max.Y-1)*OutWidth + p.Max.X - 1
			row := fb.scanSlots[0]
			if row[last]&0xffffff == 0 || row[last+1] != 0xff000000 || row[last+OutWidth] != 0xff000000 {
				t.Fatalf("%s %s bottom right %#x, right %#x, below %#x", id, crt, row[last], row[last+1], row[last+OutWidth])
			}
		}
	}
}

type overlaySwitchBackend struct {
	*fakeWorkerBackend
	beforeFirstSlot func()
}

func (b *overlaySwitchBackend) BackSlot() (uint8, error) {
	if switchOverlay := b.beforeFirstSlot; switchOverlay != nil {
		b.beforeFirstSlot = nil
		switchOverlay()
	}
	return b.fakeWorkerBackend.BackSlot()
}

func TestProgrammingTransitionKeepsInFlightOverlayPixels(t *testing.T) {
	fb := &overlaySwitchBackend{fakeWorkerBackend: newFakeWorkerBackend(t)}
	w := NewWorker(nil, fb)
	var buffers [2][]uint32
	var views [2]OverlayView
	for i := range buffers {
		buffers[i] = make([]uint32, OutWidth*OutHeight)
		ptr := unsafe.Pointer(&buffers[i][0])
		kernels.RegisterCpuHdmiHostBuffer(ptr, uintptr(len(buffers[i]))*4)
		defer kernels.UnregisterCpuHdmiHostBuffer(ptr)
		views[i] = OverlayView{Pixels: uintptr(ptr), LeftNonEmpty: true}
	}
	buffers[0][0], buffers[1][0] = 0xff112233, 0xff445566
	views[1].Picture = ProgrammingPicture("fes.spectrum")
	w.SetOverlay(&views[0])
	fb.beforeFirstSlot = func() {
		// The first generation has been sampled but has not yet rendered.
		// Publishing the dock frees the previous UI buffer for the next key.
		w.SetOverlay(&views[1])
		buffers[0][0] = 0xff778899
	}
	ctx := context.Background()
	if err := w.Start(ctx, DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	defer w.Stop(ctx)
	waitUntil(t, 2*time.Second, func() bool { return fb.publishCount.Load() >= 2 }, "both overlay generations")
	if a, b := fb.scanSlots[0][0], fb.scanSlots[1][0]; a != 0xff112233 || b != 0xff445566 {
		t.Fatalf("wrong generation pixels %#x / %#x", a, b)
	}
}

func TestProgrammingHorizontalDispatch(t *testing.T) {
	// The scalar reference always uses the X tables, but the NEON kernel
	// can hardwire 320/640/720/800 to 960. Check the actual dispatch argument.
	s := NewScaler(nil)
	defer s.Close()
	for _, w := range []int{320, 384, 640, 720, 800} {
		for _, mode := range []ScaleMode{ScaleNearest, ScaleBilinear} {
			for _, id := range []string{"fes.spectrum", "fes.zx81", "fes.c64", ""} {
				v := &OverlayView{Pixels: 1, Picture: ProgrammingPicture(id)}
				a := s.buildScaleArgs(0, CaptureStrideWordsIndex8, w, mode, CRTNone, FormatIndex8, 0,
					0, OutWidth, PictureLeft, 0, v.picture().Dy(), true, v, s.scratchA)
				want := uint64(0)
				if id == "" {
					want = uint64(w)
				}
				if a.SrcW != uint64(w) || a.FastSrcW != want {
					t.Fatalf("%q %d %v: decode %d fast %d, want %d/%d", id, w, mode, a.SrcW, a.FastSrcW, w, want)
				}
			}
		}
	}
}
