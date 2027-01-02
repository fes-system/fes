// SPDX-License-Identifier: GPL-3.0-or-later
package cpuhdmi

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi/kernels"
)

// ErrCropUnsupported may be returned by Backend.SetScanoutCrop (alongside
// computer.ErrSessionDisplayCropUnsupported) to disable 960px crop cleanly.
var ErrCropUnsupported = errors.New("cpuhdmi: scanout crop unsupported")

type capturedFrame struct {
	slotIndex  int
	sequence   uint32
	width      int
	height     int
	inProgress bool
	writeLine  int
	format     CaptureFormat
	interlaced bool
	fieldOdd   bool

	// Where a direct frame lies.
	pixels      uintptr
	strideWords uint64
}

type captureProgress struct {
	valid      bool
	frameValid bool
	token      uint32
	width      int
	height     int
	writeLine  int
}

type rasterEstimator struct {
	active      bool
	anchorFrame uint32
	anchorV     uint32
	anchorNS    uint64
	lastRawV    uint32
}

// rasterLineNS is one of the 750 lines: 22222 ns at 60 Hz, 26666 ns at 50 Hz.
func rasterLineNS(refreshHz uint32) uint64 {
	return uint64(time.Second) / (uint64(refreshHz) * rasterTotalLines)
}

func (r *rasterEstimator) update(b Backend, nowNS uint64) uint32 {
	magic := b.ReadTrailerWord(0, beaconMagicWord)
	if magic != RasterBeaconMagic {
		return r.anchorV
	}
	word := b.ReadTrailerWord(0, beaconWord)
	frame := word >> 10
	v := word & 0x3FF
	changed := !r.active || frame != r.anchorFrame || v != r.anchorV
	r.active = true
	r.lastRawV = v
	if changed {
		r.anchorFrame = frame
		r.anchorV = v % rasterTotalLines
		r.anchorNS = nowNS
	}
	var elapsed uint64
	if nowNS >= r.anchorNS {
		elapsed = nowNS - r.anchorNS
	}
	deltaLines := elapsed / rasterLineNS(b.RefreshHz())
	if deltaLines > 20 {
		deltaLines = 20
	}
	return (r.anchorV + uint32(deltaLines)) % rasterTotalLines
}

func sequenceDistance(from, to uint32) uint32 {
	if to >= from {
		return to - from
	}
	return (math.MaxUint32 - from) + to
}

func isNewerSequence(seq, prev uint32) bool {
	return seq != 0 && (prev == 0 || (seq != prev && sequenceDistance(prev, seq) <= 0x7FFFFFFF))
}

func readCaptureProgress(b Backend, slot int) captureProgress {
	for attempt := 0; attempt < 2; attempt++ {
		lo1 := b.ReadTrailerWord(slot, progressLoWord)
		hi := b.ReadTrailerWord(slot, progressHiWord)
		lo2 := b.ReadTrailerWord(slot, progressLoWord)
		if lo1 != lo2 {
			continue
		}
		if (hi&(1<<31)) == 0 || lo1 == 0 {
			return captureProgress{}
		}
		return captureProgress{
			valid:      true,
			frameValid: ((hi >> 30) & 1) != 0,
			token:      lo1,
			height:     int((hi >> 20) & 0x3FF),
			width:      int((hi >> 10) & 0x3FF),
			writeLine:  int(hi & 0x3FF),
		}
	}
	return captureProgress{}
}

func readInProgressFormat(b Backend, slot int, token uint32) CaptureFormat {
	if token == 0 {
		return FormatBGRX8888
	}
	if b.ReadTrailerWord(slot, formatTokenWord) != token {
		return FormatBGRX8888
	}
	if fmtVal, ok := CaptureFormatFromMagic(b.ReadTrailerWord(slot, formatMagicWord)); ok {
		return fmtVal
	}
	return FormatBGRX8888
}

// captureRestarted reports that the capture numbers its frames from 1 again. A
// core's reset does that, and clears the trailers. A slot's own number never
// goes back otherwise. Seen holds each slot's last number.
func captureRestarted(b Backend, seen *[CaptureSlotCount]uint32) bool {
	restarted := false
	for i := range seen {
		seq := b.ReadTrailerWord(i, trailerSeqWord)
		if seq == 0 || seq == seen[i] {
			continue
		}
		if !isNewerSequence(seq, seen[i]) {
			restarted = true
		}
		seen[i] = seq
	}
	return restarted
}

func chooseCommittedFrame(b Backend, mapping *Mapping, initial *[CaptureSlotCount]uint32, lastPresented uint32, ordered bool) (capturedFrame, bool) {
	var best, next capturedFrame
	found := false
	for i := 0; i < CaptureSlotCount; i++ {
		seq := b.ReadTrailerWord(i, trailerSeqWord)
		if seq != initial[i] {
			initial[i] = 0
		}
		if seq == initial[i] || !isNewerSequence(seq, lastPresented) {
			continue
		}
		newest := !found || isNewerSequence(seq, best.sequence)
		adjacent := ordered && lastPresented != 0 && sequenceDistance(lastPresented, seq) == 1
		if !newest && !adjacent {
			continue
		}
		dims := b.ReadTrailerWord(i, trailerDimsWord)
		fmtVal, ok := CaptureFormatFromMagic(b.ReadTrailerWord(i, trailerMagicWord))
		if !ok {
			continue
		}
		if fmtVal == FormatDirect {
			direct := capturedFrame{slotIndex: i, sequence: seq, format: fmtVal}
			if newest && readDirectFrame(b, mapping, i, &direct) {
				best, found = direct, true
			}
			continue
		}
		w, h, interlaced, fieldOdd := ParseCaptureDims(dims)
		if w <= 0 || w > kernels.CpuHdmiMaxSrcWidth || h <= 0 || h > kernels.CpuHdmiMaxSrcHeight {
			continue
		}
		candidate := capturedFrame{
			slotIndex:  i,
			sequence:   seq,
			width:      w,
			height:     h,
			writeLine:  h,
			format:     fmtVal,
			interlaced: interlaced,
			fieldOdd:   fieldOdd,
		}
		if adjacent {
			next = candidate
		}
		if newest {
			best, found = candidate, true
		}
	}
	// A short scheduling delay can leave two committed pictures in
	// the three-slot ring. Preserve continuity while the next one is
	// still safe to snapshot. Never chase a longer backlog or a slot
	// the producer has already started writing again.
	if next.sequence != 0 && sequenceDistance(lastPresented, best.sequence) == 2 &&
		best.format == next.format && best.width == next.width && best.height == next.height && best.interlaced == next.interlaced {
		progress := readCaptureProgress(b, next.slotIndex)
		if !progress.valid || progress.token == next.sequence {
			return next, true
		}
	}
	return best, found
}

