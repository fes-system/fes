package tenfoot

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func openUpdatesSection(t *testing.T, app *App, row string) {
	t.Helper()
	app.mu.Lock()
	app.settingsOpen = true
	app.openSettingsSectionLocked(settingsSectionUpdates)
	app.focusSettingsRowLocked(row)
	app.mu.Unlock()
}

// tickUntilStatus ticks the app ahead of the follow interval until the
// status line reads want.
func tickUntilStatus(t *testing.T, app *App, want string) Snapshot {
	t.Helper()
	now := time.Now()
	var snap Snapshot
	for range 500 {
		now = now.Add(time.Second)
		app.Tick(now)
		if snap = app.Snapshot(); snap.Settings.Status == want {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status never %q, last %q", want, snap.Settings.Status)
	return snap
}

// Update all's line and row go from waiting to installed, or to why not.
func TestUpdateAllReportsToTheEnd(t *testing.T) {
	core := func(id, label string) rooms.CatalogCoreItem {
		return rooms.CatalogCoreItem{SourceID: "official", CoreID: id, Label: label, Installed: true, UpdateAvailable: true, Status: "ready"}
	}
	svc := &fakeUpdatesCatalogSvc{snap: rooms.CatalogSnapshot{Cores: []rooms.CatalogCoreItem{core("mister.nes", "NES"), core("fes.zx81", "ZX81")}}}
	app := newTestApp(nil, 1280, 720)
	app.SetCatalogService(svc)
	openUpdatesSection(t, app, "update-all")
	app.mu.Lock()
	app.refreshSettingsUpdatesLocked(false)
	app.mu.Unlock()
	waitSnapshot(t, app, func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.updatesHaveSnap && !app.updatesLoading
	})
	app.HandleCommand(CmdSelect, time.Now())
	set := func(edit func(*rooms.CatalogSnapshot)) {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		jobs := append([]rooms.CatalogJobItem(nil), svc.snap.Jobs...)
		cores := append([]rooms.CatalogCoreItem(nil), svc.snap.Cores...)
		svc.snap.Jobs, svc.snap.Cores = jobs, cores
		edit(&svc.snap)
	}
	tickUntilStatus(t, app, "mister.nes: waiting to start (1 of 2)")
	set(func(s *rooms.CatalogSnapshot) {
		s.Jobs[0].Label, s.Jobs[1].Label = "NES", "ZX81"
		s.Jobs[0].Phase, s.Jobs[0].Downloaded, s.Jobs[0].Total = "downloading", 40, 100
	})
	snap := tickUntilStatus(t, app, "NES: downloading 40% (1 of 2)")
	writeHomeScreenshot(t, snap, "updates-running")
	set(func(s *rooms.CatalogSnapshot) {
		s.Jobs[0].Phase, s.Cores[0].UpdateAvailable = "ready", false
		s.Jobs[1].Phase = "installing"
	})
	tickUntilStatus(t, app, "ZX81: installing (2 of 2)")
	set(func(s *rooms.CatalogSnapshot) { s.Jobs[1].Phase, s.Jobs[1].Error = "failed", "no space left" })
	const failed = "ZX81 didn't install: no space left (1 of 2 installed)"
	snap = tickUntilStatus(t, app, failed)
	writeHomeScreenshot(t, snap, "updates-failed")
	if got := settingsRowByID(t, app, "update-all").Value; got != failed+"  ·  Select to retry" {
		t.Fatalf("row = %q", got)
	}

	// The retry installs it.
	app.HandleCommand(CmdSelect, time.Now())
	set(func(*rooms.CatalogSnapshot) {})
	tickUntilStatus(t, app, "fes.zx81: waiting to start")
	set(func(s *rooms.CatalogSnapshot) {
		s.Jobs[1].Phase, s.Jobs[2].Phase, s.Cores[1].UpdateAvailable = "ready", "ready", false
	})
	tickUntilStatus(t, app, "fes.zx81 installed")
	if got := settingsRowByID(t, app, "update-all").Value; got != "fes.zx81 installed  ·  Select to check again" {
		t.Fatalf("row = %q", got)
	}
}

func TestUpdateRunText(t *testing.T) {
	ready := rooms.CatalogJobItem{Label: "NES", Phase: "ready"}
	failed := rooms.CatalogJobItem{Label: "C64", Phase: "failed", Error: "no network"}
	for _, tc := range []struct {
		jobs []rooms.CatalogJobItem
		want string
	}{
		{[]rooms.CatalogJobItem{ready, ready}, "2 updates installed"},
		{[]rooms.CatalogJobItem{failed}, "C64 didn't install: no network"},
		{[]rooms.CatalogJobItem{ready, failed, failed}, "C64 didn't install: no network (1 of 3 installed)"},
		{[]rooms.CatalogJobItem{{Label: "C64", Phase: "canceled", Error: "context canceled"}}, "C64 didn't install: canceled"},
	} {
		if got := (updateRun{jobs: tc.jobs}).text(); got != tc.want {
			t.Errorf("text = %q, want %q", got, tc.want)
		}
	}
}

// scriptedKitSoftware offers view and fails Install with err.
type scriptedKitSoftware struct {
	mu   sync.Mutex
	view kitSoftwareView
	err  error
}

func (f *scriptedKitSoftware) set(v kitSoftwareView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.view = v
}

func (f *scriptedKitSoftware) Offer(context.Context, bool) (kitSoftwareView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view, nil
}

func (f *scriptedKitSoftware) Install(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		f.view.State = "pending"
	}
	return f.err
}

