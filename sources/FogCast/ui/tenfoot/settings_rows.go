package tenfoot

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func (a *App) settingsSnapshotLocked() SettingsSnapshot {
	if !a.settingsOpen {
		return SettingsSnapshot{}
	}
	rows := a.settingsRowsLocked()
	if a.settingsIndex < 0 {
		a.settingsIndex = 0
	}
	if n := len(rows); n > 0 && a.settingsIndex >= n {
		a.settingsIndex = n - 1
	}
	hint := a.settingsHintLocked()
	if store, ok := a.preferenceStore.(PreferenceStatus); ok {
		state := store.PreferenceSaveState()
		if state.Failed {
			hint = "Settings not saved · " + hint
		} else if state.Pending {
			hint = "Settings waiting to save · " + hint
		}
	}
	if a.settingsSection == settingsSectionBluetooth && a.bluetooth != nil {
		st := a.bluetoothStatusLocked()
		if st.BondsSaveFailed {
			hint = "Bluetooth bonds not saved · " + hint
		} else if st.BondsPending {
			hint = "Bluetooth bonds waiting to save · " + hint
		}
	}
	eff := a.currentScopeEffectiveSettingsLocked()
	kitName := strings.TrimSpace(a.kitName)
	if kitName == "" {
		kitName = strings.TrimSpace(a.kitDefaultNameLocked())
	}
	return SettingsSnapshot{
		Open:                true,
		Section:             a.settingsSection,
		Title:               a.settingsTitleLocked(),
		LiveCore:            a.settingsSection == settingsSectionCoreOptions && a.coreProfiles.provider == nil && !a.machineSettingsAvailableLocked(),
		LiveCoreGameID:      a.coreOptions.gameID,
		Index:               a.settingsIndex,
		ScopeFocus:          a.settingsScopeFocus,
		Places:              a.topBarPlacesLocked(),
		Rows:                rows,
		Loading:             a.settingsLoading,
		Busy:                a.settingsBusy,
		Status:              a.settingsStatus,
		Hint:                hint,
		LibraryCount:        len(a.settingsDraftLibraries),
		TargetCount:         len(a.settingsDraftTargets),
		SystemCount:         len(a.hostSettings.Systems),
		ScopeKind:           a.settingsScopeKind,
		ScopeLabel:          a.settingsScopeLabelLocked(),
		ScopeSystem:         a.settingsScopeSystem,
		ScopeGame:           a.settingsScopeGame,
		OverrideCount:       a.settingsOverrides.ScopeCount(),
		KitName:             kitName,
		SafeAreaPct:         a.safeAreaPct,
		Surround:            eff.Surround,
		DisplayModesEnabled: a.displayModesEnabled,
		DisplayRefresh:      a.outputDisplayRefreshLocked(eff.DisplayRefresh),
		CpuHdmiCRT:          eff.CpuHdmiCRT,
		CpuHdmiScale:        eff.CpuHdmiScale,
		CpuHdmiMode:         eff.CpuHdmiMode,
	}
}

func (a *App) settingsTitleLocked() string {
	if title := settingsSectionTitles[a.settingsSection]; title != "" {
		return title
	}
	return "Settings"
}

func (a *App) settingsRowsLocked() []SettingsRow {
	switch a.settingsSection {
	case settingsSectionFolders:
		return a.settingsFolderRowsLocked()
	case settingsSectionFirmware:
		return a.settingsFirmwareRowsLocked()
	case settingsSectionDisplay:
		return a.settingsDisplayRowsLocked()
	case settingsSectionEffects:
		return a.settingsEffectsRowsLocked()
	case settingsSectionCoreOptions:
		if a.coreProfiles.provider != nil {
			return a.coreProfiles.rows()
		}
		if a.machineSettingsAvailableLocked() {
			return a.machineSettingsRowsLocked()
		}
		return a.settingsCoreOptionsRowsLocked()
	case settingsSectionBluetooth:
		return a.settingsBluetoothRowsLocked()
	case settingsSectionNetwork:
		return a.settingsNetworkRowsLocked()
	case settingsSectionUpdates:
		return a.settingsUpdatesRowsLocked()
	case settingsSectionCatalogSources:
		return a.settingsCatalogSourcesRowsLocked()
	case settingsSectionStorage:
		return a.settingsStorageRowsLocked()
	case settingsSectionAbout:
		return a.settingsAboutRowsLocked()
	case settingsSectionPower:
		return a.settingsPowerRowsLocked()
	case settingsSectionDiagnostics:
		return a.settingsDiagnosticRowsLocked()
	case settingsSectionBrowse:
		return a.settingsBrowseRowsLocked()
	case settingsSectionOverrides:
		return a.settingsOverrideRowsLocked()
	}
	return a.settingsSectionListRowsLocked()
}

