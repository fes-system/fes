package tenfoot

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// RoomChoiceSnapshot is the edition-choice overlay shown for Needs a choice.
type RoomChoiceSnapshot struct {
	Open  bool
	Index int
	Rows  []hostclient.Game
	Hint  string
}

func roomPickKey(d rooms.Destination) string {
	return rooms.DestinationPreferenceKey(d)
}

func (a *App) roomDestinationLocked() rooms.Destination {
	if a.room == nil {
		return rooms.Destination{}
	}
	d := a.room.Destination()
	// Lease each candidate before a saved pick collapses the choice, so a
	// leased FPGA is not counted beside an emulator that can play.
	d = rooms.ApplyForeignLease(d, a.foreignKitLeaseLocked())
	if key := roomPickKey(d); key != "" && a.roomPicks != nil {
		if id := strings.TrimSpace(a.roomPicks[key]); id != "" {
			d = rooms.ApplyEditionPreference(d, id)
		}
	}
	if d.Kind == rooms.KindCore && (d.CoreLaunchable || d.CorePending) && a.client != nil && a.client.paired {
		switch {
		case a.foreignKitLeaseLocked():
			d.CorePending = false
			d.LeaseHeld = true
			d.Availability = rooms.AvailUnavailable
			d.Status = rooms.InUseStatus
			d.Action = ""
		case a.pairedKitStatusUnavailableLocked():
			d.CoreLaunchable = false
			d.CorePending = false
			d.CoreBlock = machineStatusUnknown
			d.Availability = rooms.AvailUnavailable
			d.Status = machineStatusUnknown
			d.Action = machineStatusUnknown
		}
	}
	d = a.applyKitHostCartridgeLocked(d)
	if a.session.State == "active" && a.roomDuringPlay && a.room.ID() == colecoArcadeRoomID && a.colecoSessionLocked() &&
		(d.Confirm() == rooms.ConfirmLaunch || d.Confirm() == rooms.ConfirmChoose) {
		// This room browses other ROM-linked cartridges while the current one
		// keeps running. Do not advertise its ordinary Ready / Play or choice copy.
		d.Status = colecoRunningDestinationStatus
		d.Action = colecoRunningDestinationAction
	}
	return d
}

// applyKitHostCartridgeLocked marks one present browse-only cartridge ready for
// local entry preparation on the kit host once a core for its system is
// installed (cartridgeCoreLocked). Paired
// shared hosts leave the destination unchanged because they cannot prepare that
// entry. Host-eligible rows, offline rows, and a shell with no local pad stay on
// the host classification. A missing core explains itself here.
func (a *App) applyKitHostCartridgeLocked(d rooms.Destination) rooms.Destination {
	if a == nil || !a.kitHost || a.localCores == nil || a.localFeed == nil {
		return d
	}
	game, ok := kitHostCartridgeMatch(d)
	if !ok {
		return d
	}
	d.GameID = game.ID
	d.KitHostCartridge = false
	if !a.localInstallKnown {
		d.Availability = rooms.AvailChecking
		d.Status = localCoreCheckingCopy
		d.Action = localCoreCheckingAction
		return d
	}
	if _, ok := a.cartridgeCoreLocked(game.System); !ok {
		// A core installed from the catalog since the last read (first-run
		// setup, Get More) is not in the inventory yet: read it again, at
		// most every localInventoryRecheck.
		if time.Since(a.localInstalledAt) > localInventoryRecheck {
			ctx := a.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			a.refreshKitInventoryLocked(ctx)
		}
		label := systemLabel(game.System)
		d.Availability = rooms.AvailUnavailable
		d.Status = "No " + label + " core is installed."
		d.Action = "Add the " + label + " system from Get More."
		return d
	}
	d.KitHostCartridge = true
	d.Availability = rooms.AvailReady
	d.FillCopy()
	return d
}

