package tenfoot

import (
	"fmt"
	"slices"
	"strings"
)

// SettingsScopeKind selects which tier of the override cascade Settings edits.
type SettingsScopeKind string

const (
	SettingsScopeDefault SettingsScopeKind = ""
	SettingsScopeSystem  SettingsScopeKind = "system"
	SettingsScopeGame    SettingsScopeKind = "game"
)

// Display output resolution and refresh-rate options (used by DE25 HDMI mode
// selection and portable across boards via fallback).
var (
	displayResolutionOptions = []cpuHdmiOption{
		{id: "auto", label: "Auto"},
		{id: "720p", label: "1280×720"},
		{id: "1080p", label: "1920×1080"},
		{id: "1440p", label: "2560×1440"},
	}
	displayRefreshOptions = []cpuHdmiOption{
		{id: "auto", label: "Auto (match core)"},
		{id: "50hz", label: "50 Hz (PAL)"},
		{id: "60hz", label: "60 Hz (NTSC)"},
		{id: "70hz", label: "70 Hz (VGA)"},
	}
)

func normalizeDisplayResolution(v string) string {
	return normalizeCpuHdmiOption(v, displayResolutionOptions)
}
func normalizeDisplayRefresh(v string) string {
	return normalizeCpuHdmiOption(v, displayRefreshOptions)
}
func displayResolutionLabel(v string) string {
	return cpuHdmiOptionLabel(v, displayResolutionOptions)
}
func displayRefreshLabel(v string) string {
	return cpuHdmiOptionLabel(v, displayRefreshOptions)
}
func stepDisplayResolution(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, displayResolutionOptions)
}
func stepDisplayRefresh(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, displayRefreshOptions)
}

// SettingsOverride holds sparse per-system or per-game overrides. Empty/nil
// fields inherit from the parent tier (System -> Default, Game -> System -> Default).
type SettingsOverride struct {
	DisplayResolution string `json:"display_resolution,omitempty"`
	DisplayRefresh    string `json:"display_refresh,omitempty"`
	Surround          *bool  `json:"surround,omitempty"`
	CpuHdmiMode       string `json:"cpu_hdmi_mode,omitempty"`
	CpuHdmiCRT        string `json:"cpu_hdmi_crt,omitempty"`
	CpuHdmiScale      string `json:"cpu_hdmi_scale,omitempty"`
}

func (o SettingsOverride) clone() SettingsOverride {
	out := o
	if o.Surround != nil {
		v := *o.Surround
		out.Surround = &v
	}
	return out
}

func (o SettingsOverride) isEmpty() bool {
	return o.DisplayResolution == "" &&
		o.DisplayRefresh == "" &&
		o.Surround == nil &&
		o.CpuHdmiMode == "" &&
		o.CpuHdmiCRT == "" &&
		o.CpuHdmiScale == ""
}

func (o SettingsOverride) normalized() SettingsOverride {
	out := o.clone()
	if strings.TrimSpace(out.DisplayResolution) != "" {
		out.DisplayResolution = normalizeDisplayResolution(out.DisplayResolution)
	} else {
		out.DisplayResolution = ""
	}
	if strings.TrimSpace(out.DisplayRefresh) != "" {
		out.DisplayRefresh = normalizeDisplayRefresh(out.DisplayRefresh)
	} else {
		out.DisplayRefresh = ""
	}
	if strings.TrimSpace(out.CpuHdmiMode) != "" {
		out.CpuHdmiMode = normalizeCpuHdmiMode(out.CpuHdmiMode)
	} else {
		out.CpuHdmiMode = ""
	}
	if strings.TrimSpace(out.CpuHdmiCRT) != "" {
		out.CpuHdmiCRT = normalizeCpuHdmiCRT(out.CpuHdmiCRT)
	} else {
		out.CpuHdmiCRT = ""
	}
	if strings.TrimSpace(out.CpuHdmiScale) != "" {
		out.CpuHdmiScale = normalizeCpuHdmiScale(out.CpuHdmiScale)
	} else {
		out.CpuHdmiScale = ""
	}
	return out
}

func (o SettingsOverride) summaryParts() []string {
	var parts []string
	if o.DisplayResolution != "" {
		parts = append(parts, "Res "+displayResolutionLabel(o.DisplayResolution))
	}
	if o.DisplayRefresh != "" {
		parts = append(parts, "Hz "+displayRefreshLabel(o.DisplayRefresh))
	}
	if o.Surround != nil {
		if *o.Surround {
			parts = append(parts, "Surround On")
		} else {
			parts = append(parts, "Surround Off")
		}
	}
	if o.CpuHdmiCRT != "" {
		parts = append(parts, "CRT "+cpuHdmiCRTLabel(o.CpuHdmiCRT))
	}
	if o.CpuHdmiScale != "" {
		parts = append(parts, "Scale "+cpuHdmiScaleLabel(o.CpuHdmiScale))
	}
	if o.CpuHdmiMode != "" {
		parts = append(parts, "Sync "+cpuHdmiModeLabel(o.CpuHdmiMode))
	}
	return parts
}

