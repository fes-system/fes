package rooms

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// GAMES Search: Tab opens the keys and takes typed text, the shelf follows
// the text after a pause, and Back deletes before it puts the keys away.
func TestHomeSearchFiltersTheShelfByTitle(t *testing.T) {
	opts, _ := scaleOptions(t, 1280, 720)
	r := newRoom(t, examplePack(t, "example.home"), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1-10 of 4000") })
	if r.TextInput() {
		t.Fatal("Home takes typed text before Search is opened")
	}
	r.Input("tab")
	if !r.TextInput() || !r.Modal() {
		t.Fatalf("Search did not take typed text: text_input=%v modal=%v", r.TextInput(), r.Modal())
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "DONE") && frameHas(f, "SPACE") })
	r.Text("zephyr 00")
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, " of ") && !frameHas(f, "of 4000") && frameHas(f, "zephyr 00") })
	if !frameHas(f, "ZEPHYR") || frameHas(f, "ALPHA") {
		t.Fatalf("search left other titles on the shelf: %q", frameText(f))
	}
	// B deletes one character at a time.
	r.Input("back")
	r.Input("back")
	r.Input("back")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "zephyr_") || frameHas(f, "zephyr ") })
	for range 20 {
		r.Input("back")
	}
	if r.TextInput() || r.Modal() {
		t.Fatal("Back on an empty search did not put the keys away")
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Type a title to find it on every system.") })
}

// Enter on a keyboard ends typing and leaves focus on the results.
func TestHomeSearchTextDoneKeepsResults(t *testing.T) {
	opts, _ := scaleOptions(t, 1280, 720)
	r := newRoom(t, examplePack(t, "example.home"), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1-10 of 4000") })
	r.Input("tab")
	r.Text("Nova")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "NOVA") && frameHas(f, " of ") && !frameHas(f, "of 4000") })
	r.Input("text_done")
	if r.TextInput() {
		t.Fatal("text_done left typing on")
	}
	f := stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "DONE") })
	if !frameHas(f, "Nova 0") {
		t.Fatalf("results went away after Enter: %q", frameText(f))
	}
	if d := r.Destination(); d.Label == "" || d.Label == "Search" {
		t.Fatalf("focus did not move to the first result: %+v", d)
	}
}

type favouriteServices struct {
	homeServices
	mu  sync.Mutex
	set map[string]bool
	// copies are the states of a favourite's copy, one for each look.
	copies []string
}

func (s *favouriteServices) Game(ctx context.Context, id string) (hostclient.Game, error) {
	game, err := s.homeServices.Game(ctx, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set[id] && len(s.copies) > 0 {
		game.Favorite, game.FavoriteCopy, game.FavoriteCopyPercent = true, s.copies[0], 40
		s.copies = s.copies[1:]
	}
	return game, err
}

func (s *favouriteServices) SetFavorite(_ context.Context, id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		s.set = map[string]bool{}
	}
	s.set[id] = on
	return nil
}

func (s *favouriteServices) favourite(id string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	on, ok := s.set[id]
	return on, ok
}

// X on Game info marks the game a favourite, and X again clears it.
func TestGameInfoXTogglesFavourite(t *testing.T) {
	svc := &favouriteServices{}
	g := titleEntry("t1", "fes.zx81")
	g.Title = "Mazogs"
	svc.games = []hostclient.Game{g}
	r := newRoom(t, examplePack(t, "example.game-info"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: "t1",
		StorePath: filepath.Join(t.TempDir(), "info.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Mazogs") && frameHas(f, "X Favourite") })
	r.Input("sort")
	stepUntil(t, r, func(f Frame) bool {
		on, ok := svc.favourite("t1")
		return ok && on && frameHas(f, "FAVOURITE") && frameHas(f, "X Unfavourite")
	})
	r.Input("sort")
	stepUntil(t, r, func(f Frame) bool {
		on, ok := svc.favourite("t1")
		return ok && !on && frameHas(f, "X Favourite")
	})
}

// Game info follows the copy of a network share's favourite to the card.
func TestGameInfoFollowsTheFavouritesCopy(t *testing.T) {
	svc := &favouriteServices{copies: []string{"waiting", "copying", "ready"}}
	g := titleEntry("t1", "fes.zx81")
	g.Title = "Mazogs"
	svc.games = []hostclient.Game{g}
	r := newRoom(t, examplePack(t, "example.game-info"), Options{
		Services: svc, Width: 1280, Height: 720, InitialGameID: "t1",
		StorePath: filepath.Join(t.TempDir(), "info.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Mazogs") && frameHas(f, "X Favourite") })
	r.Input("sort")
	for _, want := range []string{"Will be copied to the card.", "Copying to the card, 40%", "Copied to the card."} {
		stepUntil(t, r, func(f Frame) bool { return frameHas(f, want) })
	}
}

// Right from Search's filter with nothing typed keeps the highlight on the
// filter: the empty shelf has no game to take it.
func TestHomeEmptySearchKeepsTheHighlightOnTheFilter(t *testing.T) {
	opts, _ := scaleOptions(t, 1280, 720)
	r := newRoom(t, examplePack(t, "example.home"), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1-10 of 4000") })
	r.Input("left")
	r.Input("up")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Type a title to find it on every system.") })
	if d := r.Destination(); d.Label != "Search" {
		t.Fatalf("Search's filter = %+v", d)
	}
	r.Input("right")
	r.Step(r.last)
	if d := r.Destination(); d.Label != "Search" {
		t.Fatalf("right from an empty Search moved the highlight to %+v", d)
	}
}
