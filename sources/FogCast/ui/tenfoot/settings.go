package tenfoot

import (
	"context"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// Settings sections, in the v1 order (docs/ux/references/v1/README.md,
// Settings map). Settings opens on the section list; a section is listed
// only when it has rows, Core settings for an installed profile or live port, and
// Controllers only while a pad is attached. Library &
// rooms holds the rows outside v1 and is listed with Show all cores.
const (
	settingsSectionList           = ""
	settingsSectionDisplay        = "display"
	settingsSectionEffects        = "effects"
	settingsSectionCoreOptions    = "core-options"
	settingsSectionControllers    = "controllers"
	settingsSectionBluetooth      = "bluetooth"
	settingsSectionFolders        = "folders"
	settingsSectionFirmware       = "firmware"
	settingsSectionStorage        = "storage"
	settingsSectionNetwork        = "network"
	settingsSectionUpdates        = "updates"
	settingsSectionCatalogSources = "catalog-sources"
	settingsSectionAbout          = "about"
	settingsSectionDiagnostics    = "diagnostics"
	settingsSectionBrowse         = "browse"
	settingsSectionOverrides      = "overrides"
)

var settingsSectionTitles = map[string]string{
	settingsSectionDisplay:        "Display",
	settingsSectionEffects:        "Screen FX",
	settingsSectionCoreOptions:    "Core settings",
	settingsSectionControllers:    "Controllers",
	settingsSectionBluetooth:      "Bluetooth",
	settingsSectionFolders:        "Games folders",
	settingsSectionFirmware:       "Firmware",
	settingsSectionStorage:        "Storage",
	settingsSectionNetwork:        "Network",
	settingsSectionUpdates:        "Updates",
	settingsSectionCatalogSources: "Catalog sources",
	settingsSectionAbout:          "About & help",
	settingsSectionDiagnostics:    "Diagnostics",
	settingsSectionBrowse:         "Attract",
	settingsSectionOverrides:      "Active overrides",
}

// settingsSectionParent is where Back goes from a section.
func settingsSectionParent(id string) string {
	switch id {
	case settingsSectionDiagnostics:
		return settingsSectionAbout
	case settingsSectionCatalogSources:
		return settingsSectionUpdates
	}
	return settingsSectionList
}

// settingsSectionRowPrefix starts the ID of a row that opens a section.
const settingsSectionRowPrefix = "section-"

const (
	settingsTargetFieldName = iota
	settingsTargetFieldAddress
	settingsTargetFieldEnabled
	settingsTargetFieldAgent
	settingsTargetFieldCount
)

var settingsTargetFieldIDs = [settingsTargetFieldCount]string{"name", "address", "enabled", "agent"}

type settingsOSKKind int

const (
	settingsOSKNone settingsOSKKind = iota
	settingsOSKLibraryPath
	settingsOSKFamilyFolder
	settingsOSKTargetName
	settingsOSKKitName
	settingsOSKTargetAddress
	settingsOSKTargetAgent
	settingsOSKDevelopmentPath
	settingsOSKFirmwarePath
	settingsOSKTapePath
	settingsOSKCorePath
	settingsOSKCoreTitle
	settingsOSKShelfName
	settingsOSKDriveField
	settingsOSKCatalogSourceLabel
	settingsOSKCatalogSourceURL
	settingsOSKNetAddress
	settingsOSKNetGateway
	settingsOSKNetDNS
	settingsOSKCatalogSourceKey
)

type settingsTargetDraft struct {
	OriginalName    string
	Name            string
	Address         string
	Enabled         bool
	AgentConfigured bool
	AgentDirty      bool
	AgentClear      bool
	AgentDraft      string
}

const (
	minSettingsIdleSeconds = 1       // host library settings allow 1s (ui_shell min, config defaults only <=0)
	maxSettingsIdleSeconds = 2147483 // host MaxAttractIdleSeconds
	settingsIdleStep       = 15
)

var settingsKnownRegions = []string{"usa", "world", "europe", "japan"}

// SettingsRow is one Control Panel tile or preference sheet line.
type SettingsRow struct {
	ID            string
	Label         string
	Value         string
	Badge         string
	Description   string
	Icon          string
	Group         int
	Overridable   bool
	OverrideCount int
	IsCustom      bool
	InheritedFrom string
	Alert         bool
	Disabled      bool
}

// SettingsSnapshot is the settings view shown by the renderer.
type SettingsSnapshot struct {
	Open bool
	// Section is "" on the Control Panel icon grid, else the open section ID.
	Section string
	// Title is "Settings" on the Control Panel root, else the section's name.
	Title               string
	LiveCore            bool
	LiveCoreGameID      string // Current cartridge confirmed by the kit, which can differ from the launch.
	Index               int
	Rows                []SettingsRow
	Loading             bool
	Busy                bool
	Status              string
	Hint                string
	LibraryCount        int
	TargetCount         int
	SystemCount         int
	ScopeKind           SettingsScopeKind
	ScopeLabel          string
	ScopeSystem         string
	ScopeGame           string
	OverrideCount       int
	KitName             string
	SafeAreaPct         float64
	Surround            bool
	DisplayModesEnabled bool
	DisplayRefresh      string
	CpuHdmiCRT          string
	CpuHdmiScale        string
	CpuHdmiMode         string
}

func (a *App) SettingsOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settingsOpen
}

