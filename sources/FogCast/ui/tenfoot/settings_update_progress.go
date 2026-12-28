package tenfoot

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// updatesFollowEvery is how often Settings and setup's Update step ask again
// while an update runs or waits.
const updatesFollowEvery = 2 * time.Second

// Kinds of catalog job that belong to the FES software and System image rows
// rather than to Update all.
const (
	jobKindSoftware = "software"
	jobKindOSImage  = "os-image"
)

// updateRun is the catalog installs Update all's row and status line follow
// from waiting to installed or failed.
type updateRun struct {
	jobs []rooms.CatalogJobItem
	// line is the run's line as last put on the status line.
	line string
}

// sayLineLocked puts text on the status line and remembers it in line.
func (a *App) sayLineLocked(line *string, text string) {
	*line = text
	a.settingsStatus = text
	a.status = text
}

// moveLineLocked replaces line on the status line. Text that something else
// put there since stays.
func (a *App) moveLineLocked(line *string, text string) {
	if *line != "" && a.settingsStatus == *line {
		a.sayLineLocked(line, text)
	}
}

// jobPhaseText is what a catalog job is doing, in words.
func jobPhaseText(j rooms.CatalogJobItem) string {
	switch j.Phase {
	case "queued":
		return "waiting to start"
	case "downloading":
		if j.Total > 0 {
			return fmt.Sprintf("downloading %d%%", min(j.Downloaded*100/j.Total, 100))
		}
		return "downloading"
	case "verifying":
		return "checking the download"
	}
	return "installing"
}

func jobLabel(j rooms.CatalogJobItem) string {
	if label := strings.TrimSpace(j.Label); label != "" {
		return label
	}
	return j.TargetID
}

func (r updateRun) active() bool {
	for _, j := range r.jobs {
		if isActiveCatalogJobPhase(j.Phase) {
			return true
		}
	}
	return false
}

func (r updateRun) failed() bool {
	for _, j := range r.jobs {
		if j.Phase == "failed" || j.Phase == "canceled" {
			return true
		}
	}
	return false
}

// text is the run in one line: what installs now, or how it ended.
func (r updateRun) text() string {
	var ended, failed int
	var current, broken *rooms.CatalogJobItem
	for i := range r.jobs {
		j := &r.jobs[i]
		switch {
		case !isActiveCatalogJobPhase(j.Phase):
			ended++
			if j.Phase == "failed" || j.Phase == "canceled" {
				failed++
				if broken == nil {
					broken = j
				}
			}
		case current == nil || current.Phase == "queued" && j.Phase != "queued":
			current = j
		}
	}
	n := len(r.jobs)
	if current != nil {
		text := jobLabel(*current) + ": " + jobPhaseText(*current)
		if n > 1 {
			text += fmt.Sprintf(" (%d of %d)", ended+1, n)
		}
		return text
	}
	if broken == nil {
		if n == 1 {
			return jobLabel(r.jobs[0]) + " installed"
		}
		return fmt.Sprintf("%d updates installed", n)
	}
	why := strings.TrimSpace(broken.Error)
	if broken.Phase == "canceled" {
		why = "canceled"
	} else if why == "" {
		why = "no reason given"
	}
	text := jobLabel(*broken) + " didn't install: " + why
	if n > 1 {
		text += fmt.Sprintf(" (%d of %d installed)", n-failed, n)
	}
	return text
}

// startUpdateRunLocked follows jobs from here and says so.
func (a *App) startUpdateRunLocked(jobs []rooms.CatalogJobItem) {
	a.updateRun = updateRun{jobs: jobs}
	a.sayLineLocked(&a.updateRun.line, a.updateRun.text())
}

// followJobsLocked moves the run on to what a.updatesSnap says. Installs
// started elsewhere, such as in Get More, join a running run or start one.
func (a *App) followJobsLocked() {
	run := &a.updateRun
	wasActive := run.active()
	known := make(map[string]int, len(run.jobs))
	for i, j := range run.jobs {
		known[j.ID] = i
	}
	var joined []rooms.CatalogJobItem
	for _, j := range a.updatesSnap.Jobs {
		if i, ok := known[j.ID]; ok {
			run.jobs[i] = j
		} else if j.Kind != jobKindSoftware && j.Kind != jobKindOSImage && isActiveCatalogJobPhase(j.Phase) {
			joined = append(joined, j)
		}
	}
	if len(joined) > 0 {
		if !wasActive {
			*run = updateRun{}
		}
		run.jobs = append(run.jobs, joined...)
	}
	if len(run.jobs) > 0 {
		a.moveLineLocked(&run.line, run.text())
	}
}

// sayUpdatesInProgressLocked is the status line when everything there is to
// update is already on its way.
func (a *App) sayUpdatesInProgressLocked(active int) {
	if a.updateRun.active() {
		a.sayLineLocked(&a.updateRun.line, a.updateRun.text())
		return
	}
	a.settingsStatus = fmt.Sprintf("Updates already in progress (%d active)", active)
	a.status = a.settingsStatus
}

// systemJobLocked is the running download of FES software or a system image.
func (a *App) systemJobLocked(kind string) (rooms.CatalogJobItem, bool) {
	for _, j := range a.updatesSnap.Jobs {
		if j.Kind == kind && isActiveCatalogJobPhase(j.Phase) {
			return j, true
		}
	}
	return rooms.CatalogJobItem{}, false
}

func (a *App) systemJobActiveLocked() bool {
	_, software := a.systemJobLocked(jobKindSoftware)
	_, image := a.systemJobLocked(jobKindOSImage)
	return software || image
}

// tickUpdatesLocked asks the catalog and the FES again while an update runs
// or waits and its line is on screen, so the line ends on what happened.
func (a *App) tickUpdatesLocked(now time.Time) {
	inSetup := a.setupRoomOpenLocked() && a.setup.step >= 0 && setupSteps[a.setup.step].id == "update"
	if !a.settingsOpen && !inSetup || now.Sub(a.updatesFollowedAt) < updatesFollowEvery {
		return
	}
	jobs := a.updateRun.active() || a.systemJobActiveLocked() || a.kitSoftwareBusy || a.osImageBusy
	if !jobs {
		_, active := activeUpdateTargetsFromSnap(a.updatesSnap)
		jobs = active > 0
	}
	if jobs && a.catalogSvc != nil && !a.updatesLoading && !a.updatesBulkBusy {
		a.updatesFollowedAt = now
		a.refreshCatalogUpdatesLocked(false)
	}
	if a.kitSoftwareView.State == "pending" {
		a.updatesFollowedAt = now
		a.refreshKitSoftwareLocked(false)
	}
	if a.osImageView.State == "trial" {
		a.updatesFollowedAt = now
		a.refreshOSImageLocked(false)
	}
}

// noteRunningReleaseLocked compares the FES software and system image this
// launcher runs on with the last ones it saw. A switch to new ones restarts
// the launcher, so this is where an update that waited is known to be done.
func (a *App) noteRunningReleaseLocked(software, image string) {
	if software == "" && image == "" || a.prefsPath == "" && a.preferenceStore == nil {
		return
	}
	prefs, err := a.readPreferencesLocked()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	a.kitSoftwareUpdated = software != "" && prefs.LastSoftware != "" && prefs.LastSoftware != software
	a.osImageUpdated = image != "" && prefs.LastImage != "" && prefs.LastImage != image
	if prefs.LastSoftware != software || prefs.LastImage != image {
		a.runningSoftware, a.runningImage = software, image
		a.persistPrefsLocked("running-release")
	}
}
