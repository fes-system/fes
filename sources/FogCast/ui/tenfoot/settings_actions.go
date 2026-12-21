package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func (a *App) handleSettingsRowLocked(cmd Command, id string) {
	switch id {
	case "layout":
		switch cmd {
		case CmdLeft:
			a.setLayoutLocked(prevLayout(a.grid.Mode), true)
			a.status = "layout " + a.grid.Mode.Label()
		case CmdRight, CmdSelect:
			a.cycleLayoutLocked()
		}
	case "safe-area":
		switch cmd {
		case CmdLeft, CmdSafeAreaOut:
			a.setSafeAreaPctLocked(a.safeAreaPct-safeAreaNudge, true)
			a.status = fmt.Sprintf("safe-area %.1f%%", a.safeAreaPct*100)
		case CmdRight, CmdSelect, CmdSafeAreaIn:
			a.setSafeAreaPctLocked(a.safeAreaPct+safeAreaNudge, true)
			a.status = fmt.Sprintf("safe-area %.1f%%", a.safeAreaPct*100)
		}
	case "attract":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.toggleAttractPrefLocked()
		}
	case "home":
		switch cmd {
		case CmdLeft, CmdRight:
			a.toggleHomePrefLocked()
		case CmdSelect:
			a.goHomeNowLocked()
		}
	case "theme":
		switch cmd {
		case CmdLeft:
			a.cycleThemeLocked(-1)
		case CmdRight:
			a.cycleThemeLocked(1)
		case CmdSelect:
			if a.themeRevertActive {
				a.confirmThemeLocked()
			} else {
				a.cycleThemeLocked(1)
			}
		}
	case "kit-name":
		if cmd == CmdSelect {
			a.openKitNameOSKLocked()
		}
	case netModeRow, netAddressRow, netGatewayRow, netDNSRow, netApplyRow, netKeepRow:
		a.handleKitNetworkRowLocked(id, cmd)
	case "reduced-motion":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.toggleReducedMotionLocked()
		}
	case "menu-sounds":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.toggleMenuSoundsLocked()
		}
	case "resolution":
		if !a.displayModesEnabled {
			return
		}
		delta := 0
		switch cmd {
		case CmdLeft:
			delta = -1
		case CmdRight, CmdSelect:
			delta = 1
		}
		if delta != 0 {
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setDisplayResolutionLocked(stepDisplayResolution(a.displayResolution, delta), true)
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().DisplayResolution
				next := stepDisplayResolution(cur, delta)
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.DisplayResolution {
						ov.DisplayResolution = ""
					} else {
						ov.DisplayResolution = next
					}
				})
				a.status = a.settingsScopeLabelLocked() + " resolution " + displayResolutionLabel(next)
			}
		}
	case "refresh-rate":
		if !a.displayModesEnabled {
			return
		}
		delta := 0
		switch cmd {
		case CmdLeft:
			delta = -1
		case CmdRight, CmdSelect:
			delta = 1
		}
		if delta != 0 {
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setDisplayRefreshLocked(stepDisplayRefresh(a.displayRefresh, delta), true)
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().DisplayRefresh
				next := stepDisplayRefresh(cur, delta)
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.DisplayRefresh {
						ov.DisplayRefresh = ""
					} else {
						ov.DisplayRefresh = next
					}
				})
				a.status = a.settingsScopeLabelLocked() + " refresh " + displayRefreshLabel(next)
			}
		}
	case "surround":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setSurroundLocked(!a.surround, true)
			} else {
				next := !a.currentScopeEffectiveSettingsLocked().Surround
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.Surround {
						ov.Surround = nil
					} else {
						ov.Surround = boolPtr(next)
					}
				})
			}
		}
	case "pc-midi-synth":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.setPcMidiSynthLocked(!a.pcMidiSynth, true)
		}
	case "cpu-hdmi-mode":
		delta := 0
		switch cmd {
		case CmdLeft:
			delta = -1
		case CmdRight, CmdSelect:
			delta = 1
		}
		if delta != 0 {
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setCpuHdmiModeLocked(stepCpuHdmiMode(a.cpuHdmiMode, delta), true)
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().CpuHdmiMode
				next := stepCpuHdmiMode(cur, delta)
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.CpuHdmiMode {
						ov.CpuHdmiMode = ""
					} else {
						ov.CpuHdmiMode = next
					}
				})
			}
		}
	case "cpu-hdmi-crt":
		delta := 0
		switch cmd {
		case CmdLeft:
			delta = -1
		case CmdRight, CmdSelect:
			delta = 1
		}
		if delta != 0 {
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setCpuHdmiCRTLocked(stepCpuHdmiCRT(a.cpuHdmiCRT, delta), true)
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().CpuHdmiCRT
				next := stepCpuHdmiCRT(cur, delta)
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.CpuHdmiCRT {
						ov.CpuHdmiCRT = ""
					} else {
						ov.CpuHdmiCRT = next
					}
				})
			}
		}
	case "cpu-hdmi-scale":
		delta := 0
		switch cmd {
		case CmdLeft:
			delta = -1
		case CmdRight, CmdSelect:
			delta = 1
		}
		if delta != 0 {
			if a.settingsScopeKind == SettingsScopeDefault {
				a.setCpuHdmiScaleLocked(stepCpuHdmiScale(a.cpuHdmiScale, delta), true)
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().CpuHdmiScale
				next := stepCpuHdmiScale(cur, delta)
				a.mutateActiveOverrideLocked(func(ov *SettingsOverride, parent EffectiveDisplaySettings) {
					if next == parent.CpuHdmiScale {
						ov.CpuHdmiScale = ""
					} else {
						ov.CpuHdmiScale = next
					}
				})
			}
		}
	case "all-cores":
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.setAllCoresLocked(!a.allCores, true)
		}
	case "drives":
		if cmd == CmdSelect {
			a.openDriveSettingsLocked()
		}
	case "setup-again":
		if cmd == CmdSelect {
			a.runSetupAgainLocked()
		}
	case "idle":
		if !a.settingsHydrated {
			return
		}
		switch cmd {
		case CmdLeft:
			a.settingsDraftIdle = clampSettingsIdle(a.settingsDraftIdle - settingsIdleStep)
		case CmdRight:
			a.settingsDraftIdle = clampSettingsIdle(a.settingsDraftIdle + settingsIdleStep)
		case CmdSelect:
			a.patchSettingsLocked(hostclient.LibrarySettingsPatch{AttractIdleSeconds: intPtr(a.settingsDraftIdle)})
		}
	case "regions":
		if !a.settingsHydrated {
			return
		}
		n := len(settingsKnownRegions)
		switch cmd {
		case CmdLeft:
			a.settingsRegionIndex = (a.settingsRegionIndex - 1 + n) % n
		case CmdRight:
			a.settingsRegionIndex = (a.settingsRegionIndex + 1) % n
		case CmdSelect:
			next, ok := togglePreferredRegion(a.settingsDraftRegions, settingsKnownRegions[a.settingsRegionIndex])
			if !ok {
				a.settingsStatus = "keep at least one region"
				a.status = a.settingsStatus
				return
			}
			a.settingsDraftRegions = next
			regions := append([]string(nil), next...)
			a.patchSettingsLocked(hostclient.LibrarySettingsPatch{PreferredRegions: &regions})
		}
	case "video-profile":
		if !a.settingsHydrated || cmd != CmdLeft && cmd != CmdRight && cmd != CmdSelect {
			return
		}
		profile := "scanlines"
		if a.hostSettings.VideoProfile == "scanlines" {
			profile = "direct"
		} else if a.hostSettings.VideoProfile != "" && a.hostSettings.VideoProfile != "direct" {
			a.settingsStatus = "refresh unavailable video preference"
			return
		}
		a.patchSettingsLocked(hostclient.LibrarySettingsPatch{VideoProfile: &profile})
	case "target":
		if !a.settingsHydrated {
			return
		}
		names := a.settingsTargetNamesLocked()
		if len(names) == 0 {
			a.settingsStatus = "no targets"
			a.status = a.settingsStatus
			return
		}
		idx := indexOfString(names, a.settingsDraftTarget)
		if idx < 0 {
			idx = 0
		}
		switch cmd {
		case CmdLeft:
			idx = (idx - 1 + len(names)) % len(names)
			a.settingsDraftTarget = names[idx]
		case CmdRight:
			idx = (idx + 1) % len(names)
			a.settingsDraftTarget = names[idx]
		case CmdSelect:
			name := a.settingsDraftTarget
			if name == "" {
				name = names[0]
				a.settingsDraftTarget = name
			}
			if a.settingsSessionBlocksSelectedLocked() {
				a.settingsStatus = "cannot change target while a session is active"
				a.status = a.settingsStatus
				a.settingsDraftTarget = a.hostSettings.SelectedTarget
				return
			}
			if a.settingsTargetsDirty {
				a.saveSettingsTargetsLocked()
				return
			}
			a.patchSettingsLocked(hostclient.LibrarySettingsPatch{SelectedTarget: strPtr(name)})
		}
	case "prepare-target":
		if !a.settingsHydrated {
			return
		}
		if cmd == CmdSelect {
			if a.settingsTargetsDirty {
				a.settingsStatus = "save target edits before preparing identity"
				a.status = a.settingsStatus
				return
			}
			name := strings.TrimSpace(a.settingsDraftTarget)
			if name == "" {
				a.settingsStatus = "select a target first"
				a.status = a.settingsStatus
				return
			}
			a.patchSettingsLocked(hostclient.LibrarySettingsPatch{PrepareTarget: strPtr(name)})
		}
	case "factory-reset":
		if cmd == CmdSelect {
			if a.settingsConfirm != "factory-reset" {
				a.settingsConfirm = "factory-reset"
				return
			}
			a.factoryResetLocked()
		}
	case "add-target":
		if cmd == CmdSelect {
			a.addSettingsTargetLocked()
		}
	case "save-targets":
		if cmd == CmdSelect {
			a.saveSettingsTargetsLocked()
		}
	case "add-library":
		if cmd == CmdSelect {
			a.addSettingsLibraryLocked()
		}
	case "save-libraries":
		if cmd == CmdSelect {
			a.saveSettingsLibrariesLocked()
		}
	case "rescan-folders":
		if cmd == CmdSelect {
			a.startSettingsScanLocked()
		}
	case "development-rbf":
		if cmd == CmdSelect {
			a.openDevelopmentPathOSKLocked()
		}
	case "systems":
		if cmd == CmdSelect {
			a.openCoreLibraryLocked()
		}
	case "update-all":
		if cmd == CmdSelect {
			a.updateAllCompatibleLocked()
		}
	case "add-catalog-source":
		if cmd == CmdSelect {
			a.startAddCatalogSourceWizardLocked()
		}
	case "get-more":
		if cmd == CmdSelect {
			a.openCatalogRoomLocked()
		}
	case "kit-software":
		if cmd == CmdSelect {
			a.installKitSoftwareLocked()
		}
	case "os-image":
		if cmd == CmdSelect {
			a.selectOSImageLocked()
		}
	case "update-channel":
		switch cmd {
		case CmdLeft:
			a.cycleUpdateChannelLocked(-1)
		case CmdRight, CmdSelect:
			a.cycleUpdateChannelLocked(1)
		}
	case "rooms-installed":
		if cmd == CmdSelect {
			a.settingsOpen = false
			a.openRoomPickerLocked()
		}
	case "themes-installed":
		if cmd == CmdSelect {
			a.openSettingsSectionLocked(settingsSectionDisplay)
			a.focusSettingsRowLocked("theme")
		}
	case "release-kit":
		if cmd == CmdSelect {
			a.startReleaseIdleLeaseLocked()
		}
	case "local-shell":
		if cmd == CmdSelect {
			a.settingsOpen = false
			a.openConsoleLocked(time.Now())
		}
	case "storage-unused":
		if cmd == CmdSelect {
			a.removeUnusedMediaLocked()
		}
	case "storage-expand":
		if cmd == CmdSelect {
			a.expandDataPartitionLocked()
		}
	case "bt-pair":
		if cmd == CmdSelect {
			a.toggleSettingsBluetoothPairingLocked()
		}
	default:
		if section, ok := strings.CutPrefix(id, settingsSectionRowPrefix); ok {
			if cmd == CmdSelect {
				a.openSettingsSectionLocked(section)
			}
		} else if strings.HasPrefix(id, "override-system-") || strings.HasPrefix(id, "override-game-") {
			a.handleSettingsOverrideRowLocked(cmd, id)
		} else if sourceID, ok := parseCatalogSourceRowID(id); ok {
			a.handleCatalogSourceRowLocked(cmd, id, sourceID)
		} else if index, field, ok := parseSettingsTargetRowID(id); ok {
			a.handleSettingsTargetEntryLocked(cmd, index, field)
		} else if sysID, ok := parseSettingsFamilyFolderRowID(id); ok {
			a.handleSettingsFamilyFolderRowLocked(cmd, sysID)
		} else if index, ok := parseSettingsLibraryRowID(id); ok {
			a.handleSettingsLibraryEntryLocked(cmd, index)
		} else if index, ok := parseSettingsFirmwareRowID(id); ok && cmd == CmdSelect {
			a.openSettingsFirmwareCardLocked(index)
		} else if option, ok := a.settingsCoreOptionLocked(id); ok {
			a.stepCoreOptionLocked(option, cmd)
		} else if addr, ok := parseSettingsBluetoothDeviceRowID(id); ok && cmd == CmdSelect {
			a.handleSettingsBluetoothDeviceLocked(id, addr)
		}
	}
}

