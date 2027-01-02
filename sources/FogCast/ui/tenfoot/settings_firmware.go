package tenfoot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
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
// listed when it is installed, the current view shows it and its saved entry
// says which firmware file a user supplies; a kit with no catalog store lists
// none.
func (a *App) settingsFirmwareFamiliesLocked() []settingsFirmwareFamily {
	var families []settingsFirmwareFamily
	index := map[string]int{}
	for _, core := range a.coreInfo.Presented() {
		if core.MediaProfile.FirmwareFile == "" || a.settingsFirmware.removed(core.CoreID) || (!a.allCores && !a.coreReleased(core.CoreID)) {
			continue
		}
		if _, ok := protocol.SystemBIOSForCore(core.CoreID); ok {
			continue // listed as a system BIOS, even if the catalog names a file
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
	// Installed are the cores on this FES, or nil when they are not known.
	Installed []localcores.Core
}

// removed reports whether core is known not to be on this FES. A removed
// core's catalog entry stays saved, so the entry alone does not say.
func (f settingsFirmware) removed(core string) bool {
	return f.Installed != nil && !slices.ContainsFunc(f.Installed, func(c localcores.Core) bool { return c.CoreID == core })
}

// needsNone reports whether core's installed package takes no firmware file,
// such as a ZX81 with its ROM in the bitstream (dropUnneededFirmware).
func (f settingsFirmware) needsNone(core string) bool {
	return slices.ContainsFunc(f.Installed, func(c localcores.Core) bool { return c.CoreID == core && takesNoFirmware(c) })
}

func (a *App) fetchSettingsFirmwareLocked() {
	a.settingsFirmware = settingsFirmware{}
	a.biosFiles = biosFilesState{Gen: a.biosFiles.Gen + 1}
	a.refreshBIOSFilesLocked()
	if a.client == nil && a.localCores == nil {
		return
	}
	gen := a.settingsGen
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	client, local := a.client, a.localCores
	go func() {
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		var bundled []protocol.BundledFirmware
		var err error
		if client != nil {
			bundled, err = client.BundledFirmware(ctx)
		}
		var installed []localcores.Core // while nil, a row goes by the catalog alone
		if local != nil {
			if listed, listErr := local.List(ctx); listErr == nil {
				installed = append([]localcores.Core{}, listed...)
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.settingsGen != gen {
			return
		}
		a.settingsFirmware = settingsFirmware{Known: client != nil, Err: err != nil, Bundled: bundled, Installed: installed}
	}()
}

func (a *App) settingsFirmwareRowsLocked() []SettingsRow {
	families := a.settingsFirmwareFamiliesLocked()
	rows := make([]SettingsRow, 0, len(families))
	for i, family := range families {
		rows = append(rows, SettingsRow{ID: fmt.Sprintf("firmware-%d", i), Label: family.Label, Value: a.settingsFirmwareValueLocked(family.Cores)})
	}
	for _, spec := range a.settingsSystemBIOSesLocked() {
		rows = append(rows, SettingsRow{ID: settingsSystemBIOSRowPrefix + string(spec.System), Label: spec.Name,
			Value: a.systemBIOSValueLocked(spec), Description: a.systemBIOSDescriptionLocked(spec)})
	}
	if len(rows) == 0 {
		// A section without rows can't be drawn, so the page says why it is empty.
		summary, _, _ := a.settingsFirmwareSummaryLocked()
		rows = append(rows, SettingsRow{ID: settingsFirmwareNoneRow, Label: "Firmware files", Value: summary,
			Description: "A system that needs a firmware or BIOS file from you is listed here once it is installed."})
	}
	if a.hasBIOSFoldersLocked() {
		rows = append([]SettingsRow{{ID: settingsBIOSFoldersRow, Label: "BIOS folders", Value: a.biosFoldersValueLocked(),
			Description: "FES takes the files it needs from your BIOS folders by itself. It finds a folder named BIOS beside your games. If yours is somewhere else, such as on another network share, add it here."}}, rows...)
	}
	return rows
}

// settingsBIOSFoldersRow opens the BIOS folder picker.
const settingsBIOSFoldersRow = "bios-folders"

func (a *App) hasBIOSFoldersLocked() bool {
	return (a.kitHost && !a.nativeLocalOnly || a.nativeBIOS != nil) && a.client != nil && a.settingsHostRowsLocked()
}

// biosFoldersValueLocked names the one BIOS folder, or says how many there
// are. One that can't be read comes first, as its files look missing.
func (a *App) biosFoldersValueLocked() string {
	s := a.biosFiles
	if !s.Known {
		return "Checking…"
	}
	if s.Folders == nil {
		return "Add a network share, USB drive or folder"
	}
	reading := false
	for _, folder := range s.Folders {
		if folder.State == "offline" {
			return "Can't be read now  ·  " + a.gamesMountPathLocked(folder.Path)
		}
		reading = reading || folder.State == "reading"
	}
	value := pluralCount(len(s.Folders), "folder", "folders")
	switch len(s.Folders) {
	case 0:
		return "None found  ·  add one"
	case 1:
		value = a.gamesMountPathLocked(s.Folders[0].Path)
	}
	if reading {
		return "Reading  ·  " + value
	}
	return value
}

// settingsFirmwareNoneRow is the only row while no installed core needs a file.
const settingsFirmwareNoneRow = "firmware-none"

// settingsSystemBIOSRowPrefix starts the row of a system whose BIOS the host
// reads from a BIOS folder by itself (protocol.SystemBIOSes).
const settingsSystemBIOSRowPrefix = "system-bios-"

// settingsSystemBIOSesLocked are the systems whose BIOS the host reads from
// the BIOS folder of their games folder, for the installed cores.
func (a *App) settingsSystemBIOSesLocked() []protocol.SystemBIOS {
	var out []protocol.SystemBIOS
	for _, spec := range protocol.SystemBIOSes {
		// The package inventory is available even before the catalog
		// record arrives, and on a card with no catalog store.
		if len(a.systemBIOSFilesLocked(spec)) > 0 {
			out = append(out, spec)
			continue
		}
		for _, core := range spec.Cores {
			if a.settingsFirmware.removed(core) {
				continue
			}
			_, known, err := a.coreInfo.Get(core)
			if a.localInstalled[core] != "" || (err == nil && known && (a.allCores || a.coreReleased(core))) {
				out = append(out, spec)
				break
			}
		}
	}
	return out
}

func (a *App) unavailableBIOSCardLocked() string {
	if a.settingsStorageAvailableLocked() {
		return "FES needs a writable SD data partition. Check Settings › Storage."
	}
	return "Check that the SD card's data partition is writable, then restart FES."
}

// systemBIOSDescriptionLocked says which files to put where, and where the
// games page is.
func (a *App) systemBIOSDescriptionLocked(spec protocol.SystemBIOS) string {
	var files []string
	for _, part := range spec.Parts {
		name := part.Label
		if len(part.Names) > 0 {
			name = strings.Join(part.Names, " or ")
		}
		if part.Optional {
			name += " (optional)"
		}
		files = append(files, name)
	}
	if a.nativeLocalOnly {
		if a.nativeBIOS == nil {
			return a.unavailableBIOSCardLocked()
		}
		return "Open this row to choose a file from the SD card. FES needs " + strings.Join(files, ", ") + "."
	}
	text := "FES reads the " + spec.Name + " BIOS from the BIOS folder of your " + spec.Name + " games folder: " + strings.Join(files, ", ") + ". Add"
	if a.kitHost {
		text = "FES finds the " + spec.Name + " BIOS in a BIOS folder beside your Games folder, or in the BIOS folder of your " + spec.Name + " games folder: " + strings.Join(files, ", ") +
			". For a BIOS folder somewhere else, use BIOS folders above. Open this row to add a single file, or add"
	}
	text += " it from a browser on the games page"
	if a.storage.page.Port != 0 {
		text += ", " + a.contentPageValueLocked()
	}
	text += "."
	if spec.Hint != "" {
		text += " Tip: " + spec.Hint + "."
	}
	return text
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
	builtIn, own, lacking := 0, 0, 0
	for _, core := range cores {
		if a.settingsFirmware.needsNone(core) {
			builtIn++
			continue
		}
		fw, ok := bundledForModel(a.settingsFirmware.Bundled, firmwareCardModel{CoreID: core})
		if !ok {
			if a.ownFirmwareLocked(core) {
				own++
			} else if a.lacksFirmwareLocked(core) {
				lacking++
			}
			continue
		}
		builtIn++
		if !seen[fw.Name] {
			seen[fw.Name] = true
			names = append(names, fw.Name)
		}
	}
	switch {
	case own > 0 && lacking > 0:
		return fmt.Sprintf("Ready for %d of %d models", builtIn+own, builtIn+own+lacking)
	case own > 0:
		return "Ready  ·  your own files"
	case builtIn == 0:
		return "Needs your files"
	case builtIn < len(cores):
		return fmt.Sprintf("Built in for %d of %d models", builtIn, len(cores))
	case len(names) == 1:
		return "Built in  ·  " + names[0]
	}
	return "Built in"
}

// The tile, description and alert all use the same inventory. Ready BIOS
// files can be the player's own, and more than one system can need one.
func (a *App) settingsFirmwareSummaryLocked() (summary, badge string, alert bool) {
	families := a.settingsFirmwareFamiliesLocked()
	bioses := a.settingsSystemBIOSesLocked()
	if a.nativeLocalOnly && a.nativeBIOS == nil && len(bioses) > 0 {
		return "Check the SD card data partition", "Card unavailable", true
	}
	// The native BIOS inventory is independent of the host's bundled ROMs, and
	// FesOS has no host to wait for.
	hostless := (a.client == nil || a.nativeLocalOnly) && len(families) == 0
	if !hostless && (!a.settingsFirmware.Known || a.settingsFirmware.Err) {
		state := a.settingsFirmwareValueLocked(nil)
		return state, state, false
	}
	if len(families) == 0 && len(bioses) == 0 {
		return "No systems need firmware files", "None", false
	}
	var needs []string
	badge = "Add files"
	for _, spec := range bioses {
		if a.hasBIOSPickerLocked() {
			switch {
			case !a.biosFiles.Known || a.biosFiles.Err:
				return a.systemBIOSValueLocked(spec), "BIOS", false
			case !missingBIOSFiles(a.systemBIOSFilesLocked(spec)):
				continue
			case a.biosFiles.List.Reading:
				return a.systemBIOSValueLocked(spec), "BIOS", false
			}
			badge = "Add BIOS"
		}
		needs = append(needs, spec.Name)
	}
	partial := 0
	for _, family := range families {
		switch value := a.settingsFirmwareValueLocked(family.Cores); {
		case value == "Needs your files":
			needs = append(needs, family.Label)
		case strings.HasPrefix(value, "Built in for "), strings.HasPrefix(value, "Ready for "):
			partial++
		}
	}
	switch {
	case len(needs) == 0 && partial == 0:
		return "Ready", "Ready", false
	case len(needs) == 1 && partial == 0:
		return needs[0] + " needs your files", badge, true
	}
	return "Some models need your files", badge, true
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
