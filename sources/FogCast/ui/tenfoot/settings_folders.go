package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/protocol"
)

const settingsScanPollInterval = 350 * time.Millisecond

// Where the kit keeps the games it holds itself, and where FES mounts
// network shares and USB games drives (fogcast network_shares.go and
// usb_games.go), for naming a folder by its place.
const (
	kitCardGamesDir    = "/media/fat/games"
	kitShareMountDir   = "/run/fogcast/shares"
	kitUSBGamesDir     = "/run/fogcast/usb"
	gamesPlacesRoomID  = "example.setup-folders"
	settingsAddGamesID = "add-games"
)

// openRoomGamesFoldersLocked is a room's way to the games folders of the
// systems it shows (a system's page, the setup Found screen): Settings › Games
// folders with those systems alone, which closes straight back to the room and
// calls on_resume. Without systems it shows them all.
func (a *App) openRoomGamesFoldersLocked(systems ...string) {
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
	a.settingsFolderSystems = systems
	if len(systems) > 0 {
		a.settingsFocusSystem = systems[0]
	}
}

// focusSettingsFolderSystemLocked focuses the first folder of the system a
// room asked for, once the folders have arrived.
func (a *App) focusSettingsFolderSystemLocked() {
	sys := a.settingsFocusSystem
	if sys == "" || !a.settingsHydrated {
		return
	}
	a.settingsFocusSystem = ""
	for i, lib := range a.settingsDraftLibraries {
		if strings.EqualFold(strings.TrimSpace(lib.System), sys) {
			a.focusSettingsRowLocked(settingsFolderRowID(i))
			return
		}
	}
}

// openGamesPlacesLocked is Settings › Games folders › Add games: the same
// three ways in as setup's Games step (the games page, network shares, USB
// drives), opened over Home. Done or B comes back here.
func (a *App) openGamesPlacesLocked() {
	a.gamesPlacesReplace, a.gamesPlacesPick = nil, ""
	a.openGamesPlacesRoomLocked()
}

// openBIOSFoldersLocked is Settings › Firmware › BIOS folders: the games
// screen as the BIOS folder picker alone. Done or B comes back here.
func (a *App) openBIOSFoldersLocked() {
	a.gamesPlacesReplace, a.gamesPlacesPick = nil, "bios"
	a.openGamesPlacesRoomLocked()
}

// gamesPlacesSettingsSectionLocked is the Settings page the games screen was
// opened from.
func (a *App) gamesPlacesSettingsSectionLocked() string {
	if a.gamesPlacesPick != "" {
		return settingsSectionFirmware
	}
	return settingsSectionFolders
}

// changeSettingsFolderLocked is a games folder's Change folder: the games
// screen picks a new place for it, keeping its system.
func (a *App) changeSettingsFolderLocked(index int) {
	if index < 0 || index >= len(a.settingsDraftLibraries) || a.settingsLibrariesDirty {
		return
	}
	lib := a.settingsDraftLibraries[index]
	a.gamesPlacesReplace, a.gamesPlacesPick = &lib, ""
	a.openGamesPlacesRoomLocked()
}

func (a *App) openGamesPlacesRoomLocked() {
	if a.room != nil && a.room.ID() == gamesPlacesRoomID && a.gamesPlacesReplace == nil && a.gamesPlacesPick == "" {
		// Settings over that very screen: going back is the way there.
		// Changing a folder opens the screen again on top of it (setup's
		// Found screen opens Settings for that), and leaving that one comes
		// back here.
		a.closeSettingsLocked()
		return
	}
	if a.roomsIndex == nil {
		a.settingsStatus = "the games screen is unavailable"
		a.status = a.settingsStatus
		return
	}
	a.gamesPlacesSystems, a.gamesPlacesFromRoom = a.settingsFolderSystems, a.settingsFoldersFromRoom
	a.closeSettingsLocked()
	a.gamesPlacesFromSettings = true
	// The games page card names the page's address and PIN, which Settings
	// › Storage may not have fetched yet; the games room's status tick
	// publishes them once they arrive.
	a.refreshSettingsStorageLocked()
	a.publishSetupStatusLocked(time.Now()) // the room reads it as it opens
	if a.room != nil {
		a.openNestedRoomLocked(gamesPlacesRoomID, "")
	} else {
		a.openRoomLocked(gamesPlacesRoomID)
	}
	if a.room == nil || a.room.ID() != gamesPlacesRoomID {
		section := a.gamesPlacesSettingsSectionLocked()
		a.gamesPlacesFromSettings, a.gamesPlacesPick = false, ""
		a.openSettingsLocked()
		a.openSettingsSectionLocked(section)
		a.settingsStatus = "the games screen is unavailable"
		a.status = a.settingsStatus
		return
	}
	a.publishSetupStatusLocked(time.Now())
}