func (a *App) ConfigureAttract(disabled, forced bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attractForcedOff = forced
	a.attractDisabled = disabled || forced
	if forced {
		prefs, err := a.readPreferencesLocked()
		if err != nil {
			a.attractPrefEnabled = true
		} else {
			a.attractPrefEnabled = prefsAttractEnabled(prefs)
		}
	} else {
		a.attractPrefEnabled = !disabled
	}
	if a.attractDisabled {
		a.hideAttractLocked()
	}
}

// settingsBlockedLocked is the silent refuse used by the settings key.
// A room action entry uses the same conditions but must say so.
func (a *App) settingsBlockedLocked() bool {
	return a.gpuParked || a.session.State == "active" || a.session.State == "launching" || a.stopPhase == "stopping" || a.developmentLoadingLocked()
}

func (a *App) canOpenLiveCoreSettingsLocked() bool {
	return a.settingsCoreOptionsAvailableLocked() && !a.gpuParked && !a.sessionDisplayBusy &&
		!a.sessionDisplayUncertain && !a.mediaControlsDirect && !a.retryStopLock &&
		a.stopPhase != "stopping" && !a.developmentLoadingLocked()
}

func (a *App) openSettingsLocked() {
	if a.settingsBlockedLocked() {
		// During play only the running port's own menu is available.
		// Never unpark the GPU or open kit-wide settings over a game.
		if a.canOpenLiveCoreSettingsLocked() {
			a.settingsOpen = true
			a.openSettingsSectionLocked(settingsSectionCoreOptions)
		}
		return
	}
	hasGameOptions := a.refreshCoreProfilesLocked()
	a.refreshCoreUsesLocked()
	a.machineSettings.wanted = ""
	if a.machineSettingsAvailableLocked() {
		if d := a.detailPlayLocked(); d.GameID != "" {
			if _, ok := a.machineSchemaLocked(d.CoreID); ok {
				a.machineSettings.wanted, hasGameOptions = d.GameID, true
			}
		}
	}
	a.closeDetailLocked()
	a.settingsOpen = true
	a.settingsScopeChanged = false
	a.settingsFoldersFromRoom = false
	a.settingsFoldersChanged = false
	a.settingsPendingResumeSeq = 0
	a.settingsPendingScanResume = false
	a.settingsSection = settingsSectionList
	a.settingsIndex = 0
	a.settingsConfirm = ""
	a.settingsStatus = ""
	a.refreshSettingsWiredLocked()
	a.settingsBusy = false
	a.settingsLoading = true
	a.settingsHydrated = false
	a.settingsRegionIndex = 0
	a.closeSettingsOSKLocked()
	a.settingsGen++
	// In Game info, Settings goes straight to the selected release.
	// Back still exposes the rest of the Control Panel.
	if hasGameOptions && a.room != nil && a.room.ID() == gameInfoRoomID {
		a.openSettingsSectionLocked(settingsSectionCoreOptions)
	}
	a.fetchSettingsFirmwareLocked()
	if a.catalogSvc != nil && !a.updatesLoading {
		a.refreshSettingsUpdatesLocked(false)
	}
	if !a.settingsHostRowsLocked() {
		// The kit launcher listener serves no library settings (hostapi
		// launcherOperation), so Settings leaves the host rows out.
		a.settingsLoading = false
		return
	}
	gen := a.settingsGen
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.fetchLibrarySettings(ctx, gen)
}

