package rooms

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// searchGames is a long list: a hundred titles for each letter A to Y, with
// two Turricans deep inside it, after the computer on its own.
func searchGames() []hostclient.Game {
	games := []hostclient.Game{preparedComputer("machine", "ZX Spectrum +3", "fes.spectrum-plus3")}
	games[0].CoreEntryKind = "machine"
	add := func(id, title string) {
		g := preparedComputer(id, title, "fes.spectrum-plus3")
		g.CoreEntryKind = "title"
		games = append(games, g)
	}
	for i := range 2500 {
		add(fmt.Sprintf("large-%04d", i), fmt.Sprintf("%c Library %04d", 'A'+i/100, i))
	}
	add("turrican", "Turrican")
	add("turrican-2", "Turrican II")
	return games
}

func openSearchList(t *testing.T, opts Options) *Instance {
	t.Helper()
	r := loadCoreScreen(t, &fullWindowServices{fakeServices{games: searchGames()}}, "", "fes.spectrum-plus3", opts)
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool {
		return coreScreenSettled(f) && frameHas(f, "2502 in your library") && frameHas(f, "Search these games")
	})
	return r
}

func launchedGame(t *testing.T, r *Instance) string {
	t.Helper()
	r.Input("select")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch {
		t.Fatalf("Confirm on a game: %+v", acts)
	}
	return acts[0].GameID
}

// pressSearchKey moves the pad over the on-screen keys, from one key to
// another by row and column, and presses it.
func pressSearchKey(t *testing.T, r *Instance, from, to [2]int) {
	t.Helper()
	for range max(from[0]-to[0], to[0]-from[0]) {
		r.Input(map[bool]string{true: "down", false: "up"}[to[0] > from[0]])
	}
	for range max(from[1]-to[1], to[1]-from[1]) {
		r.Input(map[bool]string{true: "right", false: "left"}[to[1] > from[1]])
	}
	r.Input("select")
}

// A pad alone finds a game: Y, Search games, the on-screen keys, Done, and
// Confirm starts it. B then brings back every title, on that game.
func TestCoreScreenSearchWithAPad(t *testing.T) {
	r := openSearchList(t, Options{})
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Search games") })
	r.Input("select")
	if !r.TextInput() || !r.Modal() {
		t.Fatalf("Search does not take text: text_input=%v modal=%v", r.TextInput(), r.Modal())
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "DONE") && frameHas(f, "B Close") })
	// T, U, R, then Done, by row and column.
	at := [2]int{0, 0}
	for _, k := range [][2]int{{1, 9}, {2, 0}, {1, 7}} {
		pressSearchKey(t, r, at, k)
		at = k
	}
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "2 found") && frameHas(f, "TUR_") })
	if !frameHas(f, "Turrican II") || frameHas(f, "A Library") || frameHas(f, "on its own") {
		t.Fatalf("results:\n%s", frameText(f))
	}
	pressSearchKey(t, r, at, [2]int{4, 7})
	if r.TextInput() {
		t.Fatal("Done left the keys up")
	}
	f = stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "DONE") && frameHas(f, "B Clear search") })
	if !frameHas(f, "Turrican II") {
		t.Fatalf("Done lost the results:\n%s", frameText(f))
	}
	r.Input("down")
	if id := launchedGame(t, r); id != "turrican-2" {
		t.Fatalf("started %q", id)
	}
	r.Input("back")
	if r.Modal() {
		t.Fatal("Back is still the room's after the search was cleared")
	}
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "2502 in your library") && frameHas(f, "Turrican II") && frameHas(f, "B Back")
	})
	if id := launchedGame(t, r); id != "turrican-2" {
		t.Fatalf("clearing the search moved the cursor to %q", id)
	}
}

// The field is a stop over the list, a keyboard types into it, and a search
// that finds nothing offers nothing to start or set up.
func TestCoreScreenSearchWithNoMatch(t *testing.T) {
	r := openSearchList(t, Options{})
	r.Input("sort")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "B Library 0100") })
	r.Activate("search")
	r.Text("zzz")
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "0 found") && frameHas(f, "No titles match.") })
	if frameHas(f, "Set up the") || frameHas(f, "Unavailable") {
		t.Fatalf("an empty search asks for set-up:\n%s", frameText(f))
	}
	r.Input("text_done")
	r.Input("down")
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("Confirm with no results: %+v", acts)
	}
	if !r.TextInput() {
		t.Fatal("Confirm on the field did not open the keys")
	}
	// B deletes, then puts the keys away with the list where it was.
	for range 4 {
		r.Input("back")
	}
	if r.TextInput() || r.Modal() {
		t.Fatal("Back on an empty search left the keys up")
	}
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "2502 in your library") && frameHas(f, "B Library 0100") })
	if id := launchedGame(t, r); id != "large-0100" {
		t.Fatalf("an abandoned search moved the cursor to %q", id)
	}
}

// Up from the first row reaches the field, Down leaves it, and a list that
// fits on the screen has none.
func TestCoreScreenSearchFieldIsAStopOverALongList(t *testing.T) {
	r := openSearchList(t, Options{})
	// The computer on its own is above the first title.
	r.Input("up")
	r.Input("up")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "A Search") })
	r.Input("up")
	r.Step(r.last)
	r.Input("down")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "A Search") })
	r.Input("down")
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "A Search") && frameHas(f, "X A-Z") })

	short := loadCoreScreen(t, &fullWindowServices{fakeServices{games: spectrumGames()}}, "", "fes.spectrum", Options{})
	t.Cleanup(short.Close)
	f := stepUntil(t, short, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Lunar Courier") })
	if frameHas(f, "Search these games") {
		t.Fatalf("a short list has a search field:\n%s", frameText(f))
	}
}