// gamesPlacesDoneLocked is the games screen's Done outside setup: back to
// Settings › Games folders, with the folders it saved.
func (a *App) gamesPlacesDoneLocked() {
	if a.room == nil || a.room.ID() != gamesPlacesRoomID {
		return
	}
	a.leaveRoomLocked()
}

// reopenGamesFoldersAfterRoomLocked brings the Settings page back once the
// games screen opened from it has closed.
func (a *App) reopenGamesFoldersAfterRoomLocked(left string) {
	if left != gamesPlacesRoomID || !a.gamesPlacesFromSettings {
		return
	}
	section := a.gamesPlacesSettingsSectionLocked()
	replaced := a.gamesPlacesReplace
	a.gamesPlacesFromSettings, a.gamesPlacesReplace, a.gamesPlacesPick = false, nil, ""
	a.publishSetupStatusLocked(time.Now())
	a.openSettingsLocked()
	a.openSettingsSectionLocked(section)
	if section == settingsSectionFirmware {
		// Opening Settings reads the firmware rows again, with the new folder.
		a.gamesPlacesSystems, a.gamesPlacesFromRoom = nil, false
		a.focusSettingsRowLocked(settingsBIOSFoldersRow)
		return
	}
	a.settingsFolderSystems, a.settingsFoldersFromRoom = a.gamesPlacesSystems, a.gamesPlacesFromRoom
	a.gamesPlacesSystems, a.gamesPlacesFromRoom = nil, false
	if replaced != nil {
		// Back on the folder that was changed, once the folders arrive.
		a.settingsFocusSystem = replaced.System
		return
	}
	a.focusSettingsRowLocked(settingsAddGamesID)
}

// settingsFolderPlaceLocked names where a games folder is, as the games
// screen does: the FES's own card, a network share or a USB drive.
func settingsFolderPlace(root string) string {
	root = strings.TrimSpace(root)
	below := func(base, name string) (string, bool) {
		if root == base {
			return name, true
		}
		if rest, ok := strings.CutPrefix(root, base+"/"); ok {
			return name + " › " + strings.ReplaceAll(rest, "/", " › "), true
		}
		return "", false
	}
	if name, ok := below(kitCardGamesDir, "This FES's card"); ok {
		return name
	}
	if rest, ok := strings.CutPrefix(root, kitShareMountDir+"/"); ok {
		parts := strings.Split(rest, "/")
		return "Network share › " + strings.Join(parts[1:], " › ")
	}
	if rest, ok := strings.CutPrefix(root, kitUSBGamesDir+"/"); ok {
		parts := strings.Split(rest, "/")
		return "USB drive › " + strings.Join(parts[1:], " › ")
	}
	return root
}

// settingsFolderRowsLocked is Settings › Games folders: Add games, the places
// FES looks through by itself, what it could not sort there, then one row per
// folder it reads (A shows its choices, X stops reading it), then Rescan. On
// a system's page it is that system's part alone.
func (a *App) settingsFolderRowsLocked() []SettingsRow {
	if a.settingsFolderPageLocked() {
		return a.settingsSystemFolderRowsLocked()
	}
	var rows []SettingsRow
	hostRows := a.settingsHostRowsLocked()
	if !a.kitDisplay || !hostRows {
		// On a kit that manages its own folders, Add games reaches USB
		// drives and shares, and BIOS files go in a games folder's BIOS
		// folder. Elsewhere (and on a kit paired to another host, which
		// has no Add games) the file pickers still browse these drives.
		rows = append(rows, SettingsRow{ID: "drives", Label: "BIOS & media drives", Value: "Browse USB and SMB · FES or computer",
			Description: "USB drives and network shares the file pickers in a system's Set up can browse for BIOS files, tapes and disks."})
	}
	if !hostRows {
		return rows
	}
	ways := "Phone or computer, or a USB drive"
	if a.gamesPlacesSharesLocked() {
		ways = "Phone or computer, a network share or a USB drive"
	}
	rows = append([]SettingsRow{{ID: settingsAddGamesID, Label: "Add games", Value: ways,
		Description: "Add games from a browser on your phone or computer, a network share or a USB drive. FES sorts them by system itself."}}, rows...)
	rows = append(rows, a.settingsPlaceRowsLocked()...)
	for i := range a.settingsDraftLibraries {
		rows = append(rows, a.settingsLibraryRowsLocked(i)...)
	}
	rescanVal := "Scan now"
	if a.settingsScan.Running {
		rescanVal = "Scanning…"
	} else if msg := strings.TrimSpace(a.settingsScan.Error); msg != "" {
		rescanVal = "Last scan: " + msg
	}
	if len(a.settingsDraftLibraries) > 0 {
		rows = append(rows, SettingsRow{ID: "rescan-folders", Label: "Rescan all folders", Value: rescanVal,
			Description: "Look through every folder again for games added or removed."})
	}
	return rows
}