func kitHostCartridgeMatch(d rooms.Destination) (hostclient.Game, bool) {
	if game, ok := d.Game(); ok && game.KitHostCartridgeEligible() {
		return game, true
	}
	// Ready and Needs a choice already have a host play row. Do not scan
	// retained siblings or a local cartridge replaces that play.
	if d.Availability == rooms.AvailReady || d.Availability == rooms.AvailNeedsChoice {
		return hostclient.Game{}, false
	}
	if game, ok := localCatalogIn(d.Matches); ok {
		return game, true
	}
	// Fail-closed refresh keeps a local cartridge on Candidates when the
	// play rows were collapsed onto some other blocked sibling.
	return localCatalogIn(d.Candidates)
}

func localCatalogIn(games []hostclient.Game) (hostclient.Game, bool) {
	for _, game := range games {
		if game.KitHostCartridgeEligible() {
			return game, true
		}
	}
	return hostclient.Game{}, false
}

func (a *App) pairedKitStatusUnavailableLocked() bool {
	if a == nil || a.client == nil || !a.client.paired {
		return false
	}
	if !a.kitLeaseHave || a.kitLease.Unavailable {
		return true
	}
	switch strings.TrimSpace(a.kitLease.State) {
	case "free", "held", "revoking", "busy", "blocked", "recovery-required":
		return false
	default:
		return true
	}
}

// kitMutationBlockedLocked fails closed when a paired target's lease cannot be
// established or belongs to another shell.
func (a *App) kitMutationBlockedLocked() bool {
	if a == nil || a.client == nil || !a.client.paired {
		return false
	}
	if a.pairedKitStatusUnavailableLocked() {
		a.status = machineStatusUnknown
		return true
	}
	if a.foreignKitLeaseLocked() {
		a.status = localInUseCopy
		a.statusLeaseRefusal = true
		return true
	}
	return false
}

// foreignKitLeaseLocked reports a kit lease held by another session.
// Connection state busy is that holder. The same shell's retained grant
// stays ready or active and is not foreign.
func (a *App) foreignKitLeaseLocked() bool {
	if a == nil {
		return false
	}
	if a.client != nil && a.client.paired {
		return a.kitLeaseHave && kitlease.ForeignHID(kitlease.Status{State: a.kitLease.State, Owner: a.kitLease.Owner, Purpose: a.kitLease.Purpose})
	}
	return a.healthHave && a.health.Connection.State == "busy"
}

func (a *App) rememberRoomPickLocked(d rooms.Destination, game hostclient.Game) {
	if strings.TrimSpace(game.ID) == "" {
		return
	}
	if a.roomPicks == nil {
		a.roomPicks = map[string]string{}
	}
	key := roomPickKey(d)
	if key == "" {
		return
	}
	a.roomPicks[key] = game.ID
	query := strings.TrimSpace(d.Query)
	if query == "" {
		query = strings.TrimSpace(d.Label)
	}
	platform := strings.TrimSpace(d.Platform)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.persistEditionPreference(ctx, query, platform, game.ID)
}

func (a *App) persistEditionPreference(ctx context.Context, query, platform, gameID string) {
	if a == nil || a.client == nil {
		return
	}
	_, _ = a.client.SetEditionPreference(ctx, query, platform, gameID)
}

func (a *App) mergeEditionPreferencesLocked(prefs []hostclient.EditionPreference) {
	if a.roomPicks == nil {
		a.roomPicks = map[string]string{}
	}
	for _, pref := range prefs {
		id := strings.TrimSpace(pref.GameID)
		key := rooms.DestinationPreferenceKey(rooms.Destination{Query: pref.Query, Platform: pref.Platform})
		if key == "" || id == "" {
			continue
		}
		if _, exists := a.roomPicks[key]; exists {
			continue
		}
		a.roomPicks[key] = id
	}
}

func (a *App) loadEditionPreferences(ctx context.Context) {
	if a == nil || a.client == nil {
		return
	}
	prefs, err := a.client.EditionPreferences(ctx)
	if err != nil || ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mergeEditionPreferencesLocked(prefs)
}