// settingsSectionsLocked lists the Control Panel sections in two groups:
// Hardware & Picture (row 0) followed by Library & System (row 1).
func (a *App) settingsSectionsLocked() []string {
	ids := []string{settingsSectionDisplay}
	if a.settingsPictureEffectsLocked() {
		ids = append(ids, settingsSectionEffects)
	}
	if len(a.coreProfiles.cores) != 0 || a.settingsCoreOptionsAvailableLocked() || a.machineSettingsAvailableLocked() {
		ids = append(ids, settingsSectionCoreOptions)
	}
	if len(a.pads) > 0 {
		ids = append(ids, settingsSectionControllers)
	}
	if a.bluetooth != nil {
		ids = append(ids, settingsSectionBluetooth)
	}
	ids = append(ids, settingsSectionFolders, settingsSectionFirmware)
	if a.settingsStorageAvailableLocked() {
		ids = append(ids, settingsSectionStorage)
	}
	if len(a.settingsNetworkRowsLocked()) > 0 {
		ids = append(ids, settingsSectionNetwork)
	}
	ids = append(ids, settingsSectionUpdates, settingsSectionAbout)
	if a.allCores {
		ids = append(ids, settingsSectionBrowse)
	}
	if a.settingsPowerAvailableLocked() {
		ids = append(ids, settingsSectionPower)
	}
	return ids
}

func (a *App) settingsSectionListRowsLocked() []SettingsRow {
	ids := a.settingsSectionsLocked()
	rows := make([]SettingsRow, 0, len(ids))
	for _, id := range ids {
		var summary, badge string
		var alert bool
		if id == settingsSectionFirmware {
			summary, badge, alert = a.settingsFirmwareSummaryLocked()
		} else {
			summary = a.settingsSectionSummaryLocked(id)
			badge = settingsSectionShortBadge(id, summary)
		}
		ovCount := a.settingsSectionOverrideCountLocked(id)
		rows = append(rows, SettingsRow{
			ID:            settingsSectionRowPrefix + id,
			Label:         settingsSectionTitles[id],
			Value:         summary,
			Badge:         badge,
			Description:   settingsSectionDescription(id),
			Icon:          settingsSectionIconID(id),
			Group:         settingsSectionGroup(id),
			Overridable:   id == settingsSectionCoreOptions || settingsSectionOverridable(id),
			OverrideCount: ovCount,
			IsCustom:      a.settingsScopeKind != SettingsScopeDefault && ovCount > 0,
			Alert:         alert,
		})
	}
	return rows
}

func (a *App) settingsSectionSummaryLocked(id string) string {
	switch id {
	case settingsSectionFolders:
		if n := len(a.settingsDraftLibraries); n > 0 {
			return pluralCount(n, "folder", "folders") + "  ·  Add games"
		}
		return "Add games"
	case settingsSectionDisplay:
		return settingsSafeAreaValue(a.safeAreaPct) + " safe area"
	case settingsSectionEffects:
		eff := a.currentScopeEffectiveSettingsLocked()
		return fmt.Sprintf("%s  ·  %s  ·  %s", cpuHdmiCRTLabel(eff.CpuHdmiCRT), cpuHdmiScaleLabel(eff.CpuHdmiScale), cpuHdmiModeLabel(eff.CpuHdmiMode))
	case settingsSectionCoreOptions:
		if a.coreProfiles.provider != nil || a.machineSettingsAvailableLocked() {
			return "Next launch"
		}
		return "This game's core"
	case settingsSectionControllers:
		ids := a.padIDsLocked()
		if len(ids) == 1 {
			pad := a.pads[ids[0]]
			if pad.Tested {
				return pad.Name + "  ·  Tested"
			}
			return pad.Name
		}
		return fmt.Sprintf("%d pads", len(ids))
	case settingsSectionBluetooth:
		return a.settingsBluetoothSummaryLocked()
	case settingsSectionNetwork:
		if a.kitDisplay {
			return "Wired  ·  " + a.settingsWired
		}
		if !a.settingsHydrated {
			return "—"
		}
		if n := len(a.settingsDraftTargets); n != 1 {
			return fmt.Sprintf("%d FES machines", n)
		}
		return "1 FES machine"
	case settingsSectionUpdates:
		return a.settingsUpdatesSectionSummaryLocked()
	case settingsSectionStorage:
		return "Card space, unused media"
	case settingsSectionAbout:
		return "Name, setup, reset"
	case settingsSectionBrowse:
		return "Layout, Home, attract, regions"
	case settingsSectionPower:
		return "Restart, shut down"
	}
	return ""
}

// settingsHostRowsLocked reports whether this launcher edits the host's
// library settings. A paired kit's listener serves none, so those rows would
// do nothing there and are left out.
func (a *App) settingsHostRowsLocked() bool {
	return a.client == nil || !a.client.paired
}