func chooseStripeCandidate(b Backend, preferCommitted bool, mapping *Mapping, initial *[CaptureSlotCount]uint32, lastPresented uint32) (frame capturedFrame, seenProgress bool, found bool) {
	if newest, ok := chooseCommittedFrame(b, mapping, initial, lastPresented, false); ok {
		// A back-buffered stripe can start late after a page flip. Don't
		// discard the next complete frame to wait for a newer live one.
		if preferCommitted {
			return newest, false, true
		}
		frame = newest
		found = true
	}
	for i := 0; i < CaptureSlotCount; i++ {
		prog := readCaptureProgress(b, i)
		if !prog.valid {
			continue
		}
		seenProgress = true
		if !prog.frameValid || prog.width <= 0 || prog.width > kernels.CpuHdmiMaxSrcWidth ||
			prog.height <= 0 || prog.height > kernels.CpuHdmiMaxSrcHeight {
			continue
		}
		if prog.token != initial[i] {
			initial[i] = 0
		}
		if prog.token == initial[i] || !isNewerSequence(prog.token, lastPresented) {
			continue
		}
		newer := !found || prog.token == frame.sequence || isNewerSequence(prog.token, frame.sequence)
		if !newer {
			continue
		}
		committed := b.ReadTrailerWord(i, trailerSeqWord)
		commitFmt, commitFmtOK := CaptureFormatFromMagic(b.ReadTrailerWord(i, trailerMagicWord))
		completed := committed == prog.token && commitFmtOK
		fmtVal := commitFmt
		if !completed {
			fmtVal = readInProgressFormat(b, i, prog.token)
		}
		wl := prog.writeLine
		if completed {
			wl = prog.height
		}
		interlaced, fieldOdd := false, false
		if completed {
			_, _, interlaced, fieldOdd = ParseCaptureDims(b.ReadTrailerWord(i, trailerDimsWord))
		}
		frame = capturedFrame{
			slotIndex:  i,
			sequence:   prog.token,
			width:      prog.width,
			height:     prog.height,
			inProgress: !completed,
			writeLine:  wl,
			format:     fmtVal,
			interlaced: interlaced,
			fieldOdd:   fieldOdd,
		}
		found = true
	}
	return frame, seenProgress, found
}

func isBeamHazard(estV uint32, oyBegin, oyEnd int) bool {
	const guardAhead = 16
	const guardBehind = 4
	if estV >= PictureHeight {
		return oyBegin < guardAhead
	}
	v := int(estV)
	return (v+guardAhead >= oyBegin) && (v <= oyEnd+guardBehind)
}

func beamSafetyMargin(estV uint32, oyBegin, oyEnd int) int32 {
	v := int(estV % rasterTotalLines)
	if v >= PictureHeight {
		if oyBegin < 16 {
			return 0
		}
		return int32((rasterTotalLines - v) + oyBegin)
	}
	if v < oyBegin {
		return int32(oyBegin - v)
	}
	if v > oyEnd {
		behind := v - oyEnd
		aheadNext := (rasterTotalLines - v) + oyBegin
		if aheadNext < behind {
			return int32(aheadNext)
		}
		return int32(behind)
	}
	return 0
}

// Worker drives continuous FPGA capture-to-HDMI scanout scaling with SMP
// Cortex-A76 workers and optional premultiplied ARGB8888 UI overlay blending.
type Worker struct {
	pool     Pool
	slotSess SlotSession
	backend  Backend

	mu      sync.Mutex
	status  Status
	running bool
	stopReq atomic.Bool
	doneCh  chan struct{}
	startAt time.Time

	ovMu       sync.Mutex
	ovVisible  bool
	ovHasFrame bool
	ovView     OverlayView
	ovSeq      atomic.Uint64
	gameTurn   uint8 // FESMRA1, protected by ovMu

	capMu          sync.Mutex
	rawWaiters     []chan frameCaptureResult
	displayWaiters []chan frameCaptureResult
	autoWaiters    []chan frameCaptureResult

	ndsLayout atomic.Uint32
	direct    atomic.Bool // the shown picture fills the screen
}

// Picture returns the active 1280x720 destination rectangle for the presented frame.
func (w *Worker) Picture() image.Rectangle {
	switch NDSLayout(w.ndsLayout.Load()) {
	case NDSLayoutStacked:
		return image.Rect(400, 0, 880, 720)
	case NDSLayoutSideBySide:
		return image.Rect(160, 180, 1120, 540)
	default:
		if w.direct.Load() {
			return image.Rect(0, 0, OutWidth, OutHeight)
		}
		return image.Rect(PictureLeft, 0, PictureLeft+PictureWidth, PictureHeight)
	}
}

// NewWorker creates a Worker in the idle state.
func NewWorker(pool Pool, backend Backend) *Worker {
	def := DefaultConfig()
	return &Worker{
		pool:    pool,
		backend: backend,
		status: Status{
			State:   "idle",
			Scale:   def.Scale.String(),
			Mode:    def.Mode.String(),
			Stripes: def.Stripes,
			CRT:     def.CRT.String(),
			CPU:     def.CPU,
			PollUS:  def.PollUS,
		},
	}
}

// SetSlotSession binds the worker to an active App Core SlotSession (ADR 0020).
// Call before Start (or while stopped).
func (w *Worker) SetSlotSession(sess SlotSession) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.slotSess = sess
	w.mu.Unlock()
}

// Check the capture trailer after the last read from the FPGA-owned slot.
// Once pixels have been copied, the producer is free to reuse that slot.
func (w *Worker) slotReused(frame capturedFrame, overlayOnlyRefresh bool) bool {
	curSeq := w.backend.ReadTrailerWord(frame.slotIndex, trailerSeqWord)
	curFmt, fmtOK := CaptureFormatFromMagic(w.backend.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
	if curSeq == frame.sequence && fmtOK && curFmt == frame.format {
		return false
	}
	if !overlayOnlyRefresh {
		w.mu.Lock()
		w.status.SlotRaces++
		w.mu.Unlock()
	}
	return true
}

// SetArcadeTurn changes the game image only. Publish the layout and the
// turn together so a running session never uses the previous game's mask.
func (w *Worker) SetArcadeTurn(turn uint8) {
	w.ovMu.Lock()
	if w.gameTurn != turn {
		w.gameTurn = turn
		w.ovSeq.Add(1)
	}
	w.ovMu.Unlock()
}

// SetOverlay installs or clears the active 1280x720 premultiplied ARGB8888 UI
// overlay snapshot. Safe to call before Start or while running. Keep the
// supplied pixel buffer immutable until the next SetOverlay returns.
func (w *Worker) SetOverlay(view *OverlayView) {
	w.ovMu.Lock()
	if view == nil || view.Pixels == 0 {
		w.ovVisible = false
		w.ovHasFrame = false
		w.ovView = OverlayView{}
	} else {
		w.ovView = *view
		if w.ovView.StrideWords == 0 {
			w.ovView.StrideWords = OutWidth
		}
		w.ovVisible = true
		w.ovHasFrame = true
	}
	w.ovSeq.Add(1)
	w.ovMu.Unlock()
}

// Status returns a snapshot of current CPU-HDMI runtime statistics.
func (w *Worker) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.status
	if w.running && !w.startAt.IsZero() {
		now := w.now()
		if !now.Before(w.startAt) {
			st.WallNS = uint64(now.Sub(w.startAt).Nanoseconds())
		}
	}
	return st
}

