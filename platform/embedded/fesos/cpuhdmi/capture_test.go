// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

func publishFakeSlot(fb *fakeWorkerBackend, slot int, seq uint32, w, h int, format CaptureFormat, fill func(slot []uint32)) {
	fill(fb.capSlots[slot])
	var magic uint32
	switch format {
	case FormatBGR888:
		magic = CaptureMagicBGR888
	case FormatIndex8:
		magic = CaptureMagicIndex8
	case FormatRGB565:
		magic = CaptureMagicRGB565
	default:
		magic = CaptureMagicBGRX
	}
	fb.capTrailers[slot][trailerDimsWord].Store(uint32(w) | (uint32(h) << 16))
	fb.capTrailers[slot][trailerMagicWord].Store(magic)
	fb.capTrailers[slot][trailerSeqWord].Store(seq)
}

func waitPresented(t *testing.T, w *Worker, minFrames uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if w.Status().FramesPresented >= minFrames {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d presented frames (got %d)", minFrames, w.Status().FramesPresented)
}

func TestPackedDreamcastBands(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	m, err := fb.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer fb.Close()
	s := NewScaler(nil)
	defer s.Close()
	// Compare a full Soul frame, a woven field and an odd-width
	// cropped row to the same image in the scaler's native format.
	for _, size := range [][2]int{{640, 480}, {640, 240}, {639, 239}} {
		width, height := size[0], size[1]
		raw := unsafe.Slice((*byte)(unsafe.Pointer(&fb.capSlots[0][0])), CaptureSlotBytes)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				i := y*CaptureStrideWordsBGR888*4 + x*3
				b, g, r := byte(x+y), byte((x*13)^y), byte(height+y*11)
				raw[i], raw[i+1], raw[i+2] = b, g, r
				fb.capSlots[1][y*CaptureStrideWordsBGRX+x] = uint32(b) | uint32(g)<<8 | uint32(r)<<16
			}
		}
		for slot, format := range []CaptureFormat{FormatBGR888, FormatBGRX8888} {
			for _, band := range [][2]int{{0, 273}, {273, PictureHeight}} {
				if err := s.ScaleBand(m.CaptureSlots[slot], CaptureStrideWords(format), width, height, ScaleBilinear, CRTNone, format, nil, m.ScanoutSlots[slot], OutWidth, PictureLeft, band[0], band[1], true, nil); err != nil {
					t.Fatal(err)
				}
			}
		}
		for i, pixel := range fb.scanSlots[1][:OutWidth*PictureHeight] {
			if got := fb.scanSlots[0][i]; got != pixel {
				t.Fatalf("%dx%d pixel %d,%d FV24 %#x, BGRX %#x", width, height, i%OutWidth, i/OutWidth, got, pixel)
			}
		}
	}
}

func TestPackedBGRFrame(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	w := NewWorker(nil, fb)
	cfg := DefaultConfig()
	cfg.Mode = ModeFrame
	cfg.Scale = ScaleNearest
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer w.Stop(context.Background())
	publishFakeSlot(fb, 0, 1, 3, 2, FormatBGR888, func(s []uint32) {
		s[0], s[1], s[2] = 0x66112233, 0x88994455, 0x77
		s[600] = 0xabcdef
	})
	waitPresented(t, w, 1)
	raw, err := w.CaptureFrame(context.Background(), "raw")
	if err != nil || raw.CaptureFormat != "fv24" || string(raw.RGB24[:12]) != "\x11\x22\x33\x44\x55\x66\x77\x88\x99\xab\xcd\xef" {
		t.Fatalf("FV24 raw capture %q %x, err %v", raw.CaptureFormat, raw.RGB24, err)
	}
	display, err := w.CaptureFrame(context.Background(), "display")
	if err != nil {
		t.Fatal(err)
	}
	n := 3 * ((PictureHeight-1)*OutWidth + PictureLeft)
	if got := display.RGB24[n : n+3]; string(got) != "\xab\xcd\xef" {
		t.Fatalf("FV24 scale got %x", got)
	}
}

