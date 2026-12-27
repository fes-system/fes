package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

const (
	settingsFamilyFolderRowPrefix = "family-folder:"
	settingsScanPollInterval      = 350 * time.Millisecond
)

// familyFolderSpecs are the computer families Settings › Games folders always
// lists, first and in this order, whatever is installed.
var familyFolderSpecs = []settingsFolderSystem{
	{id: "zx81", label: "Sinclair ZX81"},
	{id: "spectrum", label: "ZX Spectrum"},
	{id: "atari-st", label: "Atari ST"},
	{id: "c64", label: "Commodore 64"},
	{id: "pcxt", label: "PC / XT"},
}

type settingsFolderSystem struct {
	id    string
	label string
}

func settingsFamilyFolderRowID(system string) string {
	return settingsFamilyFolderRowPrefix + system
}

func parseSettingsFamilyFolderRowID(id string) (string, bool) {
	sys, ok := strings.CutPrefix(id, settingsFamilyFolderRowPrefix)
	if !ok || strings.TrimSpace(sys) == "" {
		return "", false
	}
	return sys, true
}

// settingsFolderSystemsLocked lists the systems Settings › Games folders has
// a row for: the computer families, then every system an installed machine
// plays from files (the rows first-run setup's Games step shows, built the
// same way from the presented cores), then any other system with a folder or
// a host suggestion, by label.
func (a *App) settingsFolderSystemsLocked() []settingsFolderSystem {
	out := append([]settingsFolderSystem(nil), familyFolderSpecs...)
	seen := map[string]bool{}
	for _, spec := range familyFolderSpecs {
		seen[spec.id] = true
	}
	var extra []settingsFolderSystem
	index := map[string]int{}
	add := func(sys, label string) {
		sys = strings.TrimSpace(sys)
		if sys == "" || seen[sys] {
			return
		}
		if label == "" {
			label = sys
			if row, ok := systems.Lookup(protocol.System(sys)); ok && row.Label != "" {
				label = row.Label
			}
		}
		i, ok := index[sys]
		if !ok {
			index[sys] = len(extra)
			extra = append(extra, settingsFolderSystem{id: sys, label: label})
			return
		}
		for _, have := range strings.Split(extra[i].label, ", ") {
			if have == label {
				return
			}
		}
		extra[i].label += ", " + label
	}
	for _, core := range a.coreInfo.Presented() {
		p := core.Presentation
		// Machines that take no media (Pong, the RAM test) need no folder.
		if p == nil || core.CoreClass == corecatalog.ClassUtility || p.Media == "" || strings.HasPrefix(p.Media, "No media") {
			continue
		}
		label := p.FamilyLabel
		if label == "" {
			label = core.Label
		}
		for i, system := range systems.Played(protocol.System(strings.TrimSpace(core.System)), core.MediaProfile.Extensions) {
			if i > 0 {
				label = "" // the system's own name
			}
			add(string(system), label)
		}
	}
	for _, lib := range a.settingsDraftLibraries {
		add(lib.System, "")
	}
	for _, sug := range a.settingsSuggestions {
		add(sug.System, "")
	}
	sort.SliceStable(extra, func(i, j int) bool { return extra[i].label < extra[j].label })
	return append(out, extra...)
}

// settingsFolderLabelLocked is the Games folders row label for system.
func (a *App) settingsFolderLabelLocked(system string) string {
	for _, spec := range a.settingsFolderSystemsLocked() {
		if spec.id == system {
			return spec.label
		}
	}
	return ""
}

// openRoomGamesFoldersLocked is a room's games_folders action: Settings ›
// Games folders, which closes straight back to the room and calls on_resume.
func (a *App) openRoomGamesFoldersLocked(focusSystem string) {
	if a.settingsBlockedLocked() {
		a.status = "Settings are unavailable during play."
		return
	}
	if !a.settingsHostRowsLocked() {
		a.status = "Games folders are managed on the host."
		return
	}
	a.openSettingsLocked()
	a.openSettingsSectionLocked(settingsSectionFolders)
	a.settingsFoldersFromRoom = true
	if sys := strings.TrimSpace(focusSystem); sys != "" {
		a.focusSettingsRowLocked(settingsFamilyFolderRowID(sys))
	}
}

func (a *App) settingsFamilyFolderRowsLocked() []SettingsRow {
	specs := a.settingsFolderSystemsLocked()
	rows := make([]SettingsRow, 0, len(specs)+1)
	for _, spec := range specs {
		rows = append(rows, SettingsRow{
			ID:    settingsFamilyFolderRowID(spec.id),
			Label: spec.label,
			Value: a.settingsFamilyFolderValueLocked(spec.id),
		})
	}
	rescanVal := "Scan now"
	if a.settingsScan.Running {
		rescanVal = "Scanning…"
	} else if msg := strings.TrimSpace(a.settingsScan.Error); msg != "" {
		rescanVal = "Last scan: " + msg
	}
	rows = append(rows, SettingsRow{
		ID:    "rescan-folders",
		Label: "Rescan all folders",
		Value: rescanVal,
	})
	return rows
}

