package rooms

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// The Play on row the player highlights names its core in the destination, so
// Play starts a scanned game on that core and not on the system's first one.
func TestGameInfoPlaysOnTheHighlightedCore(t *testing.T) {
	game := scannedGame("pocket-a", "gb")
	game.Title, game.GameKey = "Pocket Quest", "pocket"
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"pocket": {game}}}
	svc.games = []hostclient.Game{game}
	secondCore := gameBoyCore
	secondCore.CoreID, secondCore.PackageID = "mister.sgb", strings.Repeat("2", 64)
	r := newRoom(t, examplePack(t, "example.game-info"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: game.ID,
		Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore, secondCore}},
		CorePresentations: func() []corecatalog.CoreV2 {
			out := append(gameBoyPresentations(), gameBoyPresentations()...)
			family := *out[1].Presentation
			family.FamilyLabel = "Super Game Boy"
			out[1].CoreID, out[1].FamilyID, out[1].Label, out[1].Presentation = secondCore.CoreID, "mister-sgb", "Super Game Boy", &family
			return out
		},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Super Game Boy") })
	if d := r.Destination(); d.GameID != game.ID || d.CoreID != gameBoyCore.CoreID {
		t.Fatalf("first row = %+v", d)
	}
	r.Input("down")
	if d := r.Destination(); d.GameID != game.ID || d.CoreID != secondCore.CoreID {
		t.Fatalf("second row = %+v", d)
	}
}