func (w *Worker) now() time.Time {
	if w.backend != nil {
		return w.backend.Now()
	}
	return time.Now()
}

// Start opens the capture/scanout backend, suppresses the menu display presenter,
// and launches the worker goroutine with cfg. If already running, it stops the
// prior run cleanly before starting with cfg.
func (w *Worker) Start(ctx context.Context, cfg Config) error {
	if w.backend == nil {
		return errors.New("cpuhdmi: nil backend")
	}
	if err := w.Stop(ctx); err != nil {
		return err
	}

	w.mu.Lock()
	sess := w.slotSess
	w.mu.Unlock()
	if sess != nil && !sess.HasHDMIScanout() {
		return kernels.ErrHDMISlotDisabled
	}

	cfg = cfg.normalized()
	mapping, err := w.backend.Open()
	if err != nil {
		return err
	}
	if err := w.backend.SetPresenterSuppressed(true); err != nil {
		w.backend.Close()
		return err
	}

	var initial [CaptureSlotCount]uint32
	for i := 0; i < CaptureSlotCount; i++ {
		initial[i] = w.backend.ReadTrailerWord(i, trailerSeqWord)
	}

	scaler := NewScaler(w.pool)
	scaler.SetSlotSession(sess)
	deint := newDeinterlacer()
	doneCh := make(chan struct{})

	w.mu.Lock()
	w.stopReq.Store(false)
	w.running = true
	w.doneCh = doneCh
	w.ndsLayout.Store(uint32(cfg.NDSLayout))
	w.direct.Store(false)
	w.startAt = w.now()
	w.status = Status{
		State:              "running",
		Scale:              cfg.Scale.String(),
		Mode:               cfg.Mode.String(),
		Stripes:            cfg.Stripes,
		CRT:                cfg.CRT.String(),
		CPU:                cfg.CPU,
		RealtimeActive:     cfg.Realtime,
		PollUS:             cfg.PollUS,
		MinBeamMarginLines: math.MaxInt32,
	}
	w.mu.Unlock()

	go func() {
		defer close(doneCh)
		// Linux schedules the calling thread. FesOS assigns dedicated cores
		// through the slot session instead.
		if thread, ok := sess.(interface {
			ConfigureThread(Config) (int, bool, func())
		}); ok {
			cpu, rt, release := thread.ConfigureThread(cfg)
			defer release()
			w.mu.Lock()
			w.status.CPU, w.status.RealtimeActive = cpu, rt
			w.mu.Unlock()
		}
		w.runLoop(cfg, mapping, initial, scaler, deint)
	}()
	return nil
}