func (a *App) settingsFamilyFolderValueLocked(sys string) string {
	if !a.settingsHydrated && a.settingsLoading {
		return "loading…"
	}
	roots := a.familyRootsLocked(sys)
	scanState, checked, games, unrecognised, reason := a.familyScanSummaryLocked(sys)
	if len(roots) > 0 {
		rootText := roots[0]
		if len(roots) > 1 {
			rootText = fmt.Sprintf("%s (+%d)", rootText, len(roots)-1)
		}
		switch scanState {
		case "scanning":
			return fmt.Sprintf("%s · Scanning (%d checked)", rootText, checked)
		case "waiting":
			return rootText + " · Waiting"
		case "offline":
			if reason != "" {
				return rootText + " · Offline: " + reason
			}
			return rootText + " · Offline"
		case "error":
			if reason != "" {
				return rootText + " · " + reason
			}
			return rootText + " · Scan error"
		case "done":
			if unrecognised > 0 {
				return fmt.Sprintf("%s · %s · %s", rootText, pluralCount(games, "game", "games"), pluralCount(unrecognised, "unrecognised", "unrecognised"))
			}
			return fmt.Sprintf("%s · %s", rootText, pluralCount(games, "game", "games"))
		default:
			if games > 0 || unrecognised > 0 {
				return fmt.Sprintf("%s · %s", rootText, pluralCount(games, "game", "games"))
			}
			return rootText
		}
	}
	if sug, ok := a.familySuggestionLocked(sys); ok {
		name := firstNonEmptyTrimmed(sug.Label, sug.RelPath, sug.Path)
		if sug.GameCount > 0 {
			return fmt.Sprintf("Suggested · %s (%s) · %s", name, pluralCount(sug.GameCount, "game", "games"), a.padHintLocked("A accept"))
		}
		return fmt.Sprintf("Suggested · %s · %s", name, a.padHintLocked("A accept"))
	}
	return a.padHintLocked("Not set · A choose")
}

func (a *App) familyRootsLocked(sys string) []string {
	var out []string
	for _, lib := range a.settingsDraftLibraries {
		if strings.EqualFold(strings.TrimSpace(lib.System), sys) {
			if r := strings.TrimSpace(lib.Root); r != "" {
				out = append(out, r)
			}
		}
	}
	return out
}

func (a *App) familySuggestionLocked(sys string) (hostclient.LibraryFolderSuggestion, bool) {
	for _, sug := range a.settingsSuggestions {
		if strings.EqualFold(strings.TrimSpace(sug.System), sys) && strings.TrimSpace(sug.Path) != "" {
			return sug, true
		}
	}
	return hostclient.LibraryFolderSuggestion{}, false
}

