package tenfoot

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func selectWord(kind InputKind) string {
	switch kind {
	case InputKeyboard:
		return "Enter"
	case InputMouse:
		return "click"
	default:
		return "A"
	}
}

func backWord(kind InputKind) string {
	switch kind {
	case InputKeyboard:
		return "Esc"
	case InputMouse:
		return "click empty"
	default:
		return "B"
	}
}

func westWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "x"
	default:
		return "X"
	}
}

func northWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "/"
	default:
		return "Y"
	}
}

func startWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "Q"
	default:
		return "START"
	}
}

func layoutWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "l"
	default:
		return "SELECT"
	}
}

func browseHint(kind InputKind) string {
	switch kind {
	case InputKeyboard:
		return "[ ] platform  x sort  g filter  Tab search  Enter launch  v fav  l layout  h home  o settings"
	case InputMouse:
		return "move focus  click launch"
	default:
		return "LB/RB platform  X sort  hold X filter  Y search  hold A view  hold Y fav  SELECT layout  hold B home  GUIDE settings"
	}
}

func sessionChromeHint(kind InputKind, retry bool, loadTape bool, keyboardHID bool) string {
	stop := "B stop"
	switch kind {
	case InputKeyboard, InputMouse:
		if retry {
			stop = "Esc/S retry Stop"
		} else if keyboardHID {
			stop = "hold Select+Start stop"
		} else {
			stop = "Backspace stop"
		}
	default:
		if retry {
			stop = "B retry Stop"
		}
	}
	hint := stop + "  " + startWord(kind) + " quit  " + layoutWord(kind) + " layout"
	if loadTape {
		hint += "  " + northWord(kind) + " load tape"
	}
	return hint
}

func detailHintFor(kind InputKind, count int) string {
	switch kind {
	case InputKeyboard:
		if count > 1 {
			return "Enter launch  Esc back  Left/Right screenshots  o settings"
		}
		return "Enter launch  Esc back  o settings"
	case InputMouse:
		return "click launch  click empty back"
	default:
		return detailHint(count)
	}
}

func oskHintFor(kind InputKind, page int) string {
	switch kind {
	case InputKeyboard:
		charset := "Tab symbols"
		if page == shared.OSKPageSymbols {
			charset = "Tab letters"
		}
		return "type  Enter done  Esc close  " + charset
	case InputMouse:
		return "click type  click empty close"
	default:
		return shared.OSKHint(page)
	}
}

func filterHintFor(kind InputKind, apply bool) string {
	if apply {
		return selectWord(kind) + " apply  " + backWord(kind) + " back"
	}
	return selectWord(kind) + " select  " + backWord(kind) + " back"
}

func viewPickerHint(kind InputKind) string {
	return selectWord(kind) + " open  " + westWord(kind) + " add/remove  " + northWord(kind) + " manage  " + backWord(kind) + " back"
}

func viewPickerFooterHint(kind InputKind) string {
	return selectWord(kind) + " open  " + westWord(kind) + " add/remove  " + northWord(kind) + " manage"
}

func collectionHintFor(kind InputKind, confirm bool) string {
	if confirm {
		return selectWord(kind) + " delete  " + backWord(kind) + " cancel"
	}
	return selectWord(kind) + " select  " + backWord(kind) + " back"
}

// The settings hints end with what Back does: "close" on the section list,
// "back" inside a section.
func settingsDefaultHint(kind InputKind, leave string) string {
	return selectWord(kind) + " confirm  " + backWord(kind) + " " + leave + "  Left/Right change"
}

func settingsActionHint(kind InputKind, action, extra, leave string) string {
	hint := selectWord(kind) + " " + action + "  " + backWord(kind) + " " + leave
	if extra != "" {
		hint = selectWord(kind) + " " + action + "  " + extra + "  " + backWord(kind) + " " + leave
	}
	return hint
}

func settingsRemoveHint(kind InputKind, action, extra, leave string) string {
	hint := selectWord(kind) + " " + action + "  " + westWord(kind) + " remove  " + backWord(kind) + " " + leave
	if extra != "" {
		hint = selectWord(kind) + " " + action + "  " + extra + "  " + westWord(kind) + " remove  " + backWord(kind) + " " + leave
	}
	return hint
}

func sessionAttachFallback(kind InputKind) string {
	return westWord(kind) + " attach/detach"
}

