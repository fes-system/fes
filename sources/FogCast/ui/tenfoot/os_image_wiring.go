//go:build !wasip1 && !tamago

package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
)

// The OS image follows the channel like kit software: a first check soon
// after start, then hourly. A staged automatic image is applied once the kit
// has been idle for osImageIdle, checked every osImageIdlePoll.
const (
	osImageFirstCheck  = 2 * time.Minute
	osImageInterval    = time.Hour
	osImageIdlePoll    = time.Minute
	osImageConfirmPoll = 10 * time.Second
	// The bootstrap falls back from an unconfirmed trial after 180 s, so a
	// trial still unconfirmed after this is left to fall back.
	osImageConfirmFor = 150 * time.Second
)

// osImageManager is the part of the catalog manager the follower uses.
type osImageManager interface {
	RefreshSources(context.Context) []catalogmanager.SourceState
	OSImageOffer(context.Context) (catalogmanager.OSImageOffer, error)
	EnqueueOSImage(catalogmanager.OSImageOffer) (catalogmanager.JobSnapshot, error)
	Job(string) (catalogmanager.JobSnapshot, bool)
	ApplyOSImage(context.Context, catalogmanager.OSImageOffer) error
	KitImageStatus(context.Context) (appliance.BootStatus, error)
	ConfirmOSImage(context.Context) (appliance.BootStatus, error)
}

type launcherOSImage struct {
	mgr  osImageManager
	idle func(now time.Time, d time.Duration) bool
	now  func() time.Time

	// tried holds the entries this launcher downloaded on its own. A failed
	// automatic download is not repeated until the launcher restarts;
	// Settings can still download it.
	mu    sync.Mutex
	tried map[string]bool
}

func (l *launcherOSImage) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l *launcherOSImage) Offer(ctx context.Context, refresh bool) (OSImageView, error) {
	if refresh {
		l.mgr.RefreshSources(ctx)
	}
	offer, err := l.mgr.OSImageOffer(ctx)
	if err != nil {
		return OSImageView{}, err
	}
	return OSImageView{
		State:          string(offer.State),
		Version:        offer.Entry.Version,
		RunningVersion: offer.RunningVersion,
		Automatic:      offer.Automatic,
		Reason:         offer.Reason,
	}, nil
}

func (l *launcherOSImage) Download(ctx context.Context) error {
	offer, err := l.mgr.OSImageOffer(ctx)
	if err != nil {
		return err
	}
	return l.download(ctx, offer)
}

func (l *launcherOSImage) Apply(ctx context.Context) error {
	offer, err := l.mgr.OSImageOffer(ctx)
	if err != nil {
		return err
	}
	return l.mgr.ApplyOSImage(ctx, offer)
}

func (l *launcherOSImage) download(ctx context.Context, offer catalogmanager.OSImageOffer) error {
	job, err := l.mgr.EnqueueOSImage(offer)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		snap, ok := l.mgr.Job(job.ID)
		if !ok {
			return errors.New("OS image job disappeared")
		}
		switch snap.Phase {
		case catalogmanager.PhaseReady:
			return nil
		case catalogmanager.PhaseFailed, catalogmanager.PhaseCanceled:
			return errors.New(snap.Error)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *launcherOSImage) followChannel(ctx context.Context) {
	l.confirmTrial(ctx)
	timer := time.NewTimer(osImageFirstCheck)
	defer timer.Stop()
	var refreshed time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if kitquiet.Job() != "" {
			timer.Reset(quietRecheck)
			continue
		}
		refresh := refreshed.IsZero() || l.clock().Sub(refreshed) >= osImageInterval
		if refresh {
			refreshed = l.clock()
		}
		timer.Reset(l.checkOnce(ctx, refresh))
	}
}

// confirmTrial confirms this boot's image when it is an unconfirmed trial.
// This launcher running on the new image is what the trial waits for.
func (l *launcherOSImage) confirmTrial(ctx context.Context) {
	deadline := l.clock().Add(osImageConfirmFor)
	for {
		status, err := l.mgr.KitImageStatus(ctx)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "tenfoot: OS image status: %v\n", err)
		case !status.Trial:
			return
		case status.RawIdleReady && status.TrialBootID == status.BootID:
			if _, err := l.mgr.ConfirmOSImage(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "tenfoot: confirm OS image trial: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "tenfoot: OS image %s confirmed\n", status.ImageSHA256)
				return
			}
		}
		if !l.clock().Before(deadline) {
			fmt.Fprintln(os.Stderr, "tenfoot: OS image trial not confirmed; the kit falls back at its next boot")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(osImageConfirmPoll):
		}
	}
}

// checkOnce downloads an automatic offer and applies a staged automatic
// image once the kit is idle. It returns when to check again.
func (l *launcherOSImage) checkOnce(ctx context.Context, refresh bool) time.Duration {
	if poolUpdates() {
		return osImageInterval
	}
	if refresh {
		l.mgr.RefreshSources(ctx)
	}
	offer, err := l.mgr.OSImageOffer(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: OS image check: %v\n", err)
		return osImageInterval
	}
	if offer.State == catalogmanager.OSImageAvailable {
		if !offer.Automatic {
			fmt.Fprintf(os.Stderr, "tenfoot: OS image %s is available but not installed automatically: %s\n", offer.Entry.Version, offer.Reason)
			return osImageInterval
		}
		l.mu.Lock()
		if l.tried == nil {
			l.tried = make(map[string]bool)
		}
		again := l.tried[offer.Entry.ID]
		l.tried[offer.Entry.ID] = true
		l.mu.Unlock()
		if again {
			return osImageInterval
		}
		if err := l.download(ctx, offer); err != nil {
			fmt.Fprintf(os.Stderr, "tenfoot: OS image %s: %v\n", offer.Entry.Version, err)
			return osImageInterval
		}
		fmt.Fprintf(os.Stderr, "tenfoot: OS image %s staged; the kit restarts into it when idle\n", offer.Entry.Version)
		if offer, err = l.mgr.OSImageOffer(ctx); err != nil {
			return osImageIdlePoll
		}
	}
	if offer.State != catalogmanager.OSImageStaged || !offer.Automatic {
		return osImageInterval
	}
	if !l.idle(l.clock(), osImageIdle) {
		return osImageIdlePoll
	}
	fmt.Fprintf(os.Stderr, "tenfoot: kit idle for %s; restarting into OS image %s\n", osImageIdle, offer.Entry.Version)
	if err := l.mgr.ApplyOSImage(ctx, offer); err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: apply OS image %s: %v\n", offer.Entry.Version, err)
		return osImageInterval
	}
	return osImageInterval
}