func (a *App) clampSettingsIndexLocked() {
	n := len(a.settingsRowsLocked())
	if n <= 0 || a.settingsIndex < 0 {
		a.settingsIndex = 0
		return
	}
	if a.settingsIndex >= n {
		a.settingsIndex = n - 1
	}
}

func (a *App) cycleThemeLocked(delta int) {
	choices := []string{theme.NameDefault, theme.NamePaper, theme.NameArcade, theme.NameNight, theme.NameRetro}
	seen := map[string]bool{}
	for _, c := range choices {
		seen[c] = true
	}
	for _, item := range a.listInstalledThemesLocked() {
		if !seen[item.ID] {
			choices = append(choices, item.ID)
			seen[item.ID] = true
		}
	}
	current := strings.ToLower(strings.TrimSpace(a.themeSpec))
	if current == "" {
		current = strings.ToLower(strings.TrimSpace(a.theme.Name))
	}
	idx := indexOfString(choices, current)
	if idx < 0 {
		idx = 0
	}
	nextSpec := choices[(idx+delta+len(choices))%len(choices)]
	th, err := a.resolveThemeLocked(nextSpec)
	if err != nil {
		a.settingsStatus = err.Error()
		a.status = a.settingsStatus
		return
	}
	a.applyThemePreviewLocked(th, nextSpec, a.clockNowLocked())
}