func (a *App) closeSettingsLocked() {
	if !a.settingsOpen {
		return
	}
	refreshHome := a.settingsScopeChanged
	wasBusy := a.settingsBusy
	resumeRoom := (a.settingsFoldersFromRoom || a.settingsFoldersChanged) && a.room != nil && !refreshHome
	a.settingsScopeChanged = false
	a.settingsFoldersFromRoom = false
	a.settingsFoldersChanged = false
	a.settingsOpen = false
	a.closeControllersLocked()
	// A firmware card still loading for Settings › Firmware is dropped.
	if a.firmwareCard.Loading {
		a.closeFirmwareCardLocked()
	}
	a.settingsBusy = false
	a.settingsLoading = false
	a.settingsStatus = ""
	a.clearCatalogSourceDraftLocked()
	a.closeSettingsOSKLocked()
	a.settingsGen++
	a.discardSettingsDraftsLocked()
	if refreshHome && !a.sessionStopOfferedLocked() && a.launch.Phase != "launching" {
		a.closeAllRoomsLocked()
		a.goHomeNowLocked()
		return
	}
	if resumeRoom && a.room != nil {
		switch {
		case wasBusy:
			a.settingsPendingResumeSeq = a.settingsPatchSeq
		case a.settingsScanInFlight:
			a.settingsPendingScanResume = true
		default:
			a.settingsPendingResumeSeq = 0
			a.settingsPendingScanResume = false
			a.room.Resume()
		}
	}
}

func (a *App) discardSettingsDraftsLocked() {
	a.settingsLibrariesDirty = false
	a.settingsTargetsDirty = false
	a.closeSettingsOSKLocked()
	if !a.settingsHydrated {
		a.settingsDraftIdle = 0
		a.settingsDraftRegions = nil
		a.settingsDraftTarget = ""
		a.settingsDraftLibraries = nil
		a.settingsDraftTargets = nil
		return
	}
	a.settingsDraftIdle = a.hostSettings.AttractIdleSeconds
	a.settingsDraftRegions = append([]string(nil), a.hostSettings.PreferredRegions...)
	a.settingsDraftTarget = a.hostSettings.SelectedTarget
	a.settingsDraftLibraries = cloneLibraryRoots(a.hostSettings.Libraries)
	a.settingsDraftTargets = cloneSettingsTargetsFromHost(a.hostSettings.Targets)
}

func (a *App) revertSettingsPatchDraftsLocked(patch hostclient.LibrarySettingsPatch) {
	if !a.settingsHydrated {
		return
	}
	if patch.AttractIdleSeconds != nil {
		idle := a.hostSettings.AttractIdleSeconds
		if idle <= 0 {
			idle = defaultAttractIdleSeconds
		}
		a.settingsDraftIdle = idle
	}
	if patch.PreferredRegions != nil {
		a.settingsDraftRegions = append([]string(nil), a.hostSettings.PreferredRegions...)
	}
	if patch.SelectedTarget != nil {
		a.settingsDraftTarget = a.hostSettings.SelectedTarget
	}
	if patch.Targets != nil {
		a.settingsTargetsDirty = false
		a.settingsDraftTargets = cloneSettingsTargetsFromHost(a.hostSettings.Targets)
		if a.settingsOSKKind == settingsOSKTargetName || a.settingsOSKKind == settingsOSKTargetAddress || a.settingsOSKKind == settingsOSKTargetAgent {
			a.closeSettingsOSKLocked()
		}
	}
	if patch.Libraries != nil {
		a.settingsLibrariesDirty = false
		a.settingsDraftLibraries = cloneLibraryRoots(a.hostSettings.Libraries)
		if a.settingsOSKKind == settingsOSKLibraryPath || a.settingsOSKKind == settingsOSKFamilyFolder {
			a.closeSettingsOSKLocked()
		}
	}
}

