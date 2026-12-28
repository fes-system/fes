package tenfoot

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

// controllerPlayerPortCount is how many players a port backend assigns
// unless it says otherwise.
const controllerPlayerPortCount = 4

// controllersNav is where each direction moves focus on the page: up,
// down, left, right. A slot that maps to itself stays put.
var controllersNav = [controllersFocusCount][4]int{
	0:                             {0, 1, 0, 2},
	1:                             {0, controllersFocusSwap, 1, 7},
	2:                             {2, 3, 0, 2},
	3:                             {2, 4, 0, 3},
	4:                             {3, 5, 0, 4},
	5:                             {4, 6, 1, 5},
	6:                             {5, 7, 1, 6},
	7:                             {6, controllersFocusReset, 1, 7},
	controllersFocusSwap:          {1, controllersFocusSwap, controllersFocusSwap, controllersFocusLearn},
	controllersFocusLearn:         {1, controllersFocusLearn, controllersFocusSwap, controllersFocusReset},
	controllersFocusReset:         {7, controllersFocusReset, controllersFocusLearn, controllersFocusSettingsChord},
	controllersFocusSettingsChord: {7, controllersFocusSettingsChord, controllersFocusReset, controllersFocusPlayerPort},
	controllersFocusPlayerPort:    {7, controllersFocusPlayerPort, controllersFocusSettingsChord, controllersFocusPlayerPort},
}

func (a *App) handleControllersLocked(cmd Command) {
	c := &a.controllers
	if _, ok := a.pads[c.pad]; !ok {
		a.closeControllersLocked()
		return
	}
	if c.learn.active {
		a.handleLearnLocked(cmd, time.Now())
		return
	}
	if c.picker.open {
		a.handleControllerPickerLocked(cmd)
		return
	}
	if c.portPicker.open {
		a.handleControllerPortPickerLocked(cmd)
		return
	}
	dir := -1
	switch cmd {
	case CmdUp:
		dir = 0
	case CmdDown:
		dir = 1
	case CmdLeft:
		dir = 2
	case CmdRight:
		dir = 3
	case CmdBack:
		if c.fromRoom {
			a.closeSettingsLocked()
			return
		}
		a.closeControllersLocked()
		a.focusSettingsRowLocked(settingsSectionRowPrefix + settingsSectionControllers)
		return
	case CmdSettings:
		a.closeSettingsLocked()
		return
	case CmdFilterPrev, CmdTabPrev:
		a.stepControllerPadLocked(-1)
		return
	case CmdFilterNext, CmdTab:
		a.stepControllerPadLocked(1)
		return
	case CmdSortCycle:
		if c.focus < len(padSources) {
			a.setPadTargetLocked(padSources[c.focus].code, padSources[c.focus].code)
		}
		return
	case CmdSelect:
		switch c.focus {
		case controllersFocusSwap:
			if status, ok := a.togglePadSwapLocked(c.pad); ok {
				c.status = status
			}
		case controllersFocusLearn:
			if !a.pads[c.pad].NoLearn {
				a.startLearnLocked(time.Now())
			}
		case controllersFocusReset:
			a.resetPadLocked()
		case controllersFocusSettingsChord:
			if status, ok := a.togglePadSettingsComboLocked(c.pad); ok {
				c.status = status
			}
		case controllersFocusPlayerPort:
			if a.padPorts != nil {
				idx := a.pads[c.pad].Player - 1
				if idx < 0 {
					idx = 0
				} else if idx >= a.padPortCount {
					idx = a.padPortCount - 1
				}
				c.portPicker.open = true
				c.portPicker.index = idx
				c.status = ""
			}
		default:
			c.picker.open = true
			c.picker.index = 0
			now := a.padEffectiveLocked()[padSources[c.focus].code]
			for i, t := range padTargets {
				if t.code == now {
					c.picker.index = i
				}
			}
			c.status = ""
		}
		return
	}
	if dir >= 0 {
		next := controllersNav[c.focus][dir]
		if next == controllersFocusLearn && a.pads[c.pad].NoLearn {
			if dir == 3 {
				next = controllersFocusReset
			} else if dir == 2 {
				next = controllersFocusSwap
			}
		}
		if next == controllersFocusPlayerPort && a.padPorts == nil {
			next = c.focus
		}
		c.focus = next
		c.status = ""
	}
}