func TestCaptureFrameRawFormatsDisplayAndStaticReuse(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	w := NewWorker(nil, fb)
	cfg := DefaultConfig()
	cfg.Mode = ModeFrame
	cfg.Scale = ScaleNearest
	cfg.PollUS = 500
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = w.Stop(stopCtx)
	}()

	// 1. FVC1 (BGRX8888) raw + display (cropped 960x720 with black pillarboxes) + static reuse.
	publishFakeSlot(fb, 0, 1, 4, 2, FormatBGRX8888, func(s []uint32) {
		s[0] = 0x00112233 // R=0x11, G=0x22, B=0x33
		s[1] = 0x00445566
	})
	waitPresented(t, w, 1)

	rawRes := make(chan CapturedFrame, 1)
	autoRes := make(chan CapturedFrame, 1)
	dispRes := make(chan CapturedFrame, 1)
	errCh := make(chan error, 3)

	go func() {
		f, err := w.CaptureFrame(context.Background(), "raw")
		if err == nil {
			rawRes <- f
		}
		errCh <- err
	}()
	go func() {
		f, err := w.CaptureFrame(context.Background(), "auto")
		if err == nil {
			autoRes <- f
		}
		errCh <- err
	}()
	go func() {
		f, err := w.CaptureFrame(context.Background(), "display")
		if err == nil {
			dispRes <- f
		}
		errCh <- err
	}()

	for i := 0; i < 3; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("CaptureFrame #%d failed: %v", i, err)
		}
	}

	raw := <-rawRes
	if raw.Source != "raw" || raw.CaptureFormat != "fvc1" || raw.Width != 4 || raw.Height != 2 || raw.Sequence != 1 || raw.MonotonicNS == 0 {
		t.Fatalf("unexpected raw meta: %+v", raw)
	}
	if raw.RGB24[0] != 0x11 || raw.RGB24[1] != 0x22 || raw.RGB24[2] != 0x33 ||
		raw.RGB24[3] != 0x44 || raw.RGB24[4] != 0x55 || raw.RGB24[5] != 0x66 {
		t.Fatalf("unexpected FVC1 pixels: %x", raw.RGB24[:6])
	}
	auto := <-autoRes
	if auto.Source != "raw" || auto.Sequence != 1 {
		t.Fatalf("expected auto to return raw seq=1, got source=%q seq=%d", auto.Source, auto.Sequence)
	}
	disp := <-dispRes
	if disp.Source != "display" || disp.Width != OutWidth || disp.Height != OutHeight || len(disp.RGB24) != OutWidth*OutHeight*3 || disp.MonotonicNS == 0 {
		t.Fatalf("unexpected display meta: source=%q %dx%d len=%d mono=%d", disp.Source, disp.Width, disp.Height, len(disp.RGB24), disp.MonotonicNS)
	}
	// Cropped 960x720 display frame must keep left pillarbox black and active area colored.
	if disp.RGB24[0] != 0 || disp.RGB24[1] != 0 || disp.RGB24[2] != 0 {
		t.Fatalf("expected black left pillarbox, got %x", disp.RGB24[:3])
	}
	centerOff := PictureLeft * 3
	if disp.RGB24[centerOff] != 0x11 || disp.RGB24[centerOff+1] != 0x22 || disp.RGB24[centerOff+2] != 0x33 {
		t.Fatalf("expected active pixel 112233 at x=%d, got %x", PictureLeft, disp.RGB24[centerOff:centerOff+3])
	}

	// 2. FV56 (RGB565).
	publishFakeSlot(fb, 1, 2, 2, 1, FormatRGB565, func(s []uint32) {
		// px0 = pure red (0xF800), px1 = pure green (0x07E0)
		s[0] = uint32(0xF800) | (uint32(0x07E0) << 16)
	})
	waitPresented(t, w, 2)
	f56, err := w.CaptureFrame(context.Background(), "raw")
	if err != nil {
		t.Fatalf("FV56 capture: %v", err)
	}
	if f56.CaptureFormat != "fv56" || f56.Sequence != 2 {
		t.Fatalf("unexpected FV56 meta: %+v", f56)
	}
	if f56.RGB24[0] != 0xFF || f56.RGB24[1] != 0x00 || f56.RGB24[2] != 0x00 ||
		f56.RGB24[3] != 0x00 || f56.RGB24[4] != 0xFF || f56.RGB24[5] != 0x00 {
		t.Fatalf("unexpected FV56 pixels: %x", f56.RGB24)
	}

	// 3. FVI1 (index8 + palette).
	publishFakeSlot(fb, 2, 3, 4, 1, FormatIndex8, func(s []uint32) {
		s[CapturePaletteWordOffset+1] = 0x00AA5500
		s[CapturePaletteWordOffset+2] = 0x000011EE
		s[0] = 0x00020102 // idx: 2, 1, 2, 0
	})
	waitPresented(t, w, 3)
	fi, err := w.CaptureFrame(context.Background(), "raw")
	if err != nil {
		t.Fatalf("FVI1 capture: %v", err)
	}
	if fi.CaptureFormat != "fvi1" || fi.Sequence != 3 {
		t.Fatalf("unexpected FVI1 meta: %+v", fi)
	}
	want := []byte{0x00, 0x11, 0xEE, 0xAA, 0x55, 0x00, 0x00, 0x11, 0xEE, 0x00, 0x00, 0x00}
	for i := range want {
		if fi.RGB24[i] != want[i] {
			t.Fatalf("FVI1 pixel mismatch at %d: got %x want %x", i, fi.RGB24, want)
		}
	}

	// Invalid source rejected cleanly.
	if _, err := w.CaptureFrame(context.Background(), "bogus"); !errors.Is(err, ErrCaptureInvalidSource) {
		t.Fatalf("expected ErrCaptureInvalidSource, got %v", err)
	}
}

