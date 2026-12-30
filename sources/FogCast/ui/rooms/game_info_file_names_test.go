package rooms

import (
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// One game in two games folders, under two file names, gives two Play on
// rows for the same core. Each names its file so the player can tell them
// apart; a game with one row names none.
func TestGameInfoNamesTheFileOfAGameInTwoFolders(t *testing.T) {
	first := scannedGame("pocket-a", "gb")
	first.Title, first.GameKey, first.FileName, first.Launchable = "Pocket Quest", "pocket", "Pocket Quest (USA).gb", true
	second := first
	second.ID, second.FileName = "pocket-b", "pocket-copy.gb"
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"pocket": {first, second}}}
	svc.games = []hostclient.Game{first, second}
	r := newRoom(t, examplePack(t, "example.game-info"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: first.ID,
		Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: gameBoyPresentations,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "pocket-copy.gb") })
	if !frameHas(f, "Pocket Quest (USA).gb") {
		t.Fatalf("one row names no file:\n%s", frameText(f))
	}
	// The file name leads the row, so a long machine name can't cut it off.
	if !frameHas(f, "pocket-copy.gb · ") {
		t.Fatalf("the file name does not lead its row:\n%s", frameText(f))
	}

	svc.releases["pocket"] = []hostclient.Game{first}
	svc.games = []hostclient.Game{first}
	r = newRoom(t, examplePack(t, "example.game-info"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: first.ID,
		Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: gameBoyPresentations,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f = stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Ready") })
	if frameHas(f, ".gb") {
		t.Fatalf("a single row names its file:\n%s", frameText(f))
	}
}
