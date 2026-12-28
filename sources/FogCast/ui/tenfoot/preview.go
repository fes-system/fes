package tenfoot

import (
	"context"
	"errors"
	"github.com/fes-system/fes/sources/software/ui/shared"
	"image"
	"io"
	"time"
)

const (
	previewRetryMin = time.Second
	previewRetryMax = 8 * time.Second
	previewLabel    = "Preview"
)

// PreviewSnapshot is the optional now-playing surface.
type PreviewSnapshot struct {
	cursor      ndsCursor
	nds         *ndsPreview
	captured    time.Time
	Label       string
	Image       *image.RGBA
	FrameSeq    int
	Live        bool
	Unavailable bool
}

func previewRetryDelay(fails int) time.Duration {
	if fails < 1 {
		fails = 1
	}
	delay := previewRetryMin
	for i := 1; i < fails && delay < previewRetryMax; i++ {
		delay *= 2
	}
	if delay > previewRetryMax {
		return previewRetryMax
	}
	return delay
}

func (a *App) previewWantedLocked() bool {
	if a.cancel == nil || a.ctx == nil {
		return false
	}
	if a.attractActive {
		return false
	}
	if a.settingsOpen || a.detailOpen {
		return false
	}
	if a.stopPhase == "stopping" {
		return false
	}
	return a.session.State == "active"
}

func (a *App) syncPreviewLocked() {
	ds := a.pairedDSLocked()
	if ds && a.nds == nil && (a.previewLive || a.previewImage != nil || a.previewUnavailable) ||
		a.nds != nil && (!ds || !a.nds.matches(a)) {
		a.stopPreviewLocked()
		a.previewUnavailable = false
		a.previewNext = time.Time{}
		a.previewFails = 0
	}
	if !a.previewWantedLocked() || (ds && !a.ndsFocusedLocked()) {
		if a.previewCancel != nil || a.previewLive || a.previewImage != nil {
			a.stopPreviewLocked()
		}
		a.previewUnavailable = false
		a.previewFails = 0
		a.previewNext = time.Time{}
		return
	}
	// applySessionLocked updates the observation timestamps immediately
	// after syncing the parked screen. Wait for the next tick to start.
	if ds && a.sessionObservedAt.IsZero() {
		return
	}
	if ds && !a.ndsReadyLocked(time.Now()) {
		if a.nds != nil {
			a.stopPreviewLocked()
		}
		return
	}
	if a.previewUnavailable {
		return
	}
	if a.previewLive {
		return
	}
	if !a.previewNext.IsZero() && time.Now().Before(a.previewNext) {
		return
	}
	a.startPreviewLocked()
}

func (a *App) startPreviewLocked() {
	a.stopPreviewLocked()
	parent := a.ctx
	if parent == nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	a.previewCancel = cancel
	a.previewLive = true
	a.previewUnavailable = false
	gen := a.previewGen
	if a.pairedDSLocked() {
		a.nds = &ndsPreview{session: a.session, lease: a.kitLease.Generation}
		go a.runNDSPreview(ctx, gen, a.nds)
		return
	}
	go a.runPreview(ctx, gen)
}

func (a *App) stopPreviewLocked() {
	if a.nds != nil {
		a.nds.cancelPen()
		a.nds = nil
	}
	a.previewGen++
	if a.previewCancel != nil {
		a.previewCancel()
		a.previewCancel = nil
	}
	a.previewLive = false
	a.previewImage = nil
	a.previewSeq = 0
}

func (a *App) runPreview(ctx context.Context, gen int) {
	defer a.finishPreview(gen)
	if a.client == nil {
		a.notePreviewError(gen, PreviewUnavailable{Message: "session preview is unavailable"})
		return
	}
	stream, err := a.client.OpenSessionPreview(ctx)
	if err != nil {
		a.notePreviewError(gen, err)
		return
	}
	defer stream.Close()
	for {
		if ctx.Err() != nil {
			return
		}
		jpeg, err := stream.NextJPEG()
		if err != nil {
			a.notePreviewError(gen, err)
			return
		}
		img, err := shared.DecodeStill(jpeg)
		if err != nil {
			continue
		}
		a.mu.Lock()
		stale := gen != a.previewGen
		if !stale {
			a.previewImage = img
			a.previewSeq++
			a.previewFails = 0
			a.previewNext = time.Time{}
		}
		a.mu.Unlock()
		if stale {
			return
		}
	}
}

func (a *App) finishPreview(gen int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if gen != a.previewGen {
		return
	}
	a.previewLive = false
}

func (a *App) notePreviewError(gen int, err error) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = PreviewUnavailable{Message: "session preview is unavailable"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if gen != a.previewGen {
		return
	}
	a.previewLive = false
	if IsPreviewUnavailable(err) && previewUnavailablePermanent(err) {
		a.previewUnavailable = true
		a.previewImage = nil
		a.previewSeq = 0
		return
	}
	a.previewFails++
	a.previewNext = time.Now().Add(previewRetryDelay(a.previewFails))
}

// Player one can aim before the pointer has ever moved. DS play consumes
// pad input directly, so the launcher's last input device can still be a mouse.
func (a *App) ndsHintLocked() string {
	const mouse = "Click or drag on the lower screen"
	if p := a.nds.pen; p != nil && p.down && !p.pad {
		return mouse
	}
	for id, pad := range a.pads {
		if pad.Player != 1 {
			continue
		}
		if !pad.NoGuide {
			return "R stick aims. RT taps. Guide stops."
		}
		keys := a.padPrompts[id]
		if padSettingsComboEnabled(pad, a.padProfilesLocked()[pad.GUID]) && keys["SELECT"] != "" && keys["START"] != "" {
			return "R stick. RT taps. Select+Start stop"
		}
		return "Right stick aims. RT touches."
	}
	return mouse
}

func (a *App) previewSnapshotLocked() PreviewSnapshot {
	wanted := a.previewWantedLocked()
	if !wanted && a.previewImage == nil && !a.previewLive {
		return PreviewSnapshot{}
	}
	label := previewLabel
	var captured time.Time
	var cursor ndsCursor
	if a.nds != nil {
		captured = a.nds.captured
		label = a.ndsHintLocked()
		if a.ndsPenReadyLocked(a.nds, time.Now()) {
			cursor = a.nds.cursor
		}
		if a.nds.pen != nil && a.nds.pen.lidOnly {
			label = "Lid closed. Release to open."
		}
		if a.nds.failed {
			label = "Input unavailable"
		}
	}
	return PreviewSnapshot{
		nds: a.nds, captured: captured, cursor: cursor,
		Label:       label,
		Image:       a.previewImage,
		FrameSeq:    a.previewSeq,
		Live:        a.previewLive,
		Unavailable: a.previewUnavailable,
	}
}