func TestCaptureFrameStoppedAndOverlayUncropped(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	w := NewWorker(nil, fb)
	if _, err := w.CaptureFrame(context.Background(), "auto"); !errors.Is(err, ErrCaptureStopped) {
		t.Fatalf("expected ErrCaptureStopped on idle worker, got %v", err)
	}

	// Verify uncropped 1280x720 display capture when an overlay is active.
	ovBuf := make([]uint32, OutWidth*OutHeight)
	ovBuf[0] = 0xFFCC3344
	p := unsafe.Pointer(&ovBuf[0])
	smp.RegisterCpuHdmiHostBuffer(p, uintptr(len(ovBuf))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(p)
	w.SetOverlay(&OverlayView{
		Pixels:       uintptr(p),
		StrideWords:  OutWidth,
		LeftNonEmpty: true,
	})
	cfg := DefaultConfig()
	cfg.Mode = ModeFrame
	cfg.PollUS = 500
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}
	publishFakeSlot(fb, 0, 1, 2, 1, FormatBGRX8888, func(s []uint32) {
		s[0] = 0x00010203
	})
	waitPresented(t, w, 1)
	disp, err := w.CaptureFrame(context.Background(), "display")
	if err != nil {
		t.Fatalf("display capture with overlay: %v", err)
	}
	if disp.RGB24[0] != 0xCC || disp.RGB24[1] != 0x33 || disp.RGB24[2] != 0x44 {
		t.Fatalf("expected overlay pixel cc3344 at (0,0), got %x", disp.RGB24[:3])
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

type hookPublishBackend struct {
	*fakeWorkerBackend
	onPublish func(slot uint8)
}

func (b *hookPublishBackend) PublishScanoutSlot(slot uint8) (ScanoutInfo, error) {
	if b.onPublish != nil {
		b.onPublish(slot)
	}
	return b.fakeWorkerBackend.PublishScanoutSlot(slot)
}

func TestCaptureFrameDisplaySequenceMatchesPublishedFrame(t *testing.T) {
	for _, mode := range []PresentMode{ModeFrame, ModeStripe} {
		t.Run(mode.String(), func(t *testing.T) {
			fb := newFakeWorkerBackend(t)
			var w *Worker
			capRes := make(chan CapturedFrame, 1)
			capErr := make(chan error, 1)
			hooked := false

			hb := &hookPublishBackend{
				fakeWorkerBackend: fb,
				onPublish: func(slot uint8) {
					if hooked {
						return
					}
					hooked = true
					go func() {
						f, err := w.CaptureFrame(context.Background(), "display")
						if err == nil {
							capRes <- f
						}
						capErr <- err
					}()
					deadline := time.Now().Add(2 * time.Second)
					for time.Now().Before(deadline) {
						w.capMu.Lock()
						queued := len(w.displayWaiters)
						w.capMu.Unlock()
						if queued > 0 {
							return
						}
						time.Sleep(100 * time.Microsecond)
					}
				},
			}

			w = NewWorker(nil, hb)
			cfg := DefaultConfig()
			cfg.Mode = mode
			cfg.Scale = ScaleNearest
			cfg.PollUS = 500
			if err := w.Start(context.Background(), cfg); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer func() {
				stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = w.Stop(stopCtx)
			}()

			publishFakeSlot(fb, 0, 7, 4, 2, FormatBGRX8888, func(s []uint32) {
				s[0] = 0x00112233
			})

			select {
			case err := <-capErr:
				if err != nil {
					t.Fatalf("display capture failed: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for display capture")
			}

			disp := <-capRes
			if disp.Source != "display" || disp.Sequence != 1 {
				t.Fatalf("expected display frame with sequence 1, got source=%q seq=%d", disp.Source, disp.Sequence)
			}
			centerOff := PictureLeft * 3
			if disp.RGB24[centerOff] != 0x11 || disp.RGB24[centerOff+1] != 0x22 || disp.RGB24[centerOff+2] != 0x33 {
				t.Fatalf("expected pixel 112233 at x=%d, got %x", PictureLeft, disp.RGB24[centerOff:centerOff+3])
			}
		})
	}
}

// Short odd rows exercise the end of each packed row and the in-place
// conversion when the final source and destination pixels overlap.
func TestCaptureNativeFramePackedRows(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	m, err := fb.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer fb.Close()
	const w, h = 3, 2
	want := []byte{255, 0, 0, 0, 255, 0, 0, 0, 255, 0, 255, 255, 255, 0, 255, 255, 255, 255}
	for _, tc := range []struct {
		format CaptureFormat
		rows   [2][]byte
	}{
		{FormatRGB565, [2][]byte{{0, 248, 224, 7, 31, 0}, {255, 7, 31, 248, 255, 255}}},
		{FormatIndex8, [2][]byte{{1, 2, 3}, {4, 5, 6}}},
		{FormatBGR888, [2][]byte{{0, 0, 255, 0, 255, 0, 255, 0, 0}, {255, 255, 0, 255, 0, 255, 255, 255, 255}}},
		{FormatBGRX8888, [2][]byte{{0, 0, 255, 19, 0, 255, 0, 20, 255, 0, 0, 21}, {255, 255, 0, 22, 255, 0, 255, 23, 255, 255, 255, 24}}},
	} {
		t.Run(CaptureFormatName(tc.format), func(t *testing.T) {
			publishFakeSlot(fb, 1, 42, w, h, tc.format, func(slot []uint32) {
				raw := unsafe.Slice((*byte)(unsafe.Pointer(&slot[0])), CaptureSlotBytes)
				for y, row := range tc.rows {
					off := y * int(CaptureStrideWords(tc.format)) * 4
					copy(raw[off:], row)
					raw[off+len(row)] = 0x55
				}
				copy(slot[CapturePaletteWordOffset+1:], []uint32{0xff0000, 0xff00, 0xff, 0xffff, 0xff00ff, 0xffffff})
			})
			got, err := CaptureNativeFrame(fb, m)
			clear(fb.capSlots[1])
			if err != nil || got.Sequence != 42 || got.Width != w || got.Height != h || got.Stride != 3*w ||
				len(got.RGB24) != cap(got.RGB24) || !bytes.Equal(got.RGB24, want) {
				t.Fatalf("capture %+v, %v", got, err)
			}
		})
	}
}

type rotatingNativeBackend struct {
	*fakeWorkerBackend
	afterScan    func()
	afterPalette func()
}

func (b *rotatingNativeBackend) ReadTrailerWord(slot, word int) uint32 {
	v := b.fakeWorkerBackend.ReadTrailerWord(slot, word)
	if slot == CaptureSlotCount-1 && word == trailerSeqWord && b.afterScan != nil {
		b.afterScan()
		b.afterScan = nil
	}
	return v
}

func (b *rotatingNativeBackend) ReadPalette(slot int, dst *[256]uint32) {
	b.fakeWorkerBackend.ReadPalette(slot, dst)
	if b.afterPalette != nil {
		b.afterPalette()
	}
}

func TestCaptureNativeFrameSlotRotation(t *testing.T) {
	b := &rotatingNativeBackend{fakeWorkerBackend: newFakeWorkerBackend(t)}
	m, err := b.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	publishFakeSlot(b.fakeWorkerBackend, 0, 41, 1, 1, FormatRGB565, func(s []uint32) { s[0] = 0xf800 })
	b.afterScan = func() {
		b.capTrailers[0][trailerSeqWord].Store(0)
		publishFakeSlot(b.fakeWorkerBackend, 1, 42, 1, 1, FormatRGB565, func(s []uint32) { s[0] = 0x7e0 })
	}
	got, err := CaptureNativeFrame(b, m)
	if err != nil || got.Sequence != 42 || !bytes.Equal(got.RGB24, []byte{0, 255, 0}) {
		t.Fatalf("did not reselect after allocation: %+v, %v", got, err)
	}
	// A mode switch to a larger frame cannot use the old allocation.
	b.afterScan = func() {
		publishFakeSlot(b.fakeWorkerBackend, 0, 43, 800, 600, FormatBGRX8888, func(s []uint32) {})
	}
	if got, err := CaptureNativeFrame(b, m); err == nil || got.RGB24 != nil {
		t.Fatalf("grew during selection: %v", err)
	}
	for _, change := range []struct {
		word  int
		value uint32
	}{
		{trailerSeqWord, 0}, {trailerSeqWord, 45}, {trailerDimsWord, 2<<16 | 1}, {trailerMagicWord, CaptureMagicRGB565},
	} {
		publishFakeSlot(b.fakeWorkerBackend, 0, 44, 1, 1, FormatIndex8, func(s []uint32) {})
		b.afterPalette = func() { b.capTrailers[0][change.word].Store(change.value) }
		if got, err := CaptureNativeFrame(b, m); err == nil || got.RGB24 != nil {
			t.Fatalf("accepted slot changed during read, word %d value %#x", change.word, change.value)
		}
	}
}
