package tenfoot

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// A generated host entry is deliberately absent from ordinary library pages.
// Resolve its display name after reattachment without holding the UI lock.
func (a *App) resolveKitHostSessionTitleLocked() {
	if !a.kitHost || a.client == nil || a.session.State != "active" || a.session.GameID == "" || (a.launch.GameID == a.session.GameID && strings.TrimSpace(a.sessionTitle) != "") || a.sessionTitlePending || a.resolvedSessionGameID == a.session.GameID || time.Now().Before(a.sessionTitleNext) {
		return
	}
	if _, ok := a.knownGameLocked(a.session.GameID); ok {
		return
	}
	prior := a.session
	a.sessionTitleRequest++
	request := a.sessionTitleRequest
	a.sessionTitlePending = true
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		game, err := a.client.Game(ctx, prior.GameID)
		a.mu.Lock()
		defer a.mu.Unlock()
		if request != a.sessionTitleRequest || !samePlayHIDSession(a.session, prior) {
			return
		}
		a.sessionTitlePending = false
		if err != nil || game.ID != prior.GameID || strings.TrimSpace(game.Title) == "" {
			a.sessionTitleNext = time.Now().Add(time.Second)
			return
		}
		a.resolvedSessionGameID = game.ID
		a.resolvedSessionTitle = game.Title
	}()
}

