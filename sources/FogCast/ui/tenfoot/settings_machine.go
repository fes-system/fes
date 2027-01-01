package tenfoot

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The fes.machine.model words, as a core's options name them.
const (
	machineModelWord  = 0
	machineMemoryWord = 1
)

var machineModelLayout = protocol.MachineModelInterface().ID

// machineSettingsPanel is Settings → Core settings while no game runs on a
// kit with a host: the model and memory a family core's title starts with. The
// catalog entry names the choices and the kit keeps them per title.
type machineSettingsPanel struct {
	gen    uint64
	wanted string // title chosen in Game info or on a core's page
	// wantedCore opens on that core's first title when there is no wanted one.
	wantedCore string
	titles     []hostclient.CoreEntry
	title      int
	listed     bool
	busy       bool
	failure    string
	saved      *protocol.CoreData
}

func (a *App) machineSchemaLocked(coreID string) (coreoptions.Schema, bool) {
	e, ok, err := a.coreInfo.Get(coreID)
	if err != nil || !ok || e.Core.Options == nil || e.Core.Options.Layout != machineModelLayout {
		return coreoptions.Schema{}, false
	}
	return *e.Core.Options, true
}

// machineSettingsAvailableLocked reports whether an idle kit has a core with a
// model to choose.
func (a *App) machineSettingsAvailableLocked() bool {
	if a.coreProfiles.provider != nil || a.client == nil || a.session.State == "active" {
		return false
	}
	return slices.ContainsFunc(a.coreInfo.Presented(), func(c corecatalog.CoreV2) bool {
		return c.Options != nil && c.Options.Layout == machineModelLayout
	})
}

// machineSettingsShownLocked reports that Core settings is the machine panel,
// not an idle port's.
func (a *App) machineSettingsShownLocked() bool {
	return a.machineSettingsAvailableLocked() && !a.savedCoreOptionsLocked()
}

func (a *App) openMachineSettingsLocked() {
	p := &a.machineSettings
	*p = machineSettingsPanel{gen: p.gen + 1, wanted: p.wanted, wantedCore: p.wantedCore}
	client := a.client
	a.machineSettingsAsyncLocked(func(ctx context.Context) (func(), error) {
		library, err := client.CoreLibrary(ctx)
		if err != nil {
			return nil, err
		}
		return func() {
			p.listed = true
			for _, entry := range library.Entries {
				if _, ok := a.machineSchemaLocked(entry.CoreID); !ok {
					continue
				}
				if first := len(p.titles) == 0 || p.titles[p.title].CoreID != p.wantedCore; entry.GameID == p.wanted || first && entry.CoreID == p.wantedCore {
					p.title = len(p.titles)
				}
				p.titles = append(p.titles, entry)
			}
			a.readMachineSettingsLocked()
		}, nil
	})
}

func (a *App) readMachineSettingsLocked() {
	p := &a.machineSettings
	p.saved, p.failure = nil, ""
	if len(p.titles) == 0 {
		return
	}
	client, game := a.client, p.titles[p.title].GameID
	a.machineSettingsAsyncLocked(func(ctx context.Context) (func(), error) {
		saved, err := client.CoreEntrySettings(ctx, game)
		return func() { p.saved = &saved }, err
	})
}

// machineSettingsAsyncLocked runs one exchange at a time and drops the answer
// if the panel was opened again meanwhile.
func (a *App) machineSettingsAsyncLocked(call func(context.Context) (func(), error)) {
	p := &a.machineSettings
	p.busy = true
	gen, ctx := p.gen, a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		apply, err := call(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if gen != p.gen {
			return
		}
		p.busy = false
		if err != nil {
			p.failure = settingsStatusError(err)
			return
		}
		focused := a.focusedSettingsRowIDLocked()
		apply()
		if a.settingsOpen && a.settingsSection == settingsSectionCoreOptions {
			a.focusSettingsRowLocked(focused)
			a.clampSettingsIndexLocked()
		}
	}()
}

func machineWord(m protocol.MachineModelSettings, word int) uint16 {
	if word == machineMemoryWord {
		return m.Memory
	}
	return m.Model
}