func (a *App) cycleUpdateChannelLocked(delta int) {
	channels := []string{"stable", "experimental", "nightly"}
	cur := normalizeUpdateChannel(a.updateChannel)
	idx := indexOfString(channels, cur)
	if idx < 0 {
		idx = 0
	}
	a.setUpdateChannelLocked(channels[(idx+delta+len(channels))%len(channels)])
}

// setUpdateChannelLocked saves the channel, tells the catalog and checks it.
func (a *App) setUpdateChannelLocked(channel string) {
	a.updateChannel = channel
	setCatalogChannel := a.catalogSetChannel
	nextChannel := a.updateChannel
	a.persistPrefsLocked("update-channel")
	a.status = "update channel " + a.settingsUpdateChannelValueLocked()
	if setCatalogChannel != nil {
		setCatalogChannel(nextChannel)
	}
	a.refreshSettingsUpdatesLocked(true)
}

func (a *App) openCatalogRoomLocked() {
	if a.roomsIndex == nil {
		a.settingsStatus = "catalog room is unavailable"
		a.status = a.settingsStatus
		return
	}
	a.settingsOpen = false
	a.openRoomLocked("example.catalog")
}

func prevLayout(mode LayoutKind) LayoutKind {
	switch mode {
	case LayoutGrid:
		return LayoutList
	case LayoutShelf:
		return LayoutGrid
	default:
		return LayoutShelf
	}
}

