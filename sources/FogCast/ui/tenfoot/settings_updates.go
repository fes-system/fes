package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const (
	themeRevertDuration    = 10 * time.Second
	catalogSourceRowPrefix = "catalog-source-"
)

func (a *App) clockNowLocked() time.Time {
	if a != nil && !a.lastTickAt.IsZero() {
		return a.lastTickAt
	}
	return time.Now()
}

func isActiveCatalogJobPhase(phase string) bool {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "queued", "downloading", "verifying", "wrapping", "installing":
		return true
	default:
		return false
	}
}

type bulkUpdateTarget struct {
	kind     string
	sourceID string
	targetID string
	label    string
}

func activeUpdateTargetsFromSnap(snap rooms.CatalogSnapshot) (map[string]struct{}, int) {
	activeTargets := make(map[string]struct{})
	activeCount := 0
	for _, j := range snap.Jobs {
		if !isActiveCatalogJobPhase(j.Phase) {
			continue
		}
		activeCount++
		kind := strings.ToLower(strings.TrimSpace(j.Kind))
		target := strings.TrimSpace(j.TargetID)
		if kind != "" && target != "" {
			activeTargets[kind+":"+target] = struct{}{}
		}
	}
	return activeTargets, activeCount
}

func collectBulkUpdateTargets(snap rooms.CatalogSnapshot) ([]bulkUpdateTarget, int) {
	seen, activeCount := activeUpdateTargetsFromSnap(snap)
	if seen == nil {
		seen = make(map[string]struct{})
	}
	// If any enabled feed failed without cache, cross-source ambiguity cannot be
	// checked safely against that feed's items, so block bulk resolution.
	if errCount, _ := snapshotSourceErrors(snap); errCount > 0 {
		return nil, activeCount
	}
	allSources := make(map[string]map[string]struct{})
	upToDate := make(map[string]bool)
	recordInstalled := func(kind, sourceID, targetID string, updateAvail bool) {
		key := kind + ":" + strings.TrimSpace(targetID)
		srcs := allSources[key]
		if srcs == nil {
			srcs = make(map[string]struct{})
			allSources[key] = srcs
		}
		srcs[strings.TrimSpace(sourceID)] = struct{}{}
		if !updateAvail {
			upToDate[key] = true
		}
	}
	for _, c := range snap.Cores {
		if c.Installed {
			recordInstalled("core", c.SourceID, c.CoreID, c.UpdateAvailable)
		}
	}
	for _, rm := range snap.Rooms {
		if rm.Installed {
			recordInstalled("room", rm.SourceID, rm.ID, rm.UpdateAvailable)
		}
	}
	for _, th := range snap.Themes {
		if th.Installed {
			recordInstalled("theme", th.SourceID, th.ID, th.UpdateAvailable)
		}
	}

	var targets []bulkUpdateTarget
	addTarget := func(kind, sourceID, targetID, label string) {
		key := kind + ":" + strings.TrimSpace(targetID)
		if _, dup := seen[key]; dup {
			return
		}
		// Exclude targets already matching an enabled feed or published by
		// multiple feeds so bulk updates cannot alternate or cross-downgrade.
		if upToDate[key] || len(allSources[key]) != 1 {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, bulkUpdateTarget{kind: kind, sourceID: sourceID, targetID: targetID, label: label})
	}
	for _, c := range snap.Cores {
		if c.Installed && c.UpdateAvailable && c.Status == "ready" {
			addTarget("core", c.SourceID, c.CoreID, c.Label)
		}
	}
	for _, rm := range snap.Rooms {
		if rm.Installed && rm.UpdateAvailable {
			addTarget("room", rm.SourceID, rm.ID, rm.Title)
		}
	}
	for _, th := range snap.Themes {
		if th.Installed && th.UpdateAvailable {
			addTarget("theme", th.SourceID, th.ID, th.Title)
		}
	}
	return targets, activeCount
}

func (a *App) updatesCountsLocked() (cores, roomsCount, themes, activeJobs int) {
	if a == nil || !a.updatesHaveSnap {
		return 0, 0, 0, 0
	}
	targets, activeCount := collectBulkUpdateTargets(a.updatesSnap)
	for _, target := range targets {
		switch target.kind {
		case "core":
			cores++
		case "room":
			roomsCount++
		case "theme":
			themes++
		}
	}
	return cores, roomsCount, themes, activeCount
}

