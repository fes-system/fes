package tenfoot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// SetRooms installs the discovered room packs. dir is shown in settings.
func (a *App) SetRooms(index *rooms.Index, dir string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.roomsIndex = index
	a.roomsDir = dir
}

// SetHomeRooms selects the Home overlay (true) or the library (false) as the
// screen shown at start. Home always lists pinned rooms, recently played
// games, installed rooms, and the library once opened.
func (a *App) SetHomeRooms(on bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.homeRooms = on
}

// SetHomeRoom names the room opened as the root at start and for Home when
// Home is rooms. Empty, or an id that cannot be opened, uses the picker.
// The id is kept even when it fails the pack id rule so the fallback can
// name it in host diagnostics.
func (a *App) SetHomeRoom(id string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.homeRoom = strings.TrimSpace(id)
}

// RoomOpen reports whether a scripted room owns the screen.
func (a *App) RoomOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.room != nil
}

// RoomPickerOpen reports whether the home picker overlay is on screen.
func (a *App) RoomPickerOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.roomPickerOpen
}

func (a *App) roomsAvailableLocked() bool {
	if a.roomsIndex == nil {
		return false
	}
	for _, pack := range a.roomsIndex.Packs {
		if userFacingRoom(pack.ID) {
			return true
		}
	}
	return false
}

func (a *App) showHomeLocked() {
	if !a.homeRooms {
		return
	}
	// Kit startup can spend tens of seconds waiting for the local host.
	// Don't run a hidden room, issue library queries or start its retry
	// clock until the host lets us show the menu.
	if a.hostAwaitStatus {
		a.roomStartup = roomStartup{awaitHost: true}
		return
	}
	a.roomStartup = roomStartup{until: time.Now().Add(roomStartupGrace)}
	if a.openHomeRoomAsRootLocked() {
		if a.rootHomeLocked() || a.setupRoomOpenLocked() {
			a.roomStartup.room = a.room
			if a.room.Err() != nil {
				a.roomFailedLocked(time.Now())
			}
		} else {
			a.roomStartup = roomStartup{}
		}
		return
	}
	a.roomStartup = roomStartup{}
	if a.roomsIndex != nil && a.roomsIndex.ValidCount() > 0 {
		a.openRoomPickerLocked()
	}
}

func (a *App) roomPickerSnapshotLocked() RoomPickerSnapshot {
	if !a.roomPickerOpen {
		return RoomPickerSnapshot{}
	}
	return RoomPickerSnapshot{Open: true, Index: a.roomPickerIndex, Rows: a.roomPickerRowsLocked()}
}

func (a *App) closeRoomPickerLocked() {
	a.roomPickerOpen = false
}

func (a *App) toggleRoomPickerLocked() {
	if a.roomPickerOpen {
		a.closeRoomPickerLocked()
		return
	}
	a.openRoomPickerLocked()
}

func (a *App) roomStorePathLocked(id string) string {
	base := a.prefsPath
	if base == "" {
		base = defaultPrefsPath()
	}
	if base == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(base), "rooms", id+".state.json")
}

// openRoomLocked replaces the current room (if any) with id. Nested rooms
// are opened by pushing the live parent instance onto roomStack first
// (see applyRoomActionsLocked) so its state survives until Back.
func (a *App) openRoomLocked(id string) {
	a.openRoomWithSelectionLocked(id, "")
}

func (a *App) openRoomWithSelectionLocked(id, initialGameID string, initialCoreID ...string) {
	pack, ok := a.roomsIndex.Find(id)
	if !ok || !pack.Valid() {
		a.roomErr = fmt.Sprintf("room %s is not installed", id)
		a.status = a.roomErr
		return
	}
	if pack.Revision != "" {
		a.openInstalledRoomLocked(pack, false, initialGameID, initialCoreID...)
		return
	}
	a.openValidRoomLocked(pack, initialGameID, initialCoreID...)
}

// openValidRoomLocked replaces the current room with pack. It reports
// false only when rooms.New fails; a script error still leaves the
// instance up so the existing error panel can show it.
func (a *App) openValidRoomLocked(pack rooms.Pack, initialGameID string, initialCoreID ...string) bool {
	a.discardLibraryOriginLocked()
	a.closeRoomLocked()
	a.closeRoomOverlaysLocked()
	a.closeFiltersLocked()
	a.closeCollectionOverlaysLocked()
	a.searchOpen = false
	inst, err := a.newRoomInstanceLocked(pack, initialGameID, initialCoreID...)
	if err != nil {
		a.roomErr = err.Error()
		a.status = a.roomErr
		return false
	}
	a.loadRoomLocked(inst)
	return true
}

