package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func (a *App) handleSettingsRowLocked(cmd Command, id string) {
	switch id {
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
	case devModeRow:
		switch cmd {
		case CmdLeft, CmdRight, CmdSelect:
			a.toggleDevModeLocked()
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
				if cmd == CmdSelect && a.displayRefreshRevertActiveLocked() {
					a.confirmDisplayRefreshLocked()
					return
				}
				if a.refuseDisplayRefreshStepLocked(a.displayRefresh) {
					return
				}
				a.chooseDisplayRefreshLocked(stepDisplayRefresh(a.displayRefresh, delta), a.clockNowLocked())
			} else {
				cur := a.currentScopeEffectiveSettingsLocked().DisplayRefresh
				if a.refuseDisplayRefreshStepLocked(cur) {
					return
				}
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
	case settingsPowerRestart, settingsPowerShutDown:
		if cmd == CmdSelect {
			a.selectPowerLocked(id)
		}
	case "add-target":
		if cmd == CmdSelect {
			a.addSettingsTargetLocked()
		}
	case "save-targets":
		if cmd == CmdSelect {
			a.saveSettingsTargetsLocked()
		}
	case settingsAddGamesID:
		if cmd == CmdSelect {
			a.openGamesPlacesLocked()
		}
	case settingsBIOSFoldersRow:
		if cmd == CmdSelect {
			a.openBIOSFoldersLocked()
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
		if cmd == CmdLeft || cmd == CmdRight || cmd == CmdSelect {
			a.setUpdateChannelLocked(nextUpdateChannel(a.updateChannel))
		}
	case "experimental-cores":
		if cmd == CmdLeft || cmd == CmdRight || cmd == CmdSelect {
			if src, ok := a.findCatalogSourceLocked(corecatalog.ExperimentalSourceID); ok {
				a.toggleCatalogSourceEnabledLocked(src)
			}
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
	case "storage-favorite-copies":
		if cmd == CmdSelect {
			a.toggleFavoriteCopiesLocked()
		}
	case "storage-page-pin":
		if cmd == CmdSelect {
			a.toggleContentPagePINLocked()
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
		} else if strings.HasPrefix(id, storageSavedRowPrefix) {
			if cmd == CmdSelect {
				a.deleteSavedProgramLocked(id)
			}
		} else if strings.HasPrefix(id, "override-system-") || strings.HasPrefix(id, "override-game-") {
			a.handleSettingsOverrideRowLocked(cmd, id)
		} else if sourceID, ok := parseCatalogSourceRowID(id); ok {
			a.handleCatalogSourceRowLocked(cmd, id, sourceID)
		} else if index, field, ok := parseSettingsTargetRowID(id); ok {
			a.handleSettingsTargetEntryLocked(cmd, index, field)
		} else if row, arg, ok := parseSettingsPlaceRowID(id); ok {
			a.handleSettingsPlaceRowLocked(cmd, id, row, arg)
		} else if index, choice, ok := parseSettingsFolderChoiceID(id); ok {
			a.handleSettingsFolderChoiceLocked(cmd, index, choice)
		} else if index, ok := parseSettingsLibraryRowID(id); ok {
			a.handleSettingsLibraryEntryLocked(cmd, index)
		} else if index, ok := parseSettingsFirmwareRowID(id); ok && cmd == CmdSelect {
			a.openSettingsFirmwareCardLocked(index)
		} else if system, ok := strings.CutPrefix(id, settingsSystemBIOSRowPrefix); ok && cmd == CmdSelect {
			a.openSystemBIOSCardLocked(system)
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

// nextUpdateChannel is the channel choice, in Settings and setup: Stable or
// Nightly. Experimental holds test images only, so it is not offered; a kit
// set to it in tenfoot.json keeps it until the player picks another.
func nextUpdateChannel(channel string) string {
	if normalizeUpdateChannel(channel) == "stable" {
		return "nightly"
	}
	return "stable"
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
	a.openRoomLocked(catalogRoomID)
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