// startKitHostEntryLocked prepares a host-owned machine or cartridge entry
// before using the normal host session path. The room lock is never held while
// content is imported or the host checks the package.
// packages is the installed packages to offer the host, best first; it starts
// the first that takes the game. disc says that the game's disc is copied to
// the kit first, anyCopy that the player chose the game and not a file, so the
// host may take another copy of it. model is the one of a family core to start.
func (a *App) startKitHostEntryLocked(packages []string, gameID, label string, disc, anyCopy bool, model protocol.KitHostModel) {
	if a.hostAwaitStatus || a.kitHostPreparing || a.launch.Phase == "launching" || a.sessionStopOfferedLocked() {
		return
	}
	a.beginKitHostPrepareLocked(label)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	coreIDs := make([]string, len(packages))
	for i, id := range packages {
		coreIDs[i] = a.installedCoreOfPackageLocked(id)
	}
	cores := a.localCores
	// A computer started without a game takes its firmware by its system.
	var system protocol.System
	if e, ok, err := a.coreInfo.Get(coreIDs[0]); gameID == "" && err == nil && ok {
		system = protocol.System(e.Core.System)
	}
	prepare := func(packages []string) (hostclient.CoreEntry, error) {
		if gameID == "" {
			return a.client.PrepareLocalMachine(ctx, packages[0], system, model)
		}
		return a.client.PrepareLocalCoreEntry(ctx, packages, gameID, anyCopy, model)
	}
	go func() {
		var err error
		if disc {
			done := make(chan struct{})
			go a.watchKitHostDisc(ctx, gameID, label, done)
			err = a.client.PrepareDisc(ctx, gameID)
			close(done)
		}
		var entry hostclient.CoreEntry
		if err == nil {
			entry, err = prepare(packages)
		}
		if isStaleRevision(err) {
			// A core changed since the menu read the kit's inventory (Get
			// More updated it): start the same game once with the package
			// that is installed now, so the press that asked for it starts it.
			if next := currentPackages(ctx, cores, coreIDs); len(next) > 0 && !slices.Equal(next, packages) {
				entry, err = prepare(next)
			}
		}
		if err == nil {
			game, readErr := a.client.Game(ctx, entry.GameID)
			err = readErr
			if err == nil {
				a.mu.Lock()
				defer a.mu.Unlock()
				a.endKitHostPrepareLocked()
				a.status = ""
				a.startLaunchGameLocked(game)
				return
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.endKitHostPrepareLocked()
		if isStaleRevision(err) {
			// The core changed since the kit's inventory was read (an update
			// or another selection): read it again so the next Play uses the
			// package that is installed now.
			a.refreshKitInventoryLocked(ctx)
			a.answerRoomLocked("The core for " + label + " changed. Press Play again.")
			return
		}
		if a.room == nil {
			a.status = "Could not prepare " + label + ": " + hostWords(err)
			return
		}
		// The launch box has room for the whole reason; the status line cuts it.
		a.status = ""
		a.bumpSessionGenLocked()
		a.launch = LaunchSnapshot{GameID: gameID, Title: label, Phase: "error", Message: "could not prepare the game",
			kitHostRetry: &kitHostStart{packages, gameID, label, disc, anyCopy, model}}
		a.launch.setErrorFrom(err)
	}()
}

// PrepareSnapshot is a game being prepared on the kit before it can launch.
// Input waits meanwhile, so the launch box says what is going on.
type PrepareSnapshot struct {
	Title     string
	Line      string // progress, when there is any to give
	StartedAt time.Time
}

func (a *App) beginKitHostPrepareLocked(title string) {
	a.kitHostPreparing = true
	a.kitHostPrepare = PrepareSnapshot{Title: title, StartedAt: time.Now()}
	a.status = "Preparing " + title + "…"
	a.clearRoomPressLocked()
}

func (a *App) endKitHostPrepareLocked() {
	a.kitHostPreparing = false
	a.kitHostPrepare = PrepareSnapshot{}
}

// kitHostStart is what startKitHostEntryLocked was asked to start, for retry in
// the launch box.
type kitHostStart struct {
	packages      []string
	gameID, label string
	disc, anyCopy bool
	model         protocol.KitHostModel
}

// watchKitHostDisc shows how far the copy of a disc is until done closes.
func (a *App) watchKitHostDisc(ctx context.Context, gameID, label string, done <-chan struct{}) {
	ticker := time.NewTicker(discProgressInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
		}
		progress, err := a.client.DiscProgress(ctx)
		a.mu.Lock()
		select {
		case <-done:
			a.mu.Unlock()
			return
		default:
		}
		if err == nil && progress.GameID == gameID && progress.TotalBytes > 0 {
			percent := discPercent(progress.DoneBytes, progress.TotalBytes)
			a.kitHostPrepare.Line = "Copying the disc  " + percent
			a.status = "Preparing " + label + "…  " + percent
		}
		a.mu.Unlock()
	}
}

func isStaleRevision(err error) bool {
	var status *hostclient.HTTPStatusError
	return errors.As(err, &status) && status.StatusCode == http.StatusConflict && strings.Contains(status.Error(), "STALE_REVISION")
}

// installedCoreOfPackageLocked is the core id the kit inventory last listed
// with packageID selected, or "".
func (a *App) installedCoreOfPackageLocked(packageID string) string {
	for coreID, pkg := range a.localInstalled {
		if pkg == packageID {
			return coreID
		}
	}
	return ""
}

// currentPackages reads the kit inventory and returns the packages now
// selected for coreIDs, in that order, without cores that are gone.
func currentPackages(ctx context.Context, cores rooms.LocalCores, coreIDs []string) []string {
	if cores == nil {
		return nil
	}
	listed, err := cores.List(ctx)
	if err != nil {
		return nil
	}
	var packages []string
	for _, id := range coreIDs {
		for _, core := range listed {
			if pkg := strings.TrimSpace(core.PackageID); id != "" && pkg != "" && strings.TrimSpace(core.CoreID) == id {
				packages = append(packages, pkg)
				break
			}
		}
	}
	return packages
}

// completeHostLaunchHandoff starts a pending host launch after the menu display is paused.
func (a *App) completeHostLaunchHandoff(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if launch := a.hostLaunchPending; launch != nil {
		a.hostLaunchPending = nil
		if err != nil {
			a.hostPresentsPaused = false
			a.launch.Phase = "error"
			a.launch.Message = "display handoff failed: " + err.Error()
			return
		}
		launch()
	}
}
