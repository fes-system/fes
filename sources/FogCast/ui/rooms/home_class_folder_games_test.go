package rooms

import (
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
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
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Handhelds") && frameHas(f, folder.Title) })
	var asked *hostclient.GameListQuery
	for _, q := range svc.windows() {
		if len(q.Query.CoreIDs) > 0 {
			asked = &q.Query
		}
	}
	if asked == nil || !slices.Contains(asked.CoreIDs, "mister.gameboy") || !slices.Contains(asked.CoreSystems, "gb") {
		t.Fatalf("class filter asked %+v:\n%s", asked, frameText(f))
	}
}
