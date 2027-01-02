// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

type fakeWorkerBackend struct {
	mu sync.Mutex

	capSlots    [CaptureSlotCount][]uint32
	capTrailers [CaptureSlotCount][16]atomic.Uint32
	scanSlots   [ScanoutSlotCount][]uint32

	backSlot          uint8
	displayedSeq      uint32
	cropUnsupported   bool
	cropHistory       []bool
	suppressedHistory []bool
	opened            bool
	publishCount      atomic.Uint64
}

func newFakeWorkerBackend(t *testing.T) *fakeWorkerBackend {
	t.Helper()
	fb := &fakeWorkerBackend{}
	for i := range fb.capSlots {
		fb.capSlots[i] = make([]uint32, CaptureSlotBytes/4)
		p := unsafe.Pointer(&fb.capSlots[i][0])
		kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(fb.capSlots[i]))*4)
		t.Cleanup(func() { kernels.UnregisterCpuHdmiHostBuffer(p) })
	}
	for i := range fb.scanSlots {
		fb.scanSlots[i] = make([]uint32, ScanoutSlotBytes/4)
		p := unsafe.Pointer(&fb.scanSlots[i][0])
		kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(fb.scanSlots[i]))*4)
		t.Cleanup(func() { kernels.UnregisterCpuHdmiHostBuffer(p) })
	}
	return fb
}

func (b *fakeWorkerBackend) Open() (Mapping, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opened = true
	var m Mapping
	for i := range b.capSlots {
		m.CaptureSlots[i] = uintptr(unsafe.Pointer(&b.capSlots[i][0]))
	}
	for i := range b.scanSlots {
		m.ScanoutSlots[i] = uintptr(unsafe.Pointer(&b.scanSlots[i][0]))
	}
	return m, nil
}

func (b *fakeWorkerBackend) Close() {
	b.mu.Lock()
	b.opened = false
	b.mu.Unlock()
}

func (b *fakeWorkerBackend) ReadTrailerWord(slot, wordIdx int) uint32 {
	if slot < 0 || slot >= CaptureSlotCount || wordIdx < 0 || wordIdx >= 16 {
		return 0
	}
	return b.capTrailers[slot][wordIdx].Load()
}

func (b *fakeWorkerBackend) ReadPalette(slot int, dst *[256]uint32) {
	b.mu.Lock()
	copy(dst[:], b.capSlots[slot][CapturePaletteWordOffset:CapturePaletteWordOffset+256])
	b.mu.Unlock()
}

func (b *fakeWorkerBackend) BackSlot() (uint8, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.backSlot, nil
}

func (b *fakeWorkerBackend) PublishScanoutSlot(slot uint8) (ScanoutInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if slot != b.backSlot {
		return ScanoutInfo{}, fmt.Errorf("invalid back slot %d (expected %d)", slot, b.backSlot)
	}
	b.backSlot = slot ^ 1
	b.displayedSeq++
	b.publishCount.Add(1)
	return ScanoutInfo{
		DisplayedSequence: b.displayedSeq,
		SubmitUS:          120,
		ScanoutWaitUS:     400,
	}, nil
}

func (b *fakeWorkerBackend) PollScanout() (ScanoutInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ScanoutInfo{DisplayedSequence: b.displayedSeq}, nil
}

func (b *fakeWorkerBackend) SetScanoutCrop(crop960 bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cropUnsupported && crop960 {
		return computer.ErrSessionDisplayCropUnsupported
	}
	b.cropHistory = append(b.cropHistory, crop960)
	return nil
}

func (b *fakeWorkerBackend) RefreshHz() uint32 { return 60 }
func (b *fakeWorkerBackend) SetPresenterSuppressed(suppressed bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.suppressedHistory = append(b.suppressedHistory, suppressed)
	return nil
}

func (b *fakeWorkerBackend) CleanScanoutRange(int, uintptr) {}
func (b *fakeWorkerBackend) WriteFence()                    {}
func (b *fakeWorkerBackend) Now() time.Time                 { return time.Now() }