func (a *App) settingsDisplayRowsLocked() []SettingsRow {
	eff := a.currentScopeEffectiveSettingsLocked()
	motion := "Off"
	if a.reducedMotion {
		motion = "On"
	}
	menuSounds := "Off"
	if a.menuSounds {
		menuSounds = "On"
	}
	surround := "Off"
	if eff.Surround {
		surround = "On"
	}
	pcMidi := "Off"
	if a.pcMidiSynth {
		pcMidi = "On"
	}
	uses := a.settingsCoreUsesLocked()
	surrCustom, surrFrom := a.fieldOverrideMetaLocked("surround")
	var rows []SettingsRow
	if a.displayModesEnabled {
		hzCustom, hzFrom := a.fieldOverrideMetaLocked("refresh-rate")
		rows = append(rows,
			SettingsRow{ID: "refresh-rate", Label: "Refresh rate", Value: a.settingsDisplayRefreshValueLocked(eff.DisplayRefresh), Description: settingsRowDescription("refresh-rate"), Overridable: true, IsCustom: hzCustom, InheritedFrom: hzFrom},
		)
	}
	rows = append(rows,
		SettingsRow{ID: "safe-area", Label: "Safe area", Value: settingsSafeAreaValue(a.safeAreaPct), Description: settingsRowDescription("safe-area")},
		SettingsRow{ID: "theme", Label: "Theme", Value: a.settingsThemeValueLocked(), Description: settingsRowDescription("theme")},
		SettingsRow{ID: "reduced-motion", Label: "Reduced motion", Value: motion, Description: settingsRowDescription("reduced-motion")},
		SettingsRow{ID: "menu-sounds", Label: "Menu sounds", Value: menuSounds, Description: settingsRowDescription("menu-sounds")},
		SettingsRow{ID: "surround", Label: "TV surround · HDMI", Value: surround, Description: settingsRowDescription("surround"), Overridable: true, IsCustom: surrCustom, InheritedFrom: surrFrom},
	)
	if uses.midi {
		rows = append(rows, SettingsRow{ID: "pc-midi-synth", Label: "PC MIDI synth", Value: pcMidi, Description: settingsRowDescription("pc-midi-synth")})
	}
	if uses.videoParts && a.settingsHostRowsLocked() {
		rows = append(rows, SettingsRow{ID: "video-profile", Label: "Video preference · next launch", Value: a.settingsVideoValueLocked(), Description: settingsRowDescription("video-profile")})
	}
	return rows
}

func (a *App) settingsEffectsRowsLocked() []SettingsRow {
	eff := a.currentScopeEffectiveSettingsLocked()
	crtCustom, crtFrom := a.fieldOverrideMetaLocked("cpu-hdmi-crt")
	scaleCustom, scaleFrom := a.fieldOverrideMetaLocked("cpu-hdmi-scale")
	modeCustom, modeFrom := a.fieldOverrideMetaLocked("cpu-hdmi-mode")
	return []SettingsRow{
		{ID: "cpu-hdmi-crt", Label: "Picture filter", Value: cpuHdmiCRTLabel(eff.CpuHdmiCRT), Description: settingsRowDescription("cpu-hdmi-crt"), Overridable: true, IsCustom: crtCustom, InheritedFrom: crtFrom},
		{ID: "cpu-hdmi-scale", Label: "Scaling", Value: cpuHdmiScaleLabel(eff.CpuHdmiScale), Description: settingsRowDescription("cpu-hdmi-scale"), Overridable: true, IsCustom: scaleCustom, InheritedFrom: scaleFrom},
		{ID: "cpu-hdmi-mode", Label: "Latency", Value: cpuHdmiModeLabel(eff.CpuHdmiMode), Description: settingsRowDescription("cpu-hdmi-mode"), Overridable: true, IsCustom: modeCustom, InheritedFrom: modeFrom},
	}
}

// settingsCoreUsesLocked is what the installed cores use, for the rows that
// only some cores need. Where this launcher lists no installed cores, or
// before the first list, every such row shows.
func (a *App) settingsCoreUsesLocked() localCoreUses {
	if a.localCores == nil || !a.localInstallKnown {
		return localCoreUses{videoParts: true, cpuPicture: true, midi: true}
	}
	return a.localUses
}

// settingsPictureEffectsLocked shows Picture effects while an installed core,
// or the one running, draws its picture through the CPU.
func (a *App) settingsPictureEffectsLocked() bool {
	return a.settingsCoreUsesLocked().cpuPicture || hostclient.CpuHdmiCapable(a.session.CorePackage)
}

// settingsDevToolsLocked shows developer tools (Diagnostics, Catalog
// sources) on a kit only in developer mode. A kit without developer mode,
// and a computer driving a kit, show them.
func (a *App) settingsDevToolsLocked() bool {
	return !a.kitDisplay || !a.dev.supported || a.dev.state.Enabled
}

func settingsSafeAreaValue(pct float64) string {
	return strings.TrimSuffix(fmt.Sprintf("%.1f", pct*100), ".0") + "%"
}

