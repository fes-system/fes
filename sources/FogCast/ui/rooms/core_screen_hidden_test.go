package rooms

import (
	"context"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// hidingServices is a host that hides games on fes.sms.
type hidingServices struct {
	fullWindowServices
	why map[string]string
}

func (s *hidingServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	s.mu.Lock()
	hidden := len(s.why)
	games := make([]hostclient.Game, 0, len(s.games))
	for _, game := range s.games {
		game.HiddenWhy = s.why[game.ID]
		if q.HiddenOn == "fes.sms" && (game.HiddenWhy == "" || q.ShowHidden) {
			games = append(games, game)
		}
	}
	s.mu.Unlock()
	page, err := fallbackQueryWindow(ctx, &fakeServices{games: games}, q, 2000)
	page.Hidden = &hidden
	return page, err
}

func (s *hidingServices) SetHidden(_ context.Context, gameID, coreID string, hidden bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.why, gameID)
	if hidden {
		s.why[gameID] = "You hid this on " + coreID
	}
	return nil
}

func TestCoreScreenHidesGamesThatDontWork(t *testing.T) {
	folder := func(id, title string) hostclient.Game {
		return hostclient.Game{ID: id, Title: title, System: "sms", RootOnline: true, State: "available"}
	}
	svc := &hidingServices{why: map[string]string{"sms-bravo": "Needs another model."}}
	svc.games = []hostclient.Game{folder("sms-alpha", "Alpha Rally"), folder("sms-bravo", "Bravo Bay"), folder("sms-cargo", "Cargo Run")}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	t.Cleanup(r.Close)
	choose := func(label, id string) {
		t.Helper()
		r.Input("details")
		stepUntil(t, r, func(f Frame) bool { return frameHas(f, label) })
		r.Activate(id)
		if r.Modal() {
			t.Fatalf("the menu stayed open after %s", label)
		}
	}
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "2 in your library, 1 hidden") && frameHas(f, "Cargo Run") })
	if frameHas(f, "Bravo Bay") {
		t.Fatalf("a hidden game is listed:\n%s", frameText(f))
	}
	choose("Show hidden games (1)", "show_hidden")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Bravo Bay") && frameHas(f, "1 don't work here") })
	r.Input("down")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Needs another model.") })
	choose("Stop hiding this game", "hide")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "3 in your library") && !frameHas(f, "Needs another model.") })
	choose("Hide this game on the", "hide")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "You hid this on fes.sms") })
	choose("Leave out the hidden games", "show_hidden")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "2 in your library, 1 hidden") && !frameHas(f, "Bravo Bay") })

	// With all of them hidden the screen says so, not that there are none.
	choose("Hide this game on the", "hide")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1 in your library, 2 hidden") })
	choose("Hide this game on the", "hide")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "3 games are hidden here") && frameHas(f, "No games shown") })
}