// These stand on the status line until the check they name ends; then
// finishUpdateCheckLocked or finishCheckLocked puts the result there.
const (
	checkingForUpdates  = "Checking for updates..."
	checkingKitSoftware = "Checking FES software..."
	checkingOSImage     = "Checking system image..."
)

// finishCheckLocked replaces a checking line with the checked row's value, or
// with why the check failed.
func (a *App) finishCheckLocked(checking, name string, value func() string, err error) {
	if a.settingsStatus != checking {
		return
	}
	if err != nil {
		a.settingsStatus = name + " check failed: " + err.Error()
	} else {
		a.settingsStatus = name + ": " + value()
	}
	a.status = a.settingsStatus
}

func (a *App) refreshSettingsUpdatesLocked(force bool) {
	// A FesOS kit follows its OS image without a catalog service.
	a.refreshOSImageLocked(force)
	if a == nil || a.catalogSvc == nil {
		return
	}
	a.refreshKitSoftwareLocked(force)
	a.refreshCatalogUpdatesLocked(force)
}

// refreshCatalogUpdatesLocked reads the catalog and its jobs alone.
func (a *App) refreshCatalogUpdatesLocked(force bool) {
	a.updatesGen++
	gen := a.updatesGen
	svc := a.catalogSvc
	done := make(chan struct{})
	a.updatesLoading = true
	a.updatesRefreshDone = done
	a.updatesErr = ""
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		snap, err := svc.Snapshot(ctx, force)
		a.mu.Lock()
		defer func() {
			close(done)
			a.mu.Unlock()
		}()
		if gen != a.updatesGen {
			return
		}
		a.updatesLoading = false
		defer a.finishUpdateCheckLocked()
		if err != nil {
			a.updatesErr = err.Error()
			return
		}
		systemJobs := a.systemJobActiveLocked()
		a.updatesSnap = snap
		a.updatesHaveSnap = true
		a.updatesErr = ""
		a.followJobsLocked()
		a.moveLineLocked(&a.kitSoftwareLine, a.kitSoftwareTextLocked())
		a.moveLineLocked(&a.osImageLine, a.osImageTextLocked())
		if systemJobs && !a.systemJobActiveLocked() {
			a.refreshKitSoftwareLocked(false)
			a.refreshOSImageLocked(false)
		}
	}()
}

// finishUpdateCheckLocked replaces checkingForUpdates with what the check
// found. A bulk update waits for the check itself and reports its own result.
func (a *App) finishUpdateCheckLocked() {
	if a.settingsStatus != checkingForUpdates || a.updatesBulkBusy {
		return
	}
	targets, active := collectBulkUpdateTargets(a.updatesSnap)
	errCount, firstErr := snapshotSourceErrors(a.updatesSnap)
	switch {
	case a.updatesErr != "":
		a.settingsStatus = "Catalog check failed: " + a.updatesErr
	case errCount > 0:
		a.settingsStatus = "Catalog check failed: " + firstErr
	case len(targets) == 1:
		a.settingsStatus = "1 update found. Select again to install it."
	case len(targets) > 1:
		a.settingsStatus = fmt.Sprintf("%d updates found. Select again to install them.", len(targets))
	case active > 0:
		a.sayUpdatesInProgressLocked(active)
	default:
		a.settingsStatus = coresUpToDate
	}
	a.status = a.settingsStatus
}