// settingsLibraryRowsLocked is one games folder and, once picked, its choices.
func (a *App) settingsLibraryRowsLocked(i int) []SettingsRow {
	library := a.settingsDraftLibraries[i]
	rows := []SettingsRow{{
		ID:          settingsFolderRowID(i),
		Label:       a.settingsSystemLabelLocked(library.System),
		Value:       a.settingsFolderValueLocked(library),
		Description: a.settingsFolderDescriptionLocked(library),
	}}
	if a.settingsFolderOpen == i+1 {
		rows = append(rows,
			SettingsRow{ID: settingsFolderChoiceID(i, settingsFolderChange), Label: "› Change folder", Value: "Card, USB drive or network share"},
			SettingsRow{ID: settingsFolderChoiceID(i, settingsFolderSystem), Label: "› System", Value: "‹ " + a.settingsSystemLabelLocked(library.System) + " ›"},
			SettingsRow{ID: settingsFolderChoiceID(i, settingsFolderScan), Label: "› Scan", Value: "Look for games added or removed here"},
			SettingsRow{ID: settingsFolderChoiceID(i, settingsFolderRemove), Label: "› Remove", Value: "FES stops reading it; your files stay"},
		)
	}
	return rows
}

// gamesPlacesSharesLocked reports that this kit can open network shares
// (its kernel has FUSE), so Add games names them.
func (a *App) gamesPlacesSharesLocked() bool {
	return sharemount.Supported()
}

// settingsFolderValueLocked leads with how the folder is doing: a long path
// is cut off in its row, and the panel below the rows shows all of it.
func (a *App) settingsFolderValueLocked(library hostclient.LibraryRoot) string {
	if !a.settingsHydrated && a.settingsLoading {
		return "loading…"
	}
	place := settingsFolderPlace(library.Root)
	if place == "" {
		place = "(empty)"
	}
	if a.settingsLibrariesDirty {
		return a.padHintLocked("A save") + " · " + place
	}
	scanState, checked, games, unrecognised, reason := a.folderScanSummaryLocked(library)
	switch scanState {
	case "scanning":
		return fmt.Sprintf("Scanning (%d checked) · %s", checked, place)
	case "waiting":
		return "Waiting · " + place
	case "offline":
		if reason != "" {
			return "Offline: " + reason + " · " + place
		}
		return "Offline · " + place
	case "error":
		if reason != "" {
			return reason + " · " + place
		}
		return "Scan error · " + place
	}
	if unrecognised > 0 {
		return fmt.Sprintf("%s · %s · %s", pluralCount(games, "game", "games"), pluralCount(unrecognised, "unrecognised", "unrecognised"), place)
	}
	if scanState == "done" || games > 0 {
		return pluralCount(games, "game", "games") + " · " + place
	}
	return place
}

