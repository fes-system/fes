package fogcast

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
	"github.com/fes-system/fes/sources/software/protocol"
)

// arcadeCores remembers which core each arcade game's MRA names, so the
// library's MRA files are read once, and again only when one changes. path
// keeps that over a restart, for a library that is offline then; "" keeps it
// in memory only.
type arcadeCores struct {
	path   string
	mu     sync.Mutex
	loaded bool
	games  map[string]arcadeCore // by game ID
}

type arcadeCore struct {
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Core     string `json:"core"`
}

func arcadeCoresPath(paths Paths) string {
	settings := libraryOverlayPath(paths)
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "arcade-cores.json")
}

// loadLocked reads the saved cores once. A missing or damaged file only means
// that the MRAs are read again.
func (a *arcadeCores) loadLocked() {
	if a.loaded {
		return
	}
	a.loaded = true
	if a.path == "" {
		return
	}
	if data, err := os.ReadFile(a.path); err == nil {
		var games map[string]arcadeCore
		if json.Unmarshal(data, &games) == nil {
			a.games = games
		}
	}
}

func (a *arcadeCores) replaceLocked(games map[string]arcadeCore) {
	if maps.Equal(a.games, games) {
		return
	}
	a.games = games
	if a.path == "" {
		return
	}
	if data, err := json.Marshal(games); err == nil {
		// The lists are right without the file until the next restart.
		_ = atomicwrite.WriteFile(a.path, append(data, '\n'), 0o600)
	}
}

// arcadeBIOSFolders are the BIOS folders that can hold a MAME device's zip,
// such as qsound.zip: the arcade ones, then the shared folders themselves.
func (s *Service) arcadeBIOSFolders() []string {
	return append(s.SystemBIOSFolders(protocol.ArcadePlatform), s.sharedBIOSRoots()...)
}

// ArcadeCoreOf is the core an arcade game's MRA names, as last read; "" when
// it has not been read. It reads no file.
func (s *Service) ArcadeCoreOf(gameID string) string {
	s.arcade.mu.Lock()
	defer s.arcade.mu.Unlock()
	s.arcade.loadLocked()
	return s.arcade.games[gameID].Core
}

// rememberArcadeCores reads the MRAs a scan found, while their library is
// online.
func (s *Service) rememberArcadeCores(ctx context.Context) {
	_, _ = s.arcadeGameIDs(ctx, nil)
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
	s.arcade.loadLocked()
	known := make(map[string]arcadeCore, len(games))
	var ids []string
	for _, game := range games {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		size, modified := game.Fingerprint.SourceSize, game.Fingerprint.ModifiedNS
		got, ok := s.arcade.games[game.ID]
		if (!ok || got.Size != size || got.Modified != modified) &&
			(game.RootOnline || catalog.IsBuiltinArcadeGame(game.RelativePath)) {
			root, _, found := s.gameSource(game)
			if !found {
				continue
			}
			core, err := catalog.ArcadeCoreID(root.Path, game.RelativePath)
			if err != nil {
				continue // Unreadable now; a launch says why.
			}
			got, ok = arcadeCore{Size: size, Modified: modified, Core: core}, true
		}
		if !ok {
			continue
		}
		known[game.ID] = got
		if slices.Contains(coreIDs, got.Core) {
			ids = append(ids, game.ID)
		}
	}
	s.arcade.replaceLocked(known)
	return ids, nil
}
