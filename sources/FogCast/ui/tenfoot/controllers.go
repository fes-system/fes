package tenfoot

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"sort"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

// PadInfo is what the kit's input layer knows about an attached pad.
type PadInfo struct {
	Name string
	GUID string
	// ID names the pad itself across restarts and reconnects: its own
	// serial number or Bluetooth address where it reports one, else its
	// GUID. It is empty where the input backend does not keep a pad's
	// chosen player.
	ID              string
	Vendor, Product uint16
	Family          gfx.PromptFamily
	// Recognised is a pad GameControllerDB has a mapping for.
	Recognised bool
	Bluetooth  bool
	// Tested is a pad verified on FES hardware (#1348).
	Tested bool
	// NoLearn marks an input backend (such as SDL_Gamepad) that uses its own
	// controller database rather than evdev step-by-step raw learning.
	NoLearn bool
	// NoGuide marks a pad without a dedicated Guide/Home button so menus can
	// default to Select + Start to open Settings.
	NoGuide bool
	// Player is the pad's controller port from 1, or 0 for a menu-only pad.
	Player int
}

// padSource is a pad button Settings › Controllers can rebind.
type padSource struct {
	code    remoteinput.Code
	control gfx.PromptControl
	label   string
}

// padSources are the Controllers rows, in focus order: the left column,
// then the right column from the top.
var padSources = []padSource{
	{remoteinput.ButtonL, gfx.PromptL, "Left shoulder"},
	{remoteinput.ButtonSelect, gfx.PromptSelect, "Select"},
	{remoteinput.ButtonR, gfx.PromptR, "Right shoulder"},
	{remoteinput.ButtonY, gfx.PromptNorth, "Top button"},
	{remoteinput.ButtonB, gfx.PromptEast, "Right button"},
	{remoteinput.ButtonA, gfx.PromptSouth, "Bottom button"},
	{remoteinput.ButtonX, gfx.PromptWest, "Left button"},
	{remoteinput.ButtonStart, gfx.PromptStart, "Start"},
}

// Focus slots after the rows.
const (
	controllersFocusSwap = iota + 8
	controllersFocusLearn
	controllersFocusReset
	controllersFocusSettingsChord
	controllersFocusPlayerPort
	controllersFocusCount
)

// padTarget is a control a button can send.
type padTarget struct {
	code  remoteinput.Code
	label string
	// note says what FES menus use the control for.
	note string
	// group is the picker section: 0 pad buttons, 1 directions, 2 keypad.
	group int
}

var padTargets = func() []padTarget {
	targets := []padTarget{
		{remoteinput.ButtonA, "A", "Confirm", 0},
		{remoteinput.ButtonB, "B", "Back", 0},
		{remoteinput.ButtonC, "C", "", 0},
		{remoteinput.ButtonX, "X", "", 0},
		{remoteinput.ButtonY, "Y", "", 0},
		{remoteinput.ButtonL, "L", "", 0},
		{remoteinput.ButtonR, "R", "", 0},
		{remoteinput.ButtonSelect, "Select", "", 0},
		{remoteinput.ButtonStart, "Start", "", 0},
		{remoteinput.ButtonDPadUp, "Up", "", 1},
		{remoteinput.ButtonDPadDown, "Down", "", 1},
		{remoteinput.ButtonDPadLeft, "Left", "", 1},
		{remoteinput.ButtonDPadRight, "Right", "", 1},
	}
	for i := 1; i <= 9; i++ {
		targets = append(targets, padTarget{remoteinput.Keypad0 + remoteinput.Code(i), fmt.Sprint(i), "", 2})
	}
	return append(targets,
		padTarget{remoteinput.KeypadStar, "*", "", 2},
		padTarget{remoteinput.Keypad0, "0", "", 2},
		padTarget{remoteinput.KeypadHash, "#", "", 2})
}()

// padTargetLabel names a control as a Controllers row shows it.
func padTargetLabel(code remoteinput.Code) string {
	for _, t := range padTargets {
		if t.code == code {
			if t.group == 2 {
				return "Keypad " + t.label
			}
			return t.label
		}
	}
	return "?"
}