// FES software says what its switch waits for, and what became of it.
func TestKitSoftwareLineFollowsTheSwitch(t *testing.T) {
	offer := kitSoftwareView{State: "available", Version: "0.2.0", RunningVersion: "0.1.0"}
	kit := &scriptedKitSoftware{view: offer, err: errors.New("no network")}
	app := newTestApp(nil, 1280, 720)
	app.SetCatalogService(&fakeUpdatesCatalogSvc{})
	app.mu.Lock()
	app.kitSoftware, app.kitSoftwareView, app.kitSoftwareHaveView = kit, offer, true
	app.mu.Unlock()
	openUpdatesSection(t, app, "kit-software")
	app.HandleCommand(CmdSelect, time.Now())
	tickUntilStatus(t, app, "FES software didn't install: no network")

	kit.mu.Lock()
	kit.err = nil
	kit.mu.Unlock()
	app.HandleCommand(CmdSelect, time.Now())
	snap := tickUntilStatus(t, app, "FES software installed. It starts when your FES is idle; the menu restarts.")
	writeHomeScreenshot(t, snap, "updates-software-waits")
	app.mu.Lock()
	app.launch.Phase = "launching"
	app.mu.Unlock()
	tickUntilStatus(t, app, "FES software installed. It starts when the game ends.")
	app.mu.Lock()
	app.launch.Phase = ""
	app.mu.Unlock()

	offer.Outcome = "recovered"
	kit.set(offer)
	tickUntilStatus(t, app, "The new FES software didn't start, so your FES went back to the old one.")
	if got := settingsRowByID(t, app, "kit-software").Value; got != "0.2.0 didn't start  ·  Select to retry  ·  Running 0.1.0" {
		t.Fatalf("row = %q", got)
	}
}

// scriptedOSImage is available until downloaded, then staged.
type scriptedOSImage struct {
	mu     sync.Mutex
	staged bool
}

func (f *scriptedOSImage) Offer(context.Context, bool) (OSImageView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := OSImageView{State: "available", Version: "0.2.0", RunningVersion: "0.1.0", Automatic: true}
	if f.staged {
		v.State = "staged"
	}
	return v, nil
}

func (f *scriptedOSImage) Download(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.staged = true
	return nil
}

func (f *scriptedOSImage) Apply(context.Context) error {
	return errors.New("the release store is busy")
}

// A downloaded system image says it waits for a restart.
func TestOSImageLineSaysWhatItWaitsFor(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	app.SetOSImageService(&scriptedOSImage{})
	app.mu.Lock()
	app.osImageView = OSImageView{State: "available", Version: "0.2.0", RunningVersion: "0.1.0", Automatic: true}
	app.osImageHaveView = true
	app.mu.Unlock()
	openUpdatesSection(t, app, "os-image")
	app.HandleCommand(CmdSelect, time.Now())
	snap := tickUntilStatus(t, app, "System image downloaded. Select to restart into it, or leave FES idle 15 min.")
	writeHomeScreenshot(t, snap, "updates-image-waits")
	app.HandleCommand(CmdSelect, time.Now())
	tickUntilStatus(t, app, "System image didn't start: the release store is busy")
}

// The restart an update needs is where it is known to be done.
func TestLauncherSaysAnUpdateWentIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	start := func(software, image string) *App {
		app := newTestApp(nil, 1280, 720)
		app.SetPrefsPath(path)
		app.SetCatalogService(&fakeUpdatesCatalogSvc{})
		app.SetOSImageService(&scriptedOSImage{})
		app.mu.Lock()
		defer app.mu.Unlock()
		app.kitSoftware = &scriptedKitSoftware{view: kitSoftwareView{State: "current", RunningVersion: "0.2.0"}}
		app.kitSoftwareView, app.kitSoftwareHaveView = kitSoftwareView{State: "current", RunningVersion: "0.2.0"}, true
		app.noteRunningReleaseLocked(software, image)
		return app
	}
	start("bundle-1", "image-1")
	if app := start("bundle-1", "image-1"); app.kitSoftwareUpdated || app.osImageUpdated {
		t.Fatal("an ordinary restart reads as an update")
	}
	app := start("bundle-2", "image-1")
	if !app.kitSoftwareUpdated || app.osImageUpdated {
		t.Fatalf("software %v image %v, want only software", app.kitSoftwareUpdated, app.osImageUpdated)
	}
	openUpdatesSection(t, app, "kit-software")
	if got := settingsRowByID(t, app, "kit-software").Value; got != "Updated  ·  0.2.0 is up to date" {
		t.Fatalf("row = %q", got)
	}
	app.mu.Lock()
	summary := app.settingsUpdatesSectionSummaryLocked()
	app.mu.Unlock()
	if !strings.HasPrefix(summary, "FES software updated") {
		t.Fatalf("summary = %q", summary)
	}
	if app := start("bundle-2", "image-2"); app.kitSoftwareUpdated || !app.osImageUpdated {
		t.Fatal("a new image was not noticed")
	}
}