func (a *App) handleControllerPickerLocked(cmd Command) {
	c := &a.controllers
	source := padSources[c.focus].code
	switch cmd {
	case CmdBack:
		c.picker.open = false
	case CmdSettings:
		a.closeSettingsLocked()
	case CmdSortCycle:
		c.picker.open = false
		a.setPadTargetLocked(source, source)
	case CmdSelect:
		c.picker.open = false
		a.setPadTargetLocked(source, padTargets[c.picker.index].code)
	case CmdUp, CmdDown, CmdLeft, CmdRight:
		c.picker.index = controllerPickerStep(c.picker.index, cmd)
	}
}

func (a *App) handleControllerPortPickerLocked(cmd Command) {
	c := &a.controllers
	switch cmd {
	case CmdBack:
		c.portPicker.open = false
	case CmdSettings:
		a.closeSettingsLocked()
	case CmdUp, CmdLeft:
		if c.portPicker.index > 0 {
			c.portPicker.index--
		}
	case CmdDown, CmdRight:
		if c.portPicker.index < a.padPortCount-1 {
			c.portPicker.index++
		}
	case CmdSelect:
		c.portPicker.open = false
		a.assignPadPlayerLocked(c.pad, c.portPicker.index+1)
	}
}

func padDisplayName(info PadInfo) string {
	if name := strings.TrimSpace(info.Name); name != "" {
		return name
	}
	return "Controller"
}

func (a *App) assignPadPlayerLocked(id int, target int) {
	c := &a.controllers
	if a.padPorts == nil {
		return
	}
	info, ok := a.pads[id]
	if !ok {
		return
	}
	label := padDisplayName(info)
	if info.Player == target {
		c.status = fmt.Sprintf("%s is already Player %d.", label, target)
		// It may hold the port by arrival order, or be Player 1 only while
		// it is alone. Choosing the player here makes it stay.
		if note := a.savePadPlayersLocked(info, PadInfo{}); note != "" {
			c.status = fmt.Sprintf("This pad is Player %d%s", target, note)
		}
		return
	}
	if err := a.padPorts.SetPlayerPort(id, target); err != nil {
		c.status = fmt.Sprintf("Not changed: %v", err)
		return
	}
	oldPlayer := info.Player
	var otherID int
	var otherInfo PadInfo
	otherFound := false
	for oid, oinfo := range a.pads {
		if oid != id && oinfo.Player == target {
			otherID = oid
			otherInfo = oinfo
			otherFound = true
			break
		}
	}
	info.Player = target
	a.pads[id] = info
	if otherFound {
		otherInfo.Player = oldPlayer
		a.pads[otherID] = otherInfo
	}
	a.padStateGen++
	switch {
	case otherFound && oldPlayer > 0:
		c.status = fmt.Sprintf("This pad is now Player %d, swapped with %s.", target, padDisplayName(otherInfo))
	case otherFound:
		c.status = fmt.Sprintf("This pad is now Player %d. %s moved to menus only.", target, padDisplayName(otherInfo))
	default:
		c.status = fmt.Sprintf("%s is now Player %d.", label, target)
	}
	if note := a.savePadPlayersLocked(info, otherInfo); note != "" {
		c.status = fmt.Sprintf("This pad is now Player %d%s", target, note)
	}
}

// savePadPlayersLocked remembers the players just given to pad and to the pad
// it swapped with, if any, and returns how to end the status when it
// could not. A menu-only pad keeps no choice, and no other pad keeps a player
// given away here.
func (a *App) savePadPlayersLocked(pad, other PadInfo) string {
	if pad.ID == "" {
		return ""
	}
	a.padProfilesLocked()
	if a.padProfilesUnread {
		return ", but not saved: FES could not read its settings."
	}
	previous := a.padPlayers
	players := map[string]int{}
	for id, player := range previous {
		if id != pad.ID && id != other.ID && player != pad.Player && player != other.Player {
			players[id] = player
		}
	}
	note := ""
	if pad.ID == other.ID {
		note = " until unplugged: FES can't tell these two pads apart."
	} else {
		players[pad.ID] = pad.Player
		if other.ID != "" && other.Player > 0 {
			players[other.ID] = other.Player
		}
	}
	a.padPlayers = players
	if err := a.persistPrefsLocked("controllers"); err != nil && !errors.Is(err, ErrPreferencesPending) {
		a.padPlayers = previous
		return ", but not saved: FES could not write its settings."
	}
	return note
}