func (o SettingsOverride) hasSectionKey(section string) bool {
	switch section {
	case settingsSectionDisplay:
		return o.DisplayResolution != "" || o.DisplayRefresh != "" || o.Surround != nil
	case settingsSectionEffects:
		return o.CpuHdmiMode != "" || o.CpuHdmiCRT != "" || o.CpuHdmiScale != ""
	default:
		return false
	}
}

func (o SettingsOverride) sectionFieldCount(section string) int {
	n := 0
	switch section {
	case settingsSectionDisplay:
		if o.DisplayResolution != "" {
			n++
		}
		if o.DisplayRefresh != "" {
			n++
		}
		if o.Surround != nil {
			n++
		}
	case settingsSectionEffects:
		if o.CpuHdmiMode != "" {
			n++
		}
		if o.CpuHdmiCRT != "" {
			n++
		}
		if o.CpuHdmiScale != "" {
			n++
		}
	}
	return n
}

// SettingsOverrides persists sparse per-system and per-game overrides in tenfoot.json.
type SettingsOverrides struct {
	Systems map[string]SettingsOverride `json:"systems,omitempty"`
	Games   map[string]SettingsOverride `json:"games,omitempty"`
}

func (s SettingsOverrides) Clone() SettingsOverrides {
	var out SettingsOverrides
	if len(s.Systems) > 0 {
		out.Systems = make(map[string]SettingsOverride, len(s.Systems))
		for k, v := range s.Systems {
			key := canonicalOverrideSystemKey(k)
			if key == "" {
				continue
			}
			if norm := v.normalized(); !norm.isEmpty() {
				out.Systems[key] = norm
			}
		}
		if len(out.Systems) == 0 {
			out.Systems = nil
		}
	}
	if len(s.Games) > 0 {
		out.Games = make(map[string]SettingsOverride, len(s.Games))
		for k, v := range s.Games {
			sys, game := parseGameOverrideKey(k)
			key := GameOverrideKey(sys, game)
			if key == "" {
				continue
			}
			if norm := v.normalized(); !norm.isEmpty() {
				out.Games[key] = norm
			}
		}
		if len(out.Games) == 0 {
			out.Games = nil
		}
	}
	return out
}

func (s SettingsOverrides) ScopeCount() int {
	return len(s.Systems) + len(s.Games)
}

func (s *SettingsOverrides) Prune() {
	if s == nil {
		return
	}
	for k, v := range s.Systems {
		if v.isEmpty() {
			delete(s.Systems, k)
		}
	}
	if len(s.Systems) == 0 {
		s.Systems = nil
	}
	for k, v := range s.Games {
		if v.isEmpty() {
			delete(s.Games, k)
		}
	}
	if len(s.Games) == 0 {
		s.Games = nil
	}
}

// EffectiveDisplaySettings is the fully resolved configuration for a given
// (system, game) pair after applying Game -> System -> Default inheritance.
type EffectiveDisplaySettings struct {
	DisplayResolution string
	DisplayRefresh    string
	Surround          bool
	CpuHdmiMode       string
	CpuHdmiCRT        string
	CpuHdmiScale      string
}

// canonicalOverrideSystemKey maps core IDs, catalog system slugs, and
// scope-picker IDs onto one shared system identity so overrides edited in
// Settings match active runtime sessions (e.g. "fes.pc386" -> "pc386",
// "fes.pcxt-dos" -> "pcxt", while the generic catalog bucket "fpga" yields "").
func canonicalOverrideSystemKey(key string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" || k == "fpga" {
		return ""
	}
	k = strings.TrimPrefix(k, "fes.")
	k = strings.TrimPrefix(k, "fpga-")
	switch k {
	case "pcxt-dos":
		return "pcxt"
	case "spectrum128", "spectrum-plus3", "pentagon":
		return "spectrum"
	case "zx80", "ts1000", "ts1500":
		return "zx81"
	}
	return k
}

// GameOverrideKey builds the canonical key for a per-game override.
func GameOverrideKey(systemID, gameID string) string {
	sys := canonicalOverrideSystemKey(systemID)
	game := strings.TrimSpace(gameID)
	if sys == "" {
		return game
	}
	if game == "" {
		return sys
	}
	return sys + "::" + game
}

func parseGameOverrideKey(key string) (systemID, gameID string) {
	if sys, game, ok := strings.Cut(key, "::"); ok {
		return canonicalOverrideSystemKey(sys), strings.TrimSpace(game)
	}
	return "", strings.TrimSpace(key)
}