func (a *App) machineSettingsRowsLocked() []SettingsRow {
	p := &a.machineSettings
	note := func(text string) SettingsRow {
		return SettingsRow{ID: "core-options-none", Label: "Core settings", Value: text}
	}
	switch {
	case len(p.titles) == 0 && p.failure != "":
		return []SettingsRow{note("unavailable · " + p.failure)}
	case !p.listed:
		return []SettingsRow{note("reading…")}
	case len(p.titles) == 0:
		return []SettingsRow{note("add a machine or a title first")}
	}
	entry := p.titles[p.title]
	rows := []SettingsRow{{ID: coreOptionTitleRow, Label: "Title", Value: entry.Title,
		Description: "Choose the title to change. Changes apply the next time it starts."}}
	switch {
	case p.saved == nil && p.failure != "":
		return append(rows, note("unavailable · "+p.failure))
	case p.saved == nil:
		return append(rows, note("reading…"))
	case p.saved.MachineModel == nil:
		return append(rows, note("this title's core has none"))
	}
	schema, _ := a.machineSchemaLocked(entry.CoreID)
	for _, option := range schema.Options {
		value, isDefault := "—", false
		for _, choice := range option.Choices {
			if choice.Value == machineWord(*p.saved.MachineModel, option.Word) {
				value, isDefault = choice.Label, choice.ID == option.Default
			}
		}
		rows = append(rows, SettingsRow{ID: coreOptionPrefix + option.Key, Label: option.Label, Value: value,
			Badge: option.Group, Description: option.Help, IsCustom: !isDefault})
	}
	return rows
}

func (a *App) handleMachineSettingsLocked(cmd Command, id string) {
	p := &a.machineSettings
	if p.busy || len(p.titles) == 0 {
		return
	}
	delta := 1
	switch cmd {
	case CmdLeft:
		delta = -1
	case CmdRight, CmdSelect, CmdSortCycle:
	default:
		return
	}
	a.settingsStatus = ""
	if id == coreOptionTitleRow {
		if n := len(p.titles); n > 1 && cmd != CmdSortCycle {
			p.title = (p.title + delta + n) % n
			a.readMachineSettingsLocked()
		}
		return
	}
	key, ok := strings.CutPrefix(id, coreOptionPrefix)
	if !ok || p.saved == nil || p.saved.MachineModel == nil {
		return
	}
	entry := p.titles[p.title]
	schema, _ := a.machineSchemaLocked(entry.CoreID)
	i := slices.IndexFunc(schema.Options, func(o coreoptions.Option) bool { return o.Key == key })
	if i < 0 {
		return
	}
	option, next := schema.Options[i], *p.saved.MachineModel
	at := slices.IndexFunc(option.Choices, func(c coreoptions.Choice) bool { return c.Value == machineWord(next, option.Word) })
	if cmd == CmdSortCycle {
		at = slices.IndexFunc(option.Choices, func(c coreoptions.Choice) bool { return c.ID == option.Default })
	} else {
		at = (max(at, 0) + delta + len(option.Choices)) % len(option.Choices)
	}
	value := option.Choices[at].Value
	if value == machineWord(next, option.Word) {
		return
	}
	switch option.Word {
	case machineModelWord:
		next.Model = value
	case machineMemoryWord:
		next.Memory = value
	default:
		return
	}
	client := a.client
	update := protocol.CoreSettingsUpdate{ExpectedPackageID: p.saved.PackageID, ExpectedRevision: p.saved.Revision, MachineModel: &next}
	a.machineSettingsAsyncLocked(func(ctx context.Context) (func(), error) {
		saved, err := client.SetCoreEntrySettings(ctx, entry.GameID, update)
		if err != nil {
			// Show what the kit holds now, with the reason.
			reason := "Core settings not saved · " + settingsStatusError(err)
			return func() {
				a.readMachineSettingsLocked()
				a.settingsStatus = reason
			}, nil
		}
		return func() { p.saved = &saved }, nil
	})
}
