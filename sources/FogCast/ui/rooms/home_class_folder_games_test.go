package rooms

import (
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// A class filter on the Games tab lists the class's folder games too. They
// have no core recorded, so the filter asks for them by the systems the
// class's cores play, beside the core ids.
func TestHomeClassFilterListsFolderGames(t *testing.T) {
	svc := &scannedServices{}
	folder := scannedGame("pocket-folder-game", "gb")
	svc.setGames(folder)
	r := newRoom(t, examplePack(t, "example.home"), Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: presentationsWithGameBoy, Width: 1280, Height: 720, ReducedMotion: true})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, folder.Title) })
	for _, cmd := range []string{"left", "left", "down", "down", "down", "down", "down"} {
		r.Input(cmd)
	}
	// The list of the class passed on the way holds the same game, so wait for
	// the question itself.
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "Handhelds") && frameHas(f, folder.Title) &&
			slices.ContainsFunc(svc.windows(), func(q GameWindowQuery) bool {
				return slices.Contains(q.Query.CoreIDs, "mister.gameboy") && slices.Contains(q.Query.CoreSystems, "gb")
			})
	})
}