func (a *App) loadRoomLocked(inst *rooms.Instance) {
	a.room = inst
	a.roomErr = ""
	a.roomWasParked = a.gpuParked
	inst.SetSessionState(a.session.State)
	inst.SetLiveControls(a.liveControlsOfferedLocked())
	inst.SetOverlay(a.roomOverlayLocked())
	a.postUIEventLocked("ui.nav", map[string]string{"reason": "room", "view": "room:" + inst.ID()})
	if err := inst.Load(); err != nil {
		a.roomErr = err.Error()
		a.status = "room failed: " + err.Error()
		return
	}
	a.applyRoomActionsLocked()
	a.status = inst.Title()
}

// openHomeRoomAsRootLocked opens home_room as the only room when Home is
// rooms and the pack can be created. It reports false when Home is the
// library, no id is set, play already owns the screen, or the pack cannot
// be opened. A false result leaves the caller on today's picker path.
func (a *App) openHomeRoomAsRootLocked() bool {
	if a == nil || !a.homeRooms || a.roomDuringPlay || a.sessionStopOfferedLocked() {
		return false
	}
	id := strings.TrimSpace(a.homeRoom)
	if id == "" {
		return false
	}
	// Until first-run setup is finished or skipped, every way Home (Start,
	// the Home command, Settings) opens setup instead.
	if a.setupPendingLocked() {
		if a.setupRoomOpenLocked() {
			return true
		}
		if a.openSetupStepLocked(a.setupStartStepLocked()) {
			return true
		}
	}
	a.setup.step = -1
	if !a.refreshInstalledRoomsLocked() {
		return false
	}
	pack, reason, ok := a.resolveHomeRoomLocked(id)
	if !ok {
		a.noteHomeRoomFallbackLocked(id, reason)
		return false
	}
	// Home from the Library reclaims the suspended home room, keeping its
	// selection, rather than loading a new instance.
	restored := a.restoreLibraryOriginLocked()
	origin := a.room
	if a.reclaimHomeRoomLocked(id, pack.Revision) {
		// Reclaim resumes a room it switches to. When the restored origin
		// is itself the home room, resume it here so on_resume runs.
		if restored && a.room == origin {
			a.postUIEventLocked("ui.nav", map[string]string{"reason": "room-resume", "view": "room:" + origin.ID()})
			origin.Resume()
			a.applyRoomActionsLocked()
		}
		return true
	}
	if pack.Revision != "" {
		if a.openInstalledRoomLocked(pack, true, "") {
			// The room may have opened a nested child during load. Its trial
			// committed, so preserve that navigation and stack as-is.
			return true
		}
		// A failed update may have rolled selection back to a working home
		// room that is still below the current nested room in the stack.
		// Reclaim that restored revision instead of treating the child as a
		// successful Home transition.
		if fallback, _, ok := a.resolveHomeRoomLocked(id); ok {
			return a.reclaimHomeRoomLocked(id, fallback.Revision)
		}
		return false
	}
	prevStatus := a.status
	a.closeAllRoomsLocked()
	a.roomPickerOpen = false
	if a.openValidRoomLocked(pack, "") {
		return true
	}
	a.closeRoomLocked()
	a.roomErr = ""
	a.status = prevStatus
	a.noteHomeRoomFallbackLocked(id, "open failed")
	return false
}

func (a *App) resolveHomeRoomLocked(id string) (rooms.Pack, string, bool) {
	if !rooms.ValidRoomID(id) {
		return rooms.Pack{}, "invalid id", false
	}
	if !userFacingRoom(id) {
		if id == colecoArcadeRoomID {
			return rooms.Pack{}, "internal browser", false
		}
		return rooms.Pack{}, "internal setup", false
	}
	if a.roomsIndex == nil {
		return rooms.Pack{}, "missing", false
	}
	pack, ok := a.roomsIndex.Find(id)
	if !ok {
		return rooms.Pack{}, "missing", false
	}
	if !pack.Valid() {
		return rooms.Pack{}, "invalid", false
	}
	return pack, "", true
}