func clampSettingsIdle(seconds int) int {
	if seconds < minSettingsIdleSeconds {
		return minSettingsIdleSeconds
	}
	if seconds > maxSettingsIdleSeconds {
		return maxSettingsIdleSeconds
	}
	return seconds
}

func (a *App) toggleAttractPrefLocked() {
	a.setAttractPrefLocked(!a.attractPrefEnabled, true)
}

func (a *App) setAttractPrefLocked(enabled bool, persist bool) {
	a.attractPrefEnabled = enabled
	if persist {
		a.persistPrefsLocked("attract")
	}
	if a.attractForcedOff {
		a.attractDisabled = true
		a.hideAttractLocked()
		if enabled {
			a.status = "attract off (flag)"
		} else {
			a.status = "attract off"
		}
		return
	}
	a.attractDisabled = !enabled
	if a.attractDisabled {
		a.hideAttractLocked()
		a.status = "attract off"
		return
	}
	a.status = "attract on"
}

func prefsAttractEnabled(prefs tenfootPrefs) bool {
	if prefs.AttractEnabled == nil {
		return true
	}
	return *prefs.AttractEnabled
}

func (a *App) settingsHomeValueLocked() string {
	if !a.roomsAvailableLocked() {
		return "Library (no rooms installed)"
	}
	if a.homeRooms {
		return fmt.Sprintf("Rooms (%d)", a.publicRoomCountLocked())
	}
	return "Library"
}

