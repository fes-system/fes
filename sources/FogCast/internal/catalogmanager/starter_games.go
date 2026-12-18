package catalogmanager

import (
	"context"
	"errors"
	"fmt"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// JobStarterGame installs one starter game.
const JobStarterGame JobKind = "starter-game"

// StarterGameKit puts starter games in the kit's games folders: the kit
// host, which unpacks each archive into its system's Starter games folder.
type StarterGameKit interface {
	InstallStarterGame(context.Context, string, []byte) error
}

// EnqueueStarterGame schedules a download and install of one starter game.
// Starter games install only when asked: a person who deletes one does not
// get it back on the next catalog refresh.
func (m *Manager) EnqueueStarterGame(sourceID string, game corecatalog.StarterGameV2) (JobSnapshot, error) {
	if m.starter == nil {
		return JobSnapshot{}, errors.New("catalog manager: this kit does not install starter games")
	}
	src, ok := m.sourceByID(sourceID)
	if !ok {
		return JobSnapshot{}, fmt.Errorf("catalog manager: unknown source %q", sourceID)
	}
	return m.startJob(JobStarterGame, sourceID, game.ID, game.Name, func(ctx context.Context, id string) error {
		m.updateJobProgress(id, PhaseDownloading, 0, game.Size)
		archive, err := m.remote.FetchStarterGameArchive(ctx, src, game)
		if err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseInstalling, game.Size, game.Size)
		return m.starter.InstallStarterGame(ctx, game.ID, archive)
	})
}
