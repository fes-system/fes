// SPDX-License-Identifier: GPL-3.0-or-later

package osimage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

type fakeKit struct {
	running   string
	failed    string
	installed []byte
}

func (k *fakeKit) Running(context.Context) (string, error) { return k.running, nil }
func (k *fakeKit) Failed(context.Context) (string, error)  { return k.failed, nil }
func (k *fakeKit) Install(_ context.Context, fit []byte) error {
	k.installed = fit
	return nil
}

type fakeCatalog struct {
	entries     []corecatalog.OSImageV2
	descriptors map[string]corecatalog.OSImageDescriptor
	payloads    map[string][]byte
	fetched     int
	payloadErr  error
	indexErr    error
}

func (c *fakeCatalog) Index(context.Context, string) (corecatalog.Source, corecatalog.IndexV2, error) {
	if c.indexErr != nil {
		return corecatalog.Source{}, corecatalog.IndexV2{}, c.indexErr
	}
	return corecatalog.Source{ID: "official", Official: true}, corecatalog.IndexV2{OSImages: c.entries}, nil
}

func (c *fakeCatalog) Descriptor(_ context.Context, _ corecatalog.Source, e corecatalog.OSImageV2) (corecatalog.OSImageDescriptor, error) {
	d, ok := c.descriptors[e.ID]
	if !ok {
		return d, errors.New("no descriptor")
	}
	return d, nil
}

func (c *fakeCatalog) Payload(_ context.Context, _ corecatalog.Source, d corecatalog.OSImageDescriptor) ([]byte, error) {
	c.fetched++
	if c.payloadErr != nil {
		return nil, c.payloadErr
	}
	return c.payloads[d.Payload.SHA256], nil
}

// channel builds a catalog listing FITs oldest first.
func channel(versions ...string) (*fakeCatalog, []string) {
	c := &fakeCatalog{descriptors: map[string]corecatalog.OSImageDescriptor{}, payloads: map[string][]byte{}}
	var shas []string
	for i, v := range versions {
		sha := strings.Repeat(string(rune('a'+i)), 64)
		id := "de25-nano.tamago-" + v
		c.entries = append(c.entries, corecatalog.OSImageV2{ID: id, Version: v, Platform: Platform,
			PublishedAt: time.Date(2026, 12, 1+i, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)})
		c.descriptors[id] = corecatalog.OSImageDescriptor{Board: "de25-nano", OS: corecatalog.OSTamaGo, Version: v,
			Payload: corecatalog.OSImagePayload{SHA256: sha, Size: 4}}
		c.payloads[sha] = []byte("fit" + v)
		shas = append(shas, sha)
	}
	return c, shas
}

func TestFollowerInstallsANewerChannelImageWhenIdle(t *testing.T) {
	cat, shas := channel("1", "2")
	kit := &fakeKit{running: shas[0]}
	idle := false
	f := &Follower{Kit: kit, Catalog: cat, Idle: func(time.Time, time.Duration) bool { return idle }}
	ctx := context.Background()

	if wait := f.CheckOnce(ctx, true); wait != IdlePoll || cat.fetched != 1 || kit.installed != nil {
		t.Fatalf("busy kit: wait %s, fetched %d, installed %q", wait, cat.fetched, kit.installed)
	}
	view, err := f.Offer(ctx, false)
	if err != nil || view.State != StateStaged || !view.Automatic || view.RunningVersion != "1" || view.Version != "2" {
		t.Fatalf("view = %+v, %v", view, err)
	}
	idle = true
	if f.CheckOnce(ctx, false); string(kit.installed) != "fit2" {
		t.Fatalf("idle kit installed %q", kit.installed)
	}
}