// settingsNetworkRowsLocked is the kit's wired link on the kit, and the
// host's kit targets where this launcher edits them. The image has no Wi-Fi.
func (a *App) settingsNetworkRowsLocked() []SettingsRow {
	var rows []SettingsRow
	if a.kitDisplay {
		rows = append(rows, SettingsRow{ID: "wired", Label: "Wired", Value: a.settingsWired})
		rows = append(rows, a.settingsKitNetworkRowsLocked()...)
	}
	// Targets are for a computer that drives a kit; the kit is its own.
	if a.kitDisplay || !a.settingsHostRowsLocked() {
		return rows
	}
	target := "—"
	if a.settingsHydrated {
		if name := strings.TrimSpace(a.settingsDraftTarget); name != "" {
			target = name
		} else if names := a.settingsTargetNamesLocked(); len(names) > 0 {
			target = names[0]
		} else {
			target = "(none)"
		}
	}
	rows = append(rows,
		SettingsRow{ID: "target", Label: "Target", Value: target},
		SettingsRow{ID: "prepare-target", Label: "Prepare target", Value: a.padHintLocked("A generate identity")},
	)
	for i, draft := range a.settingsDraftTargets {
		name := strings.TrimSpace(draft.Name)
		if name == "" {
			name = "(new)"
		}
		label := name
		if strings.TrimSpace(draft.Name) != "" && strings.TrimSpace(draft.Name) == strings.TrimSpace(a.settingsDraftTarget) {
			label = "*" + name
		}
		address := strings.TrimSpace(draft.Address)
		if address == "" {
			address = "(empty)"
		}
		enabled := "Off"
		if draft.Enabled {
			enabled = "On"
		}
		rows = append(rows,
			SettingsRow{ID: settingsTargetRowID(i, settingsTargetFieldName), Label: label + " · name", Value: name},
			SettingsRow{ID: settingsTargetRowID(i, settingsTargetFieldAddress), Label: label + " · address", Value: address},
			SettingsRow{ID: settingsTargetRowID(i, settingsTargetFieldEnabled), Label: label + " · enabled", Value: enabled},
			SettingsRow{ID: settingsTargetRowID(i, settingsTargetFieldAgent), Label: label + " · agent", Value: settingsAgentValue(draft)},
		)
	}
	saveTargets := "saved"
	if a.settingsTargetsDirty {
		saveTargets = a.padHintLocked("A save")
	}
	return append(rows,
		SettingsRow{ID: "add-target", Label: "Add target", Value: a.padHintLocked("A add")},
		SettingsRow{ID: "save-targets", Label: "Save targets", Value: saveTargets},
	)
}

// kitOSName names the system a kit's menu was built for, as a player knows it.
func kitOSName(goos string) string {
	if goos == "tamago" {
		return "FesOS"
	}
	return "Linux"
}

func (a *App) settingsAboutRowsLocked() []SettingsRow {
	// Versions are in Updates.
	var rows []SettingsRow
	if a.kitDisplay {
		value := a.kitName
		if value == "" {
			value = "Not named"
			if fallback := a.kitDefaultNameLocked(); fallback != "" {
				value = fallback + " (default)"
			}
		}
		rows = append(rows,
			SettingsRow{ID: "kit-name", Label: "FES name", Value: value},
			SettingsRow{ID: "kit-os", Label: "Operating system", Value: kitOSName(runtime.GOOS),
				Description: "The system running now. Some DE25 cards hold both Linux and FesOS."},
		)
		if a.dev.supported {
			value := "Off"
			if a.dev.state.Enabled {
				value = "On  ·  tests may use this kit"
				if a.dev.state.Hold {
					value = "On  ·  held for you"
				}
			}
			rows = append(rows, SettingsRow{ID: devModeRow, Label: "Developer mode", Value: value})
		}
	}
	if a.kitID != "" {
		rows = append(rows, SettingsRow{ID: "kit-id", Label: "FES ID", Value: a.kitID})
	}
	reset := "Erases settings, not your files"
	if a.settingsConfirm == "factory-reset" {
		reset = a.padHintLocked("A again to erase")
	}
	rows = append(rows, SettingsRow{ID: "setup-again", Label: "Run setup again", Value: "Start again from Controls"})
	if a.settingsDevToolsLocked() {
		rows = append(rows, SettingsRow{ID: settingsSectionRowPrefix + settingsSectionDiagnostics, Label: "Diagnostics", Value: "Diagnostic RBF, release kit, all cores"})
	}
	return append(rows, SettingsRow{ID: "factory-reset", Label: "Factory reset", Value: reset})
}

func (a *App) settingsDiagnosticRowsLocked() []SettingsRow {
	allCores := "Off"
	if a.allCores {
		allCores = "On"
	}
	devValue := a.padHintLocked("A type path · not a game")
	if path := strings.TrimSpace(a.developmentRBFPath); path != "" {
		devValue = path
	}
	release := "free"
	if a.retainedIdleLease || a.stopResponseLost {
		release = a.padHintLocked("A release")
	}
	rows := []SettingsRow{
		{ID: "all-cores", Label: "Show all cores · not in this release", Value: allCores},
		{ID: "development-rbf", Label: "DIAGNOSTIC RBF", Value: devValue},
		{ID: "release-kit", Label: "Release kit", Value: release},
	}
	if a.localShell != nil {
		rows = append(rows, SettingsRow{ID: "local-shell", Label: "FesOS Workbench", Value: a.padHintLocked("A open")})
	}
	return rows
}

