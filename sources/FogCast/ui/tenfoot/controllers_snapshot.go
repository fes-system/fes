package tenfoot

import (
	"fmt"
	"sort"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func (a *App) controllersSnapshotLocked() ControllersSnapshot {
	c := a.controllers
	info, ok := a.pads[c.pad]
	if !c.open || !ok {
		return ControllersSnapshot{}
	}
	snap := ControllersSnapshot{
		Open:          true,
		Family:        info.Family,
		Player:        info.Player,
		Tested:        info.Tested,
		CanLearn:      !info.NoLearn,
		CanAssignPort: a.padPorts != nil,
		SettingsCombo: padSettingsComboEnabled(info, a.padProfilesLocked()[info.GUID]),
		Focus:         c.focus,
		Status:        c.status,
	}
	for i, id := range a.padIDsLocked() {
		pad := a.pads[id]
		label := "Menu"
		if pad.Player > 0 {
			label = fmt.Sprintf("P%d", pad.Player)
		}
		snap.Tabs = append(snap.Tabs, ControllerTab{Label: label, Name: pad.Name, Pressed: len(a.padDown[id]) > 0})
		if id == c.pad {
			snap.Tab = i
		}
	}
	snap.Identity = fmt.Sprintf("%04x:%04x", info.Vendor, info.Product)
	snap.Mapped = a.padProfilesLocked()[info.GUID].Mapping != ""
	if snap.Mapped {
		snap.Identity = "Mapped step by step  ·  " + snap.Identity
	} else if info.Recognised {
		snap.Identity = "Recognised  ·  " + snap.Identity
	} else {
		snap.Identity = "Not in the pad list, using a standard layout  ·  " + snap.Identity
	}
	if info.Player > 0 {
		snap.Identity += fmt.Sprintf("  ·  Player %d", info.Player)
	} else {
		snap.Identity += "  ·  Menus only"
	}
	a.appendPadRowsLocked(&snap, c.pad)
	snap.SwapAB = a.padProfilesLocked()[info.GUID].Preset == inputmap.PresetSwapAB
	snap.Learn = a.learnSnapshotLocked(time.Now())
	if c.picker.open {
		snap.Picker.Open = true
		snap.Picker.Index = c.picker.index
		now := a.padRemapLocked(info.GUID).Target(padSources[c.focus].code)
		for _, t := range padTargets {
			snap.Picker.Targets = append(snap.Picker.Targets, ControllerTarget{Label: t.label, Note: t.note, Group: t.group, Now: t.code == now})
		}
	}
	if c.portPicker.open {
		snap.PortPicker.Open = true
		snap.PortPicker.Index = c.portPicker.index
		padIDs := a.padIDsLocked()
		for p := 1; p <= a.padPortCount; p++ {
			opt := ControllerPortOption{
				Player: p,
				Now:    info.Player == p,
			}
			for _, id := range padIDs {
				if id != c.pad && a.pads[id].Player == p {
					opt.Holder = padDisplayName(a.pads[id])
					opt.Occupied = true
					break
				}
			}
			snap.PortPicker.Options = append(snap.PortPicker.Options, opt)
		}
	}
	return snap
}

// padControlNames name a pad's controls in room.pads(), with the button
// each one is when nothing remaps it.
var padControlNames = []struct {
	name    string
	control gfx.PromptControl
	code    remoteinput.Code
}{
	{"south", gfx.PromptSouth, remoteinput.ButtonA},
	{"east", gfx.PromptEast, remoteinput.ButtonB},
	{"west", gfx.PromptWest, remoteinput.ButtonX},
	{"north", gfx.PromptNorth, remoteinput.ButtonY},
	{"l", gfx.PromptL, remoteinput.ButtonL},
	{"r", gfx.PromptR, remoteinput.ButtonR},
	{"select", gfx.PromptSelect, remoteinput.ButtonSelect},
	{"start", gfx.PromptStart, remoteinput.ButtonStart},
	{"dpad", gfx.PromptDPad, 0},
}

var padDirectionNames = map[remoteinput.Code]string{
	remoteinput.ButtonDPadUp:    "up",
	remoteinput.ButtonDPadDown:  "down",
	remoteinput.ButtonDPadLeft:  "left",
	remoteinput.ButtonDPadRight: "right",
}

var promptFamilyNames = map[gfx.PromptFamily]string{
	gfx.PromptGeneric:     "generic",
	gfx.PromptXbox:        "xbox",
	gfx.PromptPlayStation: "playstation",
	gfx.PromptDualShock4:  "playstation",
	gfx.PromptDualShock3:  "playstation",
	gfx.PromptNintendo:    "nintendo",
}

// roomPadsLocked is the attached pads as room.pads() lists them.
func (a *App) roomPadsLocked() []rooms.Pad {
	var pads []rooms.Pad
	for _, id := range a.padIDsLocked() {
		info := a.pads[id]
		profile := a.padProfilesLocked()[info.GUID]
		remap := a.padRemapLocked(info.GUID)
		p := rooms.Pad{
			Player: info.Player, Name: info.Name, Family: promptFamilyNames[info.Family],
			Recognised: info.Recognised, Bluetooth: info.Bluetooth, Tested: info.Tested,
			SwapAB: profile.Preset == inputmap.PresetSwapAB, Mapped: profile.Mapping != "",
			Glyphs: map[string]string{}, Sends: map[string]string{},
		}
		for _, c := range padControlNames {
			p.Glyphs[c.name] = string(gfx.PromptRune(info.Family, c.control))
			if c.code == 0 {
				continue
			}
			p.Sends[c.name] = padTargetLabel(remap.Target(c.code))
			if a.padDown[id][c.code] {
				p.Pressed = append(p.Pressed, c.name)
			}
		}
		for code, name := range padDirectionNames {
			if a.padDown[id][code] {
				p.Pressed = append(p.Pressed, name)
			}
		}
		sort.Strings(p.Pressed)
		pads = append(pads, p)
	}
	return pads
}

// openRoomControllersLocked is a room's controllers action: Settings ›
// Controllers, which goes back to the room when it closes.
func (a *App) openRoomControllersLocked() {
	if a.settingsBlockedLocked() {
		a.status = "Settings are unavailable during play."
		return
	}
	if len(a.pads) == 0 {
		a.status = "Plug in a controller first."
		return
	}
	a.openSettingsLocked()
	a.openControllersLocked()
	a.controllers.fromRoom = true
}

// setupSwapABLocked is setup's Swap A / B: it changes the pad the
// Controllers step lists first, Player 1's when one is attached.
func (a *App) setupSwapABLocked() {
	ids := a.padIDsLocked()
	if len(ids) == 0 {
		a.status = "Plug in a controller first."
		return
	}
	status, _ := a.togglePadSwapLocked(ids[0])
	a.status = status
}

// playerLEDColors matches TamaGo's DualSense/DS4 P1..P4 lightbar palette.
var playerLEDColors = [4][3]uint8{
	{0x00, 0x20, 0x80}, // Player 1: blue
	{0x80, 0x10, 0x10}, // Player 2: red
	{0x10, 0x70, 0x10}, // Player 3: green
	{0x70, 0x10, 0x70}, // Player 4: magenta
}

// promptFamily is the glyph set for a pad's family.
func promptFamily(family controller.Family) gfx.PromptFamily {
	switch family {
	case controller.FamilyXbox:
		return gfx.PromptXbox
	case controller.FamilyPlayStation:
		return gfx.PromptPlayStation
	case controller.FamilyDualShock4:
		return gfx.PromptDualShock4
	case controller.FamilyDualShock3:
		return gfx.PromptDualShock3
	case controller.FamilyNintendo:
		return gfx.PromptNintendo
	default:
		return gfx.PromptGeneric
	}
}

func (a *App) appendPadRowsLocked(snap *ControllersSnapshot, id int) {
	info := a.pads[id]
	remap := a.padRemapLocked(info.GUID)
	for _, s := range padSources {
		dst := remap.Target(s.code)
		snap.Rows = append(snap.Rows, ControllerRow{
			Control: s.control,
			Glyph:   string(gfx.PromptRune(info.Family, s.control)),
			Label:   s.label,
			Target:  padTargetLabel(dst),
			Changed: dst != s.code,
			Pressed: a.padDown[id][s.code],
		})
	}
}
