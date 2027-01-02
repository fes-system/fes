package tenfoot

import (
	"image"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// PointerKind is the sofa widget under a pointer coordinate.
type PointerKind int

const (
	PointerNone PointerKind = iota
	PointerDetail
	PointerCarousel
	PointerOSK
	PointerSettings
	PointerTopBar
	PointerAttract
	PointerBackdrop
	PointerRoom
	PointerRoomChoice
	PointerRoomDestination
	PointerLaunchOverlay
	PointerFirmwarePicker
	PointerStorage
	PointerCoreLibrary
	PointerTapePicker
	PointerPlayMenuButton
	PointerPlayMenu
	PointerDetailRemove
	PointerDetailRemoveCancel
	PointerGuestKeyboard
	PointerKeyboardShortcut
	PointerNDSChoice
	PointerFirmwareCard
	PointerLaunchBIOS
)

// PointerHit is one hit-test result in logical sofa pixels.
type PointerHit struct {
	Kind  PointerKind
	Index int
	KeyID string
}

func (k PointerKind) String() string {
	switch k {
	case PointerFirmwareCard:
		return "firmware-card"
	case PointerNDSChoice:
		return "nds-choice"
	case PointerDetail:
		return "detail"
	case PointerDetailRemove:
		return "detail-remove"
	case PointerDetailRemoveCancel:
		return "detail-remove-cancel"
	case PointerCarousel:
		return "carousel"
	case PointerOSK:
		return "osk"
	case PointerSettings:
		return "settings"
	case PointerTopBar:
		return "top-bar"
	case PointerAttract:
		return "attract"
	case PointerBackdrop:
		return "backdrop"
	case PointerRoom:
		return "room"
	case PointerRoomChoice:
		return "room-choice"
	case PointerRoomDestination:
		return "room-destination"
	case PointerLaunchOverlay:
		return "launch-overlay"
	case PointerLaunchBIOS:
		return "launch-bios"
	case PointerCoreLibrary:
		return "core-library"
	case PointerStorage:
		return "storage"
	case PointerFirmwarePicker:
		return "firmware-picker"
	case PointerTapePicker:
		return "tape-picker"
	case PointerGuestKeyboard:
		return "guest-keyboard"
	case PointerKeyboardShortcut:
		return "keyboard-shortcut"
	case PointerPlayMenuButton:
		return "play-menu-button"
	case PointerPlayMenu:
		return "play-menu"
	default:
		return "none"
	}
}

// HitTest reports the topmost sofa widget at logical pixel (x, y).
func HitTest(snap Snapshot, x, y int) PointerHit {
	if snap.GuestKeyboard.Machine != "" {
		if snap.GuestKeyboard.point(snap.Screen, x, y) {
			return PointerHit{Kind: PointerGuestKeyboard}
		}
		return PointerHit{}
	}
	// Settings › Controllers is driven from a pad or the keyboard.
	if snap.PadGuide.Pad.Open || snap.Controllers.Open {
		return PointerHit{}
	}
	if snap.FirmwareCard.Open && !snap.CoreLibrary.Open {
		if !snap.FirmwareCard.LicenceView {
			for i, r := range firmwareCardButtonRects(snap) {
				if r.contains(x, y) {
					return PointerHit{Kind: PointerFirmwareCard, Index: i}
				}
			}
		}
		if firmwareCardRect(snap).contains(x, y) {
			return PointerHit{}
		}
		return PointerHit{Kind: PointerBackdrop}
	}

	if snap.Attract.Active {
		return PointerHit{Kind: PointerAttract}
	}
	if snap.OSK.Open {
		geom, keys, ok := oskLayout(snap)
		if ok {
			for _, key := range keys {
				if (rectI{X: key.X, Y: key.Y, W: key.W, H: key.H}).contains(x, y) {
					return PointerHit{Kind: PointerOSK, Index: key.Row, KeyID: key.ID}
				}
			}
			if geom.contains(x, y) {
				return PointerHit{}
			}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if snap.Storage.Open {
		overlay := snap
		overlay.FirmwarePicker = snap.Storage
		if panel, ok := firmwarePickerPanel(overlay); ok {
			if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.Storage.Rows) {
				return PointerHit{Kind: PointerStorage, Index: idx}
			}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if snap.CoreLibrary.Open {
		overlay := snap
		overlay.FirmwarePicker = snap.CoreLibrary
		if panel, ok := firmwarePickerPanel(overlay); ok {
			if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.CoreLibrary.Rows) {
				return PointerHit{Kind: PointerCoreLibrary, Index: idx}
			}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if snap.GPUParked && !snap.TapePicker.Open {
		if button, ok := playMenuButton(snap); ok && button.contains(x, y) {
			return PointerHit{Kind: PointerPlayMenuButton}
		}
		return PointerHit{}
	}
	if lay, ok := settingsControlPanelLayout(snap); ok {
		if snap.Settings.Section == settingsSectionList {
			for _, tile := range lay.Tiles {
				if tile.Rect.contains(x, y) && tile.Index >= 0 && tile.Index < len(snap.Settings.Rows) {
					return PointerHit{Kind: PointerSettings, Index: tile.Index}
				}
			}
			for _, item := range lay.TopBar {
				if item.Rect.contains(x, y) {
					return PointerHit{Kind: PointerTopBar, KeyID: item.Place}
				}
			}
			if lay.Frame.contains(x, y) {
				return PointerHit{}
			}
			return PointerHit{Kind: PointerBackdrop}
		}
		if idx, hit := lay.RowsPanel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.Settings.Rows) {
			return PointerHit{Kind: PointerSettings, Index: idx}
		}
		if lay.Frame.contains(x, y) {
			return PointerHit{}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if panel, ok := firmwarePickerPanel(snap); ok {
		if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.FirmwarePicker.Rows) {
			return PointerHit{Kind: PointerFirmwarePicker, Index: idx}
		}
		if panel.contains(x, y) {
			return PointerHit{}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if panel, ok := tapePickerPanel(snap); ok {
		if machineMediaPanel(snap) && snap.TapePicker.KeyboardHint != "" && snap.keyboardShortcutRect(panel).contains(x, y) {
			return PointerHit{Kind: PointerKeyboardShortcut}
		}
		if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.TapePicker.Rows) {
			return PointerHit{Kind: PointerTapePicker, Index: idx}
		}
		if panel.contains(x, y) {
			return PointerHit{}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if panel, ok := playMenuPanel(snap); ok {
		if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.PlayMenu.Rows) {
			return PointerHit{Kind: PointerPlayMenu, Index: idx}
		}
		if panel.contains(x, y) {
			return PointerHit{}
		}
		return PointerHit{Kind: PointerBackdrop}
	}
	if snap.Room.Open {
		if panel, ok := launchOverlayPanel(snap); ok {
			if snap.LaunchBIOS != "" && launchBIOSButton(panel).contains(x, y) {
				return PointerHit{Kind: PointerLaunchBIOS}
			}
			if panel.contains(x, y) {
				return PointerHit{Kind: PointerLaunchOverlay}
			}
			return PointerHit{Kind: PointerBackdrop}
		}
		if panel, ok := roomChoicePanel(snap); ok {
			if idx, hit := panel.rowAt(x, y); hit && idx >= 0 && idx < len(snap.Room.Choice.Rows) {
				return PointerHit{Kind: PointerRoomChoice, Index: idx}
			}
			if panel.contains(x, y) {
				return PointerHit{}
			}
			return PointerHit{Kind: PointerBackdrop}
		}
		if snap.Detail.Open {
			if view := snap.Detail.nds; view != nil {
				panel := view.panel(snap)
				if i, ok := panel.rowAt(x, y); ok && i >= 0 && i < len(view.rows) {
					return PointerHit{Kind: PointerNDSChoice, Index: i}
				}
				if panel.contains(x, y) {
					return PointerHit{}
				}
				return PointerHit{Kind: PointerBackdrop}
			}
			if hit, ok := detailRemoveHit(snap, x, y); ok {
				return hit
			}
			if snap.Detail.RemoveConfirm {
				return PointerHit{}
			}
			if geom, ok := detailGeomOf(snap); ok {
				if geom.Carousel.contains(x, y) {
					return PointerHit{Kind: PointerCarousel}
				}
				if geom.Pane.contains(x, y) {
					return PointerHit{Kind: PointerDetail}
				}
			}
			return PointerHit{Kind: PointerBackdrop}
		}
		if pane, ok := roomDestGeom(snap); ok && pane.contains(x, y) {
			return PointerHit{Kind: PointerRoomDestination}
		}
		if hit, ok := snap.Room.Frame.HitAt(float32(x-snap.Room.OffsetX), float32(y-snap.Room.OffsetY)); ok {
			return PointerHit{Kind: PointerRoom, KeyID: hit.ID}
		}
		return PointerHit{}
	}
	return PointerHit{}
}

// PointerMove updates sofa focus from a pointer coordinate. Hover does not
// activate; primary click does. Coordinates are logical sofa pixels.
func (a *App) PointerMove(x, y int, now time.Time) {
	a.PointerMoveFrom(0, x, y, now)
}

// PointerMoveFrom is PointerMove with an SDL mouse instance id for affinity.
func (a *App) PointerMoveFrom(id, x, y int, now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	if a.guestKeyboard.Machine != "" {
		a.noteInputLocked(InputMouse, id)
		a.guestKeyboard.point(a.screen, x, y)
		return
	}
	if a.console.open {
		a.noteInputLocked(InputMouse, id)
		a.desktopPointerMoveLocked(x, y)
		return
	}
	if a.tapePickerOpen || a.firmwarePickerOpen || a.firmwareCard.Open {
		a.noteInputLocked(InputMouse, id)
		a.applyPointerFocusLocked(a.hitTestLocked(x, y))
		return
	}
	if a.gpuParked {
		return
	}
	if !a.roomDuringPlay && (a.forwardsCoreKeyboardLocked() || a.sessionStopOfferedLocked()) {
		return
	}
	a.noteInputLocked(InputMouse, id)
	if a.attractActive {
		a.hideAttractLocked()
		return
	}
	a.applyPointerFocusLocked(a.hitTestLocked(x, y))
}

// PointerClick focuses the widget under the pointer and activates it
// (launch, OSK key, overlay confirm). Empty space does not activate the
// previously focused title.
func (a *App) PointerClick(x, y int, now time.Time) {
	a.PointerClickFrom(0, x, y, now)
}

// PointerClickFrom is PointerClick with an SDL mouse instance id for affinity.
func (a *App) PointerClickFrom(id, x, y int, now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	if a.guestKeyboard.Machine != "" {
		a.noteInputLocked(InputMouse, id)
		if a.guestKeyboard.point(a.screen, x, y) {
			a.handleGuestKeyboardLocked(CmdSelect)
		} else if !image.Pt(x, y).In(guestKeyboardPanel(a.screen)) {
			a.handleGuestKeyboardLocked(CmdBack)
		}
		return
	}
	if a.console.open {
		a.noteInputLocked(InputMouse, id)
		a.desktopLeftDownLocked(x, y, now)
		return
	}
	if a.tapePickerOpen || a.firmwarePickerOpen || a.firmwareCard.Open {
		a.noteInputLocked(InputMouse, id)
		hit := a.hitTestLocked(x, y)
		a.applyPointerFocusLocked(hit)
		a.activatePointerHitLocked(hit, now)
		return
	}
	if a.kitHostPreparing {
		// Buttons wait while a game is prepared, and so do clicks.
		return
	}
	if a.gpuParked {
		hit := a.hitTestLocked(x, y)
		if hit.Kind == PointerPlayMenuButton {
			a.noteInputLocked(InputMouse, id)
			a.activatePointerHitLocked(hit, now)
		}
		return
	}
	if !a.roomDuringPlay && (a.forwardsCoreKeyboardLocked() || a.sessionStopOfferedLocked()) {
		return
	}
	a.noteInputLocked(InputMouse, id)
	if a.attractActive {
		a.consumeAttractLocked(CmdSelect, now)
		return
	}
	hit := a.hitTestLocked(x, y)
	if a.themeRevertActive && !a.settingsOpen && !a.settingsOSKOpenLocked() {
		if hit.Kind == PointerBackdrop {
			a.revertThemeLocked()
		} else {
			a.confirmThemeLocked()
		}
		return
	}
	a.clearRoomPressLocked()
	a.applyPointerFocusLocked(hit)
	a.activatePointerHitLocked(hit, now)
}

func (a *App) hitTestLocked(x, y int) PointerHit {
	return HitTest(a.pointerSnapshotLocked(), x, y)
}

func (a *App) pointerSnapshotLocked() Snapshot {
	session := a.sessionSnapshotLocked()
	snap := Snapshot{
		Screen:         a.screen,
		Theme:          a.theme.Complete(),
		Controllers:    ControllersSnapshot{Open: a.controllers.open},
		PadGuide:       PadGuideSnapshot{Pad: ControllersSnapshot{Open: a.padGuideOpen}},
		GPUParked:      a.gpuParked,
		Session:        session,
		Launch:         a.launch,
		LaunchBIOS:     a.launchBIOSLocked(),
		Prepare:        a.kitHostPrepare,
		Attract:        AttractSnapshot{Active: a.attractActive},
		Settings:       a.settingsSnapshotLocked(),
		OSK:            a.oskSnapshotLocked(),
		Detail:         a.detailSnapshotLocked(),
		DetailPlay:     a.detailPlayLocked(),
		Affinity:       a.affinity.current.Kind,
		FocusDetail:    a.focusDetailLocked(),
		Room:           a.roomSnapshotLocked(false),
		Storage:        a.driveSettingsSnapshotLocked(),
		CoreLibrary:    a.coreLibrarySnapshotLocked(),
		FirmwarePicker: a.firmwarePickerSnapshotLocked(),
		TapePicker:     a.tapePickerSnapshotLocked(),
		PlayMenu:       a.playMenuSnapshotLocked(session),
		FirmwareCard:   a.firmwareCardSnapshotLocked(),
	}
	return snap
}

func (a *App) applyPointerFocusLocked(hit PointerHit) {
	switch hit.Kind {
	case PointerOSK:
		if hit.KeyID == "" {
			return
		}
		if a.settingsOSKOpenLocked() {
			a.settingsOSKField.OSK.SelectID(hit.KeyID)
		}
	case PointerSettings:
		if hit.Index >= 0 {
			if hit.Index != a.settingsIndex {
				// Moving off Factory reset cancels its confirm, as Up/Down do.
				a.settingsConfirm = ""
			}
			a.settingsIndex = hit.Index
			a.settingsScopeFocus = false
		}
	case PointerStorage:
		if !a.driveSettings.Busy {
			a.driveSettings.Index = hit.Index
		}
	case PointerCoreLibrary:
		if !a.coreLibrary.Busy && hit.Index >= 0 && hit.Index < len(a.coreLibraryRowsLocked()) {
			a.coreLibrary.Index = hit.Index
		}
	case PointerFirmwareCard:
		a.firmwareCard.Focus = hit.Index
	case PointerFirmwarePicker:
		if hit.Index >= 0 && hit.Index < len(a.firmwarePickerRows) {
			a.firmwarePickerIndex = hit.Index
		}
	case PointerTapePicker:
		if hit.Index >= 0 && hit.Index < len(a.tapePickerRows) {
			a.tapePickerIndex = hit.Index
		}
	case PointerPlayMenu:
		if rows := a.playMenuRowsLocked(); hit.Index >= 0 && hit.Index < len(rows) {
			a.focusPlayMenuLocked(rows[hit.Index].ID)
		}
	case PointerNDSChoice:
		if p := a.ndsSetup; p != nil && hit.Index >= 0 && hit.Index < p.count() {
			p.index = hit.Index
		}
	case PointerRoomChoice:
		if hit.Index >= 0 && hit.Index < len(a.roomChoice) {
			a.roomChoiceIndex = hit.Index
		}
	case PointerRoom:
		if a.room != nil && hit.KeyID != "" && a.room.Err() == nil {
			a.room.Hover(hit.KeyID)
			a.applyRoomActionsLocked()
		}
	}
}

func (a *App) activatePointerHitLocked(hit PointerHit, now time.Time) {
	switch hit.Kind {
	case PointerDetailRemove:
		if a.detailRemoveID != "" {
			a.handleDetailRemoveConfirmLocked(CmdSelect)
		} else {
			a.startDetailRemovalLocked()
		}
		return
	case PointerDetailRemoveCancel:
		a.handleDetailRemoveConfirmLocked(CmdBack)
		return
	case PointerDetail:
		if a.room != nil && a.detailOpen {
			a.pressRoomLocked(func() { a.applyRoomDestinationConfirmLocked() })
		}
	case PointerCarousel:
		a.stepCarouselLocked(1)
	case PointerOSK:
		if a.settingsOSKOpenLocked() {
			a.handleSettingsOSKLocked(CmdSelect)
		}
	case PointerSettings:
		a.handleSettingsLocked(CmdSelect)
	case PointerTopBar:
		if hit.KeyID != rooms.PlaceSettings {
			a.goToPlaceLocked(hit.KeyID)
		}
	case PointerStorage:
		a.handleDriveSettingsLocked(CmdSelect)
	case PointerCoreLibrary:
		a.handleCoreLibraryLocked(CmdSelect)
	case PointerFirmwareCard:
		a.handleFirmwareCardLocked(CmdSelect)
	case PointerFirmwarePicker:
		a.handleFirmwarePickerLocked(CmdSelect)
	case PointerTapePicker:
		a.handleTapePickerLocked(CmdSelect)
	case PointerKeyboardShortcut:
		a.handleTapePickerLocked(CmdSortCycle)
	case PointerPlayMenu:
		a.handlePlayMenuLocked(CmdSelect)
	case PointerPlayMenuButton:
		a.openPlayMenuLocked()
	case PointerNDSChoice:
		a.handleNDSSetupLocked(CmdSelect)
	case PointerRoomChoice:
		a.handleRoomChoiceLocked(CmdSelect)
	case PointerLaunchOverlay:
		a.handleLaunchOverlayLocked(CmdSelect)
	case PointerLaunchBIOS:
		a.handleLaunchOverlayLocked(CmdDetails)
	case PointerRoom:
		if a.launchOverlayActiveLocked() {
			return
		}
		if a.room != nil && hit.KeyID != "" && a.room.Err() == nil {
			a.roomStartup = roomStartup{}
			a.pressRoomLocked(func() {
				a.room.Activate(hit.KeyID)
				a.applyRoomActionsLocked()
				if a.room != nil {
					a.applyRoomDestinationConfirmLocked()
				}
			})
		}
	case PointerRoomDestination:
		a.pressRoomLocked(a.openRoomDetailsLocked)
	case PointerBackdrop:
		a.pointerBackdropLocked(now)
	}
}

func (a *App) pointerBackdropLocked(now time.Time) {
	switch {
	case a.firmwareCard.Open && !a.coreLibrary.Open:
		a.handleFirmwareCardLocked(CmdBack)
	case a.settingsOSKOpenLocked():
		a.handleSettingsOSKLocked(CmdBack)
	case a.driveSettings.Open:
		a.handleDriveSettingsLocked(CmdBack)
	case a.coreLibrary.Open:
		a.handleCoreLibraryLocked(CmdBack)
	case a.firmwarePickerOpen:
		a.handleFirmwarePickerLocked(CmdBack)
	case a.tapePickerOpen:
		a.handleTapePickerLocked(CmdBack)
	case a.settingsOpen:
		a.handleSettingsLocked(CmdBack)
	case a.roomDuringPlay:
		a.handlePlayMenuLocked(CmdBack)
	case a.launchOverlayActiveLocked():
		a.handleLaunchOverlayLocked(CmdBack)
	case a.ndsSetup != nil:
		a.handleNDSSetupLocked(CmdBack)
	case a.roomChoiceOpen, a.detailOpen && a.room != nil:
		a.closeRoomOverlaysLocked()
	}
}
