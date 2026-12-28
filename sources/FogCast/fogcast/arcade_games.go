package fogcast

import (
	"context"
	"slices"
	"sync"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// arcadeCores remembers which core each arcade game's MRA names, so the
// library's MRA files are read once, and again only when one changes.
type arcadeCores struct {
	mu    sync.Mutex
	games map[string]arcadeCore // by game ID
}

type arcadeCore struct {
	size, modified int64
	core           string
}

// arcadeGameIDs lists the arcade games that run on any of coreIDs. A game
// whose library is offline keeps the core it was last read with.
func (s *Service) arcadeGameIDs(ctx context.Context, coreIDs []string) ([]string, error) {
	query := catalog.Query{Platforms: []protocol.System{protocol.ArcadePlatform}, Limit: catalog.MaxQueryLimit}
	var games []catalog.Game
	for {
		page, err := s.catalog.QueryGames(ctx, query)
		if err != nil {
			return nil, err
		}
		games = append(games, page.Games...)
		if page.NextCursor == "" {
			break
		}
		query.Cursor = page.NextCursor
	}
	s.arcade.mu.Lock()
	defer s.arcade.mu.Unlock()
	known := make(map[string]arcadeCore, len(games))
	var ids []string
	for _, game := range games {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		size, modified := game.Fingerprint.SourceSize, game.Fingerprint.ModifiedNS
		got, ok := s.arcade.games[game.ID]
		if (!ok || got.size != size || got.modified != modified) && game.RootOnline {
			root, found := s.libraryRoot(game.LibraryID)
			if !found {
				continue
			}
			core, err := catalog.ArcadeCoreID(root.Path, game.RelativePath)
			if err != nil {
				continue // Unreadable now; a launch says why.
			}
			got, ok = arcadeCore{size: size, modified: modified, core: core}, true
		}
		if !ok {
			continue
		}
		known[game.ID] = got
		if slices.Contains(coreIDs, got.core) {
			ids = append(ids, game.ID)
		}
	}
	s.arcade.games = known
	return ids, nil
}
