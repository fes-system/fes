package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func (a *App) drainResults() {
	for {
		select {
		case result := <-a.results:
			a.applyResult(result)
		default:
			return
		}
	}
}

func (a *App) applyResult(result workResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if result.gen != a.workGen {
		return
	}
	if a.gpuParked {
		delete(a.inflight, result.key())
		return
	}
	delete(a.inflight, result.key())
	if result.kind == workScreenshot {
		if result.shotGen != a.shotGen {
			return
		}
		if result.err != nil && errors.Is(result.err, context.Canceled) {
			return
		}
		a.applyScreenshotResultLocked(result)
		return
	}
	if result.err != nil && (errors.Is(result.err, context.Canceled) || errors.Is(result.err, context.DeadlineExceeded)) {
		return
	}
	if result.kind == workPresentation && result.err == nil {
		if shots := shared.ScreenshotHandles(result.screenshotIDs); len(shots) > 0 {
			a.shotIDs[result.gameID] = shots
		} else {
			delete(a.shotIDs, result.gameID)
		}
		if presentationComplete(result.state, result.attribution) {
			a.details[result.gameID] = shared.FocusDetail{
				Year:          strings.TrimSpace(result.year),
				Genre:         strings.TrimSpace(result.genre),
				Studio:        strings.TrimSpace(result.studio),
				Players:       strings.TrimSpace(result.players),
				Summary:       strings.TrimSpace(result.summary),
				Attribution:   strings.TrimSpace(result.attribution),
				ScreenshotIDs: shared.ScreenshotHandles(result.screenshotIDs),
			}
		}
		a.clampCarouselLocked()
	}
	if !a.inPrefetchLocked(result.gameID) {
		delete(a.covers, result.gameID)
		return
	}
	slot := a.covers[result.gameID]
	if slot == nil {
		slot = &coverSlot{}
		a.covers[result.gameID] = slot
	}
	if result.kind == workPresentation {
		if result.err != nil || !presentationComplete(result.state, result.attribution) {
			schedulePresentationRetry(slot)
		} else {
			slot.detailTry = 0
			slot.detailNext = time.Time{}
		}
	}
	if result.err != nil {
		if slot.phase == coverReady {
			return
		}
		if result.kind == workPresentation && slot.handle != "" {
			if slot.phase != coverFailed {
				slot.phase = coverArtwork
			}
			return
		}
		slot.phase = coverFailed
		slot.message = result.err.Error()
		return
	}
	switch result.kind {
	case workPresentation:
		complete := presentationComplete(result.state, result.attribution)
		if slot.phase == coverReady && !complete {
			return
		}
		prevHandle := slot.handle
		if result.handle != "" || result.missing {
			slot.handle = result.handle
		}
		if slot.handle == "" {
			slot.image = nil
			slot.phase = coverMissing
			return
		}
		if slot.handle == prevHandle && (slot.phase == coverReady || slot.phase == coverFailed) {
			return
		}
		if slot.handle != prevHandle {
			slot.image = nil
		}
		slot.phase = coverArtwork
	case workArtwork:
		slot.image = result.image
		slot.phase = coverReady
	}
}

func presentationComplete(state, attribution string) bool {
	state = strings.TrimSpace(state)
	switch strings.ToLower(state) {
	case "offline":
		return false
	case "ready":
		return strings.TrimSpace(attribution) != ""
	case "disabled", "unconfigured", "no_match", "ambiguous":
		return true
	default:
		return true
	}
}

func presentationRetryDelay(fails int) time.Duration {
	if fails < 1 {
		fails = 1
	}
	delay := presentationRetryMin
	for i := 1; i < fails && delay < presentationRetryMax; i++ {
		delay *= 2
	}
	if delay > presentationRetryMax {
		return presentationRetryMax
	}
	return delay
}

func schedulePresentationRetry(slot *coverSlot) {
	if slot == nil {
		return
	}
	slot.detailTry++
	slot.detailNext = time.Now().Add(presentationRetryDelay(slot.detailTry))
}

func (a *App) queueVisibleWork(now time.Time) {
	a.mu.Lock()
	if a.gpuParked || a.attractActive {
		a.mu.Unlock()
		return
	}
	var queue []pendingWork
	queue = a.queueRoomDetailWorkLocked(now, queue)
	queue = a.queueFocusedScreenshotsLocked(queue)
	a.evictCoversLocked()
	a.evictShotsLocked()
	a.mu.Unlock()
	for _, item := range queue {
		select {
		case a.jobs <- item.item:
		default:
			a.mu.Lock()
			delete(a.inflight, item.key)
			a.mu.Unlock()
		}
	}
}

