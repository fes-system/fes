package tenfoot

import (
	"context"
	"image"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func (a *App) applyRoomActionsLocked() {
	if a.room == nil {
		return
	}
	if req, ok := a.room.TakeFirmwareInfo(); ok {
		a.openFirmwareCardLocked(req)
	}
	for _, act := range a.room.TakeActions() {
		switch act.Kind {
		case rooms.ActionHardwareSetup:
			if a.session.State != "active" {
				a.openInstalledCoreSetupLocked(act.CoreID)
			}
		case rooms.ActionHardwareTapes, rooms.ActionHardwareImportExpansion:
			a.openHardwarePickerLocked(act)
		case rooms.ActionHardwareMedia:
			a.openSystemMediaLocked(act)
		case rooms.ActionHardwareAddDisk:
			a.openAddDiskLocked(act)
		case rooms.ActionHardwareDisks:
			a.openDiskShelfLocked(act)
		case rooms.ActionHardwareExpansions:
			a.openSystemExpansionsLocked(act)
		case rooms.ActionFirmwareInfo:
			a.openFirmwareCardLocked(act)
		case rooms.ActionGamesFolders:
			a.openRoomGamesFoldersLocked(act.Systems...)
		case rooms.ActionCoreSettings:
			a.openCoreSettingsLocked(act.CoreID, act.GameID, act.Title)
		case rooms.ActionLaunch:
			a.launchFromRoomWithPackageLocked(act.GameID, act.PackageID, act.ExpectedPackageID)
		case rooms.ActionLaunchCartridge:
			a.launchCartridgeFromRoomLocked(act.GameID, act.CoreID, act.Model)
		case rooms.ActionLaunchCore:
			a.launchCoreFromRoomLocked(act.PackageID, act.FamilyLabel, act.Model)
		case rooms.ActionStop:
			if a.roomSessionMatchesLocked(act) {
				a.startStopLocked()
			}
		case rooms.ActionOpenTape:
			if a.roomSessionMatchesLocked(act) {
				if act.HasMediaUnit {
					a.openTapePickerForUnitLocked(act.MediaUnit)
				} else {
					a.openTapePickerLocked()
				}
			}
		case rooms.ActionChangeDisk:
			if a.roomSessionMatchesLocked(act) {
				a.changeSessionDiskLocked(act.MediaUnit, act.MediaID, act.MediaName)
			}
		case rooms.ActionResumeSession:
			a.resumeRoomSessionLocked()
		case rooms.ActionHome:
			a.openHomeRoomAsRootLocked()
			return
		case rooms.ActionPlace:
			a.goToPlaceLocked(act.Place)
			return
		case rooms.ActionOpenRoom:
			a.openNestedRoomLocked(act.RoomID, act.InitialGameID, roomModel{coreID: act.InitialCoreID})
			return
		case rooms.ActionBack:
			if a.roomDuringPlay {
				a.resumeRoomSessionLocked()
				return
			}
			a.leaveRoomLocked()
			return
		}
		if a.room == nil {
			return
		}
	}
}

// dropRoomNavActionsLocked discards launcher requests queued by on_resume
// after a play session. Nested Back still uses leaveRoomLocked; that path
// applies parent actions normally.
func (a *App) dropRoomNavActionsLocked() {
	if a.room == nil {
		return
	}
	_ = a.room.TakeActions()
}

func (a *App) launchFromRoomLocked(gameID string) {
	a.launchFromRoomWithPackageLocked(gameID, "", "")
}

func (a *App) launchFromRoomWithPackageLocked(gameID, packageID, expectedPackageID string) {
	gameID = strings.TrimSpace(gameID)
	if gameID == "" {
		return
	}
	if a.leaseReleaseBusy {
		a.status = "Releasing FES"
		return
	}
	if a.sessionStopOfferedLocked() {
		a.status = "Stop the running machine before starting a new hardware setup."
		return
	}
	if a.room != nil {
		if game, ok := a.room.CachedGame(gameID); ok {
			a.startLaunchGameWithPackageLocked(game, packageID, expectedPackageID)
			return
		}
	}
	if a.launch.Phase == "launching" || a.sessionStopOfferedLocked() {
		return
	}
	a.launchPackageID = packageID
	a.launchExpectedPackageID = expectedPackageID
	a.launchLeaseRefusal = false
	a.launch = LaunchSnapshot{GameID: gameID, Phase: "launching", Message: "resolving " + gameID, roomGame: a.launchRoomGameLocked()}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.resolveRoomLaunch(ctx, gameID, packageID, expectedPackageID)
}

// launchCartridgeFromRoomLocked starts a scanned cartridge from a room
// (session.launch_cartridge) on the installed core the room names, through
// the kit host's entry preparation, as Play on a kit cartridge destination
// does with the system's default core.
func (a *App) launchCartridgeFromRoomLocked(gameID, coreID string, model protocol.KitHostModel) {
	if a.leaseReleaseBusy {
		a.status = "Releasing FES"
		return
	}
	if a.sessionStopOfferedLocked() {
		a.status = "Stop the running machine before starting a new hardware setup."
		return
	}
	game, ok := a.room.CachedGame(strings.TrimSpace(gameID))
	if !ok || !game.KitHostCartridgeEligible() {
		a.status = "This game can't start yet."
		return
	}
	if !a.kitHost {
		a.status = "Play on your FES to start this cartridge."
		return
	}
	coreID = strings.TrimSpace(coreID)
	if packageID, ok := a.cartridgePackageLocked(coreID, game.System); ok {
		a.startKitHostEntryLocked([]string{packageID}, game.ID, game.Title, game.NeedsDiscPreparation(), false, model)
		return
	}
	a.rereadCoresForCartridgeLocked(game, coreID, model)
}

// rereadCoresForCartridgeLocked reads the installed cores again and then starts
// the cartridge. The room lists a core the launcher does not know when the core
// was installed after the launcher last read its inventory (first-run setup,
// Get More). Input waits meanwhile, as it does while an entry is prepared.
func (a *App) rereadCoresForCartridgeLocked(game hostclient.Game, coreID string, model protocol.KitHostModel) {
	if a.localCores == nil || a.hostAwaitStatus || a.kitHostPreparing || a.launch.Phase == "launching" {
		return
	}
	a.beginKitHostPrepareLocked(game.Title)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cores, gen := a.localCores, a.supersedeKitInventoryLocked()
	go func() {
		readCtx, cancel := context.WithTimeout(ctx, cartridgeInventoryWait)
		defer cancel()
		listed, err := cores.List(readCtx)
		if err == nil {
			a.rememberInstalled(cores, gen, listed)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.endKitHostPrepareLocked()
		if current := a.localInstallGen == gen; err != nil || !current {
			if current && ctx.Err() == nil {
				// Nothing else is reading: leave a read that retries behind.
				a.refreshKitInventoryLocked(ctx)
			}
			a.answerRoomLocked("Could not check the installed cores. Press Start again.")
			return
		}
		packageID, ok := a.cartridgePackageLocked(coreID, game.System)
		if !ok {
			a.answerRoomLocked("No " + systemLabel(game.System) + " core is installed.")
			return
		}
		a.startKitHostEntryLocked([]string{packageID}, game.ID, game.Title, game.NeedsDiscPreparation(), false, model)
	}()
}

// launchCoreFromRoomLocked starts an installed kit core that no library
// entry names (an arcade core with its game built in) from its package.
func (a *App) launchCoreFromRoomLocked(packageID, label string, model protocol.KitHostModel) {
	if a.leaseReleaseBusy {
		a.status = "Releasing FES"
		return
	}
	if a.sessionStopOfferedLocked() {
		a.status = "Stop the running machine before starting another."
		return
	}
	if !a.kitHost {
		a.status = "Play on your FES to start this core."
		return
	}
	if label == "" {
		label = "the core"
	}
	a.startKitHostEntryLocked([]string{packageID}, "", label, false, false, model)
}

func (a *App) resolveRoomLaunch(ctx context.Context, gameID, packageID, expectedPackageID string) {
	game, err := a.client.Game(ctx, gameID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.launch.GameID != gameID || a.launch.Phase != "launching" {
		return
	}
	roomGame := a.launch.roomGame
	if err != nil {
		a.launchLeaseRefusal = false
		a.launch = LaunchSnapshot{GameID: gameID, Phase: "error", Message: "launch failed: " + err.Error(), roomGame: roomGame}
		a.launch.setErrorFrom(err)
		return
	}
	a.launchLeaseRefusal = false
	a.launch = LaunchSnapshot{Phase: "idle", roomGame: roomGame, resolving: true}
	a.startLaunchGameWithPackageLocked(game, packageID, expectedPackageID)
}

// tickRoomLocked advances the open room: session state, resume after play,
// async results, update/draw, and any launcher requests the script made.
func (a *App) tickRoomLocked(now time.Time) {
	if a.roomStartup.room != nil && !a.tickRoomStartupLocked(now) {
		return
	}
	if a.room == nil {
		return
	}
	a.room.SetSessionState(a.session.State)
	a.room.SetLiveControls(a.liveControlsOfferedLocked())
	a.room.SetOverlay(a.roomOverlayLocked())
	if a.gpuParked {
		a.roomWasParked = true
		return
	}
	if a.roomWasParked {
		a.roomWasParked = false
		a.room.Resume()
		// on_resume may refresh Played chrome. It must not navigate: a game
		// launched inside a nested room returns there (§5, §6), not to the
		// parent or picker.
		a.dropRoomNavActionsLocked()
		if a.room == nil {
			return
		}
	}
	if a.room.Err() != nil {
		a.roomFailedLocked(now)
		return
	}
	// Generation 0 is a room that has not had its pads yet.
	if gen := a.padStateGen + 1; a.room.PadsGeneration() != gen {
		a.room.SetPads(gen, a.roomPadsLocked())
	}
	a.room.SetPrompts(a.affinityPromptsLocked())
	a.roomFrame = a.room.Step(now)
	a.frameLua = a.room.LastStep()
	// A failed startup step must not navigate away or launch something
	// before we can retry it.
	if a.roomStartup.room != a.room || a.room.Err() == nil {
		a.applyRoomActionsLocked()
	}
	if a.room == nil {
		return
	}
	if a.room.Err() != nil {
		a.roomFailedLocked(now)
		return
	}
	a.noteHomeHealthyLocked(now)
	a.tickHeldConfirmLocked()
	if a.room == nil {
		return
	}
	for _, id := range a.room.TakeCoverRequests() {
		a.requestRoomCoverLocked(a.room, id)
	}
}

func (a *App) requestRoomCoverLocked(room *rooms.Instance, gameID string) {
	if slot := a.covers[gameID]; slot != nil && slot.image != nil {
		room.DeliverCover(gameID, slot.image, nil)
		return
	}
	if a.roomCoverSem == nil {
		a.roomCoverSem = make(chan struct{}, roomCoverWorkers)
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	sem := a.roomCoverSem
	go func() {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-sem }()
		img, err := a.fetchRoomCover(ctx, gameID)
		room.DeliverCover(gameID, img, err)
	}()
}

func (a *App) fetchRoomCover(ctx context.Context, gameID string) (*image.RGBA, error) {
	pres, err := a.client.GamePresentation(ctx, gameID)
	if err != nil {
		return nil, err
	}
	handle := shared.CoverHandle(hostclient.Game{ID: gameID}, pres)
	if handle == "" {
		return nil, nil
	}
	return a.fetchDecodedArtwork(ctx, handle, shared.CoverMaxWidth, shared.CoverMaxHeight, shared.DecodeCover)
}