// controllerPickerColumns is how many cells a picker group lays in a row.
var controllerPickerColumns = [3]int{5, 5, 6}

// controllerPickerCell is a target's group, row and column.
func controllerPickerCell(index int) (group, row, col int) {
	group = padTargets[index].group
	n := 0
	for i := 0; i < index; i++ {
		if padTargets[i].group == group {
			n++
		}
	}
	return group, n / controllerPickerColumns[group], n % controllerPickerColumns[group]
}

// controllerPickerStep moves through the picker's rows as they are laid
// out, keeping the column as near as the next row allows.
func controllerPickerStep(index int, cmd Command) int {
	switch cmd {
	case CmdLeft:
		if index > 0 {
			return index - 1
		}
	case CmdRight:
		if index < len(padTargets)-1 {
			return index + 1
		}
	case CmdUp, CmdDown:
		group, row, col := controllerPickerCell(index)
		frac := (float64(col) + 0.5) / float64(controllerPickerColumns[group])
		best, bestGap := index, 2.0
		step := 1
		if cmd == CmdUp {
			step = -1
		}
		// The next laid-out row is the first one met walking that way.
		wantGroup, wantRow := -1, -1
		for i := index + step; i >= 0 && i < len(padTargets); i += step {
			g, r, c := controllerPickerCell(i)
			if g == group && r == row {
				continue
			}
			if wantGroup < 0 {
				wantGroup, wantRow = g, r
			}
			if g != wantGroup || r != wantRow {
				break
			}
			gap := (float64(c)+0.5)/float64(controllerPickerColumns[g]) - frac
			if gap < 0 {
				gap = -gap
			}
			if gap < bestGap {
				best, bestGap = i, gap
			}
		}
		return best
	}
	return index
}

// padEffectiveLocked is what each rebindable button of the shown pad sends.
func (a *App) padEffectiveLocked() map[remoteinput.Code]remoteinput.Code {
	remap := a.padRemapLocked(a.pads[a.controllers.pad].GUID)
	sends := map[remoteinput.Code]remoteinput.Code{}
	for _, s := range padSources {
		sends[s.code] = remap.Target(s.code)
	}
	return sends
}

// padEssential are the controls FES menus cannot do without.
var padEssential = []remoteinput.Code{remoteinput.ButtonA, remoteinput.ButtonB}

// setPadTargetLocked makes a button of the shown pad send target. The one
// other button that sent target takes over what this one sent, so a rebind
// moves a control rather than doubling it. Nothing changes if that would
// leave Confirm or Back without a button.
func (a *App) setPadTargetLocked(source, target remoteinput.Code) {
	c := &a.controllers
	sends := a.padEffectiveLocked()
	old := sends[source]
	if old == target {
		return
	}
	var others []remoteinput.Code
	for _, s := range padSources {
		if s.code != source && sends[s.code] == target {
			others = append(others, s.code)
		}
	}
	if len(others) == 1 {
		sends[others[0]] = old
	}
	sends[source] = target
	sent := func(code remoteinput.Code) bool {
		for _, s := range padSources {
			if sends[s.code] == code {
				return true
			}
		}
		return false
	}
	for _, need := range padEssential {
		if sent(need) {
			continue
		}
		c.status = fmt.Sprintf("Not changed: no button would send %s, and FES menus need it. Give %s to another button first.",
			padTargetLabel(need), padTargetLabel(need))
		return
	}
	info := a.pads[c.pad]
	profile := a.padProfilesLocked()[info.GUID]
	preset, err := inputmap.NewRemapper(inputmap.Profile{Preset: profile.Preset})
	if err != nil {
		profile.Preset = ""
		preset = nil
	}
	bindings := map[string]string{}
	for from, to := range profile.Bindings {
		bindings[from] = to
	}
	for _, s := range padSources {
		name := inputmap.Name(s.code)
		delete(bindings, name)
		if sends[s.code] != preset.Target(s.code) {
			bindings[name] = inputmap.Name(sends[s.code])
		}
	}
	profile.Bindings = bindings
	if !a.savePadProfileLocked(info.GUID, profile) {
		return
	}
	c.status = fmt.Sprintf("%s now sends %s.", padSourceLabel(source), padTargetLabel(target))
	if len(others) == 1 {
		c.status += fmt.Sprintf(" %s took %s.", padSourceLabel(others[0]), padTargetLabel(old))
	}
}