func (a *App) updateAllCompatibleLocked() {
	if a == nil || a.catalogSvc == nil || a.updatesBulkBusy {
		return
	}
	if !a.updatesHaveSnap && !a.updatesLoading {
		a.refreshSettingsUpdatesLocked(true)
		a.settingsStatus = checkingForUpdates
		a.status = a.settingsStatus
		return
	}
	preTargets, preActive := collectBulkUpdateTargets(a.updatesSnap)
	preErrCount := 0
	if a.updatesHaveSnap {
		preErrCount, _ = snapshotSourceErrors(a.updatesSnap)
	}
	if a.updatesHaveSnap && !a.updatesLoading && len(preTargets) == 0 && preErrCount == 0 {
		if preActive > 0 {
			a.sayUpdatesInProgressLocked(preActive)
			a.refreshSettingsUpdatesLocked(false)
			return
		}
		a.updateRun = updateRun{}
		a.refreshSettingsUpdatesLocked(true)
		a.settingsStatus = checkingForUpdates
		a.status = a.settingsStatus
		return
	}
	a.updatesBulkBusy = true
	a.settingsBusy = true
	if !a.updatesLoading && len(preTargets) > 0 {
		a.settingsStatus = fmt.Sprintf("Queueing %d updates...", len(preTargets))
	} else {
		a.settingsStatus = checkingForUpdates
	}
	a.status = a.settingsStatus
	svc := a.catalogSvc
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		// Wait for any in-flight catalog refresh to complete first so we never
		// read an outdated index or clobber a forced network refresh.
		a.mu.Lock()
		for a.updatesLoading && a.updatesRefreshDone != nil {
			waitCh := a.updatesRefreshDone
			a.mu.Unlock()
			select {
			case <-waitCh:
			case <-ctx.Done():
				a.mu.Lock()
				a.updatesBulkBusy = false
				a.settingsBusy = false
				a.settingsStatus = ctx.Err().Error()
				a.status = a.settingsStatus
				a.mu.Unlock()
				return
			}
			a.mu.Lock()
		}
		baseSnap := a.updatesSnap
		haveSnap := a.updatesHaveSnap
		refreshErr := a.updatesErr
		gen := a.updatesGen
		a.mu.Unlock()

		if !haveSnap && refreshErr != "" {
			a.mu.Lock()
			a.updatesBulkBusy = false
			a.settingsBusy = false
			a.settingsStatus = refreshErr
			a.status = a.settingsStatus
			a.mu.Unlock()
			return
		}

		forceRetry := false
		if haveSnap {
			errAfterWait, _ := snapshotSourceErrors(baseSnap)
			forceRetry = errAfterWait > 0
		}
		// Consult live active jobs on top of the freshly refreshed catalog (force-retrying
		// if a prior or non-forced refresh still reports a source error).
		fresh, snapErr := svc.Snapshot(ctx, forceRetry)
		targetSnap := baseSnap
		if snapErr == nil {
			targetSnap = fresh
		} else if !haveSnap {
			a.mu.Lock()
			a.updatesBulkBusy = false
			a.settingsBusy = false
			a.settingsStatus = snapErr.Error()
			a.status = a.settingsStatus
			a.mu.Unlock()
			return
		}
		targets, activeCount := collectBulkUpdateTargets(targetSnap)
		if len(targets) == 0 {
			a.mu.Lock()
			a.updatesBulkBusy = false
			a.settingsBusy = false
			if snapErr == nil && !a.updatesLoading && a.updatesGen == gen {
				a.updatesSnap = fresh
				a.updatesHaveSnap = true
				a.updatesErr = ""
			}
			if errCount, firstErr := snapshotSourceErrors(targetSnap); errCount > 0 {
				a.settingsStatus = "Catalog check failed: " + firstErr
			} else if activeCount > 0 {
				a.sayUpdatesInProgressLocked(activeCount)
			} else {
				a.settingsStatus = coresUpToDate
			}
			a.status = a.settingsStatus
			a.mu.Unlock()
			return
		}
		// refused are the updates that could not start. They join the run as
		// failed, so its line gives their reason too.
		var created, refused []rooms.CatalogJobItem
		for _, target := range targets {
			var (
				job rooms.CatalogJobItem
				err error
			)
			switch target.kind {
			case "core":
				job, err = svc.InstallCore(ctx, target.sourceID, target.targetID)
			case "room":
				job, err = svc.InstallRoom(ctx, target.sourceID, target.targetID)
			case "theme":
				job, err = svc.InstallTheme(ctx, target.sourceID, target.targetID)
			}
			if err != nil {
				refused = append(refused, rooms.CatalogJobItem{Kind: target.kind, TargetID: target.targetID, Label: target.label, Phase: "failed", Error: err.Error()})
			} else {
				created = append(created, job)
			}
		}
		a.mu.Lock()
		a.updatesBulkBusy = false
		a.settingsBusy = false
		if snapErr == nil && !a.updatesLoading && a.updatesGen == gen {
			a.updatesSnap = fresh
			a.updatesHaveSnap = true
			a.updatesErr = ""
		}
		if len(created) > 0 {
			haveJob := make(map[string]struct{}, len(a.updatesSnap.Jobs))
			for _, existing := range a.updatesSnap.Jobs {
				haveJob[existing.ID] = struct{}{}
			}
			for _, j := range created {
				if _, ok := haveJob[j.ID]; !ok {
					haveJob[j.ID] = struct{}{}
					a.updatesSnap.Jobs = append(a.updatesSnap.Jobs, j)
				}
			}
			a.updatesHaveSnap = true
		}
		a.startUpdateRunLocked(append(created, refused...))
		if !a.updatesLoading && a.updatesGen == gen {
			a.refreshSettingsUpdatesLocked(false)
		}
		a.mu.Unlock()
	}()
}