// reclaimHomeRoomLocked makes an already-open home room the only room.
// The root-most live instance is kept so Home does not reload it.
func (a *App) reclaimHomeRoomLocked(id, revision string) bool {
	var home *rooms.Instance
	for _, parent := range a.roomStack {
		if parent != nil && parent.ID() == id && parent.Revision() == revision && parent.Err() == nil && parent.ReleaseOnly() == !a.allCores {
			home = parent
			break
		}
	}
	if home == nil && a.room != nil && a.room.ID() == id && a.room.Revision() == revision && a.room.Err() == nil && a.room.ReleaseOnly() == !a.allCores {
		home = a.room
	}
	if home == nil {
		return false
	}
	switched := a.room != home
	left := ""
	if switched {
		if a.room != nil {
			left = a.room.Title()
		}
		a.closeRoomLocked()
	}
	for _, parent := range a.roomStack {
		if parent != nil && parent != home {
			parent.Close()
		}
	}
	a.roomStack = nil
	a.room = home
	a.roomPickerOpen = false
	a.showRoomStatusLocked(left)
	a.roomWasParked = a.gpuParked
	a.resizeRoomsLocked()
	if switched {
		a.postUIEventLocked("ui.nav", map[string]string{"reason": "home-room", "view": "room:" + home.ID()})
		home.Resume()
		a.applyRoomActionsLocked()
	}
	return a.room != nil && a.room.ID() == id
}

func (a *App) noteHomeRoomFallbackLocked(id, reason string) {
	// TODO(slice 5): fallback notice copy per brief §4
	fmt.Fprintf(os.Stderr, "tenfoot: home_room %q fallback: %s\n", id, reason)
	a.postUIEventLocked("ui.home_room_fallback", map[string]string{
		"room":   id,
		"reason": reason,
	})
}

// closeRoomLocked closes the current room only; parents on roomStack stay alive.
func (a *App) closeRoomLocked() {
	if a.roomStartup.room != nil {
		a.roomStartup = roomStartup{}
	}
	// A pending firmware lookup belongs to the room that requested it. Stop
	// it when that room is closed so a late reply cannot overlay its successor.
	a.closeFirmwareCardLocked()
	if a.room == nil {
		return
	}
	a.leaveBrowseActionsLocked()
	id := a.room.ID()
	a.room.Close()
	a.room = nil
	a.roomWaitAck = false
	a.roomErr = ""
	a.roomFrame = rooms.Frame{}
	a.closeRoomOverlaysLocked()
	a.postUIEventLocked("ui.nav", map[string]string{"reason": "room-close", "view": "room:" + id})
}

// closeAllRoomsLocked closes the current room and every suspended parent.
func (a *App) closeAllRoomsLocked() {
	a.closeRoomLocked()
	for _, parent := range a.roomStack {
		parent.Close()
	}
	a.roomStack = nil
}

// leaveRoomLocked resumes the suspended parent room or, at the root
// (including a home_room root), returns to the picker. A failed root Home
// is reopened as a fresh instance instead.
func (a *App) leaveRoomLocked() {
	a.closeRoomOverlaysLocked()
	if n := len(a.roomStack); n > 0 {
		parent := a.roomStack[n-1]
		a.roomStack = a.roomStack[:n-1]
		left := ""
		if a.room != nil {
			left = a.room.Title()
		}
		a.closeRoomLocked()
		a.room = parent
		a.roomWasParked = a.gpuParked
		a.showRoomStatusLocked(left)
		a.resizeRoomsLocked()
		a.postUIEventLocked("ui.nav", map[string]string{"reason": "room-resume", "view": "room:" + parent.ID()})
		parent.Resume()
		a.applyRoomActionsLocked()
		return
	}
	// The release-scoped Home is the v1 root destination. Keep it on screen
	// when Back is pressed; the broader picker is available when Home cannot
	// open, or when Show all cores restores the full navigation routes.
	if a.room != nil && builtinHomeRoom(a.room.ID()) &&
		a.room.ReleaseOnly() && a.room.Err() == nil {
		return
	}
	if a.failedRootHomeLocked() {
		a.reopenHomeLocked()
		return
	}
	a.closeRoomLocked()
	a.openRoomPickerLocked()
}

// resizeRoomsLocked pushes the current safe content box into the open room
// and any suspended parents.
func (a *App) resizeRoomsLocked() {
	if a.room != nil {
		w, h := a.roomContentSizeLocked(a.room.ID())
		a.room.Resize(w, h)
	}
	for _, parent := range a.roomStack {
		w, h := a.roomContentSizeLocked(parent.ID())
		parent.Resize(w, h)
	}
}

// Workbenches draw their own action rows across the room body. Keep native
// status and hints in the reserved footer instead of over those controls.
func roomHasWorkbenchFooter(id string) bool {
	switch id {
	case hardwareRoomID, systemRoomID:
		return true
	default:
		return false
	}
}

