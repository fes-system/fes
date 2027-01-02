package tenfoot

import (
	"context"
	"fmt"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

const discProgressInterval = 250 * time.Millisecond

// prepareDisc has the host copy the game's disc or hard disk to the kit while the menu is
// still on screen, then starts the launch.
func (a *App) prepareDisc(ctx context.Context, game hostclient.Game, dispatch func()) {
	err := a.client.PrepareDisc(ctx, game.ID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.launchingLocked(game.ID) {
		return
	}
	if err != nil {
		a.bumpSessionGenLocked()
		a.launch.Phase = "error"
		a.launch.Message = "could not prepare the " + discName(game) + ": " + hostWords(err)
		a.launch.setErrorFrom(err)
		return
	}
	a.launch.Message = "starting the game"
	a.handOffLaunchLocked(dispatch)
}

// watchDiscProgress shows how far the copy is until the launch ends.
func (a *App) watchDiscProgress(ctx context.Context, game hostclient.Game) {
	ticker := time.NewTicker(discProgressInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		progress, err := a.client.DiscProgress(ctx)
		a.mu.Lock()
		if !a.launchingLocked(game.ID) {
			a.mu.Unlock()
			return
		}
		if err == nil && progress.GameID == game.ID && progress.TotalBytes > 0 {
			a.launch.Message = "preparing the " + discName(game) + "  " + discPercent(progress.DoneBytes, progress.TotalBytes)
		}
		a.mu.Unlock()
	}
}

func (a *App) launchingLocked(gameID string) bool {
	return a.launch.GameID == gameID && a.launch.Phase == "launching"
}

func discName(game hostclient.Game) string {
	if game.HasHardDisk() {
		return "hard disk"
	}
	return "disc"
}

func discPercent(done, total int64) string {
	return fmt.Sprintf("%d%%", min(done, total)*100/total)
}
