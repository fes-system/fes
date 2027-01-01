package tenfoot

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

const settingsCoreOptionRowPrefix = "core-option-"

// settingsCoreOptionsState is Settings → Core settings: what the running
// MiSTer port's own menu offers, read each time the section opens. The kit
// keeps each choice for the core's next session.
type settingsCoreOptionsState struct {
	busy    bool
	failed  bool
	session hostclient.SessionResult
	options []protocol.CoreOption
	// Use only the game identity the kit confirms for this generation.
	gameID   string
	editCore bool
	// coreID is the idle port whose next session a core's page asked to set
	// up, with the title chosen there. The kit lists what its menu last showed.
	coreID    string
	gameTitle string
}

// savedCoreOptionsLocked reports that Core settings is about an idle port.
func (a *App) savedCoreOptionsLocked() bool {
	return a.coreOptions.coreID != "" && a.session.State != "active"
}

// coreOptionsCurrentLocked reports that the options read are of the port shown.
func (a *App) coreOptionsCurrentLocked() bool {
	return a.savedCoreOptionsLocked() || samePlayHIDSession(a.coreOptions.session, a.session)
}

// coreHasSettingsLocked gives a room its test for a core with settings to
// choose between games. The test reads only the core records, or the locally
// installed cores' option descriptions, so a room may call it without a.mu.
func (a *App) coreHasSettingsLocked() func(coreID string) bool {
	info, provider := a.coreInfo, a.coreProfiles.provider
	return func(coreID string) bool {
		if provider != nil {
			return slices.ContainsFunc(provider(), func(t coreoptions.Target) bool {
				return t.CoreID == coreID && len(t.Schema.Options) != 0
			})
		}
		e, ok, err := info.Get(coreID)
		if err != nil || !ok {
			return false
		}
		if o := e.Core.Options; o != nil && len(o.Options) != 0 && o.Layout == machineModelLayout {
			return true
		}
		return e.Core.Origin == corecatalog.OriginMiSTerPort
	}
}

// openCoreSettingsLocked is a core page's Core settings: that core, and the
// title chosen on the page. Back returns to the page.
func (a *App) openCoreSettingsLocked(coreID, gameID, gameTitle string) {
	if a.settingsBlockedLocked() {
		a.openSettingsLocked()
		if !a.settingsOpen {
			a.status = "Settings are unavailable during play."
		}
		return
	}
	if !a.coreHasSettingsLocked()(coreID) {
		return
	}
	a.openSettingsLocked()
	if a.coreProfiles.provider != nil {
		p := &a.coreProfiles
		for i, titles := range p.cores {
			if titles[0].CoreID != coreID {
				continue
			}
			p.core, p.title, p.scope = i, 0, coreoptions.Core
			for j, t := range titles {
				if gameID != "" && t.GameID == gameID {
					p.title = j
				}
			}
		}
	} else if _, ok := a.machineSchemaLocked(coreID); ok {
		a.machineSettings.wanted, a.machineSettings.wantedCore = gameID, coreID
	} else {
		a.coreOptions = settingsCoreOptionsState{busy: a.coreOptions.busy, coreID: coreID, gameID: gameID, gameTitle: gameTitle, editCore: true}
	}
	a.openSettingsSectionLocked(settingsSectionCoreOptions)
	a.settingsFromRoom = true
}

func (a *App) settingsCoreOptionsAvailableLocked() bool {
	return a.coreProfiles.provider == nil && a.client != nil && a.session.State == "active" && hostclient.CoreOptionsCapable(a.session.CorePackage)
}

func (a *App) settingsCoreOptionsRowsLocked() []SettingsRow {
	note := func(text string) []SettingsRow {
		return []SettingsRow{{ID: "core-options-none", Label: "Core settings", Value: text}}
	}
	st := &a.coreOptions
	switch {
	case !a.savedCoreOptionsLocked() && !a.settingsCoreOptionsAvailableLocked():
		return note("no game running")
	case !a.coreOptionsCurrentLocked() || st.options == nil && !st.failed:
		return note("reading…")
	case st.options == nil:
		return note("unavailable")
	case len(st.options) == 0 && a.savedCoreOptionsLocked():
		return []SettingsRow{{ID: "core-options-none", Label: "Core settings", Value: "play a game on this core once",
			Description: "The core itself lists its settings. They show here after its first game."}}
	case len(st.options) == 0:
		return note("this core has none")
	}
	rows := make([]SettingsRow, 0, len(st.options)+1)
	if st.gameID != "" {
		scope := "This game"
		help := "Customise this title. Reset a setting to follow the core."
		if st.gameTitle != "" {
			help = "Customise " + st.gameTitle + ". Reset a setting to follow the core."
		}
		if st.editCore {
			scope = "Core"
			help = "Set the default for this core. A game can override it."
		}
		rows = append(rows, SettingsRow{ID: coreOptionScopeRow, Label: "Scope", Value: scope, Description: help})
	}
	for _, option := range st.options {
		idx, custom, source := st.selection(option)
		value := "—"
		if idx < uint(len(option.Values)) {
			value = option.Values[idx]
		}
		description := option.Page
		if option.NextLaunch {
			description = "A change applies the next time a game starts."
		}
		if st.editCore && option.GameValue != nil {
			description = strings.TrimSpace("This game overrides this with " + option.Values[*option.GameValue] + ". " + description)
		}
		if option.Disabled {
			description = "Not available with this game or these settings."
		}
		rows = append(rows, SettingsRow{ID: settingsCoreOptionRowPrefix + strconv.FormatUint(uint64(option.ID), 10),
			Label: option.Label, Value: value, Badge: option.Page, Description: description,
			Disabled: option.Disabled, IsCustom: custom, InheritedFrom: source})
	}
	return rows
}

