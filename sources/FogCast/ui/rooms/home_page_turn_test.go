package rooms

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func pageTurnHome(t *testing.T, svc Services) *Instance {
	t.Helper()
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 90") && r.Destination().Kind != "" })
	stepHomeRetryFor(t, r, 5)
	return r
}

// A page turn moves the tiles and the cursor in the same frame, also while
// the host answers nothing: the pages ahead are read before they are wanted.
// Seen on a DE25 with a large library: the cursor wrapped to the other side
// at once, and the old tiles stayed under it for a second.
func TestHomePageTurnShowsTheNewTilesAtOnce(t *testing.T) {
	svc := &slowWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 90)...)
	r := pageTurnHome(t, svc)
	svc.holdAfter(0)
	defer svc.release()

	r.Hover("cover:5")
	if got := r.Destination().Label; got != "c14" {
		t.Fatalf("selected %q, want c14", got)
	}
	r.Input("right")
	if got := r.Destination().Label; got != "c20" {
		t.Fatalf("the turned page selects %q, want c20", got)
	}
	stepHomeRetryFor(t, r, 1)
	if f := r.Frame(); !frameHas(f, "11-20 of 90") || !frameHas(f, "C20") || frameHas(f, "C14") {
		t.Fatalf("the tiles did not turn with the cursor: %q", frameText(f))
	}
	r.Input("left")
	stepHomeRetryFor(t, r, 1)
	if f := r.Frame(); r.Destination().Label != "c14" || !frameHas(f, "1-10 of 90") || frameHas(f, "C20") {
		t.Fatalf("turning back shows %q with %q selected", frameText(f), r.Destination().Label)
	}
}

// Down at the bottom row turns to the next page and Up at the top row back,
// in the same column. Up on the first page still leaves the shelf.
func TestHomeUpAndDownTurnThePage(t *testing.T) {
	svc := &slowWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 90)...)
	r := pageTurnHome(t, svc)
	r.Hover("cover:3")
	for _, step := range []struct{ cmd, game, shown string }{
		{"down", "c17", "1-10 of 90"},
		{"down", "c22", "11-20 of 90"},
		{"up", "c17", "1-10 of 90"},
		{"up", "c12", "1-10 of 90"},
	} {
		r.Input(step.cmd)
		stepHomeRetryFor(t, r, 1)
		if got := r.Destination().Label; got != step.game || !frameHas(r.Frame(), step.shown) {
			t.Fatalf("%s selects %q, want %q on %s:\n%s", step.cmd, got, step.game, step.shown, frameText(r.Frame()))
		}
	}
	// The last page is the end.
	r.Hover("cover:4")
	for i := 0; i < 20; i++ {
		r.Input("down")
		stepHomeRetryFor(t, r, 3)
	}
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "81-90 of 90") && r.Destination().Label == "c98" })
}

// A page whose games have not arrived shows blank tiles, never the page
// before, and nothing on it can be started. Its games fill in when they come.
func TestHomePageNotReadYetShowsBlankTiles(t *testing.T) {
	svc := &slowWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 90)...)
	r := pageTurnHome(t, svc)
	svc.holdAfter(0)

	r.Hover("cover:5")
	for i := 0; i < 26; i++ { // six pages on, past the 60 games read
		r.Input("right")
		stepHomeRetryFor(t, r, 1)
	}
	f := r.Frame()
	if !frameHas(f, "of 90") || !frameHas(f, "61-70") {
		t.Fatalf("a held direction stopped turning pages: %q", frameText(f))
	}
	for _, line := range strings.Split(frameText(f), "\n") {
		if len(line) == 3 && line[0] == 'C' {
			t.Fatalf("game %q is shown on a page not read yet", line)
		}
	}
	if d := r.Destination(); d.Kind != KindUnresolved || d.GameID != "" {
		t.Fatalf("a tile not read yet can be started: %+v", d)
	}
	svc.release()
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "C70") && r.Destination().Label == "c70" })
}

// failingWindowServices fails its window reads while down.
type failingWindowServices struct {
	revisionServices
	down bool
}

func (f *failingWindowServices) setDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

func (f *failingWindowServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return GameWindowPage{}, errors.New("host is busy")
	}
	return f.revisionServices.QueryWindow(ctx, q)
}

// A failed read of the pages ahead is tried again, so blank tiles do not
// stay blank.
func TestHomePageReadIsRetried(t *testing.T) {
	svc := &failingWindowServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 90)...)
	r := pageTurnHome(t, svc)
	svc.setDown(true)
	r.Hover("cover:5")
	for i := 0; i < 26; i++ {
		r.Input("right")
		stepHomeRetryFor(t, r, 1)
	}
	if frameHas(r.Frame(), "C70") {
		t.Fatal("the page was read while the host failed")
	}
	svc.setDown(false)
	stepHomeRetryUntil(t, r, func() bool { return r.Destination().Label == "c70" })
}