func (a *App) closeRoomOverlaysLocked() {
	a.closeDetailLocked()
	a.closeFirmwarePickerLocked()
	a.roomChoiceOpen = false
	a.roomChoice = nil
	a.roomChoiceIndex = 0
	a.roomDetail = hostclient.Game{}
}

func (a *App) handleRoomLocked(cmd Command) {
	if a.room == nil {
		return
	}
	if a.room.Err() == nil {
		a.roomStartup = roomStartup{}
	} else if a.startupRetryPendingLocked() && cmd == CmdSelect {
		return
	}
	if cmd == CmdHome {
		a.closeRoomOverlaysLocked()
		if !a.openHomeRoomAsRootLocked() {
			a.openRoomPickerLocked()
		}
		return
	}
	if a.room.Err() != nil {
		if cmd == CmdBack || cmd == CmdSelect {
			a.leaveRoomLocked()
		}
		return
	}
	if a.launchOverlayActiveLocked() {
		a.handleLaunchOverlayLocked(cmd)
		return
	}
	if a.firmwarePickerOpen {
		a.handleFirmwarePickerLocked(cmd)
		return
	}
	if a.roomChoiceOpen {
		a.handleRoomChoiceLocked(cmd)
		return
	}
	if a.detailOpen && a.room != nil {
		if a.handleRoomDetailLocked(cmd) {
			return
		}
	}
	if a.room.Modal() && (cmd == CmdBack || cmd == CmdSearch || cmd == CmdDetails) {
		// The room's own menu is open: Back and Y close it in place.
		name := "back"
		if cmd != CmdBack {
			name = "details"
		}
		a.room.Input(name)
		a.applyRoomActionsLocked()
		return
	}
	if cmd == CmdSearch || cmd == CmdDetails {
		// In the running machine's room, Y is the session's media shortcut,
		// as it is over the game. Hardware cards have no details (#766).
		if a.roomDuringPlay && a.sessionLiveMediaOfferedLocked() {
			a.openTapePickerLocked()
			return
		}
		// A room that publishes nothing has no details to show; Y is its
		// own (the system view's menu).
		if !a.roomDestinationLocked().Set() && a.room.Input("details") {
			a.applyRoomActionsLocked()
			return
		}
		a.openRoomDetailsLocked()
		return
	}
	if cmd == CmdSelect {
		if a.applyRoomDestinationConfirmLocked() {
			return
		}
	}
	if cmd == CmdBack && a.setupRoomOpenLocked() {
		// Back goes one setup step back; the first step has nowhere to go.
		a.runSetupActionLocked("setup_back")
		return
	}
	if cmd == CmdBack {
		if a.launch.Phase == "launching" {
			a.status = "launch in progress"
			return
		}
		a.leaveRoomLocked()
		return
	}
	_ = a.room.Input(roomCommandName(cmd))
	a.applyRoomActionsLocked()
	if a.room == nil {
		return
	}
}

func (a *App) handleRoomDetailLocked(cmd Command) bool {
	if a.handleDetailRemoveConfirmLocked(cmd) {
		return true
	}
	switch cmd {
	case CmdSortCycle:
		a.startDetailRemovalLocked()
		return true
	case CmdBack, CmdUp:
		a.closeDetailLocked()
		a.roomDetail = hostclient.Game{}
		return true
	case CmdSelect:
		a.applyRoomDestinationConfirmLocked()
		return true
	case CmdLeft:
		a.stepCarouselLocked(-1)
		return true
	case CmdRight:
		a.stepCarouselLocked(1)
		return true
	case CmdStop:
		a.startStopLocked()
		return true
	case CmdSearch, CmdDetails:
		return true
	default:
		return true
	}
}

