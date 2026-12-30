package rooms

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// revisionServices is a host whose library revision the test moves.
type revisionServices struct{ fakeFolderServices }

func (f *revisionServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	return fallbackQueryWindow(ctx, &f.fakeServices, q, 1<<20)
}

func (f *revisionServices) setLibrary(revision int64, games ...hostclient.Game) {
	f.fakeServices.mu.Lock()
	f.games = games
	f.fakeServices.mu.Unlock()
	f.mu.Lock()
	f.scan.LibraryRevision = revision
	f.mu.Unlock()
}

// Games copied to the kit while Home is open (from the games page on a
// phone) appear without leaving Home: the host's library revision moves and
// Home rereads its lists. A list that changed without a new revision is
// reread only when Home comes back to the front.
func TestHomeRereadsTheGamesWhenTheLibraryChanges(t *testing.T) {
	svc := &revisionServices{}
	svc.setLibrary(4, scannedGame("alpha", "nes"), scannedGame("bravo", "nes"))
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 2") })

	svc.setLibrary(4, scannedGame("alpha", "nes"), scannedGame("bravo", "nes"), scannedGame("charlie", "nes"))
	stepHomeRetryFor(t, r, 80) // 8 simulated seconds
	if f := r.Frame(); !frameHas(f, "of 2") {
		t.Fatalf("Home reread without a new revision: %q", frameText(f))
	}

	svc.setLibrary(5, scannedGame("alpha", "nes"), scannedGame("bravo", "nes"), scannedGame("charlie", "nes"), scannedGame("delta", "nes"))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 4") })
}

// A reread keeps the selected game selected: a game added before it moves
// it along the shelf, and the selection follows it there rather than
// staying at its old place, which now holds another game.
func TestHomeRereadKeepsTheSelectedGame(t *testing.T) {
	svc := &revisionServices{}
	svc.setLibrary(1, scannedGame("bravo", "nes"), scannedGame("charlie", "nes"))
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 2") })
	for i := 0; i < 4 && r.Destination().Label != "charlie"; i++ {
		r.Input("right")
		stepHomeRetryFor(t, r, 1)
	}
	if got := r.Destination().Label; got != "charlie" {
		t.Fatalf("selected %q, want charlie", got)
	}

	svc.setLibrary(2, scannedGame("alpha", "nes"), scannedGame("bravo", "nes"), scannedGame("charlie", "nes"))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 3") })
	if got := r.Destination().Label; got != "charlie" {
		t.Fatalf("after the reread %q is selected, want charlie", got)
	}
}

// pageOfGames is n games named prefix00, prefix01, ... in title order.
func pageOfGames(prefix string, from, n int) []hostclient.Game {
	games := make([]hostclient.Game, 0, n)
	for i := from; i < from+n; i++ {
		games = append(games, scannedGame(fmt.Sprintf("%s%02d", prefix, i), "nes"))
	}
	return games
}

// shelfRange reads "first-last of total" from the GAMES shelf.
func shelfRange(t *testing.T, r *Instance) (first, last, total int) {
	t.Helper()
	m := regexp.MustCompile(`(\d+)-(\d+) of (\d+)`).FindStringSubmatch(frameText(r.Frame()))
	if m == nil {
		t.Fatalf("no shelf range in %q", frameText(r.Frame()))
	}
	first, _ = strconv.Atoi(m[1])
	last, _ = strconv.Atoi(m[2])
	total, _ = strconv.Atoi(m[3])
	return first, last, total
}

// A reread that pushes the selected game onto the next page shows that
// page with the game selected, so A still starts the game the player
// chose. Seen on a DE25: the last game on a page, a game that sorts before
// it was uploaded, and the selection sat on another game.
func TestHomeRereadFollowsTheSelectedGameToItsNewPage(t *testing.T) {
	svc := &revisionServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 60)...)
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 60") })
	_, last, _ := shelfRange(t, r)
	if last >= 60 {
		t.Fatalf("one page holds the whole library (%d), the test needs two", last)
	}
	want := fmt.Sprintf("c%02d", 10+last-1)
	r.Hover(fmt.Sprintf("cover:%d", last))
	if got := r.Destination().Label; got != want {
		t.Fatalf("selected %q, want %q", got, want)
	}

	// Three games that sort before every other one arrive at once.
	svc.setLibrary(2, append(pageOfGames("c0", 0, 3), pageOfGames("c", 10, 60)...)...)
	stepHomeRetryUntil(t, r, func() bool {
		return frameHas(r.Frame(), "of 63") && r.Destination().Label == want
	})
	if first, _, _ := shelfRange(t, r); first == 1 {
		t.Fatalf("still on the first page, which no longer holds %q", want)
	}
}

// A reread that no longer lists the selected game leaves no game selected
// for A to start: the focus goes to the rail.
func TestHomeRereadSelectsNothingWhenTheGameIsGone(t *testing.T) {
	svc := &revisionServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 60)...)
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 60") })
	r.Hover("cover:2")
	if got := r.Destination().Label; got != "c11" {
		t.Fatalf("selected %q, want c11", got)
	}

	games := pageOfGames("c", 10, 60)
	svc.setLibrary(2, append(games[:1:1], games[2:]...)...)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 59") })
	stepHomeRetryFor(t, r, 10)
	if d := r.Destination(); regexp.MustCompile(`^c\d\d$`).MatchString(d.Label) {
		t.Fatalf("after c11 was removed, game %q is selected", d.Label)
	}
}