// AffinityBadge is the header device label for the current owner.
func (s Snapshot) AffinityBadge() string {
	switch s.Affinity {
	case InputMouse:
		return "MOUSE"
	case InputGamepad:
		if s.Gamepads > 0 {
			return fmt.Sprintf("PAD %d", s.Gamepads)
		}
		return "PAD"
	case InputKeyboard:
		return "KB"
	default:
		if s.Gamepads > 0 {
			return fmt.Sprintf("PAD %d", s.Gamepads)
		}
		return "KB"
	}
}

// HeaderHint is the on-screen footer/header hint for the affinity device,
// with a pad's buttons drawn as its glyphs.
func (s Snapshot) HeaderHint() string {
	return s.padHint(s.headerHintWords())
}

// padHint draws a hint's button words as the affinity pad's glyphs.
func (s Snapshot) padHint(hint string) string {
	if s.Affinity != InputGamepad {
		return hint
	}
	return s.Prompts.apply(hint)
}

func (s Snapshot) headerHintWords() string {
	kind := s.Affinity
	if s.OSK.Open {
		if h := strings.TrimSpace(s.OSK.Hint); h != "" {
			return h
		}
		return oskHintFor(kind, s.OSK.Page)
	}
	if s.Room.DuringPlay && !s.GPUParked && !s.TapePicker.Open {
		if s.RoomPicker.Open {
			return roomPickerHint(kind)
		}
		if s.Session.Coleco && s.Room.ID == colecoArcadeRoomID {
			return selectWord(kind) + " choose  " + backWord(kind) + " return to session  ·  Stop to play another cartridge"
		}
		hint := selectWord(kind) + " choose  " + backWord(kind) + " return to session"
		if s.Session.LoadTape {
			media := "load tape"
			if s.Session.MediaSelector {
				media = "change media"
			}
			hint += "  " + northWord(kind) + " " + media
		}
		return hint + "  ·  Machine keeps running"
	}
	if s.GPUParked || s.Session.State == "active" || s.Session.RetryStop {
		if s.TapePicker.Open {
			if h := strings.TrimSpace(s.TapePicker.Hint); h != "" {
				return h
			}
			return tapePickerHint(kind)
		}
		hint := sessionChromeHint(kind, s.Session.RetryStop, s.Session.LoadTape, s.Session.KeyboardHID)
		if s.Session.MediaSelector {
			hint = strings.ReplaceAll(hint, "load tape", "change media")
		}
		if s.Session.HardwareRoom {
			hint = strings.Replace(hint, "  "+layoutWord(kind)+" layout", "", 1)
			if s.Session.Coleco && !s.Session.ControlsOpen {
				switch kind {
				case InputKeyboard:
					hint += "  / change cartridge  ·  Home/F12 Coleco selector"
				case InputMouse:
					hint += "  Gamepad Guide changes cartridge  ·  Home Coleco selector"
				default:
					hint += "  GUIDE change cartridge  ·  Home Coleco selector"
				}
			} else {
				label := strings.ToLower(playingRoomLabel(s.Session))
				if s.Session.MediaSelector {
					label = "change media"
				}
				word := hardwareRoomWord(kind)
				if s.Session.KeypadSelect && word == "SELECT" {
					word = "GUIDE"
				}
				hint += "  " + word + " " + label
			}
		}
		if h := strings.TrimSpace(s.Session.InputHint); h != "" {
			return hint + "  " + h
		}
		if !s.Session.Diagnostic && s.Session.InputState != "" {
			return hint + "  " + sessionAttachFallback(kind)
		}
		return hint
	}
	if s.Filters.Open {
		if h := strings.TrimSpace(s.Filters.Hint); h != "" {
			return h
		}
		return filterHintFor(kind, false)
	}
	if s.CollectionMenu.Open {
		if h := strings.TrimSpace(s.CollectionMenu.Hint); h != "" {
			return h
		}
		return collectionHintFor(kind, s.CollectionMenu.Confirm)
	}
	if s.ViewPicker {
		return viewPickerHint(kind)
	}
	if s.RoomPicker.Open {
		return roomPickerHint(kind)
	}
	if s.CoreLibrary.Open {
		return s.CoreLibrary.Hint
	}
	if s.FirmwarePicker.Open {
		if h := strings.TrimSpace(s.FirmwarePicker.Hint); h != "" {
			return h
		}
		return firmwarePickerHint(kind)
	}
	if s.TapePicker.Open {
		if h := strings.TrimSpace(s.TapePicker.Hint); h != "" {
			return h
		}
		return tapePickerHint(kind)
	}
	if s.BrowseActions.Focused {
		return browseActionsHint(s)
	}
	if !s.Room.Open && s.BrowseActions.Visible {
		if _, hasSecondary := browseActionLabels(s.DetailPlay); hasSecondary {
			return s.libraryBrowseHint(browseActionsClosedHint(s))
		}
	}
	if s.Room.Open {
		if s.Room.Starting {
			return ""
		}
		if s.Room.Err != "" {
			return backWord(kind) + " home"
		}
		if copy := launchOverlayCopy(s); copy.Visible {
			if h := strings.TrimSpace(copy.Hint); h != "" {
				return h
			}
			if copy.Failed {
				return launchOverlayFailHint(kind)
			}
			return launchOverlayBusyHint(kind)
		}
		if s.Room.Choice.Open {
			if h := strings.TrimSpace(s.Room.Choice.Hint); h != "" {
				return h
			}
			return roomChoiceHint(kind)
		}
		if s.Room.Destination.LeaseHeld {
			return selectWord(kind) + " details  " + backWord(kind) + " back"
		}
		if s.CoreLibrary.Open {
			return s.CoreLibrary.Hint
		}
		if s.FirmwarePicker.Open {
			if h := strings.TrimSpace(s.FirmwarePicker.Hint); h != "" {
				return h
			}
			return firmwarePickerHint(kind)
		}
		if s.Detail.Open {
			if s.Detail.RemoveConfirm || s.Detail.RemoveAvailable {
				return s.Detail.Hint
			}
			if s.Room.Destination.Confirm() == rooms.ConfirmImportFirmware {
				return selectWord(kind) + " import  " + backWord(kind) + " close  " + settingsWord(kind) + " settings"
			}
			if s.Room.Destination.Kind == rooms.KindCore && s.Room.Destination.Confirm() == rooms.ConfirmExplain {
				return backWord(kind) + " close  " + settingsWord(kind) + " settings"
			}
			return selectWord(kind) + " play  " + backWord(kind) + " close  " + settingsWord(kind) + " settings"
		}
		if s.Room.ID == hardwareRoomID {
			return selectWord(kind) + " choose  ·  Arrows / D-pad move  ·  " + backWord(kind) + " back  ·  Home button opens rooms"
		}
		action := strings.TrimSpace(s.Room.Destination.Action)
		if action == "" {
			action = "confirm"
		}
		return selectWord(kind) + " " + strings.ToLower(action) + "  " + detailsWord(kind) + " details  " + backWord(kind) + " back  " + homeWord(kind) + " home  " + settingsWord(kind) + " settings"
	}
	if s.Detail.Open {
		if h := strings.TrimSpace(s.Detail.Hint); h != "" {
			return h
		}
		return detailHintFor(kind, s.Detail.Count)
	}
	return s.libraryBrowseHint(browseHint(kind))
}