func (a *App) handleSettingsLocked(cmd Command) {
	if !a.settingsOpen {
		return
	}
	if a.controllers.open {
		a.handleControllersLocked(cmd)
		return
	}
	switch cmd {
	case CmdSettings:
		a.closeSettingsLocked()
		return
	case CmdBack:
		a.settingsBackLocked()
		return
	case CmdFilterPrev:
		if a.settingsSection == settingsSectionList || settingsSectionOverridable(a.settingsSection) {
			a.settingsConfirm = ""
			a.cycleSettingsScopeLocked(-1)
			return
		}
	case CmdFilterNext:
		if a.settingsSection == settingsSectionList || settingsSectionOverridable(a.settingsSection) {
			a.settingsConfirm = ""
			a.cycleSettingsScopeLocked(1)
			return
		}
	}
	rows := a.settingsRowsLocked()
	if len(rows) == 0 {
		return
	}
	if a.settingsSection == settingsSectionList {
		switch cmd {
		case CmdLeft, CmdTabPrev:
			a.settingsConfirm = ""
			a.settingsIndex = (a.settingsIndex - 1 + len(rows)) % len(rows)
			return
		case CmdRight, CmdTab:
			a.settingsConfirm = ""
			a.settingsIndex = (a.settingsIndex + 1) % len(rows)
			return
		case CmdDown:
			a.settingsConfirm = ""
			a.settingsIndex = stepSettingsGridVertical(rows, a.settingsIndex, 1)
			return
		case CmdUp:
			a.settingsConfirm = ""
			a.settingsIndex = stepSettingsGridVertical(rows, a.settingsIndex, -1)
			return
		case CmdDetails:
			a.openSettingsSectionLocked(settingsSectionOverrides)
			return
		}
	} else {
		switch cmd {
		case CmdUp, CmdTabPrev:
			a.settingsConfirm = ""
			a.settingsIndex = (a.settingsIndex - 1 + len(rows)) % len(rows)
			return
		case CmdDown, CmdTab:
			a.settingsConfirm = ""
			a.settingsIndex = (a.settingsIndex + 1) % len(rows)
			return
		}
	}
	a.clampSettingsIndexLocked()
	id := rows[a.settingsIndex].ID
	if a.settingsBusy && settingsRowWaitsOnHost(id) {
		return
	}
	if a.settingsSection == settingsSectionCoreOptions {
		if a.coreProfiles.provider != nil {
			a.handleCoreProfilesLocked(cmd, id)
		} else if a.machineSettingsAvailableLocked() {
			a.handleMachineSettingsLocked(cmd, id)
		} else {
			a.handleLiveCoreOptionsLocked(cmd, id)
		}
		return
	}
	if cmd == CmdSortCycle && settingsSectionOverridable(a.settingsSection) && a.settingsScopeKind != SettingsScopeDefault {
		if a.resetSettingsFieldOverrideLocked(id) {
			return
		}
	}
	a.handleSettingsRowLocked(cmd, id)
}

// stepSettingsGridVertical moves vertically between the two Control Panel icon
// groups (Hardware & Picture on row 0, Library & System on row 1) while
// wrapping column-by-column so repeated Down/Up traverses every tile.
func stepSettingsGridVertical(rows []SettingsRow, idx, delta int) int {
	n := len(rows)
	if n <= 1 {
		return 0
	}
	var g0, g1 []int
	for i, r := range rows {
		if r.Group == 0 {
			g0 = append(g0, i)
		} else {
			g1 = append(g1, i)
		}
	}
	if len(g0) == 0 || len(g1) == 0 {
		return (idx + delta + n) % n
	}
	// Build a 2-row visual grid (up to maxCols columns); wrap column-major so
	// Up/Down jumps between rows AND repeated Down visits every tile.
	cols := len(g0)
	if len(g1) > cols {
		cols = len(g1)
	}
	// Find current (row, col)
	row, col := 0, 0
	for c, i := range g0 {
		if i == idx {
			row, col = 0, c
			break
		}
	}
	for c, i := range g1 {
		if i == idx {
			row, col = 1, c
			break
		}
	}
	// Flatten in column-major order across the two rows.
	order := make([]int, 0, n)
	for c := 0; c < cols; c++ {
		if c < len(g0) {
			order = append(order, g0[c])
		}
		if c < len(g1) {
			order = append(order, g1[c])
		}
	}
	_ = row
	_ = col
	pos := 0
	for i, v := range order {
		if v == idx {
			pos = i
			break
		}
	}
	return order[(pos+delta+len(order))%len(order)]
}