// The look for a moved game keeps nothing playable until the game's page
// is shown, and pointing at a cover while it runs stops it: the player's
// own choice stands.
func TestHomeFollowStopsWhenThePlayerPoints(t *testing.T) {
	svc := &slowWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 60)...)
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 60") })
	_, last, _ := shelfRange(t, r)
	r.Hover(fmt.Sprintf("cover:%d", last))

	svc.holdAfter(1) // the reread answers, every later window waits
	svc.setLibrary(2, append(pageOfGames("c0", 0, 70), pageOfGames("c", 10, 60)...)...)
	stepHomeRetryUntil(t, r, func() bool { return r.Destination().Label == "Finding your game" })
	r.Hover("cover:1")
	if got := r.Destination().Label; got != "c000" {
		t.Fatalf("pointing at the first cover selected %q, want c000", got)
	}
	svc.release()
	stepHomeRetryFor(t, r, 10)
	if got := r.Destination().Label; got != "c000" {
		t.Fatalf("the look overrode the player's choice: %q is selected", got)
	}
}

// slowWindowServices can hold window answers back.
type slowWindowServices struct {
	revisionServices
	hold    chan struct{}
	answers int
	free    int
}

func (f *slowWindowServices) holdAfter(n int) {
	f.mu.Lock()
	f.hold, f.answers, f.free = make(chan struct{}), 0, n
	f.mu.Unlock()
}

func (f *slowWindowServices) release() {
	f.mu.Lock()
	close(f.hold)
	f.hold = nil
	f.mu.Unlock()
}

func (f *slowWindowServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	f.mu.Lock()
	hold := f.hold
	f.answers++
	wait := hold != nil && f.answers > f.free
	f.mu.Unlock()
	if wait {
		select {
		case <-hold:
		case <-ctx.Done():
			return GameWindowPage{}, ctx.Err()
		}
	}
	return f.revisionServices.QueryWindow(ctx, q)
}

// Until the moved game's page arrives, nothing is playable: the shown page
// still holds the game that took the moved game's place.
func TestHomeFollowKeepsNothingPlayableUntilThePageArrives(t *testing.T) {
	svc := &slowWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 60)...)
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 60") })
	_, last, _ := shelfRange(t, r)
	r.Hover(fmt.Sprintf("cover:%d", last))
	want := r.Destination().Label

	svc.holdAfter(3) // the reread and two looks answer, the game's page waits
	svc.setLibrary(2, append(pageOfGames("c0", 0, 70), pageOfGames("c", 10, 60)...)...)
	stepHomeRetryUntil(t, r, func() bool { return r.Destination().Label == "Finding your game" })
	stepHomeRetryFor(t, r, 10)
	if got := r.Destination().Label; got != "Finding your game" {
		t.Fatalf("while the game's page was on its way %q was playable", got)
	}
	svc.release()
	stepHomeRetryUntil(t, r, func() bool { return r.Destination().Label == want })
}

// emptyHome opens Home on a library with no games.
func emptyHome(t *testing.T, setup Setup) (*Instance, *revisionServices) {
	t.Helper()
	svc := &revisionServices{}
	svc.setLibrary(1)
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc, Setup: setup,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "No games here yet.") })
	return r, svc
}

// onFilter reports that the focus is on the filter rail at label: the rail
// publishes the filter's name and nothing playable.
func onFilter(r *Instance, label string) bool {
	d := r.Destination()
	return d.Kind == "unresolved" && d.Label == label
}

func pressHome(t *testing.T, r *Instance, cmd string) {
	t.Helper()
	r.Input(cmd)
	stepHomeRetryFor(t, r, 1)
}

// An empty shelf has nothing to highlight, so a Home with no games opens on
// the filter rail and the first press moves something.
func TestHomeWithNoGamesOpensOnTheFilters(t *testing.T) {
	r, _ := emptyHome(t, Setup{})
	if !onFilter(r, "All") {
		t.Fatalf("empty Home opened on %+v, want the All filter", r.Destination())
	}
	pressHome(t, r, "down")
	if !onFilter(r, "Favourites") {
		t.Fatalf("the first Down led to %+v, want Favourites", r.Destination())
	}
}

// Games that arrive while Home is open take the focus as if they had been
// there from the start, but not from a player who has already moved it.
func TestHomeFocusWhenTheFirstGamesArrive(t *testing.T) {
	for _, pressed := range []bool{false, true} {
		t.Run(fmt.Sprintf("pressed=%v", pressed), func(t *testing.T) {
			r, svc := emptyHome(t, Setup{})
			if pressed {
				pressHome(t, r, "down")
				pressHome(t, r, "up")
			}
			svc.setLibrary(2, scannedGame("alpha", "nes"), scannedGame("bravo", "nes"))
			stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 2") })
			stepHomeRetryFor(t, r, 5)
			if pressed && !onFilter(r, "All") {
				t.Fatalf("new games moved the player's focus to %+v", r.Destination())
			}
			if !pressed && r.Destination().Label != "alpha" {
				t.Fatalf("focus is on %+v, want the first game", r.Destination())
			}
		})
	}
}

// With setup unfinished and no games, Home opens on the banner; Down from it
// skips the empty shelf.
func TestHomeWithNoGamesOpensOnTheSetupBanner(t *testing.T) {
	r, _ := emptyHome(t, Setup{Unfinished: true})
	if got := r.Destination().LauncherAction; got != "setup_resume" {
		t.Fatalf("empty Home opened on %+v, want the setup banner", r.Destination())
	}
	pressHome(t, r, "down")
	if !onFilter(r, "All") {
		t.Fatalf("Down from the banner led to %+v, want the All filter", r.Destination())
	}
}
