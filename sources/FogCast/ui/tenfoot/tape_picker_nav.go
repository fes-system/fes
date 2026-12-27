package tenfoot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/shared"
)

func (a *App) handleTapePickerLocked(cmd Command) {
	if !a.tapePickerOpen {
		return
	}
	if cmd == CmdStop {
		a.startStopLocked()
		return
	}
	if a.tapePickerBusy {
		if cmd == CmdBack {
			a.tapePickerStatus = "Tape change in progress"
			a.status = a.tapePickerStatus
		}
		return
	}
	if cmd == CmdSortCycle && a.mediaControlsDirect && a.guestKeyboardMachineLocked() != "" {
		a.openGuestKeyboardLocked()
		return
	}
	n := len(a.tapePickerRows)
	if n == 0 {
		if cmd == CmdBack {
			if a.tapePickerAtSlots {
				a.dismissMediaControlsLocked()
				return
			}
			if a.tapePickerAtRoots {
				if a.tapePickerCanReturnToSlotsLocked() {
					a.showTapePickerSlotsLocked()
					return
				}
				a.dismissMediaControlsLocked()
				return
			}
			a.showTapePickerRootsLocked(a.tapePickerPromptLocked())
		}
		return
	}
	if a.tapePickerIndex < 0 {
		a.tapePickerIndex = 0
	}
	if a.tapePickerIndex >= n {
		a.tapePickerIndex = n - 1
	}
	switch cmd {
	case CmdUp, CmdLeft, CmdTabPrev:
		a.tapePickerIndex = (a.tapePickerIndex - 1 + n) % n
	case CmdDown, CmdRight, CmdTab:
		a.tapePickerIndex = (a.tapePickerIndex + 1) % n
	case CmdBack:
		a.tapePickerBackLocked()
	case CmdDetails, CmdSearch:
		a.tapePickerDetailsLocked()
	case CmdSelect:
		a.tapePickerConfirmLocked()
	}
}

func (a *App) tapePickerBackLocked() {
	if a.tapePickerAtSlots {
		a.dismissMediaControlsLocked()
		return
	}
	if a.tapePickerAtRoots {
		if a.tapePickerCanReturnToSlotsLocked() {
			a.showTapePickerSlotsLocked()
			return
		}
		a.dismissMediaControlsLocked()
		return
	}
	path := a.tapePickerPath
	parent := filepath.Dir(path)
	if parent == path || parent == "." {
		a.showTapePickerRootsLocked(a.tapePickerPromptLocked())
		return
	}
	for _, row := range a.tapePickerRows {
		if row.Kind == tapePickerKindParent {
			a.showTapePickerDirLocked(row.Path, "")
			return
		}
	}
	a.showTapePickerDirLocked(parent, "")
}

func (a *App) tapePickerDetailsLocked() {
	row, ok := a.tapePickerRowLocked()
	if !ok {
		return
	}
	switch row.Kind {
	case tapePickerKindSlot:
		a.enterTapePickerSlotLocked(row.Unit)
	case tapePickerKindFile:
		if row.Selectable {
			a.tapePickerStatus = row.Name + " · Select to insert into the running machine."
		} else {
			a.tapePickerStatus = "This file does not match the running machine's media format or size limits."
		}
		a.status = a.tapePickerStatus
	case tapePickerKindEject:
		a.tapePickerStatus = "Eject the running machine's current medium."
		a.status = a.tapePickerStatus
	case tapePickerKindSetDisk:
		a.tapePickerStatus = row.SetMediaName + " · Select to put it in the running machine."
		a.status = a.tapePickerStatus
	case tapePickerKindStarter:
		if row.Starter != nil {
			a.tapePickerStatus = row.Starter.Controls + " · " + row.Starter.License + " · " + row.Starter.SourceURL
			if row.Starter.RAMKB > 0 {
				a.tapePickerStatus = fmt.Sprintf("%d KiB RAM · %s", row.Starter.RAMKB, a.tapePickerStatus)
			}
			a.status = a.tapePickerStatus
		}
	case tapePickerKindDir, tapePickerKindRoot:
		a.showTapePickerDirLocked(row.Path, "")
	case tapePickerKindParent:
		a.tapePickerBackLocked()
	case tapePickerKindOSK:
		a.openTapePathOSKLocked()
	}
}

func (a *App) tapePickerConfirmLocked() {
	row, ok := a.tapePickerRowLocked()
	if !ok {
		return
	}
	switch row.Kind {
	case tapePickerKindSlot:
		a.enterTapePickerSlotLocked(row.Unit)
	case tapePickerKindOSK:
		a.openTapePathOSKLocked()
	case tapePickerKindEject:
		a.startTapeEjectLocked()
	case tapePickerKindStarter:
		if row.Starter != nil {
			a.startStarterTapeArmLocked(*row.Starter)
		}
	case tapePickerKindSetDisk:
		a.startSetDiskArmLocked(row)
	case tapePickerKindRoot, tapePickerKindDir:
		a.showTapePickerDirLocked(row.Path, "")
	case tapePickerKindParent:
		a.tapePickerBackLocked()
	case tapePickerKindFile:
		if !row.Selectable {
			a.tapePickerStatus = "This file does not match the running machine's media format or size limits."
			a.status = a.tapePickerStatus
			return
		}
		a.startTapeArmLocked(row.Path)
	}
}

func (a *App) tapePickerRowLocked() (TapePickerRow, bool) {
	if a.tapePickerIndex < 0 || a.tapePickerIndex >= len(a.tapePickerRows) {
		return TapePickerRow{}, false
	}
	return a.tapePickerRows[a.tapePickerIndex], true
}

func (a *App) openTapePathOSKLocked() {
	a.settingsOSKKind = settingsOSKTapePath
	a.settingsOSKIndex = 0
	a.settingsOSKIsAdd = false
	path := a.tapePickerPath
	if _, _, _, ok := splitDrivePath(path); ok {
		path = ""
	}
	a.settingsOSKField = shared.TextField{Buffer: path}
	a.settingsOSKField.OSK.Reset()
	a.settingsOSKField.OSK.CyclePage(1)
}

func (a *App) submitTapePathOSKLocked() {
	if a.settingsOSKKind != settingsOSKTapePath {
		a.closeSettingsOSKLocked()
		return
	}
	path := strings.TrimSpace(a.settingsOSKField.Buffer)
	a.closeSettingsOSKLocked()
	if path == "" {
		a.tapePickerStatus = "Tape path is empty"
		a.status = a.tapePickerStatus
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		a.tapePickerStatus = err.Error()
		a.status = a.tapePickerStatus
		return
	}
	if info.IsDir() {
		a.showTapePickerDirLocked(path, "")
		return
	}
	a.startTapeArmLocked(path)
}
