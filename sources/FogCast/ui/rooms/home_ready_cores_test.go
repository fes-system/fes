package rooms

import (
	"errors"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// A scanned game on the shelf becomes Ready once the kit has a core that
// starts it and its catalog entry, without leaving Home and with no change to
// the library. Seen on a DE25: the entries were saved just after the menu
// started, and Donkey Kong stayed "Unavailable" until its first start.
func TestHomeGameBecomesReadyWhenItsCoreArrives(t *testing.T) {
	pong := localcores.Core{PackageID: coreZXID, CoreID: "fes.pong", Name: "Pong", Needs: "none", Launchable: true}
	for _, tc := range []struct {
		name string
		// presented is whether the core's catalog entry is known before the
		// core is there, as after a removal.
		presented bool
		before    []localcores.Core
		listErr   error
		steps     int // simulated time allowed, 100 ms each
	}{
		{name: "catalog entry saved after the menu started", before: []localcores.Core{gameBoyCore}, steps: 80},
		{name: "installed from the catalog", before: []localcores.Core{pong}, steps: 80},
		{name: "installed again", presented: true, before: []localcores.Core{pong}, steps: 400},
		{name: "core list could not be read", presented: true, listErr: errors.New("no list"), steps: 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := scannedGame("pocket-folder-game", "gb")
			folder.GameKey = "pocket"
			svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"pocket": {folder}}}
			svc.games = []hostclient.Game{folder}
			var mu sync.Mutex
			presented := tc.presented
			local := &fakeLocalCores{cores: tc.before, listErr: tc.listErr}
			r := newRoom(t, examplePack(t, "example.home"), Options{
				Services: svc, Local: local, Width: 1280, Height: 720, ReducedMotion: true,
				CorePresentations: func() []corecatalog.CoreV2 {
					mu.Lock()
					defer mu.Unlock()
					if presented {
						return presentationsWithGameBoy()
					}
					return coreinfotest.Cores()
				},
			})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			stepHomeRetryUntil(t, r, func() bool {
				return frameHas(r.Frame(), folder.Title) && frameHas(r.Frame(), "Unavailable")
			})

			mu.Lock()
			presented = true
			mu.Unlock()
			local.mu.Lock()
			local.cores, local.listErr = []localcores.Core{pong, gameBoyCore}, nil
			local.mu.Unlock()
			for i := 0; i < tc.steps && r.Destination().Kind != KindGame; i++ {
				stepHomeRetryFor(t, r, 1)
			}
			if d := r.Destination(); d.Kind != KindGame || d.GameID != folder.ID || frameHas(r.Frame(), "Unavailable") {
				t.Fatalf("destination %+v, shown %q", d, frameText(r.Frame()))
			}

			// Removed again, it says so.
			local.mu.Lock()
			local.cores = []localcores.Core{pong}
			local.mu.Unlock()
			for i := 0; i < 400 && !frameHas(r.Frame(), "Unavailable"); i++ {
				stepHomeRetryFor(t, r, 1)
			}
			if f := r.Frame(); !frameHas(f, "Unavailable") {
				t.Fatalf("still Ready without its core: %q", frameText(f))
			}
		})
	}
}
