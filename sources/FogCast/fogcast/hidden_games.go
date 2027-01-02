package fogcast

import (
	"context"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/hiddengames"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

// knownFailure is a copy of a game that was tested and doesn't work on some
// cores. The change that makes it work takes it off the list.
type knownFailure struct {
	catalog.GameCopy
	coreIDs []string
	why     string
}

// knownFailures have their test in cores/fes-amiga/docs/tested-software.md of
// fes-system/fes-amiga. That record is about titles. This one names the files,
// because another copy of a title may work.
//
// 3D Pool isn't in the record yet. Its ADF overwrites code that the A1200's
// instruction cache still holds, and on the fast A4000 its virus checker
// crashes before the menu. The copy protection of its IPF misreads the address
// that a 68020 or later saves when the game jumps to an odd one on purpose.
var knownFailures = func() []knownFailure {
	out := make([]knownFailure, 0, len(hiddengames.KnownFailures))
	for _, f := range hiddengames.KnownFailures {
		out = append(out, knownFailure{
			GameCopy: catalog.GameCopy{Name: f.Name, Size: f.Size, CRC32: f.CRC32},
			coreIDs:  f.CoreIDs,
			why:      f.Why,
		})
	}
	return out
}()

// coreHides is what the lists leave out for one core.
type coreHides struct {
	whdload  bool
	failures []knownFailure
	// chosen is the player's own word on a game: true hides it, and false
	// keeps it in the list whatever FES knows of it.
	chosen map[string]bool
}

func (s *Service) hidesOn(ctx context.Context, coreID string) (coreHides, error) {
	h := coreHides{whdload: whdloadFailsOn(coreID)}
	for _, failure := range knownFailures {
		if slices.Contains(failure.coreIDs, coreID) {
			h.failures = append(h.failures, failure)
		}
	}
	if s.users != nil {
		chosen, err := s.users.HiddenGames(ctx, coreID)
		if err != nil {
			return coreHides{}, canonicalError(protocol.CodeInternal, safeContextError(err))
		}
		h.chosen = chosen
	}
	return h, nil
}

// games is h for a catalog query, nil when nothing is hidden. It names the
// games that why has a reason for.
func (h coreHides) games() *catalog.HiddenGames {
	if !h.whdload && len(h.failures) == 0 && len(h.chosen) == 0 {
		return nil
	}
	out := &catalog.HiddenGames{}
	if h.whdload {
		out.System, out.Extensions = amigaSystem, whdloadExtensions
	}
	for _, failure := range h.failures {
		out.Copies = append(out.Copies, failure.GameCopy)
	}
	for id, hidden := range h.chosen {
		if hidden {
			out.IDs = append(out.IDs, id)
		} else {
			out.Shown = append(out.Shown, id)
		}
	}
	return out
}

// why is the reason that game is hidden on the core, for the player to read, or
// "" when it is not.
func (h coreHides) why(game catalog.Game) string {
	if hidden, chosen := h.chosen[game.ID]; chosen {
		if hidden {
			return "You hid this game here."
		}
		return ""
	}
	if h.whdload && isWHDLoadGame(game) {
		return "WHDLoad games can't start on this Amiga."
	}
	for _, failure := range h.failures {
		if failure.Is(game) {
			return failure.why
		}
	}
	return ""
}

// SetHidden hides a game in the lists of one core, or keeps it there even when
// FES knows that it doesn't work.
func (s *Service) SetHidden(ctx context.Context, gameID, coreID string, hidden bool) error {
	if s.users == nil {
		return canonicalError(protocol.CodeInternal, nil)
	}
	return userMutationError(s.users.MutateGame(ctx, func(m *libraryuser.GameMutation) error {
		if _, err := s.Game(ctx, gameID); err != nil {
			return err
		}
		return m.SetHidden(ctx, coreID, gameID, hidden)
	}))
}