// Display the tier being edited. In particular a game's own value must not
// become the starting point for a change to the shared core default.
func (s *settingsCoreOptionsState) selection(o protocol.CoreOption) (uint, bool, string) {
	if s.gameID != "" && !s.editCore {
		if o.GameValue != nil {
			return *o.GameValue, true, ""
		}
		if o.CoreValue != nil {
			return *o.CoreValue, false, "Core"
		}
	} else if o.CoreValue != nil {
		return *o.CoreValue, true, ""
	}
	if o.GameValue != nil {
		return 0, false, "Default"
	}
	return o.Value, false, "Default"
}

func (a *App) settingsCoreOptionLocked(rowID string) (protocol.CoreOption, bool) {
	text, ok := strings.CutPrefix(rowID, settingsCoreOptionRowPrefix)
	if !ok || !a.coreOptionsCurrentLocked() {
		return protocol.CoreOption{}, false
	}
	for _, option := range a.coreOptions.options {
		if strconv.FormatUint(uint64(option.ID), 10) == text {
			return option, true
		}
	}
	return protocol.CoreOption{}, false
}

// A press during an exchange is dropped. Keep selection and writes bound
// to the same menu, including a cartridge change within one kit session.
func (a *App) handleLiveCoreOptionsLocked(cmd Command, rowID string) {
	st := &a.coreOptions
	if !a.savedCoreOptionsLocked() && !a.settingsCoreOptionsAvailableLocked() || st.busy || !a.coreOptionsCurrentLocked() {
		return
	}
	changeScope := cmd == CmdFilterNext || cmd == CmdFilterPrev
	if changeScope || rowID == coreOptionScopeRow {
		if st.gameID != "" && (changeScope || cmd == CmdLeft || cmd == CmdRight || cmd == CmdSelect) {
			st.editCore = !st.editCore
			a.settingsStatus = ""
		}
		return
	}
	option, ok := a.settingsCoreOptionLocked(rowID)
	if !ok || option.Disabled || len(option.Values) < 2 {
		return
	}
	n := uint(len(option.Values))
	value, custom, _ := st.selection(option)
	switch cmd {
	case CmdLeft:
		value = (value + n - 1) % n
	case CmdRight, CmdSelect:
		value = (value + 1) % n
	case CmdSortCycle:
		if !custom {
			return
		}
		value = 0
	default:
		return
	}
	req := protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: option.ID, Value: value}, Reset: cmd == CmdSortCycle}
	if !st.editCore {
		req.GameID = st.gameID
	}
	a.settingsStatus = ""
	a.requestCoreOptionsLocked(req)
}

func (a *App) refreshCoreOptionsLocked() {
	if !a.coreOptionsCurrentLocked() {
		a.coreOptions = settingsCoreOptionsState{busy: a.coreOptions.busy}
	}
	if !a.coreOptions.busy {
		// A cartridge may have changed since the workbench was last open.
		// Show only a freshly confirmed menu, including after a failed read.
		a.coreOptions.options = nil
		a.coreOptions.failed = false
		a.requestCoreOptionsLocked(protocol.CoreOptionsRequest{})
	}
}

func (a *App) requestCoreOptionsLocked(req protocol.CoreOptionsRequest) {
	saved := a.savedCoreOptionsLocked()
	if !saved && !a.settingsCoreOptionsAvailableLocked() {
		return
	}
	core, game := a.coreOptions.coreID, a.coreOptions.gameID
	prior, client, ctx := a.session, a.client, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	a.coreOptions.busy = true
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var got protocol.CoreOptions
		var err error
		for attempt := 0; ; attempt++ {
			if saved {
				got, err = client.SavedCoreOptions(ctx, protocol.SavedCoreOptionsRequest{CoreID: core, GameID: game, SetGame: req.GameID != "", Set: req.Set, Reset: req.Reset})
			} else {
				got, err = client.CoreOptions(ctx, prior, req)
			}
			if err == nil || attempt >= maxTransientBusyRetries || !isTransientHostBusy(err) {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(transientBusyRetryDelay):
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.coreOptions.busy = false
		if saved != a.savedCoreOptionsLocked() || saved && (core != a.coreOptions.coreID || game != a.coreOptions.gameID) ||
			!saved && !samePlayHIDSession(prior, a.session) {
			if a.settingsSection == settingsSectionCoreOptions {
				a.refreshCoreOptionsLocked()
			}
			return
		}
		if err != nil {
			a.coreOptions.failed = true
			a.coreOptions.session = prior
			a.settingsStatus = fmt.Sprintf("Core settings: %s", settingsStatusError(err))
			if req.Set != nil {
				// The core may hold the choice all the same.
				a.requestCoreOptionsLocked(protocol.CoreOptionsRequest{})
			} else {
				a.coreOptions.options = nil
				if !saved {
					a.coreOptions.gameID = ""
				}
			}
			return
		}
		inSection := a.settingsOpen && a.settingsSection == settingsSectionCoreOptions
		focused := a.focusedSettingsRowIDLocked()
		a.coreOptions.failed = false
		a.coreOptions.session = prior
		if a.coreOptions.gameID != got.GameID {
			a.coreOptions.editCore = false
		}
		a.coreOptions.gameID = got.GameID
		a.coreOptions.options = got.Options
		// One choice can show or hide others: keep the row the user is on.
		if inSection {
			a.focusSettingsRowLocked(focused)
			a.clampSettingsIndexLocked()
		}
	}()
}