func (s Snapshot) libraryBrowseHint(hint string) string {
	if to := strings.TrimSpace(s.LibraryBackTo); to != "" {
		// Replace the Home shortcut rather than adding another prompt;
		// Home itself still works.
		kind := s.Affinity
		back := backWord(kind) + " back to " + to
		if home := homeWord(kind) + " home"; strings.Contains(hint, home) {
			return strings.Replace(hint, home, back, 1)
		}
		return back + "  " + hint
	}
	return hint
}

// libraryDetailHint offers A only for what Confirm will do on this title.
func libraryDetailHint(kind InputKind, count int, d rooms.Destination) string {
	parts := []string{}
	switch d.Confirm() {
	case rooms.ConfirmLaunch, rooms.ConfirmLaunchKitCartridge:
		parts = append(parts, selectWord(kind)+" play")
	case rooms.ConfirmImportFirmware:
		parts = append(parts, selectWord(kind)+" import BIOS")
	}
	parts = append(parts, backWord(kind)+" back")
	if kind == InputGamepad {
		parts = append(parts, "Y search")
	}
	if count > 1 {
		switch kind {
		case InputKeyboard, InputMouse:
			parts = append(parts, "Left/Right screenshots")
		default:
			parts = append(parts, "LEFT/RIGHT screenshots")
		}
	}
	parts = append(parts, settingsWord(kind)+" settings")
	return strings.Join(parts, "  ")
}