func (a *App) roomContentSizeLocked(id string) (int, int) {
	w, h := a.grid.contentWidth(), a.grid.contentHeight()
	if roomHasWorkbenchFooter(id) {
		h = max(1, h-hardwareRoomFooterHeight)
	}
	return w, h
}

func roomCommandName(cmd Command) string {
	return strings.ReplaceAll(cmd.String(), "-", "_")
}

func (a *App) roomSnapshotLocked(withImages bool) RoomSnapshot {
	if a.room == nil {
		return RoomSnapshot{}
	}
	w, h := a.roomContentSizeLocked(a.room.ID())
	if a.startupRetryPendingLocked() {
		return RoomSnapshot{Open: true, ID: a.room.ID(), Title: a.room.Title(), Starting: true, Width: w, Height: h}
	}
	notice := a.roomSessionNotice
	if a.roomDuringPlay && a.room.ID() == colecoArcadeRoomID {
		switch strings.TrimSpace(a.status) {
		case colecoCartridgeSessionStatus, runningMachineLibraryBlockedStatus:
			notice = strings.TrimSpace(a.status)
		}
	}
	snap := RoomSnapshot{
		Open:          true,
		ID:            a.room.ID(),
		Title:         a.room.Title(),
		Frame:         a.roomFrame,
		Err:           a.roomErr,
		OffsetX:       a.grid.contentLeft(),
		OffsetY:       a.grid.contentTop(),
		Width:         w,
		Height:        h,
		Destination:   a.roomDestinationLocked(),
		Choice:        a.roomChoiceSnapshotLocked(),
		Parents:       a.roomParentIDsLocked(),
		ReducedMotion: a.room.ReducedMotion(),
		DuringPlay:    a.roomDuringPlay,
		Notice:        notice,
	}
	snap.NoPanel = a.room.NoPanel()
	snap.ErrHome = a.failedRootHomeLocked()
	snap.HomeRetry = a.homeRetryPendingLocked()
	snap.WaitAck = a.roomWaitAck && snap.Destination.Confirm() == rooms.ConfirmWait
	if withImages {
		snap.Images = a.room.Images()
	}
	return snap
}

func (a *App) roomParentIDsLocked() []string {
	if len(a.roomStack) == 0 {
		return nil
	}
	ids := make([]string, 0, len(a.roomStack))
	for _, parent := range a.roomStack {
		if parent == nil {
			continue
		}
		ids = append(ids, parent.ID())
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

func homeWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "h"
	default:
		return "hold B"
	}
}

func settingsWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "o"
	default:
		return "GUIDE"
	}
}

func roomPickerHint(kind InputKind) string {
	return selectWord(kind) + " open  " + detailsWord(kind) + " pin  " + backWord(kind) + " close  " + settingsWord(kind) + " settings"
}

func (a *App) newRoomInstanceLocked(pack rooms.Pack, initialGameID string, initialCoreID ...string) (*rooms.Instance, error) {
	// Every room instance, including an installed room's update trial, is
	// created here. Drop queued grid covers before its scripts load, so
	// workers do not decode hidden covers during its first callbacks.
	// queueVisibleWork repeats this each frame while a room is on screen.
	a.dropHiddenGridWorkLocked()
	w, h := a.roomContentSizeLocked(pack.ID)
	coreID := ""
	if len(initialCoreID) > 0 {
		coreID = initialCoreID[0]
	}
	return rooms.New(pack, rooms.Options{
		Width:                  w,
		Height:                 h,
		Services:               roomServices{client: a.client},
		Index:                  a.roomsIndex,
		Theme:                  a.theme,
		ReducedMotion:          a.reducedMotion,
		ReleaseOnly:            !a.allCores,
		Released:               a.coreReleased,
		CoreName:               a.coreInfo.Name,
		CorePresentations:      a.coreInfo.Presented,
		CoreIcon:               a.coreInfo.Icon,
		KitName:                a.shownKitName,
		SetupStatus:            a.shownSetupStatus,
		Setup:                  a.roomSetupLocked(pack.ID),
		InitialGameID:          initialGameID,
		InitialCoreID:          coreID,
		SessionDisplayRequired: a.needsSessionDisplayLocked(),
		StorePath:              a.roomStorePathLocked(pack.ID),
		LocalShell:             a.localShell != nil,
		Local:                  a.localCores,
		Catalog:                a.catalogSvc,
		Budget:                 a.roomBudget,
	})
}
