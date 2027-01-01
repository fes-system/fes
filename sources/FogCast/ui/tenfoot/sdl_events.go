//go:build sdl3

package tenfoot

/*
#cgo pkg-config: sdl3
#include "sdl_cgo.h"
*/
import "C"

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
)

type stickTracker struct {
	x, y int
	cmd  Command
}

type sdlPad struct {
	handle        *C.SDL_Gamepad
	info          PadInfo
	remap         *inputmap.Remapper
	profileGen    uint64
	settingsCombo bool
	selectPending bool
	startPending  bool
	chordFired    bool
	// sent remembers the remapped code pressed while a physical button is down so
	// profile reloads release the same logical code that went down.
	sent map[C.int]remoteinput.Code
	down map[C.int]bool
}

type sdlPadSet struct {
	nds        sdlNDSPad
	pads       map[C.SDL_JoystickID]*sdlPad
	profileGen uint64
}

func newSDLPadSet() *sdlPadSet {
	return &sdlPadSet{pads: map[C.SDL_JoystickID]*sdlPad{}}
}

func (s *sdlPadSet) close() {
	if s == nil {
		return
	}
	for id, entry := range s.pads {
		if entry != nil && entry.handle != nil {
			C.SDL_CloseGamepad(entry.handle)
		}
		delete(s.pads, id)
	}
}

func (s *sdlPadSet) len() int {
	if s == nil {
		return 0
	}
	return len(s.pads)
}

func (s *sdlPadSet) handle(id C.SDL_JoystickID) *C.SDL_Gamepad {
	if s == nil {
		return nil
	}
	if entry := s.pads[id]; entry != nil {
		return entry.handle
	}
	return nil
}

func (s *sdlPadSet) freePlayer() int {
	var taken [5]bool
	for _, entry := range s.pads {
		if entry != nil && entry.info.Player >= 1 && entry.info.Player < len(taken) {
			taken[entry.info.Player] = true
		}
	}
	for player := 1; player < len(taken); player++ {
		if !taken[player] {
			return player
		}
	}
	return 0
}

