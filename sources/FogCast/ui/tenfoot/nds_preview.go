// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"context"
	"image"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// One capture at a time. Leave time for input and panel updates on the kit.
const ndsFrameAge = time.Second

// An input or HTTP reconnect does not restart the frame producer.
type ndsCapture struct {
	target   string
	runtime  protocol.RuntimeInputIdentity
	sequence uint32
}

// Match the FV56 writer and CpuHdmi's IsNewerSequence. With the same
// producer, a complete but older slot cannot extend input freshness.
// The writer skips zero at wrap, so the counter has 2^32-1 values.
func (c ndsCapture) newerThan(prev ndsCapture) bool {
	if c.target != prev.target || c.runtime != prev.runtime {
		return true
	}
	if c.sequence == prev.sequence || c.sequence == 0 {
		return false
	}
	if prev.sequence == 0 {
		return true
	}
	distance := c.sequence - prev.sequence
	if c.sequence < prev.sequence {
		distance--
	}
	return distance <= 0x7fffffff
}

// This local pointer is drawn only by the paired launcher. It never
// changes the captured frame or the HDMI image.
type ndsCursor struct {
	point            image.Point
	visible, pressed bool
}

type ndsPreview struct {
	cursor   ndsCursor
	session  hostclient.SessionResult
	lease    string
	captured time.Time
	shown    time.Time
	screen   Screen
	pen      *ndsStroke
	lifted   time.Time // last acknowledged lift, including a previous stream's final lift
	failed   bool
}

func (a *App) pairedDSLocked() bool {
	return a.pairedDSPlayLocked(a.session)
}

func (a *App) pairedDSPlayLocked(play hostclient.SessionResult) bool {
	return a.client != nil && a.client.paired && !a.kitHost && play.CorePackage != nil && play.CorePackage.CoreID == protocol.NDSCore
}

func (a *App) ndsFocusedLocked() bool {
	return a.gpuParked && !a.surroundShownLocked() && !a.console.open && !a.textEntryOpenLocked() &&
		!a.inputBusy && !a.session.CoreMouse && !a.playHIDInputBlockedLocked() &&
		a.forwardsPlayHIDLocked() && !a.playHIDFailClosedLocked() &&
		!a.hostUnreachable && a.kitLease.State == "held" && a.kitLease.Owner != "" && a.kitLease.Generation != "" &&
		a.kitLease.TargetReachable && hostclient.NDSFrameCapable(a.session)
}

func (a *App) ndsReadyLocked(now time.Time) bool {
	return a.pairedDSLocked() && a.previewWantedLocked() && a.ndsFocusedLocked() &&
		runtimeInputReportFresh(a.sessionObservedAt, now) && runtimeInputReportFresh(a.healthObservedAt, now) &&
		runtimeInputReportFresh(a.sessionRuntimeInputReportedAt, now)
}

func (v *ndsPreview) matches(a *App) bool {
	return v.lease == a.kitLease.Generation && samePlayHIDSession(v.session, a.session) &&
		a.session.Input != nil && a.session.Input.SessionID == v.session.Input.SessionID
}

func (a *App) runNDSPreview(ctx context.Context, gen int, v *ndsPreview) {
	defer a.finishPreview(gen)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		started := time.Now()
		frame, cancel := context.WithTimeout(ctx, ndsFrameAge)
		img, sequence, err := a.client.NDSFrame(frame, v.session)
		cancel()
		a.mu.Lock()
		if ctx.Err() != nil || gen != a.previewGen || a.nds != v {
			a.mu.Unlock()
			return
		}
		now := time.Now()
		if err != nil || now.Sub(started) >= ndsFrameAge || !a.ndsReadyLocked(now) || !v.matches(a) {
			a.stopPreviewLocked()
			a.previewFails++
			a.previewNext = now.Add(previewRetryDelay(a.previewFails))
			a.mu.Unlock()
			return
		}
		// The bridge can serve its last complete capture while the
		// producer stalls. A successful GET cannot renew that frame.
		capture := ndsCapture{v.session.TargetID, *v.session.RuntimeInput, sequence}
		if capture.newerThan(a.lastNDSCapture) {
			a.lastNDSCapture = capture
			a.previewImage = img
			a.previewSeq++
			a.previewFails = 0
			a.previewNext = time.Time{}
			v.captured = started
		} else if now.Sub(v.captured) >= ndsFrameAge && !a.ndsKeepLidLocked(v, now) {
			v.cancelPen()
			a.previewImage = nil
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Use an even number of rows for each LCD. The header and left-hand
// session controls are outside the picture, including the room button.
func ndsLCDs(s Screen) image.Rectangle {
	w, h := s.contentWidth(), s.contentHeight()
	if w < 320 || h < 210 {
		return image.Rectangle{}
	}
	// On compact windows leave a lane below the picture for the
	// full-width Hardware room button instead of shrinking the LCDs.
	left := 404
	if w < 640 {
		left = 176
		h -= 68
	}
	unit := min((h-20)/6, (w-left-10)/4)
	x := s.contentLeft() + max(left, (w-4*unit)/2)
	y := s.contentTop() + (h-6*unit)/2
	return image.Rect(x, y, x+4*unit, y+6*unit)
}

func ndsPosition(s Screen, x, y int) (image.Point, bool) {
	r := ndsLCDs(s)
	r.Min.Y += r.Dy() / 2
	if !image.Pt(x, y).In(r) {
		return image.Point{}, false
	}
	return image.Pt((x-r.Min.X)*256/r.Dx(), (y-r.Min.Y)*192/r.Dy()), true
}

// Only arm hit testing after the paired frame has actually been presented.
// The capture worker may already have fetched another frame of this play.
func (a *App) ndsPresented(s Snapshot, tex gpuTexture) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.nds
	if v == nil || v != s.Preview.nds {
		return
	}
	if !s.GPUParked || s.Surround.Active || s.Attract.Active || s.OSK.Open || s.TapePicker.Open ||
		s.Preview.Image == nil || tex.src != s.Preview.Image || s.Screen != a.screen || ndsLCDs(s.Screen).Empty() {
		v.shown = time.Time{}
		v.cancelPen()
		return
	}
	if v.screen != s.Screen {
		v.cancelPen()
	}
	v.screen = s.Screen
	v.shown = s.Preview.captured
}