func (b *fakeWorkerBackend) publishCapturedFrame(slot int, seq uint32, w, h int, magic uint32, fill uint32) {
	b.mu.Lock()
	stride := CaptureStrideWordsBGRX
	if magic == CaptureMagicRGB565 {
		stride = CaptureStrideWordsRGB565
	} else if magic == CaptureMagicIndex8 {
		stride = CaptureStrideWordsIndex8
		for i := 0; i < 256; i++ {
			b.capSlots[slot][CapturePaletteWordOffset+i] = fill
		}
	}
	for y := 0; y < h; y++ {
		base := y * stride
		for x := 0; x < w && x < stride; x++ {
			b.capSlots[slot][base+x] = fill
		}
	}
	b.mu.Unlock()
	b.capTrailers[slot][trailerDimsWord].Store(uint32(w) | (uint32(h) << 16))
	b.capTrailers[slot][trailerMagicWord].Store(magic)
	b.capTrailers[slot][trailerSeqWord].Store(seq)
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestWorkerFrameOverlayAndCrop(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	// Stale pre-existing capture sequence 5 must be ignored when worker starts.
	fb.publishCapturedFrame(0, 5, 320, 200, CaptureMagicBGRX, 0x00112233)

	w := NewWorker(nil, fb)
	ctx := context.Background()

	// Set visible overlay before Start -> should render overlay over black (uncropped) once started.
	ov := make([]uint32, OutWidth*OutHeight)
	ovPtr := unsafe.Pointer(&ov[0])
	kernels.RegisterCpuHdmiHostBuffer(ovPtr, uintptr(len(ov))*4)
	defer kernels.UnregisterCpuHdmiHostBuffer(ovPtr)
	ov[10*OutWidth+PictureLeft+20] = 0xFF0A0B0C

	view := &OverlayView{
		Pixels:            uintptr(ovPtr),
		StrideWords:       OutWidth,
		CenterNonEmpty:    true,
		RowCenterNonEmpty: [OutHeight]uint8{10: 1},
	}
	w.SetOverlay(view)

	cfg := DefaultConfig()
	cfg.PollUS = 500
	if err := w.Start(ctx, cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, time.Second, func() bool {
		return fb.publishCount.Load() >= 1
	}, "initial overlay-over-black present")

	// Clear overlay -> next fresh capture frame 6 should arm crop_960 and present.
	w.SetOverlay(nil)
	fb.publishCapturedFrame(1, 6, 320, 200, CaptureMagicBGRX, 0x00445566)
	waitUntil(t, time.Second, func() bool {
		return w.Status().FramesPresented >= 1
	}, "frame 6 presented")

	st := w.Status()
	if st.LastSourceSequence != 6 || st.SourceWidth != 320 || st.SourceHeight != 200 {
		t.Fatalf("unexpected status: %+v", st)
	}
	// Re-show overlay with no new capture frames -> idle overlay re-composition disarms crop.
	w.SetOverlay(view)
	waitUntil(t, time.Second, func() bool {
		fb.mu.Lock()
		defer fb.mu.Unlock()
		return len(fb.cropHistory) >= 2
	}, "crop disarmed when overlay restored")

	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	fb.mu.Lock()
	sup := append([]bool(nil), fb.suppressedHistory...)
	fb.mu.Unlock()
	if len(sup) < 2 || !sup[0] || sup[len(sup)-1] {
		t.Fatalf("suppressedHistory=%v, want [true, ..., false]", sup)
	}
	if st := w.Status(); st.State != "stopped" {
		t.Fatalf("state=%q, want stopped", st.State)
	}
}

// A Mega-CD disc with the 32X boot ROMs holds the core in reset while it is
// sent. The capture then clears its trailers and counts from 1 again.
func TestWorkerFollowsACaptureRestart(t *testing.T) {
	for _, mode := range []PresentMode{ModeFrame, ModeStripe} {
		fb := newFakeWorkerBackend(t)
		w := NewWorker(nil, fb)
		cfg := DefaultConfig()
		cfg.Mode = mode
		if err := w.Start(context.Background(), cfg); err != nil {
			t.Fatalf("Start: %v", err)
		}
		show := func(slot int, seq uint32) {
			t.Helper()
			fb.publishCapturedFrame(slot, seq, 320, 224, CaptureMagicBGRX, 0x00102030)
			waitUntil(t, time.Second, func() bool {
				return w.Status().LastSourceSequence == seq
			}, fmt.Sprintf("frame %d shown", seq))
		}
		for seq := uint32(4194); seq <= 4196; seq++ {
			show(int(seq%3), seq)
		}
		for slot := range fb.capTrailers {
			fb.capTrailers[slot][trailerSeqWord].Store(0)
		}
		for seq := uint32(1); seq <= 4; seq++ {
			show(int((seq-1)%3), seq)
		}
		if err := w.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}
}

func TestWorkerCropUnsupportedStripeAndFormats(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	fb.cropUnsupported = true

	w := NewWorker(nil, fb)
	ctx := context.Background()
	cfg := Config{
		Mode:    ModeStripe,
		Scale:   ScaleNearest,
		CRT:     CRTScanlines,
		Stripes: 4,
		PollUS:  200,
	}
	if err := w.Start(ctx, cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Publish in-progress stripe capture for frame 10 (FV56 RGB565), then commit it.
	fb.publishCapturedFrame(0, 0, 640, 200, CaptureMagicRGB565, 0xF800F800)
	// Simulate progress lo/hi: frameValid=1, h=200, w=640, writeLine=100
	hi := uint32(1<<31) | uint32(1<<30) | (uint32(200) << 20) | (uint32(640) << 10) | uint32(100)
	fb.capTrailers[0][formatTokenWord].Store(10)
	fb.capTrailers[0][formatMagicWord].Store(CaptureMagicRGB565)
	fb.capTrailers[0][progressLoWord].Store(10)
	fb.capTrailers[0][progressHiWord].Store(hi)

	time.Sleep(15 * time.Millisecond)
	// Commit frame 10
	fb.capTrailers[0][trailerDimsWord].Store(uint32(640) | (uint32(200) << 16))
	fb.capTrailers[0][trailerMagicWord].Store(CaptureMagicRGB565)
	fb.capTrailers[0][trailerSeqWord].Store(10)

	waitUntil(t, time.Second, func() bool {
		return w.Status().FramesPresented >= 1
	}, "stripe frame 10 presented")

	// Also publish Index8 frame 11
	fb.publishCapturedFrame(1, 11, 256, 192, CaptureMagicIndex8, 0x00123456)
	waitUntil(t, time.Second, func() bool {
		return w.Status().LastSourceSequence == 11
	}, "index8 frame 11 presented")

	st := w.Status()
	if st.State != "running" || st.StripesRendered < 4 || !st.HardwareStripeProgress {
		t.Fatalf("unexpected stripe status: %+v", st)
	}
	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestWorkerStripeInterlacedWaitsForCommit(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	w := NewWorker(nil, fb)
	ctx := context.Background()
	if err := w.Start(ctx, Config{Mode: ModeStripe, Scale: ScaleNearest, Stripes: 4, PollUS: 200}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	publishProgress := func(slot int, seq uint32, w, h int) {
		hi := uint32(1<<31) | uint32(1<<30) | (uint32(h) << 20) | (uint32(w) << 10) | uint32(h/2)
		fb.capTrailers[slot][formatTokenWord].Store(seq)
		fb.capTrailers[slot][formatMagicWord].Store(CaptureMagicBGRX)
		fb.capTrailers[slot][progressLoWord].Store(seq)
		fb.capTrailers[slot][progressHiWord].Store(hi)
	}
	fillSlot := func(slot int, fill uint32) {
		fb.mu.Lock()
		for y := 0; y < 8; y++ {
			base := y * CaptureStrideWordsBGRX
			for x := 0; x < 16; x++ {
				fb.capSlots[slot][base+x] = fill
			}
		}
		fb.mu.Unlock()
	}
	publishField := func(slot int, seq uint32, fieldOdd bool) {
		fb.capTrailers[slot][trailerDimsWord].Store(PackCaptureDims(16, 8, true, fieldOdd))
		fb.capTrailers[slot][trailerMagicWord].Store(CaptureMagicBGRX)
		fb.capTrailers[slot][trailerSeqWord].Store(seq)
	}

	// A new interlaced session must not present the in-progress field as 240p.
	fillSlot(0, 0x00aabbcc)
	publishProgress(0, 1, 16, 8)
	time.Sleep(20 * time.Millisecond)
	if seq := w.Status().LastSourceSequence; seq != 0 {
		t.Fatalf("in-progress interlaced field presented as sequence %d", seq)
	}
	publishField(0, 1, false)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 1 }, "committed even field")

	// After 240p, a same-sized 480i field may be striped, but commit must
	// reclassify it and keep the next in-progress field from presenting early.
	fillSlot(1, 0x00112233)
	fb.capTrailers[1][trailerDimsWord].Store(PackCaptureDims(16, 8, false, false))
	fb.capTrailers[1][trailerMagicWord].Store(CaptureMagicBGRX)
	fb.capTrailers[1][trailerSeqWord].Store(2)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 2 }, "progressive frame")
	fillSlot(2, 0x00aabbcc)
	publishProgress(2, 3, 16, 8)
	time.Sleep(10 * time.Millisecond)
	publishField(2, 3, true)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 3 }, "mode-switch odd field")
	fillSlot(0, 0x00aabbcc)
	publishProgress(0, 4, 16, 8)
	time.Sleep(20 * time.Millisecond)
	if seq := w.Status().LastSourceSequence; seq != 3 {
		t.Fatalf("in-progress field after 480i presented as sequence %d, want 3", seq)
	}
	publishField(0, 4, false)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 4 }, "committed even field after switch")

	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestWorkerStripeFallsBackToCommittedField(t *testing.T) {
	fb := newFakeWorkerBackend(t)
	w := NewWorker(nil, fb)
	ctx := context.Background()
	if err := w.Start(ctx, Config{Mode: ModeStripe, Scale: ScaleNearest, Stripes: 4, PollUS: 200}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	fillSlot := func(slot int, fill uint32) {
		fb.mu.Lock()
		for y := 0; y < 8; y++ {
			base := y * CaptureStrideWordsBGRX
			for x := 0; x < 16; x++ {
				fb.capSlots[slot][base+x] = fill
			}
		}
		fb.mu.Unlock()
	}
	publishField := func(slot int, seq uint32, fieldOdd bool) {
		fillSlot(slot, 0x00aabbcc)
		fb.capTrailers[slot][trailerDimsWord].Store(PackCaptureDims(16, 8, true, fieldOdd))
		fb.capTrailers[slot][trailerMagicWord].Store(CaptureMagicBGRX)
		fb.capTrailers[slot][trailerSeqWord].Store(seq)
	}
	publishProgress := func(slot int, seq uint32) {
		hi := uint32(1<<31) | uint32(1<<30) | (uint32(8) << 20) | (uint32(16) << 10) | uint32(4)
		fb.capTrailers[slot][formatTokenWord].Store(seq)
		fb.capTrailers[slot][formatMagicWord].Store(CaptureMagicBGRX)
		fb.capTrailers[slot][progressLoWord].Store(seq)
		fb.capTrailers[slot][progressHiWord].Store(hi)
	}

	publishField(0, 1, false)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 1 }, "first committed field")

	// Field 2 is committed while field 3 is already being written. Stripe
	// mode must present field 2 instead of waiting for field 3 to finish.
	publishField(1, 2, true)
	fillSlot(2, 0x00ddeeff)
	publishProgress(2, 3)
	waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 2 }, "committed field while next is live")
	if seq := w.Status().LastSourceSequence; seq != 2 {
		t.Fatalf("presented sequence %d, want committed field 2", seq)
	}

	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestWorkerInterlacedFieldsPresent(t *testing.T) {
	for _, mode := range []PresentMode{ModeFrame, ModeStripe, ModeBeam} {
		t.Run(mode.String(), func(t *testing.T) {
			fb := newFakeWorkerBackend(t)
			fb.capTrailers[0][beaconMagicWord].Store(RasterBeaconMagic)
			fb.capTrailers[0][beaconWord].Store((1 << 10) | 120)
			w := NewWorker(nil, fb)
			ctx := context.Background()
			if err := w.Start(ctx, Config{Mode: mode, Scale: ScaleNearest, PollUS: 1000}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			publish := func(slot int, seq uint32, fieldOdd bool, fill uint32) {
				fb.capSlots[slot][0] = fill
				fb.capTrailers[slot][trailerDimsWord].Store(PackCaptureDims(16, 8, true, fieldOdd))
				fb.capTrailers[slot][trailerMagicWord].Store(CaptureMagicRGB565)
				fb.capTrailers[slot][trailerSeqWord].Store(seq)
			}
			publish(0, 1, false, 0x00112233)
			waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 1 }, "even field")
			publish(1, 2, true, 0x00112233)
			waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 2 }, "odd field")
			publish(2, 3, false, 0x00112233)
			waitUntil(t, time.Second, func() bool { return w.Status().LastSourceSequence == 3 }, "woven even field")
			if st := w.Status(); st.DeinterlacedEven != 2 || st.DeinterlacedOdd != 1 {
				t.Fatalf("field counts even=%d odd=%d", st.DeinterlacedEven, st.DeinterlacedOdd)
			}
			if w.Status().SourceHeight != 8 {
				t.Fatalf("source height = %d, want field height 8", w.Status().SourceHeight)
			}
			if err := w.Stop(ctx); err != nil {
				t.Fatalf("Stop: %v", err)
			}
			if fb.publishCount.Load() != 3 {
				t.Fatalf("expected three back-buffer submissions in %s", mode)
			}
		})
	}

}