// folderScanSummaryLocked is the scan's word on one folder.
func (a *App) folderScanSummaryLocked(library hostclient.LibraryRoot) (state string, checked, games, unrecognised int, reason string) {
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
		if id := strings.TrimSpace(library.ID); id == "" || sr.RootID != id {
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
		scan, scanErr := client.LibraryScanStatus(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.settingsOpen || gen != a.settingsGen {
			return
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

// followPatchScanLocked shows the scan the host started for the folders just
// saved. The host scans what changed, also when another scan was running.
func (a *App) followPatchScanLocked() {
	if !a.settingsHostRowsLocked() || a.client == nil || a.client.Client == nil {
		a.flushPendingScanResumeLocked()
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
		status, err := client.LibraryScanStatus(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err == nil && a.applySettingsScanLocked(scanSeq, status) {
			a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
			if a.settingsOpen && gen == a.settingsGen {
				a.settingsFoldersChanged = true
			}
		}
		a.flushPendingScanResumeLocked()
	}()
}

// scanSettingsFolderLocked scans one folder. The host reads it next when a
// scan is running, so this never waits for one.
func (a *App) scanSettingsFolderLocked(library hostclient.LibraryRoot) {
	if !a.settingsHostRowsLocked() || a.client == nil || a.client.Client == nil || library.ID == "" {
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
		status, err := client.StartLibraryRootScan(ctx, library.ID)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			if a.settingsOpen && gen == a.settingsGen {
				a.settingsStatus = settingsStatusError(err)
				a.status = a.settingsStatus
			}
			return
		}
		a.applySettingsScanLocked(scanSeq, status)
		a.settingsScanPollAt = time.Now().Add(settingsScanPollInterval)
		if a.settingsOpen && gen == a.settingsGen {
			a.settingsFoldersChanged = true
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

// A games folder's choices, shown under it once it is picked.
const (
	settingsFolderChange = "change"
	settingsFolderSystem = "system"
	settingsFolderScan   = "scan"
	settingsFolderRemove = "remove"
)

func settingsFolderChoiceID(index int, choice string) string {
	return fmt.Sprintf("library-%d-%s", index, choice)
}

func parseSettingsFolderChoiceID(id string) (int, string, bool) {
	rest, ok := strings.CutPrefix(id, "library-")
	if !ok {
		return 0, "", false
	}
	num, choice, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, "", false
	}
	index, err := strconv.Atoi(num)
	if err != nil {
		return 0, "", false
	}
	switch choice {
	case settingsFolderChange, settingsFolderSystem, settingsFolderScan, settingsFolderRemove:
		return index, choice, true
	}
	return 0, "", false
}

// handleSettingsFolderChoiceLocked runs one of a games folder's choices.
func (a *App) handleSettingsFolderChoiceLocked(cmd Command, index int, choice string) {
	if !a.settingsHydrated || index < 0 || index >= len(a.settingsDraftLibraries) {
		return
	}
	switch choice {
	case settingsFolderChange:
		if cmd == CmdSelect {
			a.changeSettingsFolderLocked(index)
		}
	case settingsFolderSystem:
		switch cmd {
		case CmdLeft, CmdRight:
			a.cycleSettingsFolderSystemLocked(index, cmd == CmdLeft)
		case CmdSelect:
			if a.settingsLibrariesDirty {
				a.saveSettingsLibrariesLocked()
			}
		}
	case settingsFolderScan:
		if cmd == CmdSelect && !a.settingsLibrariesDirty {
			a.scanSettingsFolderLocked(a.settingsDraftLibraries[index])
		}
	case settingsFolderRemove:
		if cmd == CmdSelect {
			a.settingsFolderOpen = 0
			a.removeSettingsLibraryLocked(index)
		}
	}
}

// settingsFolderDescriptionLocked says what a folder is for and, for a system
// whose BIOS the host reads by itself, which files go in its BIOS folder.
func (a *App) settingsFolderDescriptionLocked(library hostclient.LibraryRoot) string {
	text := "FES reads " + a.settingsSystemLabelLocked(library.System) + " games from " + settingsFolderPlace(library.Root) + "."
	if spec, ok := protocol.SystemBIOSFor(protocol.System(library.System)); ok {
		var files []string
		for _, part := range spec.Parts {
			if part.Optional {
				continue
			}
			if len(part.Names) > 0 {
				files = append(files, strings.Join(part.Names, " or "))
			} else {
				files = append(files, "the "+part.Label)
			}
		}
		text += " Put the " + spec.Name + " BIOS (" + strings.Join(files, ", ") + ") in its BIOS folder; the games page can add it."
	}
	return text
}

func settingsFolderRowID(index int) string { return fmt.Sprintf("library-%d", index) }
