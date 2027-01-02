package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestBackgroundWorkNamesWhatRuns(t *testing.T) {
	for _, tc := range []struct {
		name string
		jobs []rooms.CatalogJobItem
		scan hostclient.LibraryScanStatus
		want string
	}{
		{name: "nothing", jobs: []rooms.CatalogJobItem{{Label: "Amiga", Phase: "ready"}, {Label: "NES", Phase: "failed"}, {Label: "SNES", Phase: "canceled"}}},
		{name: "a download", jobs: []rooms.CatalogJobItem{{Label: "Amiga", Phase: "downloading", Downloaded: 45, Total: 100}}, want: "Downloading Amiga: 45%"},
		{name: "a download of unknown size", jobs: []rooms.CatalogJobItem{{TargetID: "fes.amiga", Phase: "downloading"}}, want: "Downloading fes.amiga"},
		{name: "an install", jobs: []rooms.CatalogJobItem{{Label: "Amiga", Phase: "installing"}, {Label: "NES", Phase: "ready"}}, want: "Installing Amiga"},
		{name: "several", jobs: []rooms.CatalogJobItem{{Phase: "queued"}, {Phase: "wrapping"}, {Phase: "ready"}}, want: "Installing: 2 to go"},
	} {
		if got := catalogWorkLine(tc.jobs); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	for want, scan := range map[string]hostclient.LibraryScanStatus{
		"":                          {Roots: []hostclient.LibraryScanRoot{{State: "done", Checked: 5}}},
		"Reading games":             {Running: true, Roots: []hostclient.LibraryScanRoot{{State: "waiting"}, {State: "done", Checked: 5}}},
		"Reading games: 12 files":   {Running: true, Roots: []hostclient.LibraryScanRoot{{RootID: "a", State: "done", Checked: 5}, {RootID: "b", State: "scanning", Checked: 12}}},
		"Finding games: 1698 files": {Listing: true, ListingFiles: 1698},
		"Finding games":             {Listing: true},
	} {
		var read scanFilesRead
		if got := read.line(scan); got != want {
			t.Errorf("%+v: %q, want %q", scan, got, want)
		}
	}
}

// The count goes on from folder to folder: the host counts each folder's
// files from 0, and the bar showed one folder's count alone.
func TestBottomBarCountsTheFilesOfEveryFolderRead(t *testing.T) {
	var read scanFilesRead
	step := func(gen int64, roots ...hostclient.LibraryScanRoot) string {
		return read.line(hostclient.LibraryScanStatus{Generation: gen, Running: true, Roots: roots})
	}
	nes := hostclient.LibraryScanRoot{RootID: "nes", State: "scanning", Checked: 700}
	snes := hostclient.LibraryScanRoot{RootID: "snes", State: "waiting"}
	if got := step(3, nes, snes); got != "Reading games: 700 files" {
		t.Fatalf("first folder: %q", got)
	}
	nes.State, nes.Checked = "done", 723
	snes.State, snes.Checked = "scanning", 40
	if got := step(3, nes, snes); got != "Reading games: 763 files" {
		t.Fatalf("next folder: %q", got)
	}
	// A new scan counts from 0.
	if got := step(4, hostclient.LibraryScanRoot{RootID: "nes", State: "scanning", Checked: 9}); got != "Reading games: 9 files" {
		t.Fatalf("new scan: %q", got)
	}
}

// The bottom bar follows a scan from any screen, moves while it runs, and
// goes when it ends.
func TestBottomBarShowsAScanWhileItRuns(t *testing.T) {
	fh := placesHost()
	fh.scan.Running = true
	fh.scan.Roots[0].State, fh.scan.Roots[0].Checked = "scanning", 412
	app := openPlacesApp(t, fh)
	app.mu.Lock()
	app.background.pollAt = time.Time{}
	app.mu.Unlock()
	const line = "Reading games: 412 files"
	snap := waitFor(t, app, "the scan", func(s Snapshot) bool { return s.Background.Line == line })
	writeHomeScreenshot(t, snap, "background-work")
	lit := snap.Background.Lit
	waitFor(t, app, "the next block", func(s Snapshot) bool { return s.Background.Line == line && s.Background.Lit != lit })
	app.mu.Lock()
	app.openRoomGamesFoldersLocked()
	app.mu.Unlock()
	snap = waitFor(t, app, "Settings", func(s Snapshot) bool { return s.Settings.Open && len(s.Settings.Rows) > 3 })
	writeHomeScreenshot(t, snap, "background-work-settings")
	fh.mu.Lock()
	fh.scan.Running, fh.scan.Roots[0].State = false, "done"
	fh.mu.Unlock()
	waitFor(t, app, "the end", func(s Snapshot) bool { return s.Background.Line == "" })
}

func TestShortBackgroundWorkIsNotShown(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	start := time.Now()
	app.background = backgroundWork{line: "Reading games", since: start}
	if got := app.backgroundWorkLocked(start.Add(900 * time.Millisecond)); got.Line != "" {
		t.Fatalf("shown at once: %+v", got)
	}
	if got := app.backgroundWorkLocked(start.Add(1100 * time.Millisecond)); got.Line == "" {
		t.Fatal("never shown")
	}
}