func (a *App) handleRoomChoiceLocked(cmd Command) {
	n := len(a.roomChoice)
	if n == 0 {
		a.roomChoiceOpen = false
		return
	}
	if a.roomChoiceIndex < 0 {
		a.roomChoiceIndex = 0
	}
	if a.roomChoiceIndex >= n {
		a.roomChoiceIndex = n - 1
	}
	switch cmd {
	case CmdUp, CmdLeft, CmdTabPrev:
		a.roomChoiceIndex = (a.roomChoiceIndex - 1 + n) % n
	case CmdDown, CmdRight, CmdTab:
		a.roomChoiceIndex = (a.roomChoiceIndex + 1) % n
	case CmdBack:
		a.roomChoiceOpen = false
	case CmdSelect, CmdDetails, CmdSearch:
		game := a.roomChoice[a.roomChoiceIndex]
		dest := a.roomDestinationLocked()
		a.rememberRoomPickLocked(dest, game)
		a.roomChoiceOpen = false
		a.roomDetail = game
		if cmd == CmdSelect && game.LaunchEligible() {
			a.startLaunchGameLocked(game)
			return
		}
		a.openRoomDetailsForLocked(game)
	}
}

func (a *App) applyRoomDestinationConfirmLocked() bool {
	dest := a.roomDestinationLocked()
	if !dest.Set() {
		return false
	}
	switch dest.Confirm() {
	case rooms.ConfirmWait:
		// Acknowledge and wait. A queued Confirm could start whatever item
		// the finished list focuses, which the player has not seen.
		a.status = dest.Status
		if a.status == "" {
			a.status = rooms.CheckingStatus
		}
		a.roomWaitAck = true
		return true
	case rooms.ConfirmOpenLibrary:
		a.status = dest.Status
		if q := strings.TrimSpace(dest.Query); q != "" {
			a.searchField.Buffer = q
		}
		a.openLibraryFromRoomLocked(rooms.Action{
			Kind:     rooms.ActionOpenLibrary,
			Platform: dest.Platform,
		})
		return true
	case rooms.ConfirmChoose:
		a.openRoomChoiceLocked(dest)
		return true
	case rooms.ConfirmExplain:
		a.status = dest.Status
		if dest.LeaseHeld || dest.Status == rooms.InUseStatus {
			a.status = localInUseCopy
			a.statusLeaseRefusal = true
		}
		a.openRoomDetailsLocked()
		return true
	case rooms.ConfirmImportFirmware:
		if game, ok := dest.Game(); ok {
			a.openFirmwarePickerLocked(game)
			return true
		}
		a.openFirmwarePickerLocked(hostclient.Game{})
		return true
	case rooms.ConfirmLaunch:
		if a.launch.Phase == "launching" {
			return true
		}
		if game, ok := dest.Game(); ok {
			a.startLaunchGameLocked(game)
			return true
		}
		if dest.GameID != "" {
			a.launchFromRoomLocked(dest.GameID)
			return true
		}
		a.status = dest.Status
		return true
	case rooms.ConfirmEnterRoom:
		if dest.RoomID != "" {
			// A family opens its workbench on the model the room chose.
			gameID, coreID := "", ""
			if dest.Kind == rooms.KindFamily {
				gameID, coreID = dest.GameID, dest.CoreID
			}
			a.openNestedRoomLocked(dest.RoomID, gameID, coreID)
			return true
		}
		return false
	case rooms.ConfirmOpenLibraryBrowse:
		a.openLibraryFromRoomLocked(rooms.Action{Kind: rooms.ActionOpenLibrary})
		return true
	case rooms.ConfirmLauncherAction:
		a.runLauncherActionForDestinationLocked(dest.LauncherAction, dest.System)
		return true
	case rooms.ConfirmLaunchCore:
		if !a.kitHost {
			a.status = "The kit host is required to start this core."
		} else {
			a.startKitHostEntryLocked(dest.PackageID, "", dest.Label)
		}
		return true
	case rooms.ConfirmLaunchKitCartridge:
		if game, ok := dest.Game(); ok {
			if a.kitHost {
				packageID, ok := a.cartridgeCoreLocked(game.System)
				if !ok {
					a.status = "No " + systemLabel(game.System) + " core is installed."
					return true
				}
				a.startKitHostEntryLocked(packageID, game.ID, game.Title)
			} else {
				a.startLaunchGameLocked(game)
			}
			return true
		}
		a.status = dest.Status
		return true
	default:
		return false
	}
}