func padSourceLabel(code remoteinput.Code) string {
	for _, s := range padSources {
		if s.code == code {
			return s.label
		}
	}
	return "?"
}

// togglePadSwapLocked turns Swap A / B on or off for pad id and says
// which, or reports false with the reason in the Controllers status.
func (a *App) togglePadSwapLocked(id int) (string, bool) {
	info := a.pads[id]
	profile := a.padProfilesLocked()[info.GUID]
	bindings := map[string]string{}
	for from, to := range profile.Bindings {
		bindings[from] = to
	}
	delete(bindings, inputmap.Name(remoteinput.ButtonA))
	delete(bindings, inputmap.Name(remoteinput.ButtonB))
	profile.Bindings = bindings
	if profile.Preset == inputmap.PresetSwapAB {
		profile.Preset = ""
	} else {
		profile.Preset = inputmap.PresetSwapAB
	}
	if !a.savePadProfileLocked(info.GUID, profile) {
		return a.controllers.status, false
	}
	if profile.Preset != "" {
		return "Swap A / B is on: the right-hand button confirms.", true
	}
	return "Swap A / B is off.", true
}

func padSettingsComboEnabled(info PadInfo, profile inputmap.Profile) bool {
	switch profile.SettingsCombo {
	case inputmap.SettingsComboSelectStart:
		return true
	case inputmap.SettingsComboOff:
		return false
	default:
		return info.NoGuide
	}
}

func (a *App) togglePadSettingsComboLocked(id int) (string, bool) {
	info := a.pads[id]
	profile := a.padProfilesLocked()[info.GUID]
	enabled := !padSettingsComboEnabled(info, profile)
	if enabled == info.NoGuide {
		profile.SettingsCombo = inputmap.SettingsComboAuto
	} else if enabled {
		profile.SettingsCombo = inputmap.SettingsComboSelectStart
	} else {
		profile.SettingsCombo = inputmap.SettingsComboOff
	}
	if !a.savePadProfileLocked(info.GUID, profile) {
		return a.controllers.status, false
	}
	if enabled {
		return "Select + Start opens Settings in menus.", true
	}
	return "Only Guide opens Settings.", true
}

func (a *App) resetPadLocked() {
	info := a.pads[a.controllers.pad]
	if _, ok := a.padProfilesLocked()[info.GUID]; !ok {
		a.controllers.status = "This pad already uses its own layout."
		return
	}
	if a.savePadProfileLocked(info.GUID, inputmap.Profile{}) {
		a.controllers.status = "This pad is back to its own layout."
	}
}

// savePadProfileLocked saves a pad's profile, dropping an empty one, and
// applies it to every attached pad with that GUID.
func (a *App) savePadProfileLocked(guid string, profile inputmap.Profile) bool {
	profiles := a.padProfilesLocked()
	if a.padProfilesUnread {
		a.controllers.status = "Not saved: FES could not read its settings file."
		return false
	}
	previous, hadPrevious := profiles[guid]
	if len(profile.Bindings) == 0 {
		profile.Bindings = nil
	}
	if profile.Mapping == "" && profile.Preset == "" && profile.SettingsCombo == "" && profile.Bindings == nil {
		delete(profiles, guid)
	} else {
		profiles[guid] = profile
	}
	if err := a.persistPrefsLocked("controllers"); err != nil && !errors.Is(err, ErrPreferencesPending) {
		if hadPrevious {
			profiles[guid] = previous
		} else {
			delete(profiles, guid)
		}
		a.controllers.status = "Not saved: controller settings could not be written."
		return false
	}
	a.padProfileGen++
	a.padStateGen++
	for id, info := range a.pads {
		if info.GUID == guid {
			a.refreshPadPromptsLocked(id)
		}
	}
	return true
}
