package catalog_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestGameFilesListsEverythingAGameNeeds(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"disc/a.cue":            "FILE \"a (Track 1).bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\nFILE \"gone.bin\" BINARY\n  TRACK 02 AUDIO\n    INDEX 01 00:00:00\n",
		"disc/a (Track 1).bin":  "x",
		"_Arcade/Game.mra":      `<misterromdescription><rbf>x</rbf><rom index="0" zip="game.zip|parent.zip|absent.zip"><part name="a"/></rom></misterromdescription>`,
		"_Arcade/mame/game.zip": "x",
		"mame/PARENT.zip":       "x",
		"neo/mslug.neo":         "x",
		"plain.sfc":             "x",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		system protocol.System
		name   string
		want   []string
	}{
		{protocol.PsxPlatform, "disc/a.cue", []string{"disc/a.cue", "disc/a (Track 1).bin"}},
		{protocol.ArcadePlatform, "_Arcade/Game.mra", []string{"_Arcade/Game.mra", "_Arcade/mame/game.zip", "mame/PARENT.zip"}},
		{protocol.NeoGeoPlatform, "neo/mslug.neo", []string{"neo/mslug.neo"}},
		{protocol.SystemSNES, "plain.sfc", []string{"plain.sfc"}},
	} {
		got, err := catalog.GameFiles(catalog.Root{Path: root}, catalog.Game{System: c.system, RelativePath: c.name})
		var names []string
		for _, file := range got {
			names = append(names, file.Name)
		}
		if err != nil || !slices.Equal(names, c.want) {
			t.Errorf("%s = %q, %v, want %q", c.name, names, err, c.want)
		}
	}
}