// snapshotSourceErrors counts the sources whose list could not be read and gives
// the first reason. The experimental cores feed is left out: it carries no
// guarantee, so it must not hold back updates from the other sources. A core
// installed from it is not offered another source's build meanwhile (see
// catalogmanager), and Catalog sources still shows its error.
func snapshotSourceErrors(snap rooms.CatalogSnapshot) (int, string) {
	count := 0
	first := ""
	for _, src := range snap.Sources {
		if src.ID == corecatalog.ExperimentalSourceID {
			continue
		}
		if msg := strings.TrimSpace(src.Error); msg != "" {
			count++
			if first == "" {
				first = msg
			}
		}
	}
	return count, first
}

func (a *App) settingsUpdatesSectionSummaryLocked() string {
	cores, roomsCount, themes, active := a.updatesCountsLocked()
	total := cores + roomsCount + themes
	channel := a.settingsUpdateChannelValueLocked()
	if total > 0 {
		if total == 1 {
			return "1 update available  ·  " + channel
		}
		return fmt.Sprintf("%d updates available  ·  %s", total, channel)
	}
	if active > 0 {
		return fmt.Sprintf("Updating (%d active)  ·  %s", active, channel)
	}
	if a.updatesHaveSnap {
		if errCount, _ := snapshotSourceErrors(a.updatesSnap); errCount > 0 {
			return "Check failed  ·  " + channel
		}
	}
	switch {
	case a.kitSoftwareView.State == "pending":
		return "FES software waits to switch  ·  " + channel
	case a.osImageView.State == "staged":
		return "System image waits for a restart  ·  " + channel
	case a.osImageUpdated:
		return "System image updated  ·  " + channel
	case a.kitSoftwareUpdated:
		return "FES software updated  ·  " + channel
	}
	return "Get More, cores, channel"
}

// coresUpToDate names what Update all covers, so it can't be read as FES
// itself being up to date.
const coresUpToDate = "Cores, rooms and themes are up to date"

// settingsUpdateAllDescriptionLocked says what Update all leaves out, and
// first of all when one of those has an update.
func (a *App) settingsUpdateAllDescriptionLocked() string {
	const covers = "Updates installed cores, rooms and themes."
	software := a.kitSoftwareHaveView && a.kitSoftwareView.State == "available"
	image := a.osImageHaveView && a.osImageView.State == "available"
	switch {
	case software && image:
		return "FES software and the system image have updates too: select their own rows below. This row updates only cores, rooms and themes."
	case software:
		return "FES software has an update too: select its own row below. This row updates only cores, rooms and themes."
	case image:
		return "The system image has an update too: select its own row below. This row updates only cores, rooms and themes."
	case a.kitSoftware != nil && a.osImage != nil:
		return covers + " It doesn't update FES software or the system image: they have their own rows below."
	case a.kitSoftware != nil:
		return covers + " It doesn't update FES software: that has its own row below."
	case a.osImage != nil:
		return covers + " It doesn't update the system image: that has its own row below."
	}
	return covers
}

func (a *App) settingsUpdateAllValueLocked() string {
	if a.updatesBulkBusy {
		return "Queueing updates..."
	}
	if a.updatesLoading && !a.updatesHaveSnap {
		return "Checking catalog..."
	}
	if a.updatesErr != "" && !a.updatesHaveSnap {
		return "Select to retry check"
	}
	if a.updateRun.active() {
		return a.updateRun.text()
	}
	if a.updateRun.failed() {
		return a.updateRun.text() + "  ·  Select to retry"
	}
	cores, roomsCount, themes, active := a.updatesCountsLocked()
	total := cores + roomsCount + themes
	errCount := 0
	if a.updatesHaveSnap {
		errCount, _ = snapshotSourceErrors(a.updatesSnap)
	}
	if total > 0 {
		if total == 1 {
			return "1 update ready  ·  Select to install"
		}
		return fmt.Sprintf("%d updates ready  ·  Select to install", total)
	}
	if active > 0 {
		return fmt.Sprintf("%d active downloads", active)
	}
	if a.updatesHaveSnap {
		if errCount > 0 {
			return "Catalog check failed  ·  Select to retry"
		}
		if len(a.updateRun.jobs) > 0 {
			return a.updateRun.text() + "  ·  Select to check again"
		}
		return "Up to date  ·  Select to check again"
	}
	return "Select to check for updates"
}