func (s *sdlPadSet) sortedIDs() []C.SDL_JoystickID {
	ids := make([]C.SDL_JoystickID, 0, len(s.pads))
	for id, entry := range s.pads {
		if entry != nil && entry.handle != nil {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (s *sdlPadSet) attach(app *App, id C.SDL_JoystickID, pad *C.SDL_Gamepad, seed bool) {
	if s == nil || pad == nil || s.pads[id] != nil {
		return
	}
	player := s.freePlayer()
	info := sdlPadInfo(id, pad, player)
	var (
		profile    inputmap.Profile
		remap      *inputmap.Remapper
		profileGen uint64
	)
	if app != nil {
		if p, err := app.padProfile(info.GUID); err == nil {
			profile = p
			remap, _ = profileRemap(profile)
		}
		profileGen = app.PadProfileGeneration()
	}
	s.pads[id] = &sdlPad{
		handle:        pad,
		info:          info,
		remap:         remap,
		profileGen:    profileGen,
		settingsCombo: padSettingsComboEnabled(info, profile),
	}
	if player >= 1 && player <= 4 {
		C.SDL_SetGamepadPlayerIndex(pad, C.int(player-1))
		rgb := playerLEDColors[player-1]
		C.SDL_SetGamepadLED(pad, C.Uint8(rgb[0]), C.Uint8(rgb[1]), C.Uint8(rgb[2]))
	} else {
		C.SDL_SetGamepadPlayerIndex(pad, -1)
		C.SDL_SetGamepadLED(pad, 0, 0, 0)
	}
	if app != nil {
		app.SetPadInfo(int(id), info)
		if seed {
			app.SeedInput(InputGamepad, int(id))
		} else {
			app.AttachInput(InputGamepad, int(id))
		}
		app.SetGamepads(len(s.pads))
	}
}

func (s *sdlPadSet) detach(app *App, id C.SDL_JoystickID) {
	if s == nil {
		return
	}
	entry := s.pads[id]
	if entry == nil {
		return
	}
	if app != nil && entry == s.nds.pad {
		app.mu.Lock()
		s.nds.resetLocked(app)
		app.mu.Unlock()
	}
	if entry.handle != nil {
		C.SDL_CloseGamepad(entry.handle)
	}
	delete(s.pads, id)
	if app != nil {
		app.DetachInput(InputGamepad, int(id))
		app.SetGamepads(len(s.pads))
	}
}

func (s *sdlPadSet) syncProfiles(app *App) {
	if s == nil || app == nil {
		return
	}
	gen := app.PadProfileGeneration()
	if gen == s.profileGen {
		return
	}
	waiting := false
	for _, entry := range s.pads {
		if entry == nil || entry.info.GUID == "" || entry.profileGen == gen {
			continue
		}
		if len(entry.sent) > 0 || len(entry.down) > 0 {
			waiting = true
			continue
		}
		profile, err := app.padProfile(entry.info.GUID)
		if err != nil {
			profile = inputmap.Profile{}
		}
		entry.remap, _ = profileRemap(profile)
		entry.settingsCombo = padSettingsComboEnabled(entry.info, profile)
		if !entry.settingsCombo {
			entry.selectPending = false
			entry.startPending = false
			entry.chordFired = false
		}
		entry.profileGen = gen
	}
	if !waiting {
		s.profileGen = gen
	}
}

func sdlBusFromGUID(guid string) uint16 {
	if len(guid) < 4 {
		return 0
	}
	lo, errLo := strconv.ParseUint(guid[0:2], 16, 8)
	hi, errHi := strconv.ParseUint(guid[2:4], 16, 8)
	if errLo != nil || errHi != nil {
		return 0
	}
	return uint16(hi)<<8 | uint16(lo)
}

func sdlPadFamily(padType C.SDL_GamepadType, dev controller.Device) gfx.PromptFamily {
	switch padType {
	case C.SDL_GAMEPAD_TYPE_XBOX360, C.SDL_GAMEPAD_TYPE_XBOXONE:
		return gfx.PromptXbox
	case C.SDL_GAMEPAD_TYPE_PS3:
		return gfx.PromptDualShock3
	case C.SDL_GAMEPAD_TYPE_PS4:
		return gfx.PromptDualShock4
	case C.SDL_GAMEPAD_TYPE_PS5:
		return gfx.PromptPlayStation
	case C.SDL_GAMEPAD_TYPE_NINTENDO_SWITCH_PRO,
		C.SDL_GAMEPAD_TYPE_NINTENDO_SWITCH_JOYCON_LEFT,
		C.SDL_GAMEPAD_TYPE_NINTENDO_SWITCH_JOYCON_RIGHT,
		C.SDL_GAMEPAD_TYPE_NINTENDO_SWITCH_JOYCON_PAIR,
		C.SDL_GAMEPAD_TYPE_GAMECUBE:
		return gfx.PromptNintendo
	default:
		return promptFamily(dev.Family())
	}
}

func sdlPadInfo(id C.SDL_JoystickID, pad *C.SDL_Gamepad, player int) PadInfo {
	var name string
	var vendor, product, version uint16
	var padType C.SDL_GamepadType
	if pad != nil {
		name = strings.TrimSpace(C.GoString(C.SDL_GetGamepadName(pad)))
		vendor = uint16(C.SDL_GetGamepadVendor(pad))
		product = uint16(C.SDL_GetGamepadProduct(pad))
		version = uint16(C.SDL_GetGamepadProductVersion(pad))
		padType = C.SDL_GetGamepadType(pad)
	}
	var guidBuf [33]C.char
	C.SDL_GUIDToString(C.SDL_GetJoystickGUIDForID(id), &guidBuf[0], C.int(len(guidBuf)))
	guid := strings.TrimSpace(C.GoString(&guidBuf[0]))
	dev := controller.Device{
		Name:    name,
		Bus:     sdlBusFromGUID(guid),
		Vendor:  vendor,
		Product: product,
		Version: version,
	}
	if guid == "" || strings.Trim(guid, "0") == "" {
		guid = dev.GUID()
	}
	return PadInfo{
		Name:       name,
		GUID:       guid,
		Vendor:     vendor,
		Product:    product,
		Family:     sdlPadFamily(padType, dev),
		Recognised: true,
		Bluetooth:  dev.Bluetooth(),
		Tested:     dev.Tested(),
		NoLearn:    true,
		NoGuide:    pad != nil && !bool(C.SDL_GamepadHasButton(pad, C.SDL_GAMEPAD_BUTTON_GUIDE)),
		Player:     player,
	}
}

func pumpSDL(app *App, pads *sdlPadSet, now time.Time, renderer *C.SDL_Renderer) {
	var stick stickTracker
	C.fogcast_update_pads()
	for {
		var ev C.FogcastEvent
		if C.fogcast_poll(&ev, renderer) == 0 {
			return
		}
		_ = handleSDLEvent(app, pads, &ev, now, &stick)
	}
}

func padDump(app *App, pads *sdlPadSet) string {
	snap := app.Snapshot()
	d := snap.Room.Destination
	return fmt.Sprintf("room=%s games=%d focus=%s:%s availability=%s matches=%d pads=%d", snap.Room.ID, snap.Room.CachedGames, d.Kind, d.Label, d.Availability, len(d.Matches), pads.len())
}

func pollGamepads(app *App, pads *sdlPadSet, held map[Command]bool, stick *stickTracker, now time.Time) bool {
	if pads == nil {
		return applyPressed(app, map[Command]bool{}, held, now)
	}
	pads.syncProfiles(app)
	var ds sdlNDSSample
	pressed := map[Command]bool{}
	prevStick := CmdNone
	if stick != nil {
		prevStick = stick.cmd
	}
	stickCmd := CmdNone
	active := make([]int, 0, pads.len())
	for _, id := range pads.sortedIDs() {
		entry := pads.pads[id]
		pad := entry.handle
		used := false
		var (
			padBuf     [14]remoteinput.Code
			padButtons = padBuf[:0]
			selectDown bool
			startDown  bool
		)
		for _, button := range []C.int{
			C.SDL_GAMEPAD_BUTTON_DPAD_UP,
			C.SDL_GAMEPAD_BUTTON_DPAD_DOWN,
			C.SDL_GAMEPAD_BUTTON_DPAD_LEFT,
			C.SDL_GAMEPAD_BUTTON_DPAD_RIGHT,
			C.SDL_GAMEPAD_BUTTON_SOUTH,
			C.SDL_GAMEPAD_BUTTON_EAST,
			C.SDL_GAMEPAD_BUTTON_WEST,
			C.SDL_GAMEPAD_BUTTON_NORTH,
			C.SDL_GAMEPAD_BUTTON_LEFT_SHOULDER,
			C.SDL_GAMEPAD_BUTTON_RIGHT_SHOULDER,
			C.SDL_GAMEPAD_BUTTON_START,
			C.SDL_GAMEPAD_BUTTON_BACK,
			C.SDL_GAMEPAD_BUTTON_GUIDE,
		} {
			down := bool(C.SDL_GetGamepadButton(pad, C.SDL_GamepadButton(button)))
			if entry.down[button] != down {
				if entry.down == nil {
					entry.down = map[C.int]bool{}
				}
				if down {
					entry.down[button] = true
				} else {
					delete(entry.down, button)
				}
				if logical := logicalFromSDLButton(button); logical != 0 {
					app.NotePadButton(int(id), logical, down)
				}
			}
			if button == C.SDL_GAMEPAD_BUTTON_GUIDE {
				if down {
					pressed[CmdSettings] = true
					used = true
				}
				continue
			}
			logical := logicalFromSDLButton(button)
			if down {
				code, ok := entry.sent[button]
				if !ok {
					ev := remoteinput.Event{Kind: remoteinput.KindButton, Code: logical, Action: remoteinput.ActionPress}
					if entry.remap != nil {
						ev = entry.remap.Apply(ev)
					}
					code = ev.Code
					if entry.sent == nil {
						entry.sent = map[C.int]remoteinput.Code{}
					}
					entry.sent[button] = code
				}
				switch code {
				case remoteinput.ButtonSelect:
					selectDown = true
				case remoteinput.ButtonStart:
					startDown = true
				}
				padButtons = append(padButtons, code)
				used = true
			} else {
				delete(entry.sent, button)
			}
		}
		if entry.info.Player == 1 {
			ds.pad = entry
			ds.x = int(C.SDL_GetGamepadAxis(pad, C.SDL_GAMEPAD_AXIS_RIGHTX))
			ds.y = int(C.SDL_GetGamepadAxis(pad, C.SDL_GAMEPAD_AXIS_RIGHTY))
			ds.trigger = int(C.SDL_GetGamepadAxis(pad, C.SDL_GAMEPAD_AXIS_RIGHT_TRIGGER))
			ds.stop = entry.down[C.SDL_GAMEPAD_BUTTON_GUIDE] || (entry.settingsCombo && selectDown && startDown)
			// Stick clicks operate the lid and microphone only in DS play.
			// Keep them out of the launcher's ordinary command list.
			dsButtons := padButtons
			if bool(C.SDL_GetGamepadButton(pad, C.SDL_GAMEPAD_BUTTON_LEFT_STICK)) {
				dsButtons = append(dsButtons, remoteinput.ButtonL3)
			}
			if bool(C.SDL_GetGamepadButton(pad, C.SDL_GAMEPAD_BUTTON_RIGHT_STICK)) {
				dsButtons = append(dsButtons, remoteinput.ButtonR3)
			}
			ds.keys = sdlNDSKeysFor(dsButtons)
		}
		if entry.settingsCombo {
			if selectDown && startDown {
				entry.chordFired = true
				entry.selectPending = false
				entry.startPending = false
				pressed[CmdSettings] = true
			} else if entry.chordFired {
				entry.selectPending = false
				entry.startPending = false
				if !selectDown && !startDown {
					entry.chordFired = false
				}
			} else {
				if selectDown {
					// Defer Select so Select -> Start opens Settings without first
					// cycling the layout; a solo tap fires on release instead.
					entry.selectPending = true
				} else if entry.selectPending {
					entry.selectPending = false
					pressed[CmdLayoutCycle] = true
					used = true
				}
				if startDown {
					// Defer Start so Start -> Select opens Settings without
					// quitting first; a solo tap fires on release instead.
					entry.startPending = true
				} else if entry.startPending {
					entry.startPending = false
					pressed[CmdQuit] = true
					used = true
				}
			}
		}
		for _, code := range padButtons {
			if entry.settingsCombo && (code == remoteinput.ButtonStart || code == remoteinput.ButtonSelect) {
				continue
			}
			if cmd := CommandFromLogical(remoteinput.Event{Kind: remoteinput.KindButton, Code: code}); cmd != CmdNone {
				pressed[cmd] = true
			}
		}
		x := int(C.SDL_GetGamepadAxis(pad, C.SDL_GAMEPAD_AXIS_LEFTX))
		y := int(C.SDL_GetGamepadAxis(pad, C.SDL_GAMEPAD_AXIS_LEFTY))
		if cmd := CommandFromStickHeld(x, y, prevStick); cmd != CmdNone {
			pressed[cmd] = true
			stickCmd = cmd
			used = true
		}
		if used {
			active = append(active, int(id))
		}
	}
	if pads.nds.route(app, ds, pressed, len(active) != 0, now) {
		active = nil
		stickCmd = CmdNone
		for cmd := range held {
			app.hold.Cancel(cmd)
		}
	}
	if stick != nil {
		stick.cmd = stickCmd
	}
	if len(active) > 0 {
		app.NoteInput(InputGamepad, pickActiveGamepad(app, active))
	}
	return applyPressed(app, pressed, held, now)
}

func pickActiveGamepad(app *App, ids []int) int {
	if len(ids) == 1 {
		return ids[0]
	}
	cur := app.Affinity()
	if cur.Kind == InputGamepad {
		for _, id := range ids {
			if id == cur.ID {
				return id
			}
		}
	}
	sort.Ints(ids)
	return ids[0]
}

func takeEventText(ev *C.FogcastEvent) string {
	if ev.text == nil {
		return ""
	}
	text := C.GoString(ev.text)
	C.SDL_free(unsafe.Pointer(ev.text))
	ev.text = nil
	return text
}

func sdlDesktopKeyBytes(code C.SDL_Keycode, mods C.SDL_Keymod) []byte {
	switch code {
	case C.SDLK_RETURN, C.SDLK_KP_ENTER:
		return []byte{'\r'}
	case C.SDLK_BACKSPACE:
		return []byte{0x7f}
	case C.SDLK_TAB:
		return []byte{'\t'}
	case C.SDLK_UP:
		return []byte("\x1b[A")
	case C.SDLK_DOWN:
		return []byte("\x1b[B")
	case C.SDLK_RIGHT:
		return []byte("\x1b[C")
	case C.SDLK_LEFT:
		return []byte("\x1b[D")
	case C.SDLK_HOME:
		return []byte("\x1b[H")
	case C.SDLK_END:
		return []byte("\x1b[F")
	case C.SDLK_DELETE:
		return []byte("\x1b[3~")
	case C.SDLK_PAGEUP:
		return []byte("\x1b[5~")
	case C.SDLK_PAGEDOWN:
		return []byte("\x1b[6~")
	}
	if mods&C.SDL_KMOD_CTRL != 0 && code >= 'a' && code <= 'z' {
		return []byte{byte(code - 'a' + 1)}
	}
	return nil
}

func dispatchSyntheticSDL(app *App, kind, which int) bool {
	ev := C.FogcastEvent{kind: C.int(kind), which: C.int(which)}
	return handleSDLEvent(app, newSDLPadSet(), &ev, time.Now(), nil)
}

func dispatchSyntheticSDLKey(app *App, keyboardID, keycode, scancode int, down bool, now time.Time) bool {
	ev := C.FogcastEvent{
		kind: C.int(evKey), code: C.int(keycode), value: C.int(scancode),
		which: C.int(keyboardID), down: 0,
	}
	if down {
		ev.down = 1
	}
	return handleSDLEvent(app, newSDLPadSet(), &ev, now, nil)
}

func handleSDLEvent(app *App, pads *sdlPadSet, ev *C.FogcastEvent, now time.Time, stick *stickTracker) bool {
	switch ev.kind {
	case evQuit:
		return true
	case evText:
		text := takeEventText(ev)
		if app.ConsoleOpen() {
			app.FeedConsoleBytes([]byte(text), now)
			return false
		}
		if app.OSKOpen() {
			app.TypeText(text, now)
		}
	case evKey:
		// Remember who owns Q before a launch or Stop reply can change it.
		// Always let play handle the key, including releases across a handoff.
		dsShoulder := ev.down != 0 && ev.code == C.SDLK_Q && app.sdlNDSOwnsQuit()
		if app.handlePlayHIDScancode(int(ev.which), sdlPlayKeyName(ev.code), sdlHIDUsage(ev.value), ev.down != 0, now) || dsShoulder {
			return false
		}
		if ev.down != 0 {
			app.NoteInput(InputKeyboard, int(ev.which))
		}
		if app.ConsoleOpen() {
			if ev.down != 0 {
				mods := C.SDL_GetModState()
				switch {
				case ev.code == C.SDLK_ESCAPE:
					app.HandleDesktopEscape(now)
				case ev.code == C.SDLK_TAB && mods&C.SDL_KMOD_ALT != 0:
					app.CycleDesktopWindow(now)
				case ev.code == C.SDLK_RIGHTBRACKET && mods&C.SDL_KMOD_CTRL != 0:
					app.CloseConsole(now)
				default:
					if raw := sdlDesktopKeyBytes(C.SDL_Keycode(ev.code), mods); len(raw) > 0 {
						app.FeedConsoleBytes(raw, now)
					}
				}
			}
			return false
		}
		if app.OSKOpen() {
			return handleSearchKey(app, ev, now)
		}
		cmd := commandFromSDLKey(ev.code)
		if ev.down != 0 {
			if C.SDL_GetModState()&C.SDL_KMOD_SHIFT != 0 {
				switch cmd {
				case CmdViewNext:
					cmd = CmdViewPrev
				case CmdTab:
					cmd = CmdTabPrev
				}
			}
			if cmd == CmdQuit {
				return true
			}
			if app.AttractActive() && cmd == CmdNone {
				app.DismissAttract(now)
				return false
			}
			app.Press(cmd, now)
		} else {
			app.Release(cmd)
		}
	case evButton, evAxis:
		// Gamepad buttons and sticks are polled each frame so virtual devices
		// and dummy video still drive the focus graph.
		return false
	case evMouseMove:
		if app.ndsPointer(int(ev.which), int(ev.x), int(ev.y), false, false) {
			return false
		}
		if app.HandlePlayMouseMotion(int(ev.which), float64(ev.dx), float64(ev.dy)) {
			return false
		}
		app.PointerMoveFrom(int(ev.which), int(ev.x), int(ev.y), now)
	case evMouseButton:
		if ev.code == C.SDL_BUTTON_LEFT && app.ndsPointer(int(ev.which), int(ev.x), int(ev.y), true, ev.down != 0) {
			return false
		}
		if app.HandlePlayMouseButton(int(ev.which), int(ev.code), ev.down != 0) {
			return false
		}
		if ev.code != C.SDL_BUTTON_LEFT {
			return false
		}
		if app.ConsoleOpen() {
			app.PointerButtonFrom(int(ev.which), int(ev.x), int(ev.y), 1, ev.down != 0, now)
			return false
		}
		if ev.down != 0 {
			app.PointerClickFrom(int(ev.which), int(ev.x), int(ev.y), now)
		}
	case evMouseWheel:
		if app.ConsoleOpen() {
			dy := int(ev.dy)
			if dy == 0 && ev.dy > 0 {
				dy = 1
			} else if dy == 0 && ev.dy < 0 {
				dy = -1
			}
			app.PointerWheel(dy, now)
		}
	case evPadAdded:
		id := C.SDL_JoystickID(ev.which)
		if pads.handle(id) != nil {
			return false
		}
		if pad := C.SDL_OpenGamepad(id); pad != nil {
			pads.attach(app, id, pad, false)
		}
	case evPadRemoved:
		pads.detach(app, C.SDL_JoystickID(ev.which))
	case evKeyAdded:
		app.AttachInput(InputKeyboard, int(ev.which))
	case evKeyRemoved:
		app.releaseSDLKeyboard(int(ev.which))
		app.DetachInput(InputKeyboard, int(ev.which))
	case evMouseAdded:
		app.AttachInput(InputMouse, int(ev.which))
	case evFocusGained:
		pads.ndsFocus(app, true)
	case evFocusLost:
		pads.ndsFocus(app, false)
		app.releaseNDSPen(0, true)
		app.ReleaseAllPlayMouse()
	case evMouseRemoved:
		app.releaseNDSPen(int(ev.which), false)
		app.ReleasePlayMouse(int(ev.which))
		app.DetachInput(InputMouse, int(ev.which))
	}
	return false
}

// releaseSDLKeyboard retires this keyboard's physical holds even when SDL
// cannot deliver their key-up events. The admitted mapping is the one that
// must be neutralized; a surviving keyboard can still hold the same core key.
func (a *App) releaseSDLKeyboard(source int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for physical, key := range a.playKeyAdmitted {
		if physical.source != source {
			continue
		}
		delete(a.playKeyHeld, physical)
		delete(a.playKeySuppressed, physical)
		delete(a.playKeyAdmitted, physical)
		if a.hasOtherPlayKeyContributorLocked(physical, key) {
			continue
		}
		if _, held := a.playHIDHeld[key]; !held {
			continue
		}
		// An in-flight transition is bound to its original session. Never
		// send or defer an old neutral against a replacement session.
		if a.sessionDisplayBusy && a.sessionDisplayNonHandoff && !samePlayHIDSession(a.session, a.sessionDisplayBinding) {
			continue
		}
		event := remoteinput.Event{Player: key.player, Device: key.device, Kind: key.kind, Code: key.code, Action: remoteinput.ActionRelease}
		sent := false
		if a.sessionDisplayBusy && a.sessionDisplayNonHandoff {
			if a.playHIDRouteReadyLocked() && !a.playHIDFailClosedLocked() && a.client != nil {
				a.rememberPlayHIDLocked(event)
				a.queuePlayHIDLocked([]remoteinput.Event{event})
				sent = true
			}
		} else {
			sent = a.sendPlayHIDLocked(event)
		}
		if !sent && a.session.State == "active" {
			if a.playKeyPendingRelease == nil {
				a.playKeyPendingRelease = make(map[physicalPlayKey]playHIDKey)
			}
			a.playKeyPendingRelease[physical] = key
		}
	}
	// Suppressed or otherwise unadmitted keys have no core neutral to send.
	for physical := range a.playKeyHeld {
		if physical.source == source {
			delete(a.playKeyHeld, physical)
			delete(a.playKeySuppressed, physical)
		}
	}
}

func openExistingGamepads(pads *sdlPadSet, app *App) {
	var count C.int
	ids := C.SDL_GetGamepads(&count)
	if ids == nil {
		return
	}
	defer C.SDL_free(unsafe.Pointer(ids))
	slice := unsafe.Slice(ids, int(count))
	for _, id := range slice {
		if pads.handle(id) != nil {
			continue
		}
		if pad := C.SDL_OpenGamepad(id); pad != nil {
			pads.attach(app, id, pad, true)
		}
	}
}

func seedSDLKeyboards(app *App) {
	var count C.int
	ids := C.SDL_GetKeyboards(&count)
	if ids == nil {
		return
	}
	defer C.SDL_free(unsafe.Pointer(ids))
	slice := unsafe.Slice(ids, int(count))
	for _, id := range slice {
		app.SeedInput(InputKeyboard, int(id))
	}
}

func seedSDLMice(app *App) {
	var count C.int
	ids := C.SDL_GetMice(&count)
	if ids == nil {
		return
	}
	defer C.SDL_free(unsafe.Pointer(ids))
	slice := unsafe.Slice(ids, int(count))
	for _, id := range slice {
		app.SeedInput(InputMouse, int(id))
	}
}

func sdlPadFamilyCases() []struct {
	name string
	got  gfx.PromptFamily
	want gfx.PromptFamily
} {
	return []struct {
		name string
		got  gfx.PromptFamily
		want gfx.PromptFamily
	}{
		{"ps5", sdlPadFamily(C.SDL_GAMEPAD_TYPE_PS5, controller.Device{}), gfx.PromptPlayStation},
		{"xboxone", sdlPadFamily(C.SDL_GAMEPAD_TYPE_XBOXONE, controller.Device{}), gfx.PromptXbox},
		{"switch_pro", sdlPadFamily(C.SDL_GAMEPAD_TYPE_NINTENDO_SWITCH_PRO, controller.Device{}), gfx.PromptNintendo},
		{"fallback_sony", sdlPadFamily(C.SDL_GAMEPAD_TYPE_STANDARD, controller.Device{Vendor: 0x054c, Name: "Sony Pad"}), gfx.PromptPlayStation},
	}
}

func initSDLGamepadSubsystem() bool {
	return bool(C.SDL_InitSubSystem(C.SDL_INIT_GAMEPAD))
}

func quitSDLGamepadSubsystem() {
	C.SDL_QuitSubSystem(C.SDL_INIT_GAMEPAD)
}

func attachVirtualSDLPadForTest(app *App, pads *sdlPadSet) (uint32, func(), error) {
	id := C.fogcast_attach_virtual_gamepad()
	if id == 0 {
		return 0, nil, fmt.Errorf("attach virtual gamepad: %s", sdlError())
	}
	pad := C.SDL_OpenGamepad(id)
	if pad == nil {
		C.SDL_DetachVirtualJoystick(id)
		return 0, nil, fmt.Errorf("SDL_OpenGamepad: %s", sdlError())
	}
	pads.attach(app, id, pad, false)
	cleanup := func() {
		pads.detach(app, id)
		C.SDL_DetachVirtualJoystick(id)
	}
	return uint32(id), cleanup, nil
}

// A virtual joystick reports triggers across the full signed axis range.
// SDL maps these to 0..32767 when pollGamepads reads the gamepad.
func setVirtualSDLRightAxesForTest(pads *sdlPadSet, id uint32, x, y int16, down bool) error {
	js := C.SDL_GetGamepadJoystick(pads.handle(C.SDL_JoystickID(id)))
	trigger := C.Sint16(C.SDL_JOYSTICK_AXIS_MIN)
	if down {
		trigger = C.SDL_JOYSTICK_AXIS_MAX
	}
	if js == nil || !C.SDL_SetJoystickVirtualAxis(js, C.SDL_GAMEPAD_AXIS_RIGHTX, C.Sint16(x)) ||
		!C.SDL_SetJoystickVirtualAxis(js, C.SDL_GAMEPAD_AXIS_RIGHTY, C.Sint16(y)) ||
		!C.SDL_SetJoystickVirtualAxis(js, C.SDL_GAMEPAD_AXIS_RIGHT_TRIGGER, trigger) {
		return fmt.Errorf("virtual right axes: %s", sdlError())
	}
	C.SDL_UpdateJoysticks()
	C.SDL_UpdateGamepads()
	C.SDL_PumpEvents()
	return nil
}

func setVirtualSDLButtonForTest(pads *sdlPadSet, id uint32, btn remoteinput.Code, down bool) error {
	var sdlBtn C.int
	switch btn {
	case remoteinput.ButtonDPadUp:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_DPAD_UP
	case remoteinput.ButtonDPadDown:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_DPAD_DOWN
	case remoteinput.ButtonDPadLeft:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_DPAD_LEFT
	case remoteinput.ButtonDPadRight:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_DPAD_RIGHT
	case remoteinput.ButtonL3:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_LEFT_STICK
	case remoteinput.ButtonR3:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_RIGHT_STICK
	case remoteinput.ButtonL:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_LEFT_SHOULDER
	case remoteinput.ButtonR:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_RIGHT_SHOULDER
	case remoteinput.ButtonA:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_SOUTH
	case remoteinput.ButtonB:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_EAST
	case remoteinput.ButtonX:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_WEST
	case remoteinput.ButtonY:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_NORTH
	case remoteinput.ButtonSelect:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_BACK
	case remoteinput.ButtonStart:
		sdlBtn = C.SDL_GAMEPAD_BUTTON_START
	default:
		return fmt.Errorf("unsupported test button %v", btn)
	}
	return setVirtualSDLPhysicalButton(pads, id, sdlBtn, down)
}

func setVirtualSDLGuideForTest(pads *sdlPadSet, id uint32, down bool) error {
	return setVirtualSDLPhysicalButton(pads, id, C.SDL_GAMEPAD_BUTTON_GUIDE, down)
}

func setVirtualSDLPhysicalButton(pads *sdlPadSet, id uint32, sdlBtn C.int, down bool) error {
	v := C.int(0)
	if down {
		v = 1
	}
	pad := pads.handle(C.SDL_JoystickID(id))
	if C.fogcast_virtual_button_on(pad, sdlBtn, v) == 0 {
		return fmt.Errorf("virtual button failed: %s", sdlError())
	}
	C.SDL_PumpEvents()
	return nil
}

func sdlPadSentCode(pads *sdlPadSet, id uint32, btn remoteinput.Code) remoteinput.Code {
	entry := pads.pads[C.SDL_JoystickID(id)]
	if entry == nil {
		return 0
	}
	switch btn {
	case remoteinput.ButtonA:
		return entry.sent[C.SDL_GAMEPAD_BUTTON_SOUTH]
	case remoteinput.ButtonB:
		return entry.sent[C.SDL_GAMEPAD_BUTTON_EAST]
	case remoteinput.ButtonY:
		return entry.sent[C.SDL_GAMEPAD_BUTTON_NORTH]
	default:
		return 0
	}
}

func sdlPadForTest(pads *sdlPadSet, id uint32) *sdlPad {
	return pads.pads[C.SDL_JoystickID(id)]
}