func (a *App) defaultDisplaySettingsLocked() EffectiveDisplaySettings {
	return EffectiveDisplaySettings{
		DisplayResolution: normalizeDisplayResolution(a.displayResolution),
		DisplayRefresh:    normalizeDisplayRefresh(a.displayRefresh),
		Surround:          a.surround,
		CpuHdmiMode:       normalizeCpuHdmiMode(a.cpuHdmiMode),
		CpuHdmiCRT:        normalizeCpuHdmiCRT(a.cpuHdmiCRT),
		CpuHdmiScale:      normalizeCpuHdmiScale(a.cpuHdmiScale),
	}
}

// EffectiveDisplaySettings returns the resolved settings for (systemID, gameID).
func (a *App) EffectiveDisplaySettings(systemID, gameID string) EffectiveDisplaySettings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.effectiveDisplaySettingsLocked(systemID, gameID)
}

func (a *App) effectiveDisplaySettingsLocked(systemID, gameID string) EffectiveDisplaySettings {
	eff := a.defaultDisplaySettingsLocked()
	sysKey := canonicalOverrideSystemKey(systemID)
	if sysKey != "" {
		if ov, ok := a.settingsOverrides.Systems[sysKey]; ok {
			applyOverride(&eff, ov)
		}
	}
	if gameID = strings.TrimSpace(gameID); gameID != "" {
		if ov, ok := a.settingsOverrides.Games[GameOverrideKey(sysKey, gameID)]; ok {
			applyOverride(&eff, ov)
		} else if ov, ok := a.settingsOverrides.Games[gameID]; ok {
			applyOverride(&eff, ov)
		}
	}
	return eff
}

func applyOverride(dst *EffectiveDisplaySettings, ov SettingsOverride) {
	if ov.DisplayResolution != "" {
		dst.DisplayResolution = normalizeDisplayResolution(ov.DisplayResolution)
	}
	if ov.DisplayRefresh != "" {
		dst.DisplayRefresh = normalizeDisplayRefresh(ov.DisplayRefresh)
	}
	if ov.Surround != nil {
		dst.Surround = *ov.Surround
	}
	if ov.CpuHdmiMode != "" {
		dst.CpuHdmiMode = normalizeCpuHdmiMode(ov.CpuHdmiMode)
	}
	if ov.CpuHdmiCRT != "" {
		dst.CpuHdmiCRT = normalizeCpuHdmiCRT(ov.CpuHdmiCRT)
	}
	if ov.CpuHdmiScale != "" {
		dst.CpuHdmiScale = normalizeCpuHdmiScale(ov.CpuHdmiScale)
	}
}

// activeSessionEffectiveSettingsLocked resolves overrides for the active play
// session (if any), falling back to kit defaults.
func (a *App) activeSessionEffectiveSettingsLocked() EffectiveDisplaySettings {
	sysID := ""
	if a.session.CorePackage != nil {
		sysID = canonicalOverrideSystemKey(a.session.CorePackage.CoreID)
	}
	gameID := strings.TrimSpace(a.session.GameID)
	if sysID == "" && gameID != "" {
		for _, g := range a.games {
			if strings.TrimSpace(g.ID) == gameID {
				if sysID = canonicalOverrideSystemKey(g.CoreID); sysID == "" {
					sysID = canonicalOverrideSystemKey(g.System)
				}
				break
			}
		}
		if sysID == "" && strings.HasPrefix(strings.ToLower(gameID), "fpga-") {
			sysID = canonicalOverrideSystemKey(gameID)
		}
	}
	return a.effectiveDisplaySettingsLocked(sysID, gameID)
}

// SetDisplayModesEnabled toggles the experimental HDMI resolution and refresh
// rate selector in Settings › Display until hardware mode-switching lands.
func (a *App) SetDisplayModesEnabled(enabled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.displayModesEnabled = enabled
}

// SetDisplayResolution sets the kit-wide default display resolution.
func (a *App) SetDisplayResolution(res string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setDisplayResolutionLocked(res, false)
}

// SetDisplayRefresh sets the kit-wide default display refresh rate.
func (a *App) SetDisplayRefresh(hz string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setDisplayRefreshLocked(hz, false)
}

func (a *App) setDisplayResolutionLocked(res string, persist bool) {
	norm := normalizeDisplayResolution(res)
	a.displayResolution = norm
	if persist {
		a.persistPrefsLocked("display-resolution")
		a.status = "Display resolution " + displayResolutionLabel(norm)
	}
}

func (a *App) setDisplayRefreshLocked(hz string, persist bool) {
	norm := normalizeDisplayRefresh(hz)
	a.displayRefresh = norm
	if persist {
		a.persistPrefsLocked("display-refresh")
		a.status = "Refresh rate " + displayRefreshLabel(norm)
	}
}