func (a *App) settingsBrowseRowsLocked() []SettingsRow {
	attract := "On"
	switch {
	case a.attractForcedOff && a.attractPrefEnabled:
		attract = "Off (flag)"
	case !a.attractPrefEnabled || a.attractDisabled:
		attract = "Off"
	}
	idle := "—"
	regions := "—"
	if a.settingsHydrated {
		idle = fmt.Sprintf("%ds", a.settingsDraftIdle)
		regions = formatSettingsRegions(a.settingsDraftRegions, a.settingsRegionIndex)
	}
	rows := []SettingsRow{
		{ID: "attract", Label: "Attract", Value: attract},
	}
	if a.settingsHostRowsLocked() {
		rows = append(rows,
			SettingsRow{ID: "idle", Label: "Idle", Value: idle},
			SettingsRow{ID: "regions", Label: "Regions", Value: regions},
		)
	}
	return rows
}

func (a *App) settingsUpdatesRowsLocked() []SettingsRow {
	var rows []SettingsRow
	if a.catalogSvc != nil {
		rows = append(rows, SettingsRow{ID: "update-all", Label: "Update all compatible", Value: a.settingsUpdateAllValueLocked(),
			Description: a.settingsUpdateAllDescriptionLocked()})
	}
	rows = append(rows, SettingsRow{ID: "get-more", Label: "Get More", Value: "Browse cores, rooms and themes"})
	if !a.kitHost {
		// The page lists a PC host's published cores, which an FES has none
		// of: its cores come from Get More.
		rows = append(rows, SettingsRow{ID: "systems", Label: "Installed cores", Value: a.settingsUpdatesSystemsValueLocked()})
	}
	rows = append(rows,
		SettingsRow{ID: "update-channel", Label: "Update channel", Value: a.settingsUpdateChannelValueLocked()},
	)
	if src, ok := a.findCatalogSourceLocked(corecatalog.ExperimentalSourceID); ok {
		value := "Off"
		if src.Enabled {
			value = "On  ·  untested builds, in Get More"
		}
		rows = append(rows, SettingsRow{ID: "experimental-cores", Label: "Experimental cores", Value: value})
	}
	if a.kitSoftware != nil {
		rows = append(rows, SettingsRow{ID: "kit-software", Label: "FES software", Value: a.settingsKitSoftwareValueLocked(),
			Description: "The menu and everything that runs the cores. It normally updates by itself when FES is idle. Select this row to do it now. Cores update separately."})
	}
	if a.osImage != nil {
		rows = append(rows, SettingsRow{ID: "os-image", Label: "System image", Value: a.settingsOSImageValueLocked(),
			Description: "The Linux system underneath FES. It updates separately from FES software and cores, and restarts FES."})
	}
	if v := settingsVersionsValue(); v != "" {
		rows = append(rows, SettingsRow{ID: "update-versions", Label: "System & software", Value: v})
	}
	rows = append(rows,
		SettingsRow{ID: "rooms-installed", Label: "Rooms", Value: a.settingsUpdatesRoomsValueLocked()},
		SettingsRow{ID: "themes-installed", Label: "Themes", Value: a.settingsUpdatesThemesValueLocked()},
	)
	if a.catalogSourcesSvc != nil && a.settingsDevToolsLocked() {
		rows = append(rows, SettingsRow{
			ID:    settingsSectionRowPrefix + settingsSectionCatalogSources,
			Label: "Catalog sources",
			Value: a.settingsCatalogSourcesSummaryLocked(),
		})
	}
	return rows
}

func (a *App) settingsThemeBaseNameLocked() string {
	if label := strings.TrimSpace(a.theme.Name); label != "" {
		return label
	}
	if spec := strings.TrimSpace(a.themeSpec); spec != "" {
		return spec
	}
	return theme.NameDefault
}

func (a *App) settingsThemeValueLocked() string {
	base := a.settingsThemeBaseNameLocked()
	if a.themeRevertActive {
		secs := a.themeRevertRemainingSecondsLocked(a.clockNowLocked())
		return fmt.Sprintf("%s  ·  %s (%ds)", base, a.padHintLocked("A keep  B revert"), secs)
	}
	return base
}

func (a *App) settingsThemesSummaryLocked() string {
	count := 4 // built-in: default, paper, arcade, night
	count += len(a.listInstalledThemesLocked())
	return fmt.Sprintf("%s  ·  %d available", a.settingsThemeBaseNameLocked(), count)
}