func (a *App) settingsUpdatesSystemsValueLocked() string {
	cores, _, _, _ := a.updatesCountsLocked()
	base := "Install cores and add games"
	if cores == 1 {
		return base + "  ·  1 update"
	}
	if cores > 1 {
		return fmt.Sprintf("%s  ·  %d updates", base, cores)
	}
	return base
}

func (a *App) settingsUpdatesRoomsValueLocked() string {
	base := fmt.Sprintf("%d installed", a.publicRoomCountLocked())
	_, roomsCount, _, _ := a.updatesCountsLocked()
	if roomsCount == 1 {
		return base + "  ·  1 update"
	}
	if roomsCount > 1 {
		return fmt.Sprintf("%s  ·  %d updates", base, roomsCount)
	}
	return base
}

func (a *App) settingsUpdatesThemesValueLocked() string {
	base := a.settingsThemesSummaryLocked()
	_, _, themes, _ := a.updatesCountsLocked()
	if themes == 1 {
		return base + "  ·  1 update"
	}
	if themes > 1 {
		return fmt.Sprintf("%s  ·  %d updates", base, themes)
	}
	return base
}

func (a *App) applyThemePreviewLocked(th theme.Theme, spec string, now time.Time) {
	if a == nil {
		return
	}
	if !a.themeRevertActive {
		a.themeRevertPrevTheme = a.theme.Complete()
		prevSpec := strings.TrimSpace(a.themeSpec)
		if prevSpec == "" {
			prevSpec = strings.TrimSpace(a.themeRevertPrevTheme.Name)
		}
		if prevSpec == "" {
			prevSpec = theme.NameDefault
		}
		a.themeRevertPrevSpec = prevSpec
	}
	a.theme = th.Complete()
	a.themeSpec = spec
	if !strings.EqualFold(strings.TrimSpace(spec), strings.TrimSpace(a.themeRevertPrevSpec)) {
		a.themeRevertActive = true
		a.themeRevertDeadline = now.Add(themeRevertDuration)
		a.status = fmt.Sprintf("Theme %s · %s (%ds)", a.settingsThemeBaseNameLocked(), a.padHintLocked("A keep  B revert"), int(themeRevertDuration/time.Second))
	} else {
		a.themeRevertActive = false
		a.themeRevertDeadline = time.Time{}
		a.status = "theme " + a.settingsThemeBaseNameLocked()
	}
	if a.room != nil && a.roomsIndex != nil {
		a.openRoomLocked(a.room.ID())
	}
}

func (a *App) confirmThemeLocked() {
	if a == nil || !a.themeRevertActive {
		return
	}
	a.themeRevertActive = false
	a.themeRevertDeadline = time.Time{}
	a.persistPrefsLocked("theme")
	name := a.settingsThemeBaseNameLocked()
	a.settingsStatus = "Theme confirmed: " + name
	a.status = "theme " + name
}

func (a *App) revertThemeLocked() {
	if a == nil || !a.themeRevertActive {
		return
	}
	a.theme = a.themeRevertPrevTheme.Complete()
	a.themeSpec = a.themeRevertPrevSpec
	a.themeRevertActive = false
	a.themeRevertDeadline = time.Time{}
	name := a.settingsThemeBaseNameLocked()
	a.settingsStatus = "Theme reverted to " + name
	a.status = "Theme reverted to " + name
	if a.room != nil && a.roomsIndex != nil {
		a.openRoomLocked(a.room.ID())
	}
}

func (a *App) tickThemeRevertLocked(now time.Time) {
	if a != nil && a.themeRevertActive && !now.Before(a.themeRevertDeadline) {
		a.revertThemeLocked()
	}
}

func (a *App) themeRevertRemainingSecondsLocked(now time.Time) int {
	if a == nil || !a.themeRevertActive {
		return 0
	}
	rem := a.themeRevertDeadline.Sub(now)
	if rem <= 0 {
		return 0
	}
	secs := int((rem + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return secs
}