// runLauncherActionLocked runs one allowlisted launcher operation.
// The id is checked again here so a destination that skipped the Lua
// boundary still cannot name an arbitrary command.
func (a *App) runLauncherActionLocked(id string) {
	a.runLauncherActionForDestinationLocked(id, "")
}

func (a *App) runLauncherActionForDestinationLocked(id, system string) {
	id = strings.TrimSpace(id)
	if !rooms.LauncherActionAllowed(id) {
		a.rejectLauncherActionLocked(id)
		return
	}
	switch id {
	case "setup_continue", "setup_back", "setup_skip", "setup_finish", "setup_resume",
		"setup_offline", "setup_update", "setup_channel", "setup_guided", "setup_manual":
		a.runSetupActionLocked(id)
	case "setup_swap_ab":
		a.setupSwapABLocked()
	case "controllers":
		a.openRoomControllersLocked()
	case "games_folders":
		a.openRoomGamesFoldersLocked(system)
	case "local_shell":
		a.openConsoleLocked(time.Now())
	case "settings":
		if a.settingsBlockedLocked() {
			a.status = "Settings are unavailable during play."
			return
		}
		a.openSettingsLocked()
	default:
		a.rejectLauncherActionLocked(id)
	}
}

func (a *App) rejectLauncherActionLocked(id string) {
	fmt.Fprintf(os.Stderr, "tenfoot: unknown launcher action %q\n", id)
	a.postUIEventLocked("ui.launcher_action", map[string]string{
		"action": id,
		"result": "rejected",
	})
	a.status = "That action is not available."
}

func (a *App) openRoomChoiceLocked(dest rooms.Destination) {
	rows := rooms.PlayChoices(dest)
	if len(rows) == 0 {
		a.status = dest.Status
		return
	}
	a.closeDetailLocked()
	a.roomChoice = rows
	a.roomChoiceIndex = 0
	a.roomChoiceOpen = true
	a.status = dest.Status
}

func (a *App) openRoomDetailsLocked() {
	dest := a.roomDestinationLocked()
	switch dest.Confirm() {
	case rooms.ConfirmWait, rooms.ConfirmOpenLibrary:
		a.status = dest.Status
		return
	case rooms.ConfirmChoose:
		a.openRoomChoiceLocked(dest)
		return
	case rooms.ConfirmEnterRoom:
		if dest.Kind != rooms.KindFamily {
			a.status = dest.Status
			return
		}
	case rooms.ConfirmOpenLibraryBrowse:
		a.status = dest.Status
		return
	case rooms.ConfirmLauncherAction:
		// Details matches room and library entries: show the status, do not run it.
		a.status = dest.Status
		return
	}
	if game, ok := dest.Game(); ok {
		a.openRoomDetailsForLocked(game)
		return
	}
	if dest.LeaseHeld || dest.Status == rooms.InUseStatus {
		a.status = localInUseCopy
		a.statusLeaseRefusal = true
		return
	}
	a.status = dest.Status
}

func (a *App) openRoomDetailsForLocked(game hostclient.Game) {
	if strings.TrimSpace(game.ID) == "" {
		return
	}
	a.roomDetail = game
	a.detailOpen = true
	a.carouselIndex = skipFailedCarousel(a.focusDetailLocked().ScreenshotIDs, a.shotFailedLocked, a.carouselIndex)
}