func (a *App) settingsUpdateChannelValueLocked() string {
	switch normalizeUpdateChannel(a.updateChannel) {
	case "experimental":
		return "Experimental"
	case "nightly":
		return "Nightly"
	default:
		return "Stable"
	}
}

func normalizeUpdateChannel(ch string) string {
	switch strings.ToLower(strings.TrimSpace(ch)) {
	case "experimental", "nightly":
		return strings.ToLower(strings.TrimSpace(ch))
	default:
		return "stable"
	}
}

// settingsVersionsValue names the kit software bundle and base image the
// kit-software supervisor started tenfoot with. A host launcher has neither.
func settingsVersionsValue() string {
	var parts []string
	if id := shortSettingsID(os.Getenv("FES_SOFTWARE_BUNDLE_ID")); id != "" {
		parts = append(parts, "Software "+id)
	}
	if id := shortSettingsID(os.Getenv("FES_SOFTWARE_BASE_IDENTITY")); id != "" {
		parts = append(parts, "image "+id)
	}
	return strings.Join(parts, "  ·  ")
}

func shortSettingsID(id string) string {
	id = strings.TrimSpace(id)
	if i := strings.LastIndexAny(id, ":/"); i >= 0 {
		id = id[i+1:]
	}
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

func settingsTargetRowID(index, field int) string {
	return fmt.Sprintf("target-%d-%s", index, settingsTargetFieldIDs[field])
}

// parseSettingsTargetRowID reads a row ID from settingsTargetRowID.
func parseSettingsTargetRowID(id string) (index, field int, ok bool) {
	rest, ok := strings.CutPrefix(id, "target-")
	if !ok {
		return 0, 0, false
	}
	num, name, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, 0, false
	}
	index, err := strconv.Atoi(num)
	if err != nil {
		return 0, 0, false
	}
	field = slices.Index(settingsTargetFieldIDs[:], name)
	return index, field, field >= 0
}

func parseSettingsFirmwareRowID(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "firmware-")
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	return index, err == nil
}

func parseSettingsLibraryRowID(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "library-")
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	return index, err == nil
}
func (a *App) settingsVideoValueLocked() string {
	if !a.settingsHydrated {
		return "—"
	}
	switch a.hostSettings.VideoProfile {
	case "", "direct":
		return "Direct"
	case "scanlines":
		return "Scanlines"
	default:
		return "Unavailable"
	}
}

