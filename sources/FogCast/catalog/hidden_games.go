package catalog

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// GameCopy is one exact file of a game. Another copy of the same title may
// work, so a title is never enough to name one. A file in a ZIP is known by its
// size and CRC-32, which the ZIP states. A loose file is known by its size and
// name, because the scan does not read it.
type GameCopy struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	CRC32 uint32 `json:"crc32"`
}

// HiddenGames are the games a list leaves out because they don't work on one
// core.
type HiddenGames struct {
	// System and Extensions name whole kinds of file the core can't run.
	System     protocol.System
	Extensions []string
	// Copies are files that failed on the core.
	Copies []GameCopy
	// IDs are games the player hid, and Shown those they chose to keep in the
	// list whatever the rest says.
	IDs, Shown []string
}

// FileName is the game's file, or the file inside a ZIP that the scan took.
func (g Game) FileName() string {
	if g.Kind == SourceKindZIP {
		return strings.ReplaceAll(g.Fingerprint.ZIPMember, `\`, "/")
	}
	return g.RelativePath
}

// Is reports whether game is this copy.
func (c GameCopy) Is(game Game) bool {
	if game.Kind == SourceKindZIP {
		return game.Fingerprint.ZIPSize == c.Size && game.Fingerprint.ZIPCRC32 == c.CRC32
	}
	return game.Kind == SourceKindRaw && game.Fingerprint.SourceSize == c.Size && path.Base(game.RelativePath) == c.Name
}

// hiddenGameSQL is true for the games in h. It matches what Is and FileName
// say of a row.
func hiddenGameSQL(h HiddenGames, alias string) (string, []any) {
	tests := []string{}
	var args []any
	if len(h.IDs) != 0 {
		clause, idArgs := idListSQL(alias+".game_id", h.IDs, false)
		tests = append(tests, "(1 = 1"+clause+")")
		args = append(args, idArgs...)
	}
	for _, extension := range h.Extensions {
		tests = append(tests, "("+alias+".system = ? AND lower(CASE "+alias+".source_kind WHEN 'zip' THEN "+alias+".zip_member ELSE "+alias+".relative_path END) LIKE ?)")
		args = append(args, string(h.System), "%."+extension)
	}
	if len(h.Copies) != 0 {
		raw, _ := json.Marshal(h.Copies)
		tests = append(tests, `EXISTS (SELECT 1 FROM json_each(?) AS c WHERE
			(`+alias+`.source_kind = 'zip' AND `+alias+`.zip_size = c.value ->> 'size' AND `+alias+`.zip_crc32 = c.value ->> 'crc32') OR
			(`+alias+`.source_kind = 'raw' AND `+alias+`.source_size = c.value ->> 'size' AND
			 substr('/' || `+alias+`.relative_path, -length(c.value ->> 'name') - 1) = '/' || (c.value ->> 'name')))`)
		args = append(args, string(raw))
	}
	if len(tests) == 0 {
		return "0", nil
	}
	shown, shownArgs := idListSQL(alias+".game_id", slices.Clone(h.Shown), true)
	return "((" + strings.Join(tests, " OR ") + ")" + shown + ")", append(args, shownArgs...)
}
