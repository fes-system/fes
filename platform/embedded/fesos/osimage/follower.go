// SPDX-License-Identifier: GPL-3.0-or-later

// Package osimage keeps a DE25 TamaGo kit on its update channel's dual-boot
// FIT (ADR 0012). It reads the signed catalog, downloads a newer FIT into
// memory, and installs it through the kit's existing UPLOAD.BIN trial once
// the kit is idle. The selector rolls back a FIT that does not come up.
package osimage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// Platform is the catalog platform of a DE25 TamaGo kit.
var Platform = corecatalog.OSImagePlatform("de25-nano", corecatalog.OSTamaGo)

// The follower checks soon after start, then hourly. A downloaded automatic
// image is installed once the kit has been idle for Idle, checked every
// IdlePoll.
const (
	FirstCheck = 2 * time.Minute
	Interval   = time.Hour
	IdlePoll   = time.Minute
	Idle       = 15 * time.Minute
	// olderLookups bounds how many older entries are read to recognise the
	// image the kit runs.
	olderLookups = 5
)

// Offer states, as tenfoot.OSImageView shows them.
const (
	StateNone      = "none"
	StateCurrent   = "current"
	StateAvailable = "available"
	StateStaged    = "staged"
	StateFailed    = "failed"
)

// Kit is the kit's dual-boot FIT store.
type Kit interface {
	// Running is the SHA-256 of the FIT this boot runs.
	Running(context.Context) (string, error)
	// Failed is the SHA-256 of the FIT the kit last fell back from, or "".
	Failed(context.Context) (string, error)
	// Install writes fit as a trial upload and restarts the kit into it.
	Install(context.Context, []byte) error
}

// Catalog reads the kit's channel.
type Catalog interface {
	Index(ctx context.Context, channel string) (corecatalog.Source, corecatalog.IndexV2, error)
	Descriptor(context.Context, corecatalog.Source, corecatalog.OSImageV2) (corecatalog.OSImageDescriptor, error)
	Payload(context.Context, corecatalog.Source, corecatalog.OSImageDescriptor) ([]byte, error)
}

// Offer is the channel's newest FIT for this kit and what to do with it.
type Offer struct {
	State          string
	Source         corecatalog.Source
	Entry          corecatalog.OSImageV2
	Descriptor     corecatalog.OSImageDescriptor
	RunningVersion string
	// Automatic is true when the kit runs an older image of its channel and
	// has not fallen back from this one. A kit running any other FIT (a
	// development build, say) is offered the image but not updated on its own.
	Automatic bool
	Reason    string
}

// Image is the offered FIT's SHA-256.
func (o Offer) Image() string { return o.Descriptor.Payload.SHA256 }

// Follower implements tenfoot.OSImageService for a TamaGo kit.
type Follower struct {
	Kit     Kit
	Catalog Catalog
	Channel func() string
	Idle    func(now time.Time, d time.Duration) bool
	Now     func() time.Time
	Log     func(format string, args ...any)

	mu      sync.Mutex
	offer   Offer
	planned bool
	// fit holds a downloaded image until it is installed. Installing it is
	// what changes the card, so nothing is written before the kit is idle.
	fit   []byte
	fitOf string
	tried map[string]bool
	// failures counts checks in a row that could not reach the channel.
	failures int
}

var _ tenfoot.OSImageService = (*Follower)(nil)

func (f *Follower) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *Follower) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log(format, args...)
	}
}

// Plan reads the channel and compares it with the running FIT.
func (f *Follower) Plan(ctx context.Context) (Offer, error) {
	channel := "stable"
	if f.Channel != nil {
		channel = f.Channel()
	}
	src, idx, err := f.Catalog.Index(ctx, channel)
	if err != nil {
		return Offer{}, err
	}
	running, err := f.Kit.Running(ctx)
	if err != nil {
		return Offer{}, fmt.Errorf("read running image: %w", err)
	}
	failed, err := f.Kit.Failed(ctx)
	if err != nil {
		f.logf("os image: read failed image: %v", err)
	}
	entries := corecatalog.OSImagesFor(idx, Platform)
	offer := Offer{State: StateNone, Source: src, RunningVersion: shortImage(running)}
	if len(entries) == 0 {
		offer.Reason = "no OS image published for this kit"
		return offer, nil
	}
	newest, err := f.Catalog.Descriptor(ctx, src, entries[0])
	if err != nil {
		return Offer{}, fmt.Errorf("OS image %s: %w", entries[0].ID, err)
	}
	if newest.OS != corecatalog.OSTamaGo || newest.Board != "de25-nano" {
		return Offer{}, fmt.Errorf("OS image %s is not a DE25 TamaGo image", entries[0].ID)
	}
	offer.Entry, offer.Descriptor = entries[0], newest
	image := newest.Payload.SHA256
	if image == running {
		offer.State, offer.RunningVersion = StateCurrent, newest.Version
		return offer, nil
	}
	for i, e := range entries[1:] {
		if i == olderLookups {
			break
		}
		d, err := f.Catalog.Descriptor(ctx, src, e)
		if err != nil {
			continue
		}
		if d.Payload.SHA256 == running {
			offer.RunningVersion, offer.Automatic = d.Version, true
			break
		}
	}
	if !offer.Automatic {
		offer.Reason = "the kit does not run an older image of this channel"
	}
	if image == failed {
		offer.State, offer.Automatic = StateFailed, false
		offer.Reason = "the kit tried this image and went back to the one it had; install it from Settings to retry"
		return offer, nil
	}
	offer.State = StateAvailable
	f.mu.Lock()
	if f.fitOf == image {
		offer.State = StateStaged
	}
	f.mu.Unlock()
	return offer, nil
}