// SetSettingsScope sets the active override scope in Settings (for contextual
// entry from a computer or game screen, or tests).
func (a *App) SetSettingsScope(kind SettingsScopeKind, systemID, gameID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setSettingsScopeLocked(kind, systemID, gameID)
}

func (a *App) setSettingsScopeLocked(kind SettingsScopeKind, systemID, gameID string) {
	switch kind {
	case SettingsScopeSystem:
		a.settingsScopeKind = SettingsScopeSystem
		a.settingsScopeSystem = canonicalOverrideSystemKey(systemID)
		if a.settingsScopeSystem == "" {
			if systems := a.settingsOverrideSystemChoicesLocked(); len(systems) > 0 {
				a.settingsScopeSystem = systems[0]
			}
		}
		a.settingsScopeGame = ""
	case SettingsScopeGame:
		a.settingsScopeKind = SettingsScopeGame
		a.settingsScopeSystem = canonicalOverrideSystemKey(systemID)
		a.settingsScopeGame = strings.TrimSpace(gameID)
		if a.settingsScopeGame == "" {
			if sys, game, ok := a.settingsDefaultGameScopeLocked(); ok {
				if a.settingsScopeSystem == "" {
					a.settingsScopeSystem = sys
				}
				a.settingsScopeGame = game
			}
		}
	default:
		a.settingsScopeKind = SettingsScopeDefault
	}
}

// SetSystemOverride replaces a system's override entry and persists it.
func (a *App) SetSystemOverride(systemID string, ov SettingsOverride) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := canonicalOverrideSystemKey(systemID)
	if key == "" {
		return
	}
	norm := ov.normalized()
	if norm.isEmpty() {
		delete(a.settingsOverrides.Systems, key)
	} else {
		if a.settingsOverrides.Systems == nil {
			a.settingsOverrides.Systems = map[string]SettingsOverride{}
		}
		a.settingsOverrides.Systems[key] = norm
	}
	a.settingsOverrides.Prune()
	a.persistPrefsLocked("overrides")
	a.syncSurroundLocked()
	a.syncCpuHdmiLocked()
}

// SetGameOverride replaces a game's override entry and persists it.
func (a *App) SetGameOverride(systemID, gameID string, ov SettingsOverride) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := GameOverrideKey(systemID, gameID)
	if key == "" {
		return
	}
	norm := ov.normalized()
	if norm.isEmpty() {
		delete(a.settingsOverrides.Games, key)
	} else {
		if a.settingsOverrides.Games == nil {
			a.settingsOverrides.Games = map[string]SettingsOverride{}
		}
		a.settingsOverrides.Games[key] = norm
	}
	a.settingsOverrides.Prune()
	a.persistPrefsLocked("overrides")
	a.syncSurroundLocked()
	a.syncCpuHdmiLocked()
}

// settingsSectionOverridable reports whether a section supports per-system / per-game overrides.
func settingsSectionOverridable(id string) bool {
	switch id {
	case settingsSectionDisplay, settingsSectionEffects, settingsSectionControllers:
		return true
	default:
		return false
	}
}