func TestWorkerBeamModeOverlayRefreshUsesBackSlot(t *testing.T) {
	fb := newFakeWorkerBackend(t)

	// Active raster beacon keeps ModeBeam in direct-beam mode for new frames.
	fb.capTrailers[0][beaconMagicWord].Store(RasterBeaconMagic)
	fb.capTrailers[0][beaconWord].Store((1 << 10) | 120)

	ovPixels := make([]uint32, OutWidth*OutHeight)
	p := unsafe.Pointer(&ovPixels[0])
	kernels.RegisterCpuHdmiHostBuffer(p, uintptr(len(ovPixels))*4)
	defer kernels.UnregisterCpuHdmiHostBuffer(p)
	ovPixels[10*OutWidth+PictureLeft+5] = 0x80402010
	ov := OverlayView{
		Pixels:            uintptr(p),
		StrideWords:       OutWidth,
		CenterNonEmpty:    true,
		RowCenterNonEmpty: [OutHeight]uint8{10: 1},
	}

	w := NewWorker(nil, fb)
	w.SetOverlay(&ov)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := w.Start(ctx, Config{Scale: ScaleNearest, Mode: ModeBeam, Stripes: 4, CRT: CRTNone, PollUS: 500}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	fb.publishCapturedFrame(0, 1, 320, 240, CaptureMagicBGRX, 0x00102030)
	waitUntil(t, time.Second, func() bool {
		return w.Status().FramesPresented >= 1
	}, "initial beam frame presented")
	before := fb.publishCount.Load()

	// Update overlay without advancing capture frame -> overlay-only refresh must
	// render and publish via the spare back slot, never the displayed slot.
	ovPixels[10*OutWidth+PictureLeft+5] = 0xFFFF0000
	w.SetOverlay(&ov)

	waitUntil(t, time.Second, func() bool {
		return fb.publishCount.Load() >= before+1
	}, "overlay-only refresh published in beam mode")

	st := w.Status()
	if st.State != "running" {
		t.Fatalf("worker failed after beam overlay refresh: %+v", st)
	}
	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

type refreshBackend struct {
	fakeWorkerBackend
	hz   uint32
	word uint32
}

func (b *refreshBackend) RefreshHz() uint32 { return b.hz }
func (b *refreshBackend) ReadTrailerWord(_, word int) uint32 {
	if word == beaconMagicWord {
		return RasterBeaconMagic
	}
	return b.word
}

// The estimate between beacons runs at the output's line rate, not 60 Hz's.
func TestRasterEstimateFollowsRefreshRate(t *testing.T) {
	for _, tc := range []struct {
		hz   uint32
		want uint32
	}{{60, 109}, {50, 107}} {
		b := &refreshBackend{hz: tc.hz, word: 1<<10 | 100}
		var r rasterEstimator
		if got := r.update(b, 1_000_000); got != 100 {
			t.Fatalf("%d Hz anchor = %d", tc.hz, got)
		}
		if got := r.update(b, 1_200_000); got != tc.want {
			t.Fatalf("%d Hz after 200 us = line %d, want %d", tc.hz, got, tc.want)
		}
	}
}

func TestPackedFieldRGB565MatchesReference(t *testing.T) {
	const width, height = 257, 256
	src := make([]uint32, CaptureStrideWordsRGB565*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			src[y*CaptureStrideWordsRGB565+x/2] |= uint32(uint16(y*width+x)) << ((x & 1) * 16)
		}
	}
	ptr := unsafe.Pointer(&src[0])
	kernels.RegisterCpuHdmiHostBuffer(ptr, uintptr(len(src))*4)
	defer kernels.UnregisterCpuHdmiHostBuffer(ptr)
	want, got := make([]uint32, width*height), make([]uint32, width*height)
	if !decodeStridedCapture(uintptr(ptr), CaptureStrideWordsRGB565, FormatRGB565, width, height, nil, want) || !decodeCaptureFieldBGRX(uintptr(ptr), FormatRGB565, width, height, nil, got) {
		t.Fatal("decode failed")
	}
	for i, v := range got {
		if want[i] != v {
			t.Fatalf("RGB565 %#x: got %#x want %#x", uint16(i), v, want[i])
		}
	}
}

type delayedWorkerBackend struct {
	*fakeWorkerBackend
	release chan error
}

func (b *delayedWorkerBackend) PublishScanoutSlot(slot uint8) (ScanoutInfo, error) {
	info, err := b.fakeWorkerBackend.PublishScanoutSlot(slot)
	seq := info.DisplayedSequence
	info.DisplayedSequence = seq - 1
	info.WaitDisplayed = func() (uint32, error) { return seq, <-b.release }
	return info, err
}

func TestWorkerDisplayCompletion(t *testing.T) {
	for _, mode := range []PresentMode{ModeFrame, ModeStripe} {
		fb := &delayedWorkerBackend{newFakeWorkerBackend(t), make(chan error, 2)}
		w := NewWorker(nil, fb)
		cfg := DefaultConfig()
		cfg.Mode = mode
		if err := w.Start(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { close(fb.release); w.Stop(context.Background()) })
		fb.publishCapturedFrame(0, 1, 320, 200, CaptureMagicBGRX, 0)
		waitUntil(t, time.Second, func() bool { return fb.publishCount.Load() == 1 }, "accepted frame")
		time.Sleep(10 * time.Millisecond)
		if st := w.Status(); st.FramesPresented != 0 || st.CaptureToDisplayed.Calls != 0 || st.LastDisplayedSequence != 0 {
			t.Fatalf("early display %+v", st)
		}
		fb.release <- nil
		waitUntil(t, time.Second, func() bool { return w.Status().FramesPresented == 1 }, "latched frame")
		if st := w.Status(); st.ScanoutWait.TotalNS < 10000000 || st.CaptureToDisplayed.TotalNS < 10000000 || st.LastDisplayedSequence != 1 {
			t.Fatalf("missing wait %+v", st)
		}
		fb.publishCapturedFrame(1, 2, 320, 200, CaptureMagicBGRX, 0)
		fb.release <- fmt.Errorf("display fault")
		waitUntil(t, time.Second, func() bool { return w.Status().State == "failed" }, "display fault")
		if st := w.Status(); st.FramesPresented != 1 || st.FrameInterval.Calls != 0 {
			t.Fatalf("counted failed flip %+v", st)
		}
	}
}

func TestVectorFieldRows(t *testing.T) {
	for _, n := range []int{1, 3, 4, 7, 8, 15, 320, 383, 384, 800} {
		a, b, out := make([]uint32, n), make([]uint32, n), make([]uint32, n)
		for i := range a {
			a[i] = uint32(i+1) * 0xfac10943
			b[i] = uint32(i+7) * 0xabc04da7
		}
		avgLine(out, a, b)
		for i := range out {
			if out[i] != avgBGRX(a[i], b[i]) {
				t.Fatalf("width %d pixel %d average = %#x", n, i, out[i])
			}
		}
		if got, want := fieldSAD(a, b, n*765), sadTail(a, b, n*765); got != want {
			t.Fatalf("width %d SAD %d want %d", n, got, want)
		}
		for i := range a {
			a[i] = 0xff000000
			b[i] = deinterlaceMotionPerPixel
		}
		if fieldLineMotion(a, b, n) {
			t.Fatalf("padding or exact threshold counted as motion at width %d", n)
		}
		b[n-1]++
		if !fieldLineMotion(a, b, n) {
			t.Fatalf("missed motion at width %d", n)
		}
	}
}

func TestCommittedFrameOrder(t *testing.T) {
	b := newFakeWorkerBackend(t)
	var initial [CaptureSlotCount]uint32
	b.publishCapturedFrame(0, 12, 320, 224, CaptureMagicRGB565, 0)
	b.publishCapturedFrame(1, 11, 320, 224, CaptureMagicRGB565, 0)
	check := func(ordered bool, want uint32) {
		t.Helper()
		f, ok := chooseCommittedFrame(b, &Mapping{}, &initial, 10, ordered)
		if !ok || f.sequence != want {
			t.Fatalf("ordered=%v got %d want %d", ordered, f.sequence, want)
		}
	}
	check(false, 12)
	check(true, 11)
	b.capTrailers[1][progressLoWord].Store(14)
	b.capTrailers[1][progressHiWord].Store(1 << 31)
	check(true, 12)
	b.capTrailers[1][progressHiWord].Store(0)
	b.publishCapturedFrame(2, 13, 320, 224, CaptureMagicRGB565, 0)
	check(true, 13)
}

type stagingPool struct {
	Pool
	copies atomic.Int32
}

func (*stagingPool) CortexA76Workers() []int { return []int{1, 2} }
func (p *stagingPool) CopyCpuHdmiBands(a, b *kernels.CpuHdmiCopyArgs) error {
	kernels.ExecuteCpuHdmiCopyScalar(a)
	kernels.ExecuteCpuHdmiCopyScalar(b)
	p.copies.Add(1)
	return nil
}
func (*stagingPool) ScaleCpuHdmiBands(a, b *kernels.CpuHdmiScaleBandArgs) error {
	kernels.ExecuteCpuHdmiScaleBandScalar(a)
	if b != nil {
		kernels.ExecuteCpuHdmiScaleBandScalar(b)
	}
	return nil
}

func TestWorkerStagesFrameBeforeSlotReuse(t *testing.T) {
	b := newFakeWorkerBackend(t)
	p := new(stagingPool)
	w := NewWorker(p, recyclingArcadeBackend{b})
	cfg := DefaultConfig()
	cfg.Mode = ModeFrame
	if err := w.Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer w.Stop(context.Background())
	b.publishCapturedFrame(0, 1, 320, 224, CaptureMagicRGB565, 0x12341234)
	waitUntil(t, time.Second, func() bool { return w.Status().FramesPresented == 1 }, "staged frame")
	if p.copies.Load() != 1 || w.Status().SlotRaces != 0 {
		t.Fatal("capture was not isolated before scaling")
	}
}