func formatSettingsRegions(selected []string, cursor int) string {
	enabled := map[string]bool{}
	for _, region := range selected {
		enabled[strings.ToLower(strings.TrimSpace(region))] = true
	}
	parts := make([]string, 0, len(settingsKnownRegions))
	for i, region := range settingsKnownRegions {
		label := region
		if enabled[region] {
			label += "*"
		}
		if i == cursor {
			label = "[" + label + "]"
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, "  ")
}

func (a *App) settingsHintLocked() string {
	if a.settingsOSKOpenLocked() {
		return ""
	}
	kind := a.affinity.current.Kind
	hint := a.settingsRowHintLocked(kind)
	if a.settingsSection != settingsSectionList {
		hint = settingsSectionTitles[a.settingsSection] + "  ·  " + hint
	}
	return hint
}

func (a *App) settingsRowHintLocked(kind InputKind) string {
	rows := a.settingsRowsLocked()
	leave := "back"
	if a.settingsSection == settingsSectionList {
		leave = "close"
	}
	if a.settingsIndex < 0 || a.settingsIndex >= len(rows) {
		return settingsDefaultHint(kind, leave)
	}
	id := rows[a.settingsIndex].ID
	if a.settingsSection == settingsSectionCoreOptions && a.machineSettingsAvailableLocked() {
		if id != coreOptionTitleRow && !strings.HasPrefix(id, coreOptionPrefix) {
			return backWord(kind) + " " + leave
		}
		extra := "Left/Right"
		if rows[a.settingsIndex].IsCustom {
			extra += "  " + westWord(kind) + " reset"
		}
		return settingsActionHint(kind, "change", extra, leave)
	}
	if a.settingsSection == settingsSectionCoreOptions {
		if a.coreProfiles.provider == nil && id != coreOptionScopeRow {
			if option, ok := a.settingsCoreOptionLocked(id); !ok || option.Disabled {
				return backWord(kind) + " " + leave
			}
		}
		extra := "Left/Right"
		if a.coreProfiles.provider != nil || a.coreOptions.gameID != "" {
			if kind == InputKeyboard || kind == InputMouse {
				extra += "  [ ] scope"
			} else {
				extra += "  LB/RB scope"
			}
		}
		if rows[a.settingsIndex].IsCustom {
			extra += "  " + westWord(kind) + " reset"
		}
		return settingsActionHint(kind, "change", extra, leave)
	}
	if strings.HasPrefix(id, settingsSectionRowPrefix) {
		base := settingsActionHint(kind, "open", topBarHint(kind), leave)
		if a.settingsScopeFocus {
			base = "Left/Right scope  Down settings  " + topBarHint(kind) + "  " + backWord(kind) + " " + leave
		}
		return formatScopeOverrideHint(base, a.settingsOverrides.ScopeCount(), false)
	}
	if strings.HasPrefix(id, "override-system-") || strings.HasPrefix(id, "override-game-") {
		return settingsRemoveHint(kind, "edit scope", "", leave)
	}
	if _, field, ok := parseSettingsTargetRowID(id); ok {
		switch field {
		case settingsTargetFieldName:
			return settingsRemoveHint(kind, "name", "", leave)
		case settingsTargetFieldAddress:
			return settingsRemoveHint(kind, "address", "", leave)
		case settingsTargetFieldEnabled:
			return settingsRemoveHint(kind, "enabled", "Left/Right", leave)
		case settingsTargetFieldAgent:
			return settingsRemoveHint(kind, "set agent", "Left/Right clear", leave)
		}
	}
	if row, arg, ok := parseSettingsPlaceRowID(id); ok {
		return a.settingsPlaceHintLocked(kind, id, row, arg, leave)
	}
	if _, choice, ok := parseSettingsFolderChoiceID(id); ok {
		switch {
		case choice == settingsFolderSystem && a.settingsLibrariesDirty:
			return settingsActionHint(kind, "save", "Left/Right system", leave)
		case choice == settingsFolderSystem:
			return "Left/Right system  " + backWord(kind) + " " + leave
		case choice == settingsFolderChange:
			return settingsActionHint(kind, "pick a folder", "", leave)
		case choice == settingsFolderScan && a.settingsLibrariesDirty:
			return backWord(kind) + " " + leave
		case choice == settingsFolderScan:
			return settingsActionHint(kind, "scan this folder", "", leave)
		default:
			return settingsActionHint(kind, "remove", "", leave)
		}
	}
	if index, ok := parseSettingsLibraryRowID(id); ok {
		if a.settingsLibrariesDirty {
			return settingsActionHint(kind, "save", "", leave)
		}
		if a.settingsFolderOpen == index+1 {
			return settingsRemoveHint(kind, "hide choices", "", leave)
		}
		return settingsRemoveHint(kind, "change", "", leave)
	}
	if _, ok := parseSettingsFirmwareRowID(id); ok {
		return settingsActionHint(kind, "details", "", leave)
	}
	if strings.HasPrefix(id, settingsSystemBIOSRowPrefix) {
		return settingsActionHint(kind, "details", "", leave)
	}
	if _, ok := parseSettingsBluetoothDeviceRowID(id); ok {
		if a.settingsConfirm == id {
			return settingsActionHint(kind, "forget controller", "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, "forget", "", leave)
	}
	if sourceID, ok := parseCatalogSourceRowID(id); ok {
		src, found := a.findCatalogSourceLocked(sourceID)
		if found && src.Official {
			return settingsActionHint(kind, "toggle", "Left/Right · official source", leave)
		}
		if a.settingsConfirm == id {
			return settingsActionHint(kind, "remove source", "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, "toggle", detailsWord(kind)+" remove", leave)
	}
	switch id {
	case "theme":
		if a.themeRevertActive {
			return settingsActionHint(kind, "keep theme", "Left/Right preview · "+backWord(kind)+" revert", leave)
		}
		return settingsActionHint(kind, "cycle theme", "Left/Right", leave)
	case "update-all":
		return settingsActionHint(kind, "update all compatible", "", leave)
	case "add-catalog-source":
		return settingsActionHint(kind, "add catalog source", "", leave)
	case "kit-name":
		return settingsActionHint(kind, "rename", "", leave)
	case devModeRow:
		return settingsActionHint(kind, "switch", "Left/Right", leave)
	case netModeRow:
		return settingsActionHint(kind, "switch", "Left/Right", leave)
	case netAddressRow, netGatewayRow, netDNSRow:
		return settingsActionHint(kind, "type", "", leave)
	case netApplyRow:
		return settingsActionHint(kind, "apply", "", leave)
	case netKeepRow:
		return settingsActionHint(kind, "keep", "", leave)
	case "refresh-rate", "reduced-motion", "menu-sounds", "surround", "all-cores", "cpu-hdmi-mode", "cpu-hdmi-crt", "cpu-hdmi-scale":
		if id == "refresh-rate" && a.settingsScopeKind == SettingsScopeDefault && a.displayRefreshRevertActiveLocked() {
			return settingsActionHint(kind, "keep rate", backWord(kind)+" revert", leave)
		}
		isCustom, _ := a.fieldOverrideMetaLocked(id)
		extra := "Left/Right"
		if isCustom {
			extra = "Left/Right · " + westWord(kind) + " reset"
		}
		return settingsActionHint(kind, "change", extra, leave)
	case "versions", "kit-id", "kit-os", "wired", "bt-adapter", "bt-none", "override-none", settingsFirmwareNoneRow:
		return backWord(kind) + " " + leave
	case "bt-pair":
		st := a.bluetoothStatusLocked()
		if st.PairingActive {
			return settingsActionHint(kind, "stop pairing", "", leave)
		}
		if st.DongleConnected && a.settingsConfirm == "bt-pair" {
			return settingsActionHint(kind, "confirm pairing", "Up/Down cancel", leave)
		}
		if st.DongleConnected {
			return settingsActionHint(kind, "pair device", "", leave)
		}
		return backWord(kind) + " " + leave
	case "setup-again":
		return settingsActionHint(kind, "start setup", "", leave)
	case "factory-reset":
		if a.settingsConfirm == "factory-reset" {
			return settingsActionHint(kind, "erase settings", "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, "reset", "", leave)
	case settingsPowerRestart, settingsPowerShutDown:
		action := "restart"
		if id == settingsPowerShutDown {
			action = "shut down"
		}
		if a.settingsConfirm == id {
			return settingsActionHint(kind, action, "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, action, "", leave)
	case "add-target":
		return settingsActionHint(kind, "add target", "", leave)
	case "save-targets":
		return settingsActionHint(kind, "save targets", "", leave)
	case "systems":
		return settingsActionHint(kind, "browse systems", "", leave)
	case settingsAddGamesID:
		return settingsActionHint(kind, "add games", "", leave)
	case settingsBIOSFoldersRow:
		return settingsActionHint(kind, "see and add folders", "", leave)
	case "rescan-folders":
		return settingsActionHint(kind, "rescan all folders", "", leave)
	case "development-rbf":
		return settingsActionHint(kind, "type path", "", leave) + " · not a game session · HDMI/input may be down"
	case "release-kit":
		return settingsActionHint(kind, "release kit", "Returning to the menu keeps it", leave)
	case "local-shell":
		return settingsActionHint(kind, "open system shell", "Local console (no SSH/network)", leave)
	case "storage-space", "storage-media", "storage-page":
		return backWord(kind) + " " + leave
	case "storage-favorite-copies":
		if a.storage.copies != nil && a.storage.copies.Enabled {
			return settingsActionHint(kind, "stop copying favourites", "", leave)
		}
		return settingsActionHint(kind, "copy favourites to the card", "", leave)
	case "storage-page-pin":
		if a.storage.page.PINRequired != nil && *a.storage.page.PINRequired {
			return settingsActionHint(kind, "turn the PIN off", "", leave)
		}
		return settingsActionHint(kind, "turn the PIN on", "", leave)
	case "storage-unused":
		if a.settingsConfirm == "storage-unused" {
			return settingsActionHint(kind, "remove unused media", "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, "remove", "", leave)
	case "storage-expand":
		if a.settingsConfirm == "storage-expand" {
			return settingsActionHint(kind, "expand data partition", "Up/Down cancel", leave)
		}
		if a.storage.loaded && a.storage.usage.DataPartition != nil && a.storage.usage.DataPartition.CanExpand {
			if a.storage.usage.DataPartition.Action == "create" {
				return settingsActionHint(kind, "create data partition", "", leave)
			}
			return settingsActionHint(kind, "expand data partition", "", leave)
		}
		return backWord(kind) + " " + leave
	}
	if strings.HasPrefix(id, storageSavedRowPrefix) {
		if a.settingsConfirm == id {
			return settingsActionHint(kind, "delete this program", "Up/Down cancel", leave)
		}
		return settingsActionHint(kind, "delete", "", leave)
	}
	return settingsDefaultHint(kind, leave)
}

func (a *App) settingsSystemIDsLocked() []string {
	ids := make([]string, 0, len(a.hostSettings.Systems))
	seen := map[string]struct{}{}
	for _, system := range a.hostSettings.Systems {
		id := strings.TrimSpace(system.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (a *App) settingsSystemChoicesLocked(current string) []string {
	ids := a.settingsSystemIDsLocked()
	current = strings.TrimSpace(current)
	if current != "" && indexOfString(ids, current) < 0 {
		ids = append([]string{current}, ids...)
	}
	return ids
}

func (a *App) settingsSystemLabelLocked(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "(system)"
	}
	for _, system := range a.hostSettings.Systems {
		if strings.TrimSpace(system.ID) != id {
			continue
		}
		if label := strings.TrimSpace(system.Label); label != "" {
			return label
		}
		break
	}
	return id
}

func togglePreferredRegion(current []string, region string) ([]string, bool) {
	region = strings.ToLower(strings.TrimSpace(region))
	out := make([]string, 0, len(current)+1)
	found := false
	for _, item := range current {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if item == region {
			found = true
			continue
		}
		out = append(out, item)
	}
	if found {
		if len(out) == 0 {
			return append([]string(nil), current...), false
		}
		return out, true
	}
	return append(out, region), true
}

func indexOfString(items []string, want string) int {
	want = strings.TrimSpace(want)
	for i, item := range items {
		if item == want {
			return i
		}
	}
	return -1
}