func (a *App) settingsOverrideSystemChoicesLocked() []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(id string) {
		id = canonicalOverrideSystemKey(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, sys := range a.hostSettings.Systems {
		add(sys.ID)
	}
	for _, g := range a.games {
		if g.CoreID != "" {
			add(g.CoreID)
		}
		add(g.System)
	}
	for k := range a.settingsOverrides.Systems {
		add(k)
	}
	for _, fallback := range []string{"zx81", "spectrum", "atari-st", "c64", "pc386"} {
		add(fallback)
	}
	return out
}

func (a *App) settingsDefaultGameScopeLocked() (string, string, bool) {
	pickGame := func(idx int) (string, string, bool) {
		if idx < 0 || idx >= len(a.games) {
			return "", "", false
		}
		g := a.games[idx]
		id := strings.TrimSpace(g.ID)
		if id == "" {
			return "", "", false
		}
		sys := canonicalOverrideSystemKey(g.CoreID)
		if sys == "" {
			sys = canonicalOverrideSystemKey(g.System)
		}
		if sys == "" && strings.HasPrefix(strings.ToLower(id), "fpga-") {
			sys = canonicalOverrideSystemKey(id)
		}
		return sys, id, true
	}
	if sys, id, ok := pickGame(a.grid.Focus); ok {
		return sys, id, true
	}
	if sys, id, ok := pickGame(0); ok {
		return sys, id, true
	}
	for k := range a.settingsOverrides.Games {
		sys, game := parseGameOverrideKey(k)
		if game != "" {
			return sys, game, true
		}
	}
	return "", "", false
}

func (a *App) settingsScopeLabelLocked() string {
	switch a.settingsScopeKind {
	case SettingsScopeSystem:
		if a.settingsScopeSystem != "" {
			return a.settingsSystemDisplayNameLocked(a.settingsScopeSystem)
		}
		return "System"
	case SettingsScopeGame:
		name := a.settingsGameDisplayNameLocked(a.settingsScopeGame)
		if a.settingsScopeSystem != "" {
			return a.settingsSystemDisplayNameLocked(a.settingsScopeSystem) + " › " + name
		}
		return name
	default:
		return "All Systems"
	}
}

func (a *App) settingsSystemDisplayNameLocked(id string) string {
	norm := canonicalOverrideSystemKey(id)
	for _, sys := range a.hostSettings.Systems {
		if canonicalOverrideSystemKey(sys.ID) == norm && strings.TrimSpace(sys.Label) != "" {
			return strings.TrimSpace(sys.Label)
		}
	}
	switch norm {
	case "zx81":
		return "Sinclair ZX81"
	case "spectrum":
		return "ZX Spectrum"
	case "atari-st":
		return "Atari ST"
	case "c64":
		return "Commodore 64"
	case "pc386":
		return "386 PC"
	case "pcxt":
		return "PC/XT"
	}
	if norm == "" {
		return "System"
	}
	return strings.ToUpper(norm)
}

func (a *App) settingsGameDisplayNameLocked(gameID string) string {
	gameID = strings.TrimSpace(gameID)
	for _, g := range a.games {
		if strings.TrimSpace(g.ID) == gameID && strings.TrimSpace(g.Title) != "" {
			return strings.TrimSpace(g.Title)
		}
	}
	if gameID == "" {
		return "Game"
	}
	return gameID
}

// cycleSettingsScopeLocked steps Default -> System -> Game (or through systems
// if already in System scope when no games are loaded).
func (a *App) cycleSettingsScopeLocked(delta int) {
	systems := a.settingsOverrideSystemChoicesLocked()
	_, _, hasGame := a.settingsDefaultGameScopeLocked()
	if a.settingsScopeGame != "" {
		hasGame = true
	}

	type entry struct {
		kind SettingsScopeKind
		sys  string
		game string
	}
	ring := []entry{{kind: SettingsScopeDefault}}
	for _, s := range systems {
		ring = append(ring, entry{kind: SettingsScopeSystem, sys: s})
	}
	if hasGame {
		sys, game := a.settingsScopeSystem, a.settingsScopeGame
		if game == "" {
			sys, game, _ = a.settingsDefaultGameScopeLocked()
		}
		ring = append(ring, entry{kind: SettingsScopeGame, sys: sys, game: game})
	}
	cur := 0
	for i, e := range ring {
		if e.kind == a.settingsScopeKind {
			if e.kind == SettingsScopeDefault ||
				(e.kind == SettingsScopeSystem && e.sys == a.settingsScopeSystem) ||
				(e.kind == SettingsScopeGame && e.game == a.settingsScopeGame) {
				cur = i
				break
			}
		}
	}
	next := ring[((cur+delta)%len(ring)+len(ring))%len(ring)]
	a.settingsScopeKind = next.kind
	a.settingsScopeSystem = next.sys
	a.settingsScopeGame = next.game
	a.settingsStatus = "Scope: " + a.settingsScopeLabelLocked()
}

func (a *App) activeSettingsOverrideLocked() (SettingsOverride, bool) {
	switch a.settingsScopeKind {
	case SettingsScopeSystem:
		ov, ok := a.settingsOverrides.Systems[a.settingsScopeSystem]
		return ov, ok
	case SettingsScopeGame:
		ov, ok := a.settingsOverrides.Games[GameOverrideKey(a.settingsScopeSystem, a.settingsScopeGame)]
		return ov, ok
	default:
		return SettingsOverride{}, false
	}
}

func (a *App) currentScopeEffectiveSettingsLocked() EffectiveDisplaySettings {
	switch a.settingsScopeKind {
	case SettingsScopeSystem:
		return a.effectiveDisplaySettingsLocked(a.settingsScopeSystem, "")
	case SettingsScopeGame:
		return a.effectiveDisplaySettingsLocked(a.settingsScopeSystem, a.settingsScopeGame)
	default:
		return a.defaultDisplaySettingsLocked()
	}
}

func (a *App) parentScopeEffectiveSettingsLocked() (EffectiveDisplaySettings, string) {
	switch a.settingsScopeKind {
	case SettingsScopeGame:
		if a.settingsScopeSystem != "" {
			if _, ok := a.settingsOverrides.Systems[a.settingsScopeSystem]; ok {
				return a.effectiveDisplaySettingsLocked(a.settingsScopeSystem, ""), a.settingsSystemDisplayNameLocked(a.settingsScopeSystem)
			}
		}
		return a.defaultDisplaySettingsLocked(), "Default"
	case SettingsScopeSystem:
		return a.defaultDisplaySettingsLocked(), "Default"
	default:
		return a.defaultDisplaySettingsLocked(), "Default"
	}
}

// fieldOverrideMetaLocked returns (isCustomHere, inheritedFrom) for an overridable row ID.
func (a *App) fieldOverrideMetaLocked(rowID string) (bool, string) {
	if a.settingsScopeKind == SettingsScopeDefault {
		return false, ""
	}
	ov, _ := a.activeSettingsOverrideLocked()
	isCustom := false
	switch rowID {
	case "resolution":
		isCustom = ov.DisplayResolution != ""
	case "refresh-rate":
		isCustom = ov.DisplayRefresh != ""
	case "surround":
		isCustom = ov.Surround != nil
	case "cpu-hdmi-mode":
		isCustom = ov.CpuHdmiMode != ""
	case "cpu-hdmi-crt":
		isCustom = ov.CpuHdmiCRT != ""
	case "cpu-hdmi-scale":
		isCustom = ov.CpuHdmiScale != ""
	default:
		return false, ""
	}
	if isCustom {
		return true, ""
	}
	if a.settingsScopeKind == SettingsScopeGame && a.settingsScopeSystem != "" {
		sysOv := a.settingsOverrides.Systems[a.settingsScopeSystem]
		sysHas := false
		switch rowID {
		case "resolution":
			sysHas = sysOv.DisplayResolution != ""
		case "refresh-rate":
			sysHas = sysOv.DisplayRefresh != ""
		case "surround":
			sysHas = sysOv.Surround != nil
		case "cpu-hdmi-mode":
			sysHas = sysOv.CpuHdmiMode != ""
		case "cpu-hdmi-crt":
			sysHas = sysOv.CpuHdmiCRT != ""
		case "cpu-hdmi-scale":
			sysHas = sysOv.CpuHdmiScale != ""
		}
		if sysHas {
			return false, a.settingsSystemDisplayNameLocked(a.settingsScopeSystem)
		}
	}
	return false, "Default"
}

func (a *App) mutateActiveOverrideLocked(fn func(ov *SettingsOverride, parent EffectiveDisplaySettings)) {
	if a.settingsScopeKind == SettingsScopeDefault {
		return
	}
	parent, _ := a.parentScopeEffectiveSettingsLocked()
	var ov SettingsOverride
	switch a.settingsScopeKind {
	case SettingsScopeSystem:
		if a.settingsScopeSystem == "" {
			return
		}
		ov = a.settingsOverrides.Systems[a.settingsScopeSystem].clone()
		fn(&ov, parent)
		ov = ov.normalized()
		if ov.isEmpty() {
			delete(a.settingsOverrides.Systems, a.settingsScopeSystem)
		} else {
			if a.settingsOverrides.Systems == nil {
				a.settingsOverrides.Systems = map[string]SettingsOverride{}
			}
			a.settingsOverrides.Systems[a.settingsScopeSystem] = ov
		}
	case SettingsScopeGame:
		key := GameOverrideKey(a.settingsScopeSystem, a.settingsScopeGame)
		if key == "" {
			return
		}
		ov = a.settingsOverrides.Games[key].clone()
		fn(&ov, parent)
		ov = ov.normalized()
		if ov.isEmpty() {
			delete(a.settingsOverrides.Games, key)
		} else {
			if a.settingsOverrides.Games == nil {
				a.settingsOverrides.Games = map[string]SettingsOverride{}
			}
			a.settingsOverrides.Games[key] = ov
		}
	}
	a.settingsOverrides.Prune()
	a.persistPrefsLocked("overrides")
	a.syncSurroundLocked()
	a.syncCpuHdmiLocked()
}

func (a *App) resetSettingsFieldOverrideLocked(rowID string) bool {
	if a.settingsScopeKind == SettingsScopeDefault {
		return false
	}
	changed := false
	a.mutateActiveOverrideLocked(func(ov *SettingsOverride, _ EffectiveDisplaySettings) {
		switch rowID {
		case "resolution":
			if ov.DisplayResolution != "" {
				ov.DisplayResolution = ""
				changed = true
			}
		case "refresh-rate":
			if ov.DisplayRefresh != "" {
				ov.DisplayRefresh = ""
				changed = true
			}
		case "surround":
			if ov.Surround != nil {
				ov.Surround = nil
				changed = true
			}
		case "cpu-hdmi-mode":
			if ov.CpuHdmiMode != "" {
				ov.CpuHdmiMode = ""
				changed = true
			}
		case "cpu-hdmi-crt":
			if ov.CpuHdmiCRT != "" {
				ov.CpuHdmiCRT = ""
				changed = true
			}
		case "cpu-hdmi-scale":
			if ov.CpuHdmiScale != "" {
				ov.CpuHdmiScale = ""
				changed = true
			}
		}
	})
	if changed {
		a.settingsStatus = "Reset to inherited setting"
		a.status = a.settingsStatus
	}
	return changed
}

// settingsSectionOverrideCountLocked counts custom fields (in System/Game scope)
// or scopes with overrides (in Default scope) for a section tile badge.
func (a *App) settingsSectionOverrideCountLocked(section string) int {
	if !settingsSectionOverridable(section) {
		return 0
	}
	if a.settingsScopeKind == SettingsScopeDefault {
		n := 0
		for _, ov := range a.settingsOverrides.Systems {
			if ov.hasSectionKey(section) {
				n++
			}
		}
		for _, ov := range a.settingsOverrides.Games {
			if ov.hasSectionKey(section) {
				n++
			}
		}
		return n
	}
	ov, ok := a.activeSettingsOverrideLocked()
	if !ok {
		return 0
	}
	return ov.sectionFieldCount(section)
}

func (a *App) settingsOverrideRowsLocked() []SettingsRow {
	var rows []SettingsRow
	sysKeys := make([]string, 0, len(a.settingsOverrides.Systems))
	for k := range a.settingsOverrides.Systems {
		sysKeys = append(sysKeys, k)
	}
	slices.Sort(sysKeys)
	for _, k := range sysKeys {
		ov := a.settingsOverrides.Systems[k]
		rows = append(rows, SettingsRow{
			ID:          "override-system-" + k,
			Label:       "System · " + a.settingsSystemDisplayNameLocked(k),
			Value:       strings.Join(ov.summaryParts(), "  ·  "),
			Description: "A edit scope · X clear all overrides for this system",
			IsCustom:    true,
		})
	}
	gameKeys := make([]string, 0, len(a.settingsOverrides.Games))
	for k := range a.settingsOverrides.Games {
		gameKeys = append(gameKeys, k)
	}
	slices.Sort(gameKeys)
	for _, k := range gameKeys {
		ov := a.settingsOverrides.Games[k]
		sysID, gameID := parseGameOverrideKey(k)
		lbl := a.settingsGameDisplayNameLocked(gameID)
		if sysID != "" {
			lbl = a.settingsSystemDisplayNameLocked(sysID) + " › " + lbl
		}
		rows = append(rows, SettingsRow{
			ID:          "override-game-" + k,
			Label:       "Game · " + lbl,
			Value:       strings.Join(ov.summaryParts(), "  ·  "),
			Description: "A edit scope · X clear all overrides for this game",
			IsCustom:    true,
		})
	}
	if len(rows) == 0 {
		rows = append(rows, SettingsRow{
			ID:          "override-none",
			Label:       "No active overrides",
			Value:       "All systems and games use defaults",
			Description: "Press LB / RB on Settings to choose a system or game and customize Display or Screen FX.",
		})
	}
	return rows
}

func (a *App) handleSettingsOverrideRowLocked(cmd Command, id string) {
	if key, ok := strings.CutPrefix(id, "override-system-"); ok {
		switch cmd {
		case CmdSelect:
			a.setSettingsScopeLocked(SettingsScopeSystem, key, "")
			a.settingsSection = settingsSectionList
			a.settingsIndex = 0
			a.settingsStatus = "Editing overrides for " + a.settingsSystemDisplayNameLocked(key)
		case CmdSortCycle:
			delete(a.settingsOverrides.Systems, key)
			a.settingsOverrides.Prune()
			a.persistPrefsLocked("overrides")
			a.syncCpuHdmiLocked()
			a.clampSettingsIndexLocked()
			a.settingsStatus = "Cleared overrides for " + a.settingsSystemDisplayNameLocked(key)
		}
		return
	}
	if key, ok := strings.CutPrefix(id, "override-game-"); ok {
		sysID, gameID := parseGameOverrideKey(key)
		switch cmd {
		case CmdSelect:
			a.setSettingsScopeLocked(SettingsScopeGame, sysID, gameID)
			a.settingsSection = settingsSectionList
			a.settingsIndex = 0
			a.settingsStatus = "Editing overrides for " + a.settingsGameDisplayNameLocked(gameID)
		case CmdSortCycle:
			delete(a.settingsOverrides.Games, key)
			a.settingsOverrides.Prune()
			a.persistPrefsLocked("overrides")
			a.syncCpuHdmiLocked()
			a.clampSettingsIndexLocked()
			a.settingsStatus = "Cleared overrides for " + a.settingsGameDisplayNameLocked(gameID)
		}
	}
}

func settingsRowDescription(id string) string {
	switch id {
	case "resolution":
		return "HDMI output resolution (Auto uses display default; applies on mode switch)."
	case "refresh-rate":
		return "Target HDMI refresh rate (Auto matches 50 Hz PAL, 60 Hz NTSC, or 70 Hz VGA)."
	case "safe-area":
		return "Pulls menu chrome inward for TV overscan · applies immediately."
	case "theme":
		return "Kit-wide front-end look (Retro, Paper, Arcade, Night) · applies immediately."
	case "reduced-motion":
		return "Freezes blinking cursor and screen transitions · applies immediately."
	case "menu-sounds":
		return "Plays short move, confirm, and back blips through HDMI menu audio · applies immediately."
	case "surround":
		return "Draws the TV bezel surround around a running machine on kit HDMI · next start."
	case "pc-midi-synth":
		return "Enables the built-in pc386 MPU-401 General MIDI SoundFont synth · next launch."
	case "video-profile":
		return "Selects the linked FPGA video part (Direct or Scanlines) for next launch."
	case "cpu-hdmi-crt":
		return "DE25 real-time AArch64 NEON CRT shader (CRT full adds 5-tap phosphor bloom)."
	case "cpu-hdmi-scale":
		return "DE25 CPU HDMI scaling filter: Bilinear softens pixels; Nearest keeps sharp edges."
	case "cpu-hdmi-mode":
		return "DE25 CPU HDMI sync schedule: Beam chases the raster for lowest latency."
	default:
		return ""
	}
}

func settingsSectionDescription(id string) string {
	switch id {
	case settingsSectionDisplay:
		return "HDMI resolution, refresh rate (Hz), TV safe area, surround bezel and UI theme."
	case settingsSectionEffects:
		return "DE25 CPU HDMI CRT filters (scanlines, aperture grille, shadow mask, bloom), scale and sync."
	case settingsSectionCoreOptions:
		return "The running MiSTer core's own menu: region, palette, sound and controller choices. The kit keeps them for its next game."
	case settingsSectionControllers:
		return "Connected gamepads, live button test, visual remapping and A/B swap."
	case settingsSectionBluetooth:
		return "USB Bluetooth adapter status, 30-second controller pairing and bonded devices."
	case settingsSectionFolders:
		return "Read-only games folders per computer, USB and SMB media drives, and rescan."
	case settingsSectionFirmware:
		return "Built-in open firmware licences and user-supplied system ROMs per computer."
	case settingsSectionStorage:
		return "SD card free space, partition expansion and unused media cleanup."
	case settingsSectionNetwork:
		return "Kit Ethernet link status and optional computer pairing / targets."
	case settingsSectionUpdates:
		return "Get More catalog, OS image channel, FES software bundles and core updates."
	case settingsSectionAbout:
		return "Versions, Kit name, Kit ID, Run setup again, Diagnostics and Factory reset."
	case settingsSectionBrowse:
		return "Library layout, Home room, attract mode and preferred regions."
	default:
		return ""
	}
}

func settingsSectionGroup(id string) int {
	switch id {
	case settingsSectionDisplay, settingsSectionEffects, settingsSectionCoreOptions, settingsSectionControllers, settingsSectionBluetooth:
		return 0 // Hardware & Picture
	default:
		return 1 // Library & System
	}
}

func settingsSectionIconID(id string) string {
	switch id {
	case settingsSectionDisplay, settingsSectionEffects, settingsSectionCoreOptions, settingsSectionControllers, settingsSectionBluetooth,
		settingsSectionFolders, settingsSectionFirmware, settingsSectionStorage, settingsSectionNetwork,
		settingsSectionUpdates, settingsSectionAbout, settingsSectionBrowse:
		return id
	default:
		return settingsSectionAbout
	}
}

func settingsSectionShortBadge(id, summary string) string {
	switch id {
	case settingsSectionFolders:
		return "Drives"
	case settingsSectionFirmware:
		if strings.Contains(strings.ToLower(summary), "needs your files") {
			return "Needs ROM"
		}
		return "Built in"
	case settingsSectionUpdates:
		if strings.Contains(strings.ToLower(summary), "update") {
			return "Updates"
		}
		return "Catalog"
	case settingsSectionAbout:
		return "Kit & help"
	default:
		if head, _, ok := strings.Cut(summary, "  ·  "); ok && strings.TrimSpace(head) != "" {
			return strings.TrimSpace(head)
		}
		return summary
	}
}

// formatScopeOverrideHint appends override shortcut hints when viewing an
// overridable section or the Control Panel root.
func formatScopeOverrideHint(base string, overrideCount int, isCustom bool) string {
	var extra []string
	if isCustom {
		extra = append(extra, "X reset field")
	}
	if overrideCount >= 0 {
		extra = append(extra, fmt.Sprintf("Y overrides (%d)", overrideCount))
	}
	if len(extra) == 0 {
		return base
	}
	return base + "  ·  " + strings.Join(extra, "  ·  ")
}