// Stop requests shutdown and waits until the worker restores presenter state and exits.
func (w *Worker) Stop(ctx context.Context) error {
	w.mu.Lock()
	// A failing worker can have cleared running while it is still closing
	// the backend. Its mapping must remain owned until that close finishes.
	if w.doneCh == nil {
		w.mu.Unlock()
		return nil
	}
	doneCh := w.doneCh
	w.stopReq.Store(true)
	w.mu.Unlock()

	if ctx == nil {
		<-doneCh
		return nil
	}
	select {
	case <-doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) runLoop(cfg Config, mapping Mapping, initial [CaptureSlotCount]uint32, scaler *Scaler, deint *deinterlacer) {
	cropSupported := true
	cropArmed := false
	var ndsArranged []uint32
	defer func() {
		w.mu.Lock()
		w.running = false
		w.mu.Unlock()
		w.ndsLayout.Store(uint32(NDSLayoutNone))
		w.drainFrameWaiters(ErrCaptureStopped)
		if ndsArranged != nil {
			kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&ndsArranged[0]))
		}
		if cropArmed {
			_ = w.backend.SetScanoutCrop(false)
		}
		_ = w.backend.SetPresenterSuppressed(false)
		scaler.Close()
		deint.Close()
		w.backend.Close()
	}()

	var (
		activeOverlay        *OverlayView
		overlayGenSeen              = ^uint64(0)
		lastRenderedOvGen           = uint64(0)
		pillarboxVersion     uint64 = 1
		slotPillarboxVersion [ScanoutSlotCount]uint64
		activeSlot           uint8
		hasActiveSlot        bool
		activeSlotCropped    bool
		activeSlotDocked     bool
		lastPresented        uint32
		slotSequences        = initial
		lastFrame            capturedFrame
		hasLastFrame         bool
		lastInterlaced       bool
		framePalette         [256]uint32
		lastFramePalette     [256]uint32
		raster               rasterEstimator
		hasPrevDisplayed     bool
		prevDisplayedNS      uint64
		failureMessage       string
		lastScanoutPoll      time.Time
	)

	nowNS := func() uint64 {
		return uint64(w.now().UnixNano())
	}

	// Observe the hardware latch concurrently with the next capture. At
	// most one flip can be outstanding. Join before touching either
	// scanout slot, changing crop, reading display pixels or stopping.
	var pending bool
	completed := make(chan error, 1)
	var fenceNS uint64
	waitScanout := func() error {
		if !pending {
			return nil
		}
		start := nowNS()
		err := <-completed
		if end := nowNS(); end >= start {
			fenceNS += end - start
		}
		pending = false
		if err != nil {
			failureMessage = err.Error()
		}
		return err
	}
	type presentation struct {
		info                     ScanoutInfo
		capture, submitted, dist uint64
		width, height            int
		sequence                 uint32
		deinterlaced, odd        bool
	}
	finish := func(p presentation) error {
		seq, end := p.info.DisplayedSequence, p.submitted
		wait := uint64(p.info.ScanoutWaitUS) * 1000
		if p.info.WaitDisplayed != nil {
			var err error
			seq, err = p.info.WaitDisplayed()
			if err != nil {
				return err
			}
			end = nowNS()
			if end >= p.submitted {
				wait += end - p.submitted
			}
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.status.LastDisplayedSequence = seq
		if p.dist == 0 { // overlay only
			return nil
		}
		w.status.ScanoutWait.Record(wait)
		if end >= p.capture {
			w.status.CaptureToDisplayed.Record(end - p.capture)
		}
		if hasPrevDisplayed && end >= prevDisplayedNS {
			w.status.FrameInterval.Record(end - prevDisplayedNS)
		}
		hasPrevDisplayed, prevDisplayedNS = true, end
		w.status.FramesPresented++
		if p.deinterlaced {
			if p.odd {
				w.status.DeinterlacedOdd++
			} else {
				w.status.DeinterlacedEven++
			}
		}
		w.status.SourceFramesObserved += p.dist
		if p.dist > 1 {
			w.status.SourceFramesSkipped += p.dist - 1
		}
		w.status.Underflows += uint64(p.info.Underflows)
		w.status.SourceWidth = uint32(p.width)
		w.status.SourceHeight = uint32(p.height)
		w.status.LastSourceSequence = p.sequence
		return nil
	}
	present := func(p presentation) {
		if p.info.WaitDisplayed == nil {
			_ = finish(p)
			return
		}
		pending = true
		go func() { completed <- finish(p) }()
	}

	ensureCropArmed := func(wantCrop bool) (bool, error) {
		target := wantCrop && cropSupported
		if target != cropArmed {
			if err := waitScanout(); err != nil {
				return false, err
			}
			if err := w.backend.SetScanoutCrop(target); err != nil {
				if target && (errors.Is(err, computer.ErrSessionDisplayCropUnsupported) || errors.Is(err, ErrCropUnsupported)) {
					cropSupported = false
					target = false
				} else {
					return false, err
				}
			} else {
				cropArmed = target
			}
		}
		return target, nil
	}

	waitStartNS := nowNS()
	pollDur := time.Duration(cfg.PollUS) * time.Microsecond
	spinUS := cfg.PollUS
	if spinUS > 50 {
		spinUS = 50
	}
	spinDur := time.Duration(spinUS) * time.Microsecond

	serviceFrameWaiters := func(allowDisplay bool) {
		rawBatch, dispBatch, autoBatch := w.takeFrameWaiters()
		if len(rawBatch) == 0 && len(dispBatch) == 0 && len(autoBatch) == 0 {
			return
		}
		var dispFrame CapturedFrame
		var dispErr error
		dispCaptured := false
		ensureDisplay := func() (CapturedFrame, error) {
			if dispCaptured {
				return dispFrame, dispErr
			}
			dispCaptured = true
			if !allowDisplay || !hasActiveSlot {
				dispErr = errors.New("cpuhdmi: no displayed frame available")
				return CapturedFrame{}, dispErr
			}
			if dispErr = waitScanout(); dispErr != nil {
				return CapturedFrame{}, dispErr
			}
			w.mu.Lock()
			dispSeq := w.status.LastDisplayedSequence
			w.mu.Unlock()
			dispFrame, dispErr = captureDisplayFrameRGB24(scaler, mapping, activeSlot, activeSlotCropped, dispSeq)
			return dispFrame, dispErr
		}

		if len(rawBatch) > 0 || len(autoBatch) > 0 {
			var rawFrame CapturedFrame
			gotRaw := false
			if hasLastFrame && hasActiveSlot && lastFrame.format == FormatDirect &&
				activeOverlay == nil && lastRenderedOvGen == overlayGenSeen {
				// The output is the core's picture, and the core can't change it
				// during the copy.
				if picture, err := scaler.copyPicture(mapping.ScanoutSlots[activeSlot], OutWidth); err == nil {
					rawFrame, gotRaw = directFrameRGB24(picture, lastFrame.sequence), true
				}
			}
			capture := func(frame capturedFrame, palette *[256]uint32) (CapturedFrame, bool) {
				if frame.format == FormatDirect {
					return captureDirectFrameRGB24(w.backend, scaler, frame)
				}
				return captureRawFrameRGB24(w.backend, scaler, mapping, frame, palette)
			}
			for attempt := 0; attempt < maxRawCaptureRetries && !gotRaw; attempt++ {
				if hasLastFrame {
					curSeq := w.backend.ReadTrailerWord(lastFrame.slotIndex, trailerSeqWord)
					curFmt, fmtOK := CaptureFormatFromMagic(w.backend.ReadTrailerWord(lastFrame.slotIndex, trailerMagicWord))
					if curSeq == lastFrame.sequence && fmtOK && curFmt == lastFrame.format {
						var palPtr *[256]uint32
						if lastFrame.format == FormatIndex8 {
							palPtr = &lastFramePalette
						}
						if cf, ok := capture(lastFrame, palPtr); ok {
							rawFrame = cf
							gotRaw = true
							break
						}
					}
				}
				var zeroInit [CaptureSlotCount]uint32
				if newest, ok := chooseCommittedFrame(w.backend, &mapping, &zeroInit, 0, false); ok {
					if cf, ok := capture(newest, nil); ok {
						rawFrame = cf
						gotRaw = true
						break
					}
				}
			}
			if gotRaw {
				fulfillWaiters(rawBatch, rawFrame, nil)
				if len(autoBatch) > 0 {
					autoFrame := rawFrame
					if cfg.NDSLayout == NDSLayoutStacked && rawFrame.Width == 2*NDSWidth && rawFrame.Height == NDSHeight {
						autoFrame = stackNDSPanelsRGB24(rawFrame)
					}
					fulfillWaiters(autoBatch, autoFrame, nil)
				}
			} else {
				fulfillWaiters(rawBatch, CapturedFrame{}, errors.New("cpuhdmi: raw frame unavailable or raced"))
				if len(autoBatch) > 0 {
					if allowDisplay && hasActiveSlot {
						df, err := ensureDisplay()
						fulfillWaiters(autoBatch, df, err)
					} else {
						fulfillWaiters(autoBatch, CapturedFrame{}, errors.New("cpuhdmi: no capture or display frame available"))
					}
				}
			}
		}

		if len(dispBatch) > 0 {
			df, err := ensureDisplay()
			fulfillWaiters(dispBatch, df, err)
		}
	}

	canStage := scaler.slotSess != nil || scaler.pool != nil
	var rotation uint8
	var arcade arcadePicture
	defer arcade.close()
	for !w.stopReq.Load() {
		// In beam mode the stripe waits normally let FesOS service input
		// and network requests. Rotation uses complete frames instead and
		// can always have another frame ready, even after a slot race.
		if rotation > 1 && !pending {
			time.Sleep(pollDur)
		}
		if pending {
			select {
			case err := <-completed:
				pending = false
				if err != nil {
					failureMessage = err.Error()
				}
			default:
			}
		}
		if failureMessage != "" {
			break
		}
		latestOvSeq := w.ovSeq.Load()
		if latestOvSeq != overlayGenSeen {
			w.ovMu.Lock()
			rotation = w.gameTurn
			portrait := rotation == 2 || rotation == 3
			if w.ovVisible && w.ovHasFrame {
				ov := w.ovView
				if portrait {
					ov.Picture = portraitPicture
				}
				if cfg.NDSLayout == NDSLayoutStacked {
					ov.Picture = image.Rect(400, 0, 880, 720)
				} else if cfg.NDSLayout == NDSLayoutSideBySide {
					ov.Picture = image.Rect(160, 180, 1120, 540)
				}
				activeOverlay = scaler.prepareOverlay(&ov)
			} else if portrait {
				activeOverlay = scaler.prepareOverlay(&OverlayView{Picture: portraitPicture})
			} else if cfg.NDSLayout != NDSLayoutNone {
				var maskView OverlayView
				if cfg.NDSLayout == NDSLayoutStacked {
					maskView.Picture = image.Rect(400, 0, 880, 720)
				} else {
					maskView.Picture = image.Rect(160, 180, 1120, 540)
				}
				activeOverlay = scaler.prepareOverlay(&maskView)
			} else {
				activeOverlay = nil
			}
			overlayGenSeen = w.ovSeq.Load()
			w.ovMu.Unlock()
			pillarboxVersion++
		}

		if captureRestarted(w.backend, &slotSequences) {
			lastPresented = 0
		}

		var frame capturedFrame
		var seenProgress, found bool
		// Quarter turns need complete columns, not stripes that the core is writing.
		wholeFrame := cfg.Mode == ModeFrame || rotation > 1
		if wholeFrame || lastInterlaced {
			frame, found = chooseCommittedFrame(w.backend, &mapping, &initial, lastPresented, canStage)
		} else {
			frame, seenProgress, found = chooseStripeCandidate(w.backend, cfg.Mode == ModeStripe, &mapping, &initial, lastPresented)
		}

		_ = raster.update(w.backend, nowNS())
		if !seenProgress {
			for i := 0; i < CaptureSlotCount; i++ {
				if readCaptureProgress(w.backend, i).valid {
					seenProgress = true
					break
				}
			}
		}
		if seenProgress || raster.active {
			w.mu.Lock()
			if seenProgress {
				w.status.HardwareStripeProgress = true
			}
			if raster.active {
				w.status.HardwareRasterBeacon = true
				w.status.LastRasterV = raster.lastRawV
			}
			w.mu.Unlock()
		}

		overlayOnlyRefresh := false
		if found && frame.inProgress && (frame.interlaced || lastInterlaced || !hasLastFrame) {
			// Interlace flags live in the committed dims word. Until a
			// committed frame classifies the stream, and for every field
			// of a 480i session, do not stripe a live field. Keep the
			// newest committed field so a capture that has already
			// started cannot hide the field that just finished.
			frame, found = chooseCommittedFrame(w.backend, &mapping, &initial, lastPresented, canStage)
		}
		if !found {
			serviceFrameWaiters(hasActiveSlot)
			overlayDirty := lastRenderedOvGen != overlayGenSeen
			if !overlayDirty {
				if !pending && cfg.Mode == ModeBeam && hasActiveSlot && w.now().Sub(lastScanoutPoll) >= time.Millisecond {
					if info, err := w.backend.PollScanout(); err == nil {
						w.mu.Lock()
						w.status.LastDisplayedSequence = info.DisplayedSequence
						w.mu.Unlock()
					}
					lastScanoutPoll = w.now()
				}
				time.Sleep(pollDur)
				continue
			}

			if hasLastFrame {
				curSeq := w.backend.ReadTrailerWord(lastFrame.slotIndex, trailerSeqWord)
				curFmt, fmtOK := CaptureFormatFromMagic(w.backend.ReadTrailerWord(lastFrame.slotIndex, trailerMagicWord))
				if curSeq != lastFrame.sequence || !fmtOK || curFmt != lastFrame.format {
					hasLastFrame = false
					continue
				}
				frame = lastFrame
				frame.inProgress = false
				frame.writeLine = frame.height
				overlayOnlyRefresh = true
			} else if activeOverlay != nil || hasActiveSlot {
				useCrop, err := ensureCropArmed(activeOverlay == nil)
				if err != nil {
					failureMessage = err.Error()
					break
				}
				if err := waitScanout(); err != nil {
					failureMessage = err.Error()
					break
				}
				blackSlot, err := w.backend.BackSlot()
				if err != nil {
					failureMessage = err.Error()
					break
				}
				if int(blackSlot) >= ScanoutSlotCount {
					failureMessage = fmt.Sprintf("invalid scanout back slot %d", blackSlot)
					break
				}
				if useCrop {
					if err := scaler.FillCroppedBlack(mapping.ScanoutSlots[blackSlot]); err != nil {
						failureMessage = err.Error()
						break
					}
				} else {
					if err := scaler.CompositeOverlayOverBlack(activeOverlay, mapping.ScanoutSlots[blackSlot], OutWidth, 0, PictureHeight); err != nil {
						failureMessage = err.Error()
						break
					}
				}
				w.backend.CleanScanoutRange(int(blackSlot), ScanoutSlotBytes)
				w.backend.WriteFence()
				if w.stopReq.Load() {
					break
				}
				info, err := w.backend.PublishScanoutSlot(blackSlot)
				if err != nil {
					failureMessage = err.Error()
					break
				}
				activeSlot = blackSlot
				hasActiveSlot = true
				activeSlotCropped = useCrop
				activeSlotDocked = activeOverlay.picture().Dy() < PictureHeight
				lastScanoutPoll = w.now()
				if useCrop {
					slotPillarboxVersion[blackSlot] = 0
				} else {
					slotPillarboxVersion[blackSlot] = pillarboxVersion
				}
				lastRenderedOvGen = overlayGenSeen
				present(presentation{info: info, submitted: nowNS()})
				serviceFrameWaiters(true)
				continue
			} else {
				lastRenderedOvGen = overlayGenSeen
				time.Sleep(pollDur)
				continue
			}
		}

		fenceNS = 0
		capSeenNS := nowNS()
		direct := frame.format == FormatDirect
		w.direct.Store(direct)
		useCrop, err := ensureCropArmed(activeOverlay == nil && cfg.NDSLayout == NDSLayoutNone && !direct)
		if err != nil {
			failureMessage = err.Error()
			break
		}

		capStride := CaptureStrideWords(frame.format)
		var activePalette *[256]uint32
		if frame.format == FormatIndex8 {
			if overlayOnlyRefresh {
				framePalette = lastFramePalette
			} else {
				w.backend.ReadPalette(frame.slotIndex, &framePalette)
			}
			activePalette = &framePalette
		}

		deinterlaced := false
		privateSource := false
		scaleSrc := mapping.CaptureSlots[frame.slotIndex]
		scaleStride := capStride
		scaleW := frame.width
		scaleH := frame.height
		scaleFmt := frame.format
		scalePal := activePalette
		// Copy committed captures with the scaler workers while the prior
		// flip is outstanding. CPU 0 then reads cacheable memory and the
		// FPGA can recycle this slot during reconstruction or scanout.
		// No frame waiter can reuse the scratch picture until we publish.
		if canStage && (wholeFrame || frame.interlaced) && !direct && !overlayOnlyRefresh && !frame.inProgress {
			if w.slotReused(frame, false) {
				continue
			}
			pixels, err := scaler.copyWords(scaleSrc, int(capStride)*frame.height)
			if err != nil {
				failureMessage = err.Error()
				break
			}
			if w.slotReused(frame, false) {
				continue
			}
			scaleSrc = uintptr(unsafe.Pointer(&pixels[0]))
			privateSource = true
		}
		if cfg.NDSLayout != NDSLayoutNone && frame.width == 2*NDSWidth && frame.height == NDSHeight && frame.format == FormatRGB565 {
			panelW := NDSWidth
			if cfg.NDSLayout == NDSLayoutSideBySide {
				panelW = 2 * NDSWidth
			}
			panelH := 2 * NDSHeight
			panelStride := uint64(panelW / 2)
			needWords := int(panelStride) * panelH
			if len(ndsArranged) != needWords {
				if ndsArranged != nil {
					kernels.UnregisterCpuHdmiHostBuffer(unsafe.Pointer(&ndsArranged[0]))
				}
				ndsArranged = make([]uint32, needWords)
				kernels.RegisterCpuHdmiHostBuffer(unsafe.Pointer(&ndsArranged[0]), uintptr(needWords)*4)
			} else if cfg.NDSLayout == NDSLayoutSideBySide {
				clear(ndsArranged)
			}
			srcWords := unsafe.Slice((*uint32)(kernels.ResolveCpuHdmiPointer(uint64(scaleSrc))), int(capStride)*NDSHeight)
			if cfg.NDSLayout == NDSLayoutStacked {
				for y := 0; y < NDSHeight; y++ {
					copy(ndsArranged[y*int(panelStride):(y+1)*int(panelStride)], srcWords[y*int(capStride):y*int(capStride)+int(panelStride)])
					copy(ndsArranged[(y+NDSHeight)*int(panelStride):(y+NDSHeight+1)*int(panelStride)], srcWords[y*int(capStride)+int(panelStride):y*int(capStride)+2*int(panelStride)])
				}
			} else {
				for y := 0; y < NDSHeight; y++ {
					dstRow := (y + NDSHeight/2) * int(panelStride)
					copy(ndsArranged[dstRow:dstRow+int(panelStride)], srcWords[y*int(capStride):y*int(capStride)+int(panelStride)])
				}
			}
			scaleSrc = uintptr(unsafe.Pointer(&ndsArranged[0]))
			scaleStride = panelStride
			scaleW = panelW
			scaleH = panelH
			if activeOverlay == nil {
				var maskView OverlayView
				if cfg.NDSLayout == NDSLayoutStacked {
					maskView.Picture = image.Rect(400, 0, 880, 720)
				} else {
					maskView.Picture = image.Rect(160, 180, 1120, 540)
				}
				activeOverlay = scaler.prepareOverlay(&maskView)
			}
		} else if frame.interlaced && frame.height <= deinterlaceMaxFieldHeight {
			if overlayOnlyRefresh && deint.wovenH > 0 && deint.lastSeq == frame.sequence &&
				deint.wovenW == frame.width {
				scaleSrc = deint.wovenBase()
				scaleStride = uint64(frame.width)
				scaleH = deint.wovenH
				scaleFmt = FormatBGRX8888
				scalePal = nil
				lastInterlaced = true
			} else {
				if !privateSource && w.slotReused(frame, overlayOnlyRefresh) {
					continue
				}
				if !decodeCaptureFieldBGRX(scaleSrc, frame.format, frame.width, frame.height, activePalette, deint.scratchField()) {
					failureMessage = "cpuhdmi: interlaced field decode failed"
					break
				}
				if !privateSource && w.slotReused(frame, overlayOnlyRefresh) {
					continue
				}
				wovenH, ok := deint.Process(frame.sequence, frame.width, frame.height, frame.fieldOdd, deint.scratchField())
				if !ok {
					failureMessage = "cpuhdmi: interlaced field deinterlace failed"
					break
				}
				scaleSrc = deint.wovenBase()
				scaleStride = uint64(frame.width)
				deinterlaced = true
				scaleH = wovenH
				scaleFmt = FormatBGRX8888
				scalePal = nil
				lastInterlaced = true
			}
			privateSource = true
		} else {
			deint.reset()
			lastInterlaced = false
		}

		rotated := rotation > 1 && !direct
		if rotated {
			if !arcade.snapshot(scaleSrc, scaleStride, scaleW, scaleH, scaleFmt) {
				failureMessage = "cpuhdmi: invalid arcade capture"
				break
			}
			if !privateSource && w.slotReused(frame, overlayOnlyRefresh) {
				continue
			}
			if !arcade.orient(scaleW, scaleH, rotation, scaleFmt, scalePal) {
				failureMessage = "cpuhdmi: invalid arcade picture"
				break
			}
			scaleSrc, scaleStride, scaleW, scaleH, scaleFmt, scalePal = arcade.source, arcade.stride, arcade.width, arcade.height, FormatBGRX8888, nil
		}
		// Copy and reconstruct while the previous flip is pending. Only
		// progressive stripes can update the active slot behind the beam.
		// Switch layouts and update the keyboard on a back slot. Normal
		// surrounds retain their existing direct beam path.
		dockChanged := (activeSlotDocked || activeOverlay.picture().Dy() < PictureHeight) && lastRenderedOvGen != overlayGenSeen
		useBeamDirect := cfg.Mode == ModeBeam && !wholeFrame && !frame.interlaced && !overlayOnlyRefresh && !direct && hasActiveSlot && raster.active &&
			useCrop == activeSlotCropped && !dockChanged
		var targetSlot uint8
		if err := waitScanout(); err != nil {
			failureMessage = err.Error()
			break
		}
		if useBeamDirect {
			targetSlot = activeSlot
		} else {
			slot, err := w.backend.BackSlot()
			if err != nil {
				failureMessage = err.Error()
				break
			}
			if int(slot) >= ScanoutSlotCount {
				failureMessage = fmt.Sprintf("invalid scanout back slot %d", slot)
				break
			}
			targetSlot = slot
		}

		var dstStrideWords uint64 = OutWidth
		var dstXOffset uint64 = PictureLeft
		if useCrop {
			dstStrideWords = PictureWidth
			dstXOffset = 0
		}
		needPillarboxes := !useCrop && (slotPillarboxVersion[targetSlot] != pillarboxVersion)
		if wholeFrame || overlayOnlyRefresh || frame.interlaced || direct {
			var err error
			if direct {
				err = scaler.CopyDirectFrame(frame.pixels, frame.strideWords, mapping.ScanoutSlots[targetSlot], activeOverlay)
			} else {
				err = scaler.ScaleBand(
					scaleSrc, scaleStride,
					scaleW, scaleH, cfg.Scale, cfg.CRT, scaleFmt, scalePal,
					mapping.ScanoutSlots[targetSlot], dstStrideWords, dstXOffset,
					0, PictureHeight, needPillarboxes, activeOverlay,
				)
			}
			if err != nil {
				failureMessage = err.Error()
				break
			}
			w.backend.CleanScanoutRange(int(targetSlot), ScanoutSlotBytes)
			w.backend.WriteFence()

			if !rotated && !privateSource && w.slotReused(frame, overlayOnlyRefresh) {
				continue
			}

			afterScaleNS := nowNS()
			if w.stopReq.Load() {
				break
			}
			info, err := w.backend.PublishScanoutSlot(targetSlot)
			afterPresentNS := nowNS()
			if err != nil {
				failureMessage = err.Error()
				break
			}

			activeSlot = targetSlot
			hasActiveSlot = true
			activeSlotCropped = useCrop
			activeSlotDocked = activeOverlay.picture().Dy() < PictureHeight
			lastScanoutPoll = w.now()
			if useCrop || direct {
				slotPillarboxVersion[targetSlot] = 0
			} else {
				slotPillarboxVersion[targetSlot] = pillarboxVersion
			}
			lastRenderedOvGen = overlayGenSeen
			lastFrame = frame
			lastFrame.inProgress = false
			lastFrame.writeLine = frame.height
			hasLastFrame = true
			if frame.format == FormatIndex8 {
				lastFramePalette = framePalette
			}

			if overlayOnlyRefresh {
				present(presentation{info: info, submitted: nowNS()})
				serviceFrameWaiters(true)
				continue
			}

			var dist uint64 = 1
			if lastPresented != 0 {
				dist = uint64(sequenceDistance(lastPresented, frame.sequence))
			}
			lastPresented = frame.sequence

			w.mu.Lock()
			if capSeenNS >= waitStartNS {
				w.status.CaptureWait.Record(capSeenNS - waitStartNS)
			}
			var scaleNS uint64
			if afterScaleNS >= capSeenNS+fenceNS {
				scaleNS = afterScaleNS - capSeenNS - fenceNS
			}
			w.status.ScaleWrite.Record(scaleNS)
			w.status.Publish.Record(uint64(info.SubmitUS) * 1000)
			w.status.CaptureToPublish.Record(scaleNS + uint64(info.CleanUS+info.SubmitUS)*1000)
			w.mu.Unlock()
			present(presentation{
				info: info, capture: capSeenNS, submitted: afterPresentNS, dist: dist,
				width: frame.width, height: frame.height, sequence: frame.sequence,
				deinterlaced: deinterlaced, odd: frame.fieldOdd,
			})
			serviceFrameWaiters(true)
			waitStartNS = afterPresentNS
			continue
		}

		// ModeStripe / ModeBeam progressive partitioning
		type stripeState struct {
			oyBegin, oyEnd int
			syBegin, syEnd int
			ready          bool
			readyNS        uint64
			beamWaited     bool
			beamWaitStart  time.Time
		}
		stripes := int(cfg.Stripes)
		var plan [16]stripeState
		dstH := activeOverlay.picture().Dy()
		for s := 0; s < stripes; s++ {
			oy0 := (s * dstH) / stripes
			oy1 := ((s + 1) * dstH) / stripes
			sy0, sy1 := SourceRowsForBand(scaleH, dstH, cfg.Scale, cfg.CRT, oy0, oy1)
			if s == stripes-1 && needPillarboxes {
				oy1 = OutHeight // Include the dock in the final band of a dirty slot.
			}
			plan[s] = stripeState{oyBegin: oy0, oyEnd: oy1, syBegin: sy0, syEnd: sy1}
		}

		remainingMask := uint32((1 << stripes) - 1)
		frameRaced := false
		var totalScaleNS uint64
		stripeWaitActive := false
		var stripeWaitStart uint64

		for remainingMask != 0 && !w.stopReq.Load() {
			commit := w.backend.ReadTrailerWord(frame.slotIndex, trailerSeqWord)
			commitFmt, commitOK := CaptureFormatFromMagic(w.backend.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
			if commit == frame.sequence && commitOK {
				if commitFmt != frame.format {
					frameRaced = true
					break
				}
				frame.inProgress = false
				frame.writeLine = frame.height
			} else {
				prog := readCaptureProgress(w.backend, frame.slotIndex)
				if !prog.valid || !prog.frameValid || prog.token != frame.sequence ||
					prog.width != frame.width || prog.height != frame.height {
					frameRaced = true
					break
				}
				frame.writeLine = prog.writeLine
			}

			curNS := nowNS()
			estV := raster.update(w.backend, curNS)
			chosen := -1
			anyReady := false

			for s := 0; s < stripes; s++ {
				if remainingMask&(1<<s) == 0 {
					continue
				}
				st := &plan[s]
				if !st.ready && (!frame.inProgress || frame.writeLine >= st.syEnd) {
					st.ready = true
					st.readyNS = curNS
				}
				if !st.ready {
					continue
				}
				anyReady = true
				if chosen < 0 {
					if useBeamDirect && raster.active && isBeamHazard(estV, st.oyBegin, st.oyEnd) {
						if !st.beamWaited {
							st.beamWaited = true
							st.beamWaitStart = w.now()
							w.mu.Lock()
							w.status.BeamWaits++
							w.mu.Unlock()
						}
						if w.now().Sub(st.beamWaitStart) < beamHazardTimeout {
							continue
						}
					}
					chosen = s
				}
			}

			if chosen < 0 {
				if anyReady && stripeWaitActive {
					stripeWaitActive = false
					w.mu.Lock()
					if curNS >= stripeWaitStart {
						w.status.StripeWait.Record(curNS - stripeWaitStart)
					}
					w.mu.Unlock()
				} else if !anyReady && !stripeWaitActive {
					stripeWaitActive = true
					stripeWaitStart = curNS
				}
				time.Sleep(spinDur)
				continue
			}

			if stripeWaitActive {
				stripeWaitActive = false
				w.mu.Lock()
				if curNS >= stripeWaitStart {
					w.status.StripeWait.Record(curNS - stripeWaitStart)
				}
				w.mu.Unlock()
			}

			st := &plan[chosen]
			if st.beamWaited {
				beamWaitNS := uint64(w.now().Sub(st.beamWaitStart).Nanoseconds())
				w.mu.Lock()
				w.status.BeamWait.Record(beamWaitNS)
				w.mu.Unlock()
			}
			margin := beamSafetyMargin(estV, st.oyBegin, st.oyEnd)
			sStart := nowNS()
			if err := scaler.ScaleBand(
				scaleSrc, scaleStride,
				frame.width, scaleH, cfg.Scale, cfg.CRT, scaleFmt, scalePal,
				mapping.ScanoutSlots[targetSlot], dstStrideWords, dstXOffset,
				st.oyBegin, st.oyEnd, needPillarboxes, activeOverlay,
			); err != nil {
				failureMessage = err.Error()
				frameRaced = true
				break
			}
			w.backend.CleanScanoutRange(int(targetSlot), ScanoutSlotBytes)
			w.backend.WriteFence()
			sEnd := nowNS()
			if sEnd >= sStart {
				totalScaleNS += sEnd - sStart
			}
			if st.readyNS > 0 && sEnd >= st.readyNS {
				w.mu.Lock()
				w.status.StripeToScanout.Record(sEnd - st.readyNS)
				w.mu.Unlock()
			}
			remainingMask &^= 1 << chosen
			w.mu.Lock()
			w.status.StripesRendered++
			if useBeamDirect && raster.active && margin < w.status.MinBeamMarginLines {
				w.status.MinBeamMarginLines = margin
			}
			w.mu.Unlock()
		}

		if failureMessage != "" {
			break
		}
		if w.stopReq.Load() {
			break
		}
		if frameRaced {
			w.mu.Lock()
			w.status.SlotRaces++
			w.mu.Unlock()
			continue
		}

		// Wait for full commit before ending stripe/beam frame. Dims,
		// including interlaced flags, are written with that commit.
		for !w.stopReq.Load() {
			commitSeq := w.backend.ReadTrailerWord(frame.slotIndex, trailerSeqWord)
			commitFmt, commitOK := CaptureFormatFromMagic(w.backend.ReadTrailerWord(frame.slotIndex, trailerMagicWord))
			if commitSeq == frame.sequence && commitOK && commitFmt == frame.format {
				break
			}
			prog := readCaptureProgress(w.backend, frame.slotIndex)
			if !prog.valid || prog.token != frame.sequence {
				w.mu.Lock()
				w.status.SlotRaces++
				w.mu.Unlock()
				frameRaced = true
				break
			}
			time.Sleep(spinDur)
		}
		if w.stopReq.Load() {
			break
		}
		if frameRaced {
			continue
		}
		_, _, committedInterlaced, committedFieldOdd := ParseCaptureDims(w.backend.ReadTrailerWord(frame.slotIndex, trailerDimsWord))
		if committedInterlaced {
			// A 240p stripe session can switch to 480i at the same field
			// size. Drop the progressive stripe result and reconsider the
			// committed field through the deinterlace path.
			lastInterlaced = true
			frame.interlaced = true
			frame.fieldOdd = committedFieldOdd
			continue
		}

		var info ScanoutInfo
		if !useBeamDirect {
			info, err = w.backend.PublishScanoutSlot(targetSlot)
			if err != nil {
				failureMessage = err.Error()
				break
			}
		} else {
			if polled, err := w.backend.PollScanout(); err == nil {
				info = polled
			}
		}
		afterPresentNS := nowNS()

		activeSlot = targetSlot
		hasActiveSlot = true
		activeSlotCropped = useCrop
		activeSlotDocked = activeOverlay.picture().Dy() < PictureHeight
		lastScanoutPoll = w.now()
		if useCrop {
			slotPillarboxVersion[targetSlot] = 0
		} else {
			slotPillarboxVersion[targetSlot] = pillarboxVersion
		}
		lastRenderedOvGen = overlayGenSeen
		lastFrame = frame
		lastFrame.inProgress = false
		lastFrame.writeLine = frame.height
		hasLastFrame = true
		if frame.format == FormatIndex8 {
			lastFramePalette = framePalette
		}

		var dist uint64 = 1
		if lastPresented != 0 {
			dist = uint64(sequenceDistance(lastPresented, frame.sequence))
		}
		lastPresented = frame.sequence

		w.mu.Lock()
		if capSeenNS >= waitStartNS {
			w.status.CaptureWait.Record(capSeenNS - waitStartNS)
		}
		w.status.ScaleWrite.Record(totalScaleNS)
		w.status.Publish.Record(uint64(info.SubmitUS) * 1000)
		w.status.CaptureToPublish.Record(totalScaleNS + uint64(info.CleanUS+info.SubmitUS)*1000)
		w.mu.Unlock()
		present(presentation{
			info: info, capture: capSeenNS, submitted: afterPresentNS, dist: dist,
			width: frame.width, height: frame.height, sequence: frame.sequence,
			deinterlaced: deinterlaced, odd: frame.fieldOdd,
		})
		serviceFrameWaiters(true)
		waitStartNS = afterPresentNS
	}

	if err := waitScanout(); err != nil && failureMessage == "" {
		failureMessage = err.Error()
	}
	w.mu.Lock()
	w.running = false
	if !w.startAt.IsZero() {
		now := w.now()
		if !now.Before(w.startAt) {
			w.status.WallNS = uint64(now.Sub(w.startAt).Nanoseconds())
		}
	}
	if failureMessage != "" {
		w.status.State = "failed"
		w.status.Error = failureMessage
	} else {
		w.status.State = "stopped"
	}
	w.mu.Unlock()
}