// A change of model ends the search, and a game picked from results is
// where the whole list opens next time.
func TestCoreScreenSearchEndsWithTheModelAndRemembersTheGame(t *testing.T) {
	store := filepath.Join(t.TempDir(), "core.state.json")
	r := openSearchList(t, Options{StorePath: store})
	r.Activate("search")
	r.Text("turrican ii")
	r.Input("text_done")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1 found") && frameHas(f, "Turrican II") })
	if id := launchedGame(t, r); id != "turrican-2" {
		t.Fatalf("started %q", id)
	}
	r.Close()

	r = openSearchList(t, Options{StorePath: store})
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Turrican II") })
	if id := launchedGame(t, r); id != "turrican-2" {
		t.Fatalf("reopened on %q", id)
	}
	r.Activate("search")
	r.Text("turr")
	r.Input("text_done")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "2 found") })
	r.Input("filter_prev")
	if r.Modal() {
		t.Fatal("the search still has Back after a change of model")
	}
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "0 in your library") })
	if frameHas(f, "turr") {
		t.Fatalf("the search followed to another model:\n%s", frameText(f))
	}
}

// countedWindowServices counts the library windows the view reads.
type countedWindowServices struct {
	fullWindowServices
	reads atomic.Int64
}

func (s *countedWindowServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	s.reads.Add(1)
	return s.fullWindowServices.QueryWindow(ctx, q)
}

// Clearing a search goes straight to the game under the cursor, also in a
// list whose titles all share a letter, and never shows the list's top.
func TestCoreScreenSearchClearsOntoTheGameAtOnce(t *testing.T) {
	var games []hostclient.Game
	for i := range 5000 {
		g := preparedComputer(fmt.Sprintf("tape-%05d", i), fmt.Sprintf("Made Up Tape %05d", i), "fes.spectrum-plus3")
		g.CoreEntryKind = "title"
		games = append(games, g)
	}
	host := &countedWindowServices{fullWindowServices: fullWindowServices{fakeServices{games: games}}}
	r := loadCoreScreen(t, host, "", "fes.spectrum-plus3", Options{})
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "5000 in your library") })
	r.Activate("search")
	r.Text("04321")
	r.Input("text_done")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1 found") && frameHas(f, "Made Up Tape 04321") })
	before := host.reads.Load()
	r.Input("back")
	stepUntil(t, r, func(f Frame) bool {
		if frameHas(f, "Made Up Tape 00000") {
			t.Fatal("clearing the search showed the top of the list")
		}
		return frameHas(f, "5000 in your library") && frameHas(f, "Made Up Tape 04321")
	})
	if id := launchedGame(t, r); id != "tape-04321" {
		t.Fatalf("clearing the search moved the cursor to %q", id)
	}
	// The game's window and the one beside it.
	if n := host.reads.Load() - before; n > 2 {
		t.Fatalf("clearing the search read %d windows", n)
	}
}

// Over a running game B and Y stay the launcher's, and the panel still
// names the running game while a search hides its row.
func TestCoreScreenSearchKeepsTheRunningGame(t *testing.T) {
	var games []hostclient.Game
	for i := range 60 {
		g := preparedComputer(fmt.Sprintf("c64-%03d", i), fmt.Sprintf("Canyon %03d", i), "fes.c64")
		g.CoreEntryKind = "title"
		games = append(games, g)
	}
	host := &c64Host{fakeServices: fakeServices{games: games}}
	host.snap.Session = c64DiskSession("c64-001")
	r := loadCoreScreen(t, host, "", "fes.c64", Options{})
	t.Cleanup(r.Close)
	r.SetSessionState("active")
	stepUntil(t, r, func(f Frame) bool {
		return coreScreenSettled(f) && frameHas(f, "Canyon 001 is running.") && frameHasHit(f, "search")
	})
	r.Activate("search")
	r.Text("05")
	r.Input("text_done")
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "11 found") })
	if !frameHas(f, "Return to play") || !frameHas(f, "Canyon 001 is running.") {
		t.Fatalf("the search lost the running game:\n%s", frameText(f))
	}
	if r.Modal() || frameHas(f, "B Clear search") {
		t.Fatal("a search took Back over a running game")
	}
}

// Draws with the keys up stay under the system view's own ceiling
// (TestCoreScreenDrawWorkCeiling).
func TestCoreScreenSearchDrawWork(t *testing.T) {
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		r := openSearchList(t, Options{Width: size[0], Height: size[1]})
		w := &workMeter{}
		r.work = w
		r.Activate("search")
		for _, step := range []string{"right", "down", "select", "select", "back"} {
			r.Input(step)
			for range 6 {
				r.Step(time.Now())
			}
		}
		stepUntil(t, r, func(f Frame) bool { return frameHas(f, "DONE") })
		worst := 0
		for _, c := range w.calls {
			if c.kind == "draw" {
				worst = max(worst, int(c.instructions))
			}
		}
		t.Logf("%dx%d: worst draw %d instructions", size[0], size[1], worst)
		if worst > 8800 {
			t.Errorf("%dx%d: a draw ran %d instructions, over 8800", size[0], size[1], worst)
		}
	}
}