func (a *App) familyScanSummaryLocked(sys string) (state string, checked, games, unrecognised int, reason string) {
	rank := func(s string) int {
		switch s {
		case "scanning":
			return 4
		case "waiting":
			return 3
		case "error", "offline":
			return 2
		case "done":
			return 1
		default:
			return 0
		}
	}
	for _, sr := range a.settingsScan.Roots {
		if !strings.EqualFold(strings.TrimSpace(sr.System), sys) {
			continue
		}
		checked += sr.Checked
		games += sr.Games
		unrecognised += sr.Unrecognised
		if sr.Reason != "" && reason == "" {
			reason = sr.Reason
		}
		srState := sr.State
		if sr.Offline && (srState == "" || srState == "done") {
			srState = "offline"
		}
		if rank(srState) >= rank(state) {
			state = srState
		}
	}
	return state, checked, games, unrecognised, reason
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (a *App) handleSettingsFamilyFolderRowLocked(cmd Command, sys string) {
	if !a.settingsHydrated {
		return
	}
	switch cmd {
	case CmdSelect:
		roots := a.familyRootsLocked(sys)
		if len(roots) == 0 {
			if sug, ok := a.familySuggestionLocked(sys); ok {
				a.settingsDraftLibraries = append(a.settingsDraftLibraries, hostclient.LibraryRoot{
					System: sys,
					Root:   sug.Path,
				})
				a.settingsLibrariesDirty = true
				a.settingsFoldersChanged = true
				libs := cloneLibraryRoots(a.settingsDraftLibraries)
				a.patchSettingsAndScanLocked(hostclient.LibrarySettingsPatch{Libraries: &libs})
				return
			}
		}
		buf := ""
		if len(roots) > 0 {
			buf = roots[0]
		}
		a.openFamilyFolderOSKLocked(sys, buf)
	case CmdSortCycle:
		removed := false
		kept := make([]hostclient.LibraryRoot, 0, len(a.settingsDraftLibraries))
		for _, lib := range a.settingsDraftLibraries {
			if strings.EqualFold(strings.TrimSpace(lib.System), sys) {
				removed = true
				continue
			}
			kept = append(kept, lib)
		}
		if !removed {
			return
		}
		a.settingsDraftLibraries = kept
		a.settingsLibrariesDirty = true
		a.settingsFoldersChanged = true
		libs := cloneLibraryRoots(a.settingsDraftLibraries)
		a.patchSettingsAndScanLocked(hostclient.LibrarySettingsPatch{Libraries: &libs})
	}
}

func (a *App) openFamilyFolderOSKLocked(sys, initial string) {
	if !a.settingsHydrated {
		return
	}
	a.settingsOSKKind = settingsOSKFamilyFolder
	a.settingsFamilyOSKSystem = sys
	a.settingsOSKIndex = 0
	a.settingsOSKIsAdd = false
	a.settingsOSKField = shared.TextField{Buffer: initial}
	a.settingsOSKField.OSK.Reset()
	a.settingsOSKField.OSK.CyclePage(1)
}

func (a *App) submitFamilyFolderOSKLocked() {
	sys := strings.TrimSpace(a.settingsFamilyOSKSystem)
	if sys == "" {
		a.closeSettingsOSKLocked()
		return
	}
	path := strings.TrimSpace(a.settingsOSKField.Buffer)
	if path == "" {
		a.settingsStatus = "folder path is required"
		a.status = a.settingsStatus
		return
	}
	replaced := false
	for i := range a.settingsDraftLibraries {
		if strings.EqualFold(strings.TrimSpace(a.settingsDraftLibraries[i].System), sys) {
			a.settingsDraftLibraries[i].Root = path
			replaced = true
			break
		}
	}
	if !replaced {
		a.settingsDraftLibraries = append(a.settingsDraftLibraries, hostclient.LibraryRoot{
			System: sys,
			Root:   path,
		})
	}
	a.settingsLibrariesDirty = true
	a.settingsFoldersChanged = true
	a.closeSettingsOSKLocked()
	a.settingsStatus = ""
	libs := cloneLibraryRoots(a.settingsDraftLibraries)
	a.patchSettingsAndScanLocked(hostclient.LibrarySettingsPatch{Libraries: &libs})
}

func isFolderOptionalHTTPMissing(err error) bool {
	var httpErr *hostclient.HTTPStatusError
	if !errors.As(err, &httpErr) {
		return false
	}
	switch httpErr.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	default:
		return false
	}
}

func (a *App) nextSettingsScanSeqLocked() uint64 {
	a.settingsScanReqSeq++
	return a.settingsScanReqSeq
}

func (a *App) applySettingsScanLocked(reqSeq uint64, next hostclient.LibraryScanStatus) bool {
	if reqSeq <= a.settingsScanAppliedSeq {
		return false
	}
	a.settingsScanAppliedSeq = reqSeq
	a.settingsScan = next
	return true
}

func (a *App) fetchSettingsFoldersExtrasLocked() {
	if !a.settingsOpen || !a.settingsHostRowsLocked() || a.client == nil || a.client.Client == nil {
		return
	}
	gen := a.settingsGen
	scanSeq := a.nextSettingsScanSeqLocked()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		suggestions, sugErr := client.LibrarySuggestions(ctx, "")
		scan, scanErr := client.LibraryScanStatus(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.settingsOpen || gen != a.settingsGen {
			return
		}
		if sugErr == nil {
			a.settingsSuggestions = suggestions
		} else if isFolderOptionalHTTPMissing(sugErr) {
			a.settingsSuggestions = nil
		}
		if scanErr == nil {
			if !a.settingsScanInFlight {
				wasRunning := a.settingsScan.Running
				if a.applySettingsScanLocked(scanSeq, scan) {
					if scan.Running {
						a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
					} else if wasRunning {
						if a.settingsScanQueued {
							a.settingsScanQueued = false
							a.startSettingsScanLocked()
						} else {
							a.settingsFoldersChanged = true
						}
					}
				}
			}
		} else if isFolderOptionalHTTPMissing(scanErr) && !a.settingsScanInFlight && scanSeq > a.settingsScanAppliedSeq {
			a.settingsScanAppliedSeq = scanSeq
			a.settingsScan = hostclient.LibraryScanStatus{}
		}
	}()
}

func (a *App) flushPendingScanResumeLocked() {
	if !a.settingsPendingScanResume {
		return
	}
	a.settingsPendingScanResume = false
	if a.room != nil && !a.settingsOpen {
		a.room.Resume()
	}
}

func settingsScanStamp(status hostclient.LibraryScanStatus) string {
	if status.Generation <= 0 {
		return ""
	}
	return fmt.Sprintf("%d|%s|%s", status.Generation, status.StartedAt, status.CompletedAt)
}

