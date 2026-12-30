package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// The bottom bar says what FES does by itself behind the menu, with four
// blocks that a light runs along: it reads games, downloads or installs.
// The bar keeps the room's own words when there is nothing to say.

const (
	backgroundWorkPoll = 1500 * time.Millisecond
	// Work that ends sooner is not shown: a look at an unchanged folder would
	// only flicker.
	backgroundWorkShowAfter = time.Second
	backgroundWorkStep      = 250 * time.Millisecond
	backgroundWorkBlocks    = 4
)

// catalogJobLister is a catalog service that can tell its jobs alone. A
// whole catalog snapshot reads the installed cores too.
type catalogJobLister interface {
	CatalogJobs() []rooms.CatalogJobItem
}

type backgroundWork struct {
	line     string
	since    time.Time // when the work was first seen
	pollAt   time.Time
	inFlight bool
}

// BackgroundWorkSnapshot is what FES does behind the menu, or "" for nothing.
// Lit is the block of the row that is lit.
type BackgroundWorkSnapshot struct {
	Line string
	Lit  int
}

// tickBackgroundWorkLocked asks the host and the catalog what is under way,
// while a menu shows.
func (a *App) tickBackgroundWorkLocked(now time.Time) {
	w := &a.background
	if w.inFlight || now.Before(w.pollAt) || a.room == nil || a.attractActive || a.session.State == "active" && !a.roomDuringPlay {
		return
	}
	var client *hostclient.Client
	if a.client != nil && !a.client.paired {
		client = a.client.Client
	}
	jobs, _ := a.catalogSvc.(catalogJobLister)
	if client == nil && jobs == nil {
		return
	}
	w.inFlight = true
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		line := ""
		if jobs != nil {
			line = catalogWorkLine(jobs.CatalogJobs())
		}
		if line == "" && client != nil {
			if scan, err := client.LibraryScanStatus(ctx); err == nil {
				line = scanWorkLine(scan)
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		at := time.Now()
		if line != "" && w.line == "" {
			w.since = at
		}
		w.line, w.inFlight, w.pollAt = line, false, at.Add(backgroundWorkPoll)
	}()
}

func (a *App) backgroundWorkLocked(now time.Time) BackgroundWorkSnapshot {
	w := &a.background
	if w.line == "" || now.Sub(w.since) < backgroundWorkShowAfter {
		return BackgroundWorkSnapshot{}
	}
	return BackgroundWorkSnapshot{Line: w.line, Lit: int(now.Sub(w.since)/backgroundWorkStep) % backgroundWorkBlocks}
}

func catalogWorkLine(jobs []rooms.CatalogJobItem) string {
	var busy []rooms.CatalogJobItem
	for _, job := range jobs {
		switch job.Phase {
		case "queued", "downloading", "verifying", "wrapping", "installing":
			busy = append(busy, job)
		}
	}
	if len(busy) == 0 {
		return ""
	}
	if len(busy) > 1 {
		return fmt.Sprintf("Installing: %d to go", len(busy))
	}
	job := busy[0]
	label := strings.TrimSpace(job.Label)
	if label == "" {
		label = job.TargetID
	}
	if job.Phase == "downloading" && job.Total > 0 {
		return fmt.Sprintf("Downloading %s: %d%%", label, min(100, job.Downloaded*100/job.Total))
	}
	if job.Phase == "queued" || job.Phase == "downloading" {
		return "Downloading " + label
	}
	return "Installing " + label
}

func scanWorkLine(scan hostclient.LibraryScanStatus) string {
	switch {
	case scan.Running:
		for _, root := range scan.Roots {
			if root.State == "scanning" && root.Checked > 0 {
				return "Reading games: " + pluralCount(root.Checked, "file", "files")
			}
		}
		return "Reading games"
	case scan.Listing && scan.ListingFiles > 0:
		return "Finding games: " + pluralCount(scan.ListingFiles, "file", "files")
	case scan.Listing:
		return "Finding games"
	}
	return ""
}

// backgroundBlocksWidth is the width of the row of blocks and the gap after
// it, at scale s.
func backgroundBlocksWidth(s int) int { return (backgroundWorkBlocks*6 + 4) * s }

func drawBackgroundBlocks(dev gfx.Device, x, y, s, lit int, on, off gfx.Color) {
	for i := range backgroundWorkBlocks {
		c := off
		if i == lit {
			c = on
		}
		dev.FillRect(gfx.Rect{X: float32(x + i*6*s), Y: float32(y), W: float32(4 * s), H: float32(4 * s)}, c)
	}
}