// settingsRowWaitsOnHost reports whether a row is held while a host settings
// write is in flight.
func settingsRowWaitsOnHost(id string) bool {
	switch id {
	case "idle", "regions", "target", "prepare-target", "add-target", "save-targets",
		"add-library", "save-libraries", "rescan-folders", "development-rbf", "systems", "release-kit", "local-shell":
		return true
	}
	if _, ok := parseSettingsFamilyFolderRowID(id); ok {
		return true
	}
	if _, _, ok := parseSettingsTargetRowID(id); ok {
		return true
	}
	_, ok := parseSettingsLibraryRowID(id)
	return ok
}

// openSettingsSectionLocked shows a section's rows from the top.
func (a *App) openSettingsSectionLocked(id string) {
	// Controllers is a page of its own, not a list of rows.
	if id == settingsSectionControllers {
		a.openControllersLocked()
		return
	}
	if _, ok := settingsSectionTitles[id]; !ok {
		return
	}
	a.settingsStatus = ""
	if id == settingsSectionCoreOptions && a.coreProfiles.provider != nil {
		if len(a.coreProfiles.cores) == 0 {
			return
		}
		if err := a.loadCoreProfilesLocked(); err != nil {
			a.settingsStatus = "Cannot read core settings · " + err.Error()
			return
		}
	} else if a.settingsScopeKind != SettingsScopeDefault && id != settingsSectionOverrides && id != settingsSectionCoreOptions && !settingsSectionOverridable(id) {
		a.settingsScopeKind = SettingsScopeDefault
		a.settingsStatus = settingsSectionTitles[id] + " applies to all systems — switched to All Systems"
	}
	a.settingsSection = id
	a.settingsIndex = 0
	a.settingsConfirm = ""
	if id == settingsSectionFolders && a.settingsHostRowsLocked() {
		a.fetchSettingsFoldersExtrasLocked()
	}
	if id == settingsSectionNetwork {
		a.refreshSettingsWiredLocked()
		a.network.editing = false
		a.refreshKitNetworkLocked()
	}
	if id == settingsSectionUpdates && !a.updatesLoading {
		a.refreshSettingsUpdatesLocked(false)
	}
	if id == settingsSectionCoreOptions && a.machineSettingsAvailableLocked() {
		a.openMachineSettingsLocked()
	} else if id == settingsSectionCoreOptions && a.coreProfiles.provider == nil {
		a.refreshCoreOptionsLocked()
	}
	if id == settingsSectionStorage {
		a.refreshSettingsStorageLocked()
	}
}

// settingsBackLocked goes up one level, focusing the section it left, and
// closes Settings from the section list.
func (a *App) settingsBackLocked() {
	if a.settingsSection == settingsSectionList || a.settingsSection == settingsSectionCoreOptions && a.session.State == "active" {
		a.closeSettingsLocked()
		return
	}
	if a.settingsSection == settingsSectionFolders && a.settingsFoldersFromRoom {
		a.closeSettingsLocked()
		return
	}
	left := a.settingsSection
	a.settingsSection = settingsSectionParent(left)
	a.settingsConfirm = ""
	a.settingsStatus = ""
	a.settingsIndex = 0
	a.focusSettingsRowLocked(settingsSectionRowPrefix + left)
}

func (a *App) focusedSettingsRowIDLocked() string {
	rows := a.settingsRowsLocked()
	if a.settingsIndex < 0 || a.settingsIndex >= len(rows) {
		return ""
	}
	return rows[a.settingsIndex].ID
}

// focusSettingsRowLocked moves focus to a row of the open section.
func (a *App) focusSettingsRowLocked(id string) {
	for i, row := range a.settingsRowsLocked() {
		if row.ID == id {
			a.settingsIndex = i
			return
		}
	}
}
