package tenfoot

import (
	"context"
	"fmt"
	"time"
)

const discProgressInterval = 250 * time.Millisecond

// prepareDisc has the host copy the game's disc to the kit while the menu is
// still on screen, then starts the launch.
func (a *App) prepareDisc(ctx context.Context, gameID string, dispatch func()) {
	err := a.client.PrepareDisc(ctx, gameID)
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.launchingLocked(gameID) {
		return
	}
	if err != nil {
		a.bumpSessionGenLocked()
		a.launch.Phase = "error"
		a.launch.Message = "could not prepare the disc: " + hostWords(err)
		a.launch.setErrorFrom(err)
		return
	}
	a.launch.Message = "starting the game"
	a.handOffLaunchLocked(dispatch)
}

// watchDiscProgress shows how far the disc's copy is until the launch ends.
func (a *App) watchDiscProgress(ctx context.Context, gameID string) {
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
		if !a.launchingLocked(gameID) {
			a.mu.Unlock()
			return
		}
		if err == nil && progress.GameID == gameID && progress.TotalBytes > 0 {
			a.launch.Message = discProgressMessage(progress.DoneBytes, progress.TotalBytes)
		}
		a.mu.Unlock()
	}
}

func (a *App) launchingLocked(gameID string) bool {
	return a.launch.GameID == gameID && a.launch.Phase == "launching"
}

func discProgressMessage(done, total int64) string {
	return "preparing the disc  " + discPercent(done, total)
}

func discPercent(done, total int64) string {
	return fmt.Sprintf("%d%%", min(done, total)*100/total)
}
