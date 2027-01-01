package fogcast

import (
	"context"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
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
var knownFailures = []knownFailure{
	{catalog.GameCopy{Name: "ikplus.adf", Size: 901120, CRC32: 0x8fb02905}, []string{"fes.amiga-ntsc"}, "This copy of IK+ needs a PAL Amiga."},
	{catalog.GameCopy{Name: "ABreed-1.adf", Size: 901120, CRC32: 0xb9e0905b}, []string{"fes.amiga-ntsc"}, "This copy of Alien Breed needs a PAL Amiga."},
	{catalog.GameCopy{Name: "sensi1.adf", Size: 901120, CRC32: 0x9a2bc183}, []string{"fes.amiga-ntsc"}, "This copy of Sensible Soccer needs a PAL Amiga."},
	{catalog.GameCopy{Name: "worms-1.adf", Size: 901120, CRC32: 0xacf5524b}, []string{"fes.amiga", "fes.amiga-ntsc", "fes.amiga-600", "fes.amiga-600-ntsc"}, "This copy of Worms needs an Amiga 1200."},
	{catalog.GameCopy{Name: "3D_Pool.adf", Size: 901120, CRC32: 0x2c2a7144}, []string{"fes.amiga-1200", "fes.amiga-1200-ntsc", "fes.amiga-4000-fast", "fes.amiga-4000-fast-ntsc"}, "This copy of 3D Pool crashes here. It works on an Amiga 500."},
	{catalog.GameCopy{Name: "3D Pool (Europe).ipf", Size: 1049304, CRC32: 0x662b9574}, []string{"fes.amiga-1200", "fes.amiga-1200-ntsc", "fes.amiga-4000-fast", "fes.amiga-4000-fast-ntsc"}, "The copy protection of 3D Pool crashes here. It works on an Amiga 500."},
	{catalog.GameCopy{Name: "newzealandstory.adf", Size: 901120, CRC32: 0x295401bf}, []string{"fes.amiga"}, "This copy of The New Zealand Story crashes. Another copy may work."},
	{catalog.GameCopy{Name: "Xenophobe (Europe) (Disk 1).ipf", Size: 556138, CRC32: 0xdba796f8}, []string{"fes.amiga"}, "This copy of Xenophobe stops after disk 2 goes in."},
	{catalog.GameCopy{Name: "Super Skidmarks v2.2 (1995)(Acid Software)(Track 1 of 4)[!][GH 1 10 AUG 95].iso", Size: 31033344, CRC32: 0xcc58a9a3}, []string{"fes.amiga-cd32-ntsc"}, "Super Skidmarks 2 needs a PAL CD32. The picture is garbled on this one."},
}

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