func (a *App) openNestedRoomLocked(id, initialGameID string, initialCoreID ...string) {
	if a.room == nil {
		return
	}
	parent := a.room
	pack, ok := a.roomsIndex.Find(id)
	if !ok || !pack.Valid() {
		a.status = "room " + id + " is not installed"
		return
	}
	a.closeRoomOverlaysLocked()
	a.room = nil
	a.roomStack = append(a.roomStack, parent)
	a.openRoomWithSelectionLocked(id, initialGameID, initialCoreID...)
	if a.room == nil {
		a.roomStack = a.roomStack[:len(a.roomStack)-1]
		a.room = parent
	}
}

func (a *App) roomChoiceSnapshotLocked() RoomChoiceSnapshot {
	if !a.roomChoiceOpen {
		return RoomChoiceSnapshot{}
	}
	hint := roomChoiceHint(a.affinity.current.Kind)
	if a.session.State == "active" && a.roomDuringPlay && a.room != nil && a.room.ID() == colecoArcadeRoomID && a.colecoSessionLocked() {
		hint = colecoRunningDestinationAction
	}
	return RoomChoiceSnapshot{
		Open:  true,
		Index: a.roomChoiceIndex,
		Rows:  append([]hostclient.Game(nil), a.roomChoice...),
		Hint:  hint,
	}
}

func roomChoiceHint(kind InputKind) string {
	return selectWord(kind) + " choose  " + detailsWord(kind) + " details  " + backWord(kind) + " close"
}

func (a *App) queueRoomDetailWorkLocked(now time.Time, queue []pendingWork) []pendingWork {
	if a.room == nil || !a.detailOpen || a.roomDetail.ID == "" || a.gpuParked {
		return queue
	}
	return a.queueDetailGameWorkLocked(now, queue, a.roomDetail)
}

func (a *App) queueLibraryDetailWorkLocked(now time.Time, queue []pendingWork) []pendingWork {
	if a.room != nil || !a.detailOpen || strings.TrimSpace(a.libraryDetail.ID) == "" || a.gpuParked {
		return queue
	}
	return a.queueDetailGameWorkLocked(now, queue, a.libraryDetail)
}

func (a *App) queueDetailGameWorkLocked(now time.Time, queue []pendingWork, game hostclient.Game) []pendingWork {
	if len(a.inflight) >= maxInflight {
		return queue
	}
	slot := a.covers[game.ID]
	if slot == nil {
		slot = &coverSlot{phase: coverIdle}
		if handle := hostclient.NormalizeHandle(game.Cover); handle != "" {
			slot.handle = handle
			slot.phase = coverArtwork
		}
		a.covers[game.ID] = slot
	}
	if _, have := a.details[game.ID]; !have && slot.phase != coverIdle && slot.phase != coverArtwork {
		if _, busy := a.inflight[game.ID]; !busy && !now.Before(slot.detailNext) {
			a.inflight[game.ID] = workPresentation
			return append(queue, pendingWork{item: workItem{kind: workPresentation, gameID: game.ID, handle: slot.handle, gen: a.loadGen}, key: game.ID})
		}
	}
	if _, busy := a.inflight[game.ID]; busy {
		return queue
	}
	switch slot.phase {
	case coverIdle:
		a.inflight[game.ID] = workPresentation
		return append(queue, pendingWork{item: workItem{kind: workPresentation, gameID: game.ID, handle: slot.handle, gen: a.loadGen}, key: game.ID})
	case coverArtwork:
		if slot.handle == "" {
			slot.phase = coverMissing
			return queue
		}
		a.inflight[game.ID] = workArtwork
		return append(queue, pendingWork{item: workItem{kind: workArtwork, gameID: game.ID, handle: slot.handle, gen: a.loadGen}, key: game.ID})
	}
	return queue
}

func detailsWord(kind InputKind) string {
	switch kind {
	case InputKeyboard, InputMouse:
		return "i"
	default:
		return "Y"
	}
}
