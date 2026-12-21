package tenfoot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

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
}

func (a *App) settingsCoreOptionsAvailableLocked() bool {
	return a.client != nil && a.session.State == "active" && hostclient.CoreOptionsCapable(a.session.CorePackage)
}

func (a *App) settingsCoreOptionsRowsLocked() []SettingsRow {
	note := func(text string) []SettingsRow {
		return []SettingsRow{{ID: "core-options-none", Label: "Core settings", Value: text}}
	}
	st := &a.coreOptions
	switch {
	case !a.settingsCoreOptionsAvailableLocked():
		return note("no game running")
	case !samePlayHIDSession(st.session, a.session) || st.options == nil && !st.failed:
		return note("reading…")
	case st.options == nil:
		return note("unavailable")
	case len(st.options) == 0:
		return note("this core has none")
	}
	rows := make([]SettingsRow, 0, len(st.options))
	for _, option := range st.options {
		value := "—"
		if option.Value < uint(len(option.Values)) {
			value = option.Values[option.Value]
		}
		description := option.Page
		if option.NextLaunch {
			description = "A change applies the next time a game starts."
		}
		if option.Disabled {
			description = "Not available with this game or these settings."
		}
		rows = append(rows, SettingsRow{ID: settingsCoreOptionRowPrefix + strconv.FormatUint(uint64(option.ID), 10),
			Label: option.Label, Value: value, Description: description})
	}
	return rows
}

func (a *App) settingsCoreOptionLocked(rowID string) (protocol.CoreOption, bool) {
	text, ok := strings.CutPrefix(rowID, settingsCoreOptionRowPrefix)
	if !ok || !samePlayHIDSession(a.coreOptions.session, a.session) {
		return protocol.CoreOption{}, false
	}
	for _, option := range a.coreOptions.options {
		if strconv.FormatUint(uint64(option.ID), 10) == text {
			return option, true
		}
	}
	return protocol.CoreOption{}, false
}

// stepCoreOptionLocked moves a setting to its next or previous value. The core
// takes it at once, or at the next launch if it says so; a press during that exchange is dropped.
func (a *App) stepCoreOptionLocked(option protocol.CoreOption, cmd Command) {
	n := uint(len(option.Values))
	value := option.Value
	switch cmd {
	case CmdLeft:
		value = (value + n - 1) % n
	case CmdRight, CmdSelect:
		value = (value + 1) % n
	default:
		return
	}
	if option.Disabled || a.coreOptions.busy {
		return
	}
	a.requestCoreOptionsLocked(&protocol.CoreOptionChange{ID: option.ID, Value: value})
}

func (a *App) refreshCoreOptionsLocked() {
	if !samePlayHIDSession(a.coreOptions.session, a.session) {
		a.coreOptions = settingsCoreOptionsState{busy: a.coreOptions.busy}
	}
	if !a.coreOptions.busy {
		a.requestCoreOptionsLocked(nil)
	}
}

func (a *App) requestCoreOptionsLocked(change *protocol.CoreOptionChange) {
	if !a.settingsCoreOptionsAvailableLocked() {
		return
	}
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
			got, err = client.CoreOptions(ctx, prior, protocol.CoreOptionsRequest{Set: change})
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
		if !samePlayHIDSession(prior, a.session) {
			if a.settingsSection == settingsSectionCoreOptions {
				a.refreshCoreOptionsLocked()
			}
			return
		}
		if err != nil {
			a.coreOptions.failed = true
			a.coreOptions.session = prior
			a.settingsStatus = fmt.Sprintf("Core settings: %s", settingsStatusError(err))
			if change != nil {
				// The core may hold the choice all the same.
				a.requestCoreOptionsLocked(nil)
			}
			return
		}
		inSection := a.settingsOpen && a.settingsSection == settingsSectionCoreOptions
		focused := a.focusedSettingsRowIDLocked()
		a.coreOptions.failed = false
		a.coreOptions.session = prior
		a.coreOptions.options = got.Options
		// One choice can show or hide others: keep the row the user is on.
		if inSection {
			a.focusSettingsRowLocked(focused)
			a.clampSettingsIndexLocked()
		}
	}()
}