// consumePatchScanOrStartLocked inspects the post-PATCH scan status (even
// when local state still thinks a prior generation is running) so a completed
// synchronous scan produced by PatchLibrarySettings is reused without queuing
// or running a redundant full traversal.
func (a *App) consumePatchScanOrStartLocked(prevStamp string) {
	if !a.settingsHostRowsLocked() || a.client == nil || a.client.Client == nil {
		a.flushPendingScanResumeLocked()
		return
	}
	claimedInFlight := !a.settingsScanInFlight
	if claimedInFlight {
		a.settingsScanInFlight = true
	}
	gen := a.settingsGen
	scanSeq := a.nextSettingsScanSeqLocked()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		status, err := client.LibraryScanStatus(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if claimedInFlight {
			a.settingsScanInFlight = false
		}
		if err == nil {
			a.applySettingsScanLocked(scanSeq, status)
			if a.settingsOpen && gen == a.settingsGen {
				a.settingsFoldersChanged = true
			}
			if status.Running {
				a.settingsScanQueued = true
				a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
				a.flushPendingScanResumeLocked()
				return
			}
			if curStamp := settingsScanStamp(status); (curStamp != "" && curStamp != prevStamp) || len(a.hostSettings.Libraries) == 0 {
				a.settingsScanQueued = false
				a.flushPendingScanResumeLocked()
				return
			}
		}
		a.startSettingsScanLocked()
		if !a.settingsScanInFlight {
			a.flushPendingScanResumeLocked()
		}
	}()
}

func (a *App) startSettingsScanLocked() {
	if !a.settingsHostRowsLocked() || a.client == nil || a.client.Client == nil {
		a.flushPendingScanResumeLocked()
		return
	}
	if a.settingsScan.Running || a.settingsScanInFlight {
		// Wait for the active generation to finish before starting a scan
		// for newly saved roots (fogcast StartLibraryScan attaches to an
		// active generation without restarting it).
		a.settingsScanQueued = true
		if a.settingsScan.Running && a.settingsScanPollAt.IsZero() {
			a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
		}
		if !a.settingsScanInFlight {
			a.flushPendingScanResumeLocked()
		}
		return
	}
	a.settingsScanInFlight = true
	prevStamp := settingsScanStamp(a.settingsScan)
	gen := a.settingsGen
	scanSeq := a.nextSettingsScanSeqLocked()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		status, err := client.StartLibraryScan(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.settingsScanInFlight = false
		if err != nil {
			a.settingsScanQueued = false
			if a.settingsOpen && gen == a.settingsGen && !isFolderOptionalHTTPMissing(err) {
				a.settingsStatus = settingsStatusError(err)
				a.status = a.settingsStatus
			}
			a.flushPendingScanResumeLocked()
			return
		}
		a.applySettingsScanLocked(scanSeq, status)
		a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
		if a.settingsOpen && gen == a.settingsGen {
			a.settingsFoldersChanged = true
		}
		if !a.settingsScan.Running {
			if a.settingsScanQueued {
				a.settingsScanQueued = false
				a.startSettingsScanLocked()
				if !a.settingsScanInFlight {
					a.flushPendingScanResumeLocked()
				}
				return
			}
			a.flushPendingScanResumeLocked()
			return
		}
		if prevStamp != "" && settingsScanStamp(a.settingsScan) == prevStamp {
			a.settingsScanQueued = true
		}
		a.flushPendingScanResumeLocked()
	}()
}

func (a *App) pollSettingsScanLocked(now time.Time) {
	if !a.settingsHostRowsLocked() || !a.settingsScan.Running || a.settingsScanInFlight || now.Before(a.settingsScanPollAt) {
		return
	}
	if !a.settingsScanQueued && (!a.settingsOpen || a.settingsSection != settingsSectionFolders) {
		return
	}
	if a.client == nil || a.client.Client == nil {
		return
	}
	a.settingsScanInFlight = true
	gen := a.settingsGen
	scanSeq := a.nextSettingsScanSeqLocked()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	client := a.client
	go func() {
		status, err := client.LibraryScanStatus(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.settingsScanInFlight = false
		defer func() {
			if !a.settingsScanInFlight {
				a.flushPendingScanResumeLocked()
			}
		}()
		if err != nil {
			a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
			return
		}
		wasRunning := a.settingsScan.Running
		a.applySettingsScanLocked(scanSeq, status)
		a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
		if !a.settingsScan.Running {
			if a.settingsScanQueued {
				a.settingsScanQueued = false
				a.startSettingsScanLocked()
				return
			}
			if wasRunning {
				if a.settingsOpen && gen == a.settingsGen {
					a.settingsFoldersChanged = true
				}
			}
		}
	}()
}