// controllersState is the Settings › Controllers page.
type controllersState struct {
	open bool
	// pad is the shown pad's input ID.
	pad    int
	focus  int
	picker struct {
		open  bool
		index int
	}
	portPicker struct {
		open  bool
		index int
	}
	learn  padLearn
	status string
	// fromRoom is the page opened from a room's controllers action: leaving
	// it closes Settings and returns to the room.
	fromRoom bool
}

// ControllerTab is a pad in the Controllers header.
type ControllerTab struct {
	Label string
	Name  string
	// Pressed is a pad with a button down, so a player can find theirs.
	Pressed bool
}

// ControllerRow is one button of the shown pad.
type ControllerRow struct {
	Control gfx.PromptControl
	Glyph   string
	Label   string
	Target  string
	// Changed is a button that no longer sends its own control.
	Changed bool
	Pressed bool
}

// ControllerTarget is a picker cell.
type ControllerTarget struct {
	Label, Note string
	Group       int
	// Now is what the button sends today.
	Now bool
}

// ControllerPortOption is one selectable player port (P1..P4) in Settings › Controllers.
type ControllerPortOption struct {
	Player   int
	Holder   string
	Now      bool
	Occupied bool
}

// PlayerPortController reassigns or swaps a connected pad's player port (1..4)
// on the local input backend (including updating physical player LEDs).
// Implementations must not call back into App. One with fewer than four ports
// also has a PlayerPorts() int method that says how many.
type PlayerPortController interface {
	SetPlayerPort(padID int, player int) error
}

// SetPlayerPortController attaches an optional player-port reassignment backend
// before Start.
func (a *App) SetPlayerPortController(ports PlayerPortController) error {
	if a == nil || ports == nil {
		return fmt.Errorf("tenfoot player port controller is nil")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return fmt.Errorf("tenfoot player port controller must be set before Start")
	}
	a.padPorts = ports
	a.padPortCount = controllerPlayerPortCount
	if limited, ok := ports.(interface{ PlayerPorts() int }); ok {
		a.padPortCount = limited.PlayerPorts()
	}
	return nil
}

// ControllersSnapshot is the Controllers page as the renderer draws it.
type ControllersSnapshot struct {
	Open     bool
	Tabs     []ControllerTab
	Tab      int
	Family   gfx.PromptFamily
	Identity string
	Player   int
	Tested   bool
	Rows     []ControllerRow
	SwapAB   bool
	// Mapped is a pad read through a mapping its player made step by step.
	Mapped bool
	// CanLearn reports whether this pad supports step-by-step raw mapping.
	CanLearn bool
	// CanAssignPort reports whether this platform supports player port reassignment.
	CanAssignPort bool
	// SettingsCombo reports whether Select + Start opens Settings in menus.
	SettingsCombo bool
	Focus         int
	Status        string
	Learn         LearnSnapshot
	Picker        struct {
		Open    bool
		Index   int
		Targets []ControllerTarget
	}
	PortPicker struct {
		Open    bool
		Index   int
		Options []ControllerPortOption
	}
}

// SetPadInfo records an attached pad and draws its hints with the glyphs of
// its family and saved profile.
func (a *App) SetPadInfo(id int, info PadInfo) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pads == nil {
		a.pads = map[int]PadInfo{}
	}
	a.pads[id] = info
	a.padStateGen++
	a.refreshPadPromptsLocked(id)
}

// NotePadButton records a pad's physical button going down or up, before
// its profile remaps it.
func (a *App) NotePadButton(id int, code remoteinput.Code, down bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.pads[id]; !ok {
		return
	}
	if a.padDown == nil {
		a.padDown = map[int]map[remoteinput.Code]bool{}
	}
	if a.padDown[id][code] == down {
		return
	}
	a.padStateGen++
	if down {
		if a.padDown[id] == nil {
			a.padDown[id] = map[remoteinput.Code]bool{}
		}
		if a.padGuideOpen && a.pads[id].Player > 0 {
			a.padGuideID = id
		}
		a.padDown[id][code] = true
	} else {
		delete(a.padDown[id], code)
	}
}

// PadProfileGeneration changes whenever a pad's saved profile does. The
// input layer reloads its pads' profiles when it sees a new value.
func (a *App) PadProfileGeneration() uint64 {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.padProfileGen
}

