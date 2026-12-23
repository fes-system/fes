package tenfoot

import (
	"time"

	"github.com/fes-system/fes/sources/software/ui/shared"
)

// TypeText sends text from a physical keyboard to whatever takes it: the
// console, a Settings field, or a room that takes typed text.
func (a *App) TypeText(text string, now time.Time) {
	text = shared.SanitizeFieldText(text)
	if text == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.typeTextLocked(text, now)
}

func (a *App) typeTextLocked(text string, now time.Time) {
	a.noteActivityLocked(now)
	if a.consumeAttractLocked(CmdNone, now) {
		return
	}
	if a.console.open {
		if a.console.io != nil {
			a.console.scrollOffset = 0
			a.console.io.feed([]byte(text))
		}
		return
	}
	if a.settingsOSKOpenLocked() {
		a.settingsOSKField.Insert(text)
		return
	}
	if a.roomTextInputLocked() {
		a.room.Text(text)
		a.applyRoomActionsLocked()
	}
}

// SearchBackspace deletes the last typed rune.
func (a *App) SearchBackspace(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.searchBackspaceLocked(now)
}

func (a *App) searchBackspaceLocked(now time.Time) {
	a.noteActivityLocked(now)
	if a.consumeAttractLocked(CmdBack, now) {
		return
	}
	if a.settingsOSKOpenLocked() {
		if a.settingsOSKField.Buffer == "" {
			return
		}
		a.settingsOSKField.Backspace()
		return
	}
	if a.roomTextInputLocked() {
		a.room.Input("backspace")
		a.applyRoomActionsLocked()
	}
}

// ConfirmSearch ends text entry (physical Enter).
func (a *App) ConfirmSearch(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirmSearchLocked(now)
}

func (a *App) confirmSearchLocked(now time.Time) {
	a.noteActivityLocked(now)
	if a.consumeAttractLocked(CmdSelect, now) {
		return
	}
	if a.settingsOSKOpenLocked() {
		a.submitSettingsOSKLocked()
		return
	}
	if a.roomTextInputLocked() {
		// Enter ends the room's entry.
		a.room.Input("text_done")
		a.applyRoomActionsLocked()
	}
}

// roomTextInputLocked reports whether the open room takes typed text
// (room.text_input) and has the input: no launcher overlay is above it.
func (a *App) roomTextInputLocked() bool {
	return a.room != nil && a.room.TextInput() && !a.settingsOpen &&
		!a.settingsOSKOpenLocked() && !a.firmwarePickerOpen && !a.tapePickerOpen &&
		!a.firmwareCard.Open && !a.detailOpen && !a.roomChoiceOpen && !a.console.open
}

// OSKOpen reports whether key characters are text: a Settings field or a
// room that takes typed text.
func (a *App) OSKOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.textEntryOpenLocked()
}

// textEntryOpenLocked reports whether key characters are text, not
// shortcuts: a Settings field or a room that takes typed text
// (room.text_input). Every keyboard path asks this.
func (a *App) textEntryOpenLocked() bool {
	return a.settingsOSKOpenLocked() || a.roomTextInputLocked()
}