func (a *App) inPrefetchLocked(gameID string) bool {
	if a.room != nil && a.detailOpen && a.roomDetail.ID == gameID {
		return true
	}
	return false
}

func (a *App) evictCoversLocked() {
	keep := map[string]struct{}{}
	if a.room != nil && a.detailOpen && a.roomDetail.ID != "" {
		keep[a.roomDetail.ID] = struct{}{}
	}
	for id := range a.covers {
		if _, ok := keep[id]; ok {
			continue
		}
		// Drop the slot even when its request is still running. A later result
		// is discarded by applyResult if the game remains outside the window;
		// retaining the slot would expose stale artwork until that request ends.
		delete(a.covers, id)
	}
}

func (a *App) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-a.jobs:
			a.mu.Lock()
			jobCtx := a.workCtx
			gen := a.workGen
			parked := a.gpuParked
			shotGen := a.shotGen
			shotCtx := a.shotCtx
			a.mu.Unlock()
			if jobCtx == nil {
				jobCtx = ctx
			}
			workCtx := jobCtx
			if item.kind == workScreenshot && shotCtx != nil {
				workCtx = shotCtx
			}
			if item.gen != gen || parked || (item.kind == workScreenshot && item.shotGen != shotGen) {
				a.dropStaleWork(item)
				continue
			}
			result := a.doWork(workCtx, item)
			result.gen = item.gen
			if item.gen != gen || workCtx.Err() != nil {
				a.dropStaleWork(item)
				continue
			}
			if item.kind == workScreenshot {
				a.mu.Lock()
				staleShot := item.shotGen != a.shotGen
				a.mu.Unlock()
				if staleShot {
					a.dropStaleWork(item)
					continue
				}
			}
			select {
			case a.results <- result:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (a *App) dropStaleWork(item workItem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.workGen != item.gen {
		return
	}
	if item.kind == workScreenshot && a.shotGen != item.shotGen {
		return
	}
	delete(a.inflight, item.key())
}

func (a *App) doWork(ctx context.Context, item workItem) workResult {
	switch item.kind {
	case workPresentation:
		pres, err := a.client.GamePresentation(ctx, item.gameID)
		if err != nil {
			return workResult{kind: workPresentation, gameID: item.gameID, err: err}
		}
		handle := shared.CoverHandle(hostclient.Game{ID: item.gameID}, pres)
		result := workResult{kind: workPresentation, gameID: item.gameID, handle: handle, missing: handle == "", state: pres.State}
		if pres.Presentation != nil {
			result.year = pres.Presentation.Year
			result.genre = pres.Presentation.Genre
			result.summary = pres.Presentation.Summary
			result.studio = pres.Presentation.Studio
			result.players = pres.Presentation.Players
			result.screenshotIDs = shared.ScreenshotHandles(pres.Presentation.ScreenshotIDs)
		}
		result.attribution = pres.AttributionLabel()
		return result
	case workArtwork:
		img, err := a.fetchDecodedArtwork(ctx, item.handle, shared.CoverMaxWidth, shared.CoverMaxHeight, shared.DecodeCover)
		if err != nil {
			return workResult{kind: workArtwork, gameID: item.gameID, err: err}
		}
		return workResult{kind: workArtwork, gameID: item.gameID, handle: item.handle, image: img}
	case workScreenshot:
		img, err := a.fetchDecodedArtwork(ctx, item.handle, shared.ScreenshotMaxWidth, shared.ScreenshotMaxHeight, shared.DecodeScreenshot)
		if err != nil {
			return workResult{kind: workScreenshot, gameID: item.gameID, handle: item.handle, shotGen: item.shotGen, err: err}
		}
		return workResult{kind: workScreenshot, gameID: item.gameID, handle: item.handle, image: img, shotGen: item.shotGen}
	default:
		return workResult{kind: item.kind, gameID: item.gameID, err: fmt.Errorf("unknown work")}
	}
}

func (a *App) fetchDecodedArtwork(ctx context.Context, handle string, maxW, maxH int, decode func([]byte) (*image.RGBA, error)) (*image.RGBA, error) {
	cache := a.thumbCacheValue()
	if cache != nil && handle != "" {
		if img, ok := cache.Get(handle, maxW, maxH); ok {
			return img, nil
		}
	}
	data, _, err := a.client.Artwork(ctx, handle)
	if err != nil {
		return nil, err
	}
	img, err := decode(data)
	if err != nil {
		return nil, err
	}
	if cache != nil && handle != "" {
		// Best-effort cache write: unwritable dirs or uncacheable handles must not break display.
		_, _ = cache.Put(handle, maxW, maxH, img)
	}
	return img, nil
}