func TestFollowerLeavesOtherImagesToSettings(t *testing.T) {
	cat, shas := channel("1", "2")
	ctx := context.Background()
	idle := func(time.Time, time.Duration) bool { return true }

	// A development build is offered, not replaced.
	kit := &fakeKit{running: strings.Repeat("f", 64)}
	f := &Follower{Kit: kit, Catalog: cat, Idle: idle}
	if f.CheckOnce(ctx, true); cat.fetched != 0 || kit.installed != nil {
		t.Fatal("a development build was replaced on its own")
	}
	if err := f.Download(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.Apply(ctx); err != nil || string(kit.installed) != "fit2" {
		t.Fatalf("Settings install = %v, %q", err, kit.installed)
	}

	// An image the kit fell back from is not retried on its own.
	kit = &fakeKit{running: shas[0], failed: shas[1]}
	f = &Follower{Kit: kit, Catalog: cat, Idle: idle}
	if f.CheckOnce(ctx, true); kit.installed != nil {
		t.Fatal("a failed image was installed again")
	}
	if view, _ := f.Offer(ctx, false); view.State != StateFailed || view.Automatic {
		t.Fatalf("failed view = %+v", view)
	}

	// The kit already runs the newest image.
	kit = &fakeKit{running: shas[1]}
	f = &Follower{Kit: kit, Catalog: cat, Idle: idle}
	if view, _ := f.Offer(ctx, true); view.State != StateCurrent || view.RunningVersion != "2" {
		t.Fatalf("current view = %+v", view)
	}
	if err := f.Apply(ctx); err == nil {
		t.Fatal("applied with nothing downloaded")
	}
}

func TestFollowerRetriesAFailedDownload(t *testing.T) {
	cat, shas := channel("1", "2")
	kit := &fakeKit{running: shas[0]}
	f := &Follower{Kit: kit, Catalog: cat, Idle: func(time.Time, time.Duration) bool { return false }}
	ctx := context.Background()
	cat.payloadErr = errors.New("network down")
	if wait := f.CheckOnce(ctx, true); wait != FirstCheck {
		t.Fatalf("failed download: wait %s", wait)
	}
	cat.payloadErr = nil
	if wait := f.CheckOnce(ctx, true); wait != IdlePoll || cat.fetched != 2 {
		t.Fatalf("retry: wait %s, fetched %d", wait, cat.fetched)
	}
}

func TestFollowerStagesOnlyTheOfferItDownloaded(t *testing.T) {
	cat, shas := channel("1", "2")
	kit := &fakeKit{running: shas[0]}
	f := &Follower{Kit: kit, Catalog: cat}
	ctx := context.Background()
	offer, err := f.plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The channel moves on while the download runs.
	f.offer.Descriptor.Payload.SHA256 = strings.Repeat("9", 64)
	f.offer.State = StateAvailable
	if err := f.download(ctx, offer); err != nil {
		t.Fatal(err)
	}
	if f.offer.State != StateAvailable {
		t.Fatalf("another offer became %s", f.offer.State)
	}
	if err := f.Apply(ctx); err == nil || kit.installed != nil {
		t.Fatal("installed a FIT for another offer")
	}
}

func TestFollowerBacksOffWhileTheChannelIsUnreachable(t *testing.T) {
	cat, shas := channel("1", "2")
	kit := &fakeKit{running: shas[0]}
	f := &Follower{Kit: kit, Catalog: cat, Idle: func(time.Time, time.Duration) bool { return false }}
	ctx := context.Background()
	cat.indexErr = errors.New("wall clock not synchronized yet")
	var waits []time.Duration
	for range 7 {
		// Not a refresh: a failed check must replan on its own.
		waits = append(waits, f.CheckOnce(ctx, false))
	}
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, Interval, Interval}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("waits %v, want %v", waits, want)
		}
	}
	cat.indexErr = nil
	if wait := f.CheckOnce(ctx, false); wait != IdlePoll || cat.fetched != 1 {
		t.Fatalf("after the clock synced: wait %s, fetched %d", wait, cat.fetched)
	}
	cat.indexErr = errors.New("offline again")
	if wait := f.CheckOnce(ctx, true); wait != FirstCheck {
		t.Fatalf("backoff did not restart: %s", wait)
	}
}

func TestFollowerLogsThePlanWhenItChanges(t *testing.T) {
	cat, _ := channel()
	kit := &fakeKit{running: strings.Repeat("f", 64)}
	var lines []string
	f := &Follower{Kit: kit, Catalog: cat, Log: func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}}
	ctx := context.Background()
	f.CheckOnce(ctx, true)
	f.CheckOnce(ctx, true)
	if len(lines) != 1 || !strings.Contains(lines[0], "none") || !strings.Contains(lines[0], "no OS image published") {
		t.Fatalf("logged %q", lines)
	}
}
