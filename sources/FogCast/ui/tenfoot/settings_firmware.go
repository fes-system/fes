package tenfoot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// settingsFirmwareFamily is one Settings firmware row: a catalog family
// with the shown models whose entry names a user-supplied firmware file.
type settingsFirmwareFamily struct {
	ID, Label string
	Cores     []string
}

// settingsFirmwareFamiliesLocked lists the families, in catalog order, with
// the family IDs and labels the workbenches give the firmware card
// (stdlib/systems.lua builds both from the same presentations). A core is
// listed when the current view shows it and its saved entry says which
// firmware file a user supplies; a kit with no catalog store lists none.
func (a *App) settingsFirmwareFamiliesLocked() []settingsFirmwareFamily {
	var families []settingsFirmwareFamily
	index := map[string]int{}
	for _, core := range a.coreInfo.Presented() {
		if core.MediaProfile.FirmwareFile == "" || (!a.allCores && !a.coreReleased(core.CoreID)) {
			continue
		}
		id := core.FamilyID
		if id == "" {
			id = core.CoreID
		}
		i, ok := index[id]
		if !ok {
			label := core.Presentation.FamilyLabel
			if label == "" {
				label = core.Label
			}
			i, index[id] = len(families), len(families)
			families = append(families, settingsFirmwareFamily{ID: id, Label: label})
		}
		families[i].Cores = append(families[i].Cores, core.CoreID)
	}
	return families
}

// settingsFirmware is the host's bundled firmware list, fetched as Settings
// opens.
type settingsFirmware struct {
	Known   bool
	Err     bool
	Bundled []protocol.BundledFirmware
}

func (a *App) fetchSettingsFirmwareLocked() {
	a.settingsFirmware = settingsFirmware{}
	if a.client == nil {
		return
	}
	gen := a.settingsGen
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	client := a.client
	go func() {
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		bundled, err := client.BundledFirmware(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.settingsGen != gen {
			return
		}
		a.settingsFirmware = settingsFirmware{Known: true, Err: err != nil, Bundled: bundled}
	}()
}

func (a *App) settingsFirmwareRowsLocked() []SettingsRow {
	families := a.settingsFirmwareFamiliesLocked()
	rows := make([]SettingsRow, 0, len(families))
	for i, family := range families {
		rows = append(rows, SettingsRow{ID: fmt.Sprintf("firmware-%d", i), Label: family.Label, Value: a.settingsFirmwareValueLocked(family.Cores)})
	}
	return rows
}

// settingsFirmwareValueLocked says whether a family's models start with
// firmware that comes with FES or need the user's files.
func (a *App) settingsFirmwareValueLocked(cores []string) string {
	switch {
	case !a.settingsFirmware.Known:
		return "Checking…"
	case a.settingsFirmware.Err:
		return "Unavailable"
	}
	var names []string
	seen := map[string]bool{}
	builtIn := 0
	for _, core := range cores {
		fw, ok := bundledForModel(a.settingsFirmware.Bundled, firmwareCardModel{CoreID: core})
		if !ok {
			continue
		}
		builtIn++
		if !seen[fw.Name] {
			seen[fw.Name] = true
			names = append(names, fw.Name)
		}
	}
	switch {
	case builtIn == 0:
		return "Needs your files"
	case builtIn < len(cores):
		return fmt.Sprintf("Built in for %d of %d models", builtIn, len(cores))
	case len(names) == 1:
		return "Built in  ·  " + names[0]
	}
	return "Built in"
}

// settingsFirmwareSummaryLocked names the families that need the user's
// files, for the section list.
func (a *App) settingsFirmwareSummaryLocked() string {
	if !a.settingsFirmware.Known || a.settingsFirmware.Err {
		return a.settingsFirmwareValueLocked(nil)
	}
	families := a.settingsFirmwareFamiliesLocked()
	if len(families) == 0 {
		return "No systems need firmware files"
	}
	var needs []string
	partial := 0
	for _, family := range families {
		switch value := a.settingsFirmwareValueLocked(family.Cores); {
		case value == "Needs your files":
			needs = append(needs, family.Label)
		case strings.HasPrefix(value, "Built in for "):
			partial++
		}
	}
	switch {
	case len(needs) == 0 && partial == 0:
		return "Built in"
	case len(needs) == 1 && partial == 0:
		return needs[0] + " needs your files"
	}
	return "Some models need your files"
}

// openSettingsFirmwareCardLocked shows a family's firmware card over
// Settings, as the workbench's Firmware button does. Closing it returns to
// Settings.
func (a *App) openSettingsFirmwareCardLocked(index int) {
	families := a.settingsFirmwareFamiliesLocked()
	if index < 0 || index >= len(families) {
		return
	}
	family := families[index]
	a.openFirmwareCardLocked(rooms.Action{CoreID: family.Cores[0], FamilyID: family.ID, FamilyLabel: family.Label, CoreIDs: family.Cores})
}
