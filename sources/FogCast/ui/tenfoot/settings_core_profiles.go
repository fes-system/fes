package tenfoot

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/coreoptions"
)

const (
	coreOptionCoreRow  = "core-picker"
	coreOptionTitleRow = "core-title"
	coreOptionScopeRow = "core-scope"
	coreOptionPrefix   = settingsCoreOptionRowPrefix
)

type coreOptionsPanel struct {
	provider    func() []coreoptions.Target
	cores       [][]coreoptions.Target
	core, title int
	scope       coreoptions.Scope
	profiles    coreoptions.Profiles
}

// SetCoreOptions connects the installed cores' option descriptions before Start.
// The provider returns a read-only snapshot from memory, with or without the
// App lock held. It must not perform I/O or call back into the App.
func (a *App) SetCoreOptions(provider func() []coreoptions.Target) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.coreProfiles.provider = provider
}

// Refresh at Settings entry, before closing Game info. Keep the identities
// stable throughout editing, even if the catalog changes under the menu.
func (a *App) refreshCoreProfilesLocked() bool {
	p := &a.coreProfiles
	p.cores, p.core, p.title, p.scope = nil, 0, 0, coreoptions.Core
	if p.provider == nil {
		return false
	}
	d := a.detailPlayLocked()
	byCore := make(map[string]int)
	for _, target := range p.provider() {
		if target.CoreID == "" || len(target.Schema.Options) == 0 {
			continue
		}
		i, found := byCore[target.CoreID]
		if !found {
			i = len(p.cores)
			byCore[target.CoreID] = i
			p.cores = append(p.cores, nil)
		}
		if d.GameID != "" && target.GameID == d.GameID {
			p.core, p.title, p.scope = i, len(p.cores[i]), coreoptions.Game
		} else if d.GameID == "" && target.CoreID == d.CoreID {
			p.core = i
		}
		p.cores[i] = append(p.cores[i], target)
	}
	return p.scope == coreoptions.Game
}

// Use the latest preferences when entering the editor, including a queued
// store's in-memory changes. Never read the filesystem while drawing rows.
func (a *App) loadCoreProfilesLocked() error {
	if a.preferenceStore == nil && a.prefsPath == "" {
		a.prefsPath = defaultPrefsPath()
	}
	prefs, err := a.readPreferencesLocked()
	if err != nil && !(a.preferenceStore == nil && errors.Is(err, fs.ErrNotExist)) {
		return err
	}
	a.coreProfiles.profiles = prefs.CoreOptions
	return nil
}

func coreOptionScopeLabel(scope coreoptions.Scope) string {
	switch scope {
	case coreoptions.Game:
		return "This game"
	case coreoptions.Disk:
		return "Hard disk"
	case coreoptions.Core:
		return "Core"
	default:
		return "Default"
	}
}

func (p *coreOptionsPanel) rows() []SettingsRow {
	if len(p.cores) == 0 {
		return nil
	}
	t := p.cores[p.core][p.title]
	scopeHelp := "Use these settings for all titles on this core. A disk or game can override them."
	scopeName := coreOptionScopeLabel(p.scope)
	switch p.scope {
	case coreoptions.Game:
		scopeHelp = "Change only this title. Unset options follow the hard disk or core."
	case coreoptions.Disk:
		scopeHelp = "Share these settings across titles using this hard disk. A game can override them."
		if t.DiskName != "" {
			scopeName += " · " + t.DiskName
		}
	}
	rows := []SettingsRow{
		{ID: coreOptionCoreRow, Label: "Core", Value: t.CoreName, Description: "Choose an installed core to edit its defaults."},
		{ID: coreOptionTitleRow, Label: "Title", Value: t.Title, Description: "Choose the title to customise. Use Scope to edit shared settings."},
		{ID: coreOptionScopeRow, Label: "Scope", Value: scopeName, Description: scopeHelp},
	}
	for _, option := range t.Schema.Options {
		choice, source := p.profiles.Resolve(t, p.scope, option)
		row := SettingsRow{
			ID: coreOptionPrefix + option.Key, Label: option.Label, Value: choice.Label,
			Badge: option.Group, Description: option.Help, IsCustom: source == p.scope,
		}
		if !row.IsCustom {
			row.InheritedFrom = coreOptionScopeLabel(source)
		}
		if p.scope != coreoptions.Game {
			if actual, from := p.profiles.Resolve(t, coreoptions.Game, option); from != source {
				row.Description = strings.TrimSpace(coreOptionScopeLabel(from) + " overrides this with " + actual.Label + ". " + option.Help)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func (a *App) handleCoreProfilesLocked(cmd Command, id string) {
	p := &a.coreProfiles
	t := p.cores[p.core][p.title]
	delta := 1
	switch cmd {
	case CmdFilterNext, CmdFilterPrev:
		id = coreOptionScopeRow
		if cmd == CmdFilterPrev {
			delta = -1
		}
	case CmdLeft:
		delta = -1
	case CmdRight, CmdSelect:
	case CmdSortCycle:
		if !strings.HasPrefix(id, coreOptionPrefix) {
			return
		}
	default:
		return
	}
	a.settingsStatus = ""
	switch id {
	case coreOptionCoreRow:
		if len(p.cores) > 1 {
			p.core = (p.core + delta + len(p.cores)) % len(p.cores)
			p.title, p.scope = 0, coreoptions.Core
		}
	case coreOptionTitleRow:
		titles := p.cores[p.core]
		if len(titles) > 1 {
			p.title = (p.title + delta + len(titles)) % len(titles)
			p.scope = coreoptions.Game
			if titles[p.title].GameID == "" {
				p.scope = coreoptions.Core
			}
		}
	case coreOptionScopeRow:
		scopes := []coreoptions.Scope{coreoptions.Core}
		if t.DiskID != "" {
			scopes = append(scopes, coreoptions.Disk)
		}
		if t.GameID != "" {
			scopes = append(scopes, coreoptions.Game)
		}
		p.scope = scopes[(slices.Index(scopes, p.scope)+delta+len(scopes))%len(scopes)]
	default:
		for _, option := range t.Schema.Options {
			if id == coreOptionPrefix+option.Key {
				a.changeCoreOptionLocked(t, option, delta, cmd == CmdSortCycle)
				return
			}
		}
	}
}

func (a *App) changeCoreOptionLocked(t coreoptions.Target, option coreoptions.Option, delta int, reset bool) {
	p := &a.coreProfiles
	cur, source := p.profiles.Resolve(t, p.scope, option)
	next := ""
	if reset {
		if source != p.scope {
			return
		}
	} else {
		i := slices.Index(option.Choices, cur)
		if i < 0 {
			return
		}
		n := len(option.Choices)
		next = option.Choices[(i+delta+n)%n].ID
	}
	updated := p.profiles.Clone()
	if err := updated.Set(t, p.scope, option, next); err != nil {
		a.settingsStatus = err.Error()
		return
	}
	previous := p.profiles
	p.profiles = updated
	if err := a.persistPrefsLocked("core-options"); err != nil && !errors.Is(err, ErrPreferencesPending) {
		// A store may retain a pending change after a checkpoint fails.
		// Show the same value it would use at launch.
		if a.loadCoreProfilesLocked() != nil {
			p.profiles = previous
		}
		a.settingsStatus = "Core settings not saved · " + err.Error()
	}
}
