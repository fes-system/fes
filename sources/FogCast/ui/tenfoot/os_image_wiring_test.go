//go:build !wasip1 && !tamago

package tenfoot

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/internal/kitdev"
)

type fakeOSImageManager struct {
	mu        sync.Mutex
	offer     catalogmanager.OSImageOffer
	status    appliance.BootStatus
	refreshed int
	enqueued  int
	applied   int
	confirmed int
}

func (f *fakeOSImageManager) RefreshSources(context.Context) []catalogmanager.SourceState {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed++
	return nil
}

func (f *fakeOSImageManager) OSImageOffer(context.Context) (catalogmanager.OSImageOffer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.offer, nil
}

func (f *fakeOSImageManager) EnqueueOSImage(catalogmanager.OSImageOffer) (catalogmanager.JobSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueued++
	f.offer.State = catalogmanager.OSImageStaged
	return catalogmanager.JobSnapshot{ID: "job"}, nil
}

func (f *fakeOSImageManager) Job(string) (catalogmanager.JobSnapshot, bool) {
	return catalogmanager.JobSnapshot{ID: "job", Phase: catalogmanager.PhaseReady}, true
}

func (f *fakeOSImageManager) ApplyOSImage(context.Context, catalogmanager.OSImageOffer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied++
	return nil
}

func (f *fakeOSImageManager) KitImageStatus(context.Context) (appliance.BootStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeOSImageManager) ConfirmOSImage(context.Context) (appliance.BootStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmed++
	f.status.Trial = false
	return f.status, nil
}

func TestOSImageFollowerDownloadsThenAppliesWhenIdle(t *testing.T) {
	mgr := &fakeOSImageManager{offer: catalogmanager.OSImageOffer{
		State: catalogmanager.OSImageAvailable, Automatic: true,
		Entry: corecatalog.OSImageV2{ID: "de10-nano.linux-2026.12.15-1", Version: "2026.12.15-1"},
	}}
	idle := false
	l := &launcherOSImage{mgr: mgr, idle: func(time.Time, time.Duration) bool { return idle }}
	ctx := context.Background()

	if wait := l.checkOnce(ctx, true); wait != osImageIdlePoll {
		t.Fatalf("after staging, next check in %s, want %s", wait, osImageIdlePoll)
	}
	if mgr.enqueued != 1 || mgr.applied != 0 {
		t.Fatalf("enqueued %d applied %d, want 1 and 0 while the kit is in use", mgr.enqueued, mgr.applied)
	}
	if wait := l.checkOnce(ctx, false); wait != osImageIdlePoll || mgr.applied != 0 {
		t.Fatalf("busy kit: wait %s, applied %d", wait, mgr.applied)
	}
	idle = true
	l.checkOnce(ctx, false)
	if mgr.applied != 1 {
		t.Fatalf("idle kit applied %d times, want 1", mgr.applied)
	}
	if mgr.refreshed != 1 {
		t.Fatalf("sources refreshed %d times, want 1", mgr.refreshed)
	}
}

func TestOSImageFollowerLeavesManualOffersAlone(t *testing.T) {
	for _, state := range []catalogmanager.OSImageState{catalogmanager.OSImageAvailable, catalogmanager.OSImageStaged, catalogmanager.OSImageFailed} {
		mgr := &fakeOSImageManager{offer: catalogmanager.OSImageOffer{State: state}}
		l := &launcherOSImage{mgr: mgr, idle: func(time.Time, time.Duration) bool { return true }}
		if wait := l.checkOnce(context.Background(), false); wait != osImageInterval || mgr.enqueued != 0 || mgr.applied != 0 {
			t.Fatalf("%s: wait %s, enqueued %d, applied %d", state, wait, mgr.enqueued, mgr.applied)
		}
	}
}

func TestAKitTheTestPoolUpdatesTakesNoUpdateByItself(t *testing.T) {
	pool := true
	poolUpdates = func() bool { return pool }
	t.Cleanup(func() { poolUpdates = kitdev.PoolUpdates })
	mgr := &fakeOSImageManager{offer: catalogmanager.OSImageOffer{State: catalogmanager.OSImageStaged, Automatic: true}}
	images := &launcherOSImage{mgr: mgr, idle: func(time.Time, time.Duration) bool { return true }}
	// Without a catalog manager, a check of the software ends in a message.
	software := &launcherKitSoftware{}
	check := func() string {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer read.Close()
		stderr := os.Stderr
		os.Stderr = write
		software.checkOnce(context.Background())
		os.Stderr = stderr
		write.Close()
		said, _ := io.ReadAll(read)
		images.checkOnce(context.Background(), true)
		return string(said)
	}
	if said := check(); said != "" || mgr.refreshed != 0 || mgr.applied != 0 {
		t.Fatalf("software check %q, images refreshed %d and applied %d times; want nothing", said, mgr.refreshed, mgr.applied)
	}
	pool = false
	if said := check(); !strings.Contains(said, "kit software check") || mgr.applied != 1 {
		t.Fatalf("software check %q, images applied %d times; want a check and 1", said, mgr.applied)
	}
}

func TestOSImageFollowerConfirmsItsOwnTrial(t *testing.T) {
	image := strings.Repeat("a", 64)
	mgr := &fakeOSImageManager{status: appliance.BootStatus{
		BootID: "boot-1", ImageSHA256: image, Trial: true, TrialBootID: "boot-1", TrialImage: image, RawIdleReady: true,
	}}
	l := &launcherOSImage{mgr: mgr}
	l.confirmTrial(context.Background())
	if mgr.confirmed != 1 {
		t.Fatalf("confirmed %d times, want 1", mgr.confirmed)
	}

	mgr = &fakeOSImageManager{status: appliance.BootStatus{BootID: "boot-1", ImageSHA256: image}}
	l = &launcherOSImage{mgr: mgr}
	l.confirmTrial(context.Background())
	if mgr.confirmed != 0 {
		t.Fatal("confirmed a boot that is not a trial")
	}
}

func TestOSImageIdleCountsGamesAndInput(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	a := &App{}
	a.osImage = &launcherOSImage{}
	a.osImageStartedAt = now.Add(-time.Hour)
	a.noteActivityLocked(now.Add(-20 * time.Minute))
	// Attract with nothing to play resets lastInput every minute; that is
	// not someone at the kit.
	a.lastInput = now
	if !a.osImageIdleFor(now, osImageIdle) {
		t.Fatal("20 minutes without input or game is idle")
	}
	a.noteActivityLocked(now.Add(-time.Minute))
	if a.osImageIdleFor(now, osImageIdle) {
		t.Fatal("input a minute ago is not idle")
	}
	a.noteActivityLocked(now.Add(-20 * time.Minute))
	a.session.State = "active"
	a.noteOSImageActivityLocked(now.Add(-time.Minute))
	if a.osImageIdleFor(now, osImageIdle) {
		t.Fatal("a running game is never idle")
	}
	a.session.State = ""
	if a.osImageIdleFor(now, osImageIdle) {
		t.Fatal("a game stopped a minute ago is not idle")
	}
	if !a.osImageIdleFor(now.Add(15*time.Minute), osImageIdle) {
		t.Fatal("15 minutes after the game stopped is idle")
	}
}