func (a *App) toggleHomePrefLocked() {
	if !a.roomsAvailableLocked() {
		a.settingsStatus = "no rooms installed"
		if dir := strings.TrimSpace(a.roomsDir); dir != "" {
			a.settingsStatus = "no rooms in " + dir
		}
		a.status = a.settingsStatus
		return
	}
	a.homeRooms = !a.homeRooms
	if a.homeRooms {
		a.homeRoom = menuDisplayDefaultHome(a.gfxBackend, homePrefValue(true), a.homeRoom)
	}
	a.persistPrefsLocked("home")
	a.status = "home: " + homePrefValue(a.homeRooms)
}

func (a *App) toggleReducedMotionLocked() {
	a.setReducedMotionLocked(!a.reducedMotion, true)
}

func (a *App) setReducedMotionLocked(on bool, persist bool) {
	a.reducedMotion = on
	if persist {
		a.persistPrefsLocked("reduced-motion")
	}
	if a.room != nil {
		a.room.SetReducedMotion(on)
	}
	for _, parent := range a.roomStack {
		if parent != nil {
			parent.SetReducedMotion(on)
		}
	}
	a.setSuspendedReducedMotionLocked(on)
	if on {
		a.status = "reduced motion on"
		return
	}
	a.status = "reduced motion off"
}

// setSurroundLocked changes the TV surround drawn around a running machine
// on kit HDMI. A running session follows it once the machine has input.
func (a *App) setSurroundLocked(on bool, persist bool) {
	a.surround = on
	a.displaySurroundOverride = nil
	if !persist {
		return
	}
	a.persistPrefsLocked("surround")
	if on {
		a.status = "TV surround on"
		return
	}
	a.status = "TV surround off"
}

func (a *App) setPcMidiSynthLocked(on bool, persist bool) {
	a.pcMidiSynth = on
	if persist {
		a.pcMidiSynthExplicit = true
	}
	if a.pcMidiSynthExplicit {
		a.syncPcMidiSynthAsyncLocked(on)
	}
	if !persist {
		return
	}
	a.persistPrefsLocked("pc-midi-synth")
	if on {
		a.status = "PC MIDI synth on"
		return
	}
	a.status = "PC MIDI synth off"
}

func (a *App) syncPcMidiSynthAsyncLocked(on bool) {
	if a.client == nil || a.client.Client == nil || a.cancel == nil || a.ctx == nil {
		return
	}
	a.pcMidiSyncDesired = on
	if a.pcMidiSyncRunning {
		return
	}
	a.pcMidiSyncRunning = true
	client := a.client
	ctx := a.ctx
	go func() {
		for {
			a.mu.Lock()
			target := a.pcMidiSyncDesired
			a.mu.Unlock()
			reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = client.SetMidiEnabled(reqCtx, target)
			cancel()
			a.mu.Lock()
			if a.pcMidiSyncDesired == target || a.ctx != ctx {
				a.pcMidiSyncRunning = false
				a.mu.Unlock()
				return
			}
			a.mu.Unlock()
		}
	}()
}

// setAllCoresLocked lists or hides held-back cores. The core
// catalog view and Home recents follow it at once. A room keeps the list it
// was opened with, so a change from Settings rebuilds Home when Settings closes.
func (a *App) setAllCoresLocked(on bool, persist bool) {
	a.allCores = on
	if !persist {
		return
	}
	a.persistPrefsLocked("all-cores")
	status := "supported and PC cores shown"
	if on {
		status = "all cores shown"
	}
	if a.settingsOpen && !a.sessionStopOfferedLocked() && a.launch.Phase != "launching" {
		a.settingsScopeChanged = true
	}
	a.status = status
}

func (a *App) SetAllCores(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setAllCoresLocked(on, false)
}

func (a *App) SetSurround(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setSurroundLocked(on, false)
}

func (a *App) SetPcMidiSynth(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setPcMidiSynthLocked(on, false)
}

func (a *App) SetReducedMotion(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setReducedMotionLocked(on, false)
}

func (a *App) ReducedMotion() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reducedMotion
}