func (a *App) dropPadInfoLocked(id int) {
	a.padStateGen++
	delete(a.pads, id)
	delete(a.padDown, id)
	delete(a.padPrompts, id)
	if a.controllers.open && a.controllers.pad == id {
		ids := a.padIDsLocked()
		if len(ids) == 0 {
			a.controllers.open = false
			return
		}
		a.showControllerPadLocked(ids[0])
	}
}

// padIDsLocked orders pads by player, then by the order they attached.
func (a *App) padIDsLocked() []int {
	ids := make([]int, 0, len(a.pads))
	for id := range a.pads {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		pi, pj := a.pads[ids[i]].Player, a.pads[ids[j]].Player
		if (pi == 0) != (pj == 0) {
			return pj == 0
		}
		if pi != pj {
			return pi < pj
		}
		return ids[i] < ids[j]
	})
	return ids
}

// padProfilesLocked is the saved profiles, read once from the preferences.
func (a *App) padProfilesLocked() map[string]inputmap.Profile {
	if a.padProfiles != nil {
		return a.padProfiles
	}
	a.padProfiles = map[string]inputmap.Profile{}
	if a.preferenceStore == nil && a.prefsPath == "" {
		return a.padProfiles
	}
	prefs, err := a.readPreferencesLocked()
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.padProfilesUnread = true
		}
		return a.padProfiles
	}
	for guid, profile := range prefs.Controllers {
		a.padProfiles[guid] = profile
	}
	a.padPlayers = maps.Clone(prefs.PadPlayers)
	return a.padProfiles
}

// padPlayer is the player chosen for a pad in Settings › Controllers, or 0.
func (a *App) padPlayer(id string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.padProfilesLocked()
	return a.padPlayers[id]
}

// padRemapLocked compiles a pad's saved profile. A profile that does not
// compile reads as none, as it does when the pad attaches.
func (a *App) padRemapLocked(guid string) *inputmap.Remapper {
	remap, _ := profileRemap(a.padProfilesLocked()[guid])
	return remap
}

// profileRemap compiles a profile's preset and bindings, or returns nil
// when it has neither or they do not compile.
func profileRemap(profile inputmap.Profile) (*inputmap.Remapper, error) {
	if profile.Preset == "" && len(profile.Bindings) == 0 {
		return nil, nil
	}
	remap, err := inputmap.NewRemapper(profile)
	if err != nil {
		return nil, err
	}
	return remap, nil
}

func (a *App) refreshPadPromptsLocked(id int) {
	info, ok := a.pads[id]
	if !ok {
		return
	}
	if a.padPrompts == nil {
		a.padPrompts = map[int]PadPrompts{}
	}
	profile := a.padProfilesLocked()[info.GUID]
	prompts := NewPadPrompts(info.Family, a.padRemapLocked(info.GUID))
	if padSettingsComboEnabled(info, profile) && prompts["SELECT"] != "" && prompts["START"] != "" {
		prompts["GUIDE"] = prompts["SELECT"] + "+" + prompts["START"]
	}
	a.padPrompts[id] = prompts
}

func (a *App) openControllersLocked() {
	ids := a.padIDsLocked()
	if len(ids) == 0 {
		a.settingsStatus = "Plug in a controller first."
		return
	}
	a.controllers = controllersState{open: true, focus: 5}
	pad := ids[0]
	// Open on the pad that asked, when it is one of them.
	if a.affinity.current.Kind == InputGamepad {
		if _, ok := a.pads[a.affinity.current.ID]; ok {
			pad = a.affinity.current.ID
		}
	}
	a.controllers.pad = pad
}

func (a *App) closeControllersLocked() {
	a.controllers = controllersState{}
}

func (a *App) showControllerPadLocked(id int) {
	a.controllers.pad = id
	a.controllers.picker.open = false
	a.controllers.portPicker.open = false
	a.controllers.learn = padLearn{}
	a.controllers.status = ""
	if a.controllers.focus == controllersFocusLearn && a.pads[id].NoLearn {
		a.controllers.focus = controllersFocusSwap
	}
	if a.controllers.focus == controllersFocusPlayerPort && a.padPorts == nil {
		a.controllers.focus = controllersFocusSettingsChord
	}
}

func (a *App) stepControllerPadLocked(step int) {
	ids := a.padIDsLocked()
	for i, id := range ids {
		if id == a.controllers.pad {
			a.showControllerPadLocked(ids[(i+step+len(ids))%len(ids)])
			return
		}
	}
}