func (f *Follower) plan(ctx context.Context) (Offer, error) {
	offer, err := f.Plan(ctx)
	if err != nil {
		return Offer{}, err
	}
	f.mu.Lock()
	prev, had := f.offer, f.planned
	f.offer, f.planned = offer, true
	f.mu.Unlock()
	if !had || prev.State != offer.State || prev.Image() != offer.Image() || prev.Source.Channel != offer.Source.Channel {
		// Logged when it changes, so a quiet follower can still be read.
		f.logf("os image: channel %s: %s %s (running %s) %s", offer.Source.Channel, offer.State,
			offer.Descriptor.Version, offer.RunningVersion, offer.Reason)
	}
	return offer, nil
}

// Offer implements tenfoot.OSImageService.
func (f *Follower) Offer(ctx context.Context, refresh bool) (tenfoot.OSImageView, error) {
	f.mu.Lock()
	offer, planned := f.offer, f.planned
	f.mu.Unlock()
	if refresh || !planned {
		var err error
		if offer, err = f.plan(ctx); err != nil {
			return tenfoot.OSImageView{}, err
		}
	}
	return tenfoot.OSImageView{
		State:          offer.State,
		Version:        offer.Descriptor.Version,
		RunningVersion: offer.RunningVersion,
		Automatic:      offer.Automatic,
		Reason:         offer.Reason,
	}, nil
}

// Download implements tenfoot.OSImageService: it downloads the offered FIT
// into memory. Nothing is written to the card.
func (f *Follower) Download(ctx context.Context) error {
	offer, err := f.plan(ctx)
	if err != nil {
		return err
	}
	if offer.State != StateAvailable && offer.State != StateFailed {
		return fmt.Errorf("no OS image to download (%s)", offer.State)
	}
	return f.download(ctx, offer)
}

func (f *Follower) download(ctx context.Context, offer Offer) error {
	fit, err := f.Catalog.Payload(ctx, offer.Source, offer.Descriptor)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.fit, f.fitOf = fit, offer.Image()
	// The channel may have changed while the FIT downloaded: only the offer
	// this FIT belongs to becomes staged.
	if f.offer.Image() == offer.Image() {
		f.offer.State = StateStaged
	}
	f.mu.Unlock()
	return nil
}

// Apply implements tenfoot.OSImageService: it installs the downloaded FIT
// as a trial and restarts the kit.
func (f *Follower) Apply(ctx context.Context) error {
	f.mu.Lock()
	fit, image := f.fit, f.fitOf
	offer := f.offer
	f.mu.Unlock()
	if fit == nil || offer.State != StateStaged || offer.Image() != image {
		return errors.New("no downloaded OS image to install")
	}
	return f.Kit.Install(ctx, fit)
}

// failed replans at the next check and backs off from FirstCheck to
// Interval, so a kit whose clock or network is not up yet catches up soon.
func (f *Follower) failed() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planned = false
	f.failures++
	wait := FirstCheck
	for i := 1; i < f.failures && wait < Interval; i++ {
		wait *= 2
	}
	return min(wait, Interval)
}

// CheckOnce downloads an automatic offer and installs it once the kit is
// idle. It returns when to check again; the caller replans the channel
// (refresh) at most every Interval.
func (f *Follower) CheckOnce(ctx context.Context, refresh bool) time.Duration {
	f.mu.Lock()
	offer, planned := f.offer, f.planned
	f.mu.Unlock()
	if refresh || !planned {
		var err error
		if offer, err = f.plan(ctx); err != nil {
			f.logf("os image: check: %v", err)
			return f.failed()
		}
	}
	if offer.State != StateAvailable {
		// Nothing left to fetch: the channel was reached.
		f.mu.Lock()
		f.failures = 0
		f.mu.Unlock()
	}
	if offer.State == StateAvailable {
		if !offer.Automatic {
			f.logf("os image: %s is available but not installed automatically: %s", offer.Descriptor.Version, offer.Reason)
			return Interval
		}
		f.mu.Lock()
		if f.tried == nil {
			f.tried = make(map[string]bool)
		}
		again := f.tried[offer.Image()]
		f.tried[offer.Image()] = true
		f.mu.Unlock()
		if again {
			return Interval
		}
		if err := f.download(ctx, offer); err != nil {
			// A download that failed (the network dropped, say) is retried
			// at the next check; only a fallback stops automatic installs.
			f.mu.Lock()
			delete(f.tried, offer.Image())
			f.mu.Unlock()
			f.logf("os image: download %s: %v", offer.Descriptor.Version, err)
			return f.failed()
		}
		f.mu.Lock()
		f.failures = 0
		f.mu.Unlock()
		f.logf("os image: %s downloaded; the kit restarts into it when idle", offer.Descriptor.Version)
		offer.State = StateStaged
	}
	if offer.State != StateStaged || !offer.Automatic {
		return Interval
	}
	if f.Idle == nil || !f.Idle(f.now(), Idle) {
		return IdlePoll
	}
	f.logf("os image: kit idle for %s; installing %s", Idle, offer.Descriptor.Version)
	if err := f.Apply(ctx); err != nil {
		f.logf("os image: install %s: %v", offer.Descriptor.Version, err)
	}
	return Interval
}

func shortImage(sha string) string {
	if len(sha) < 12 {
		return "unknown"
	}
	return "build " + sha[:12]
}
