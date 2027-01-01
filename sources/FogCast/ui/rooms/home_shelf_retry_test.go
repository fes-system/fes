package rooms

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// busyLibraryServices answers no library read of Home's lists in time while
// busy, or answers them with err.
type busyLibraryServices struct {
	revisionServices
	err     error
	windows int
	recents int
}

func (f *busyLibraryServices) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *busyLibraryServices) reads() (windows, recents int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.windows, f.recents
}

func (f *busyLibraryServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	f.mu.Lock()
	err := f.err
	// The shelf reads whole blocks; the system tiles ask for one row.
	if q.Limit > 1 {
		f.windows++
	}
	f.mu.Unlock()
	if err != nil {
		return GameWindowPage{}, err
	}
	return f.revisionServices.QueryWindow(ctx, q)
}

func (f *busyLibraryServices) QueryGames(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	if q.Collection == "recents" {
		f.mu.Lock()
		err := f.err
		f.recents++
		f.mu.Unlock()
		if err != nil {
			return nil, false, err
		}
	}
	return f.revisionServices.QueryGames(ctx, q, max)
}

func busyLibraryHome(t *testing.T, svc *busyLibraryServices) *Instance {
	t.Helper()
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

// A host with a very large library can answer the first read too late. Home
// asks again by itself, less and less often, and shows the games once they
// come. Seen on a board with 18,358 games: Home stayed on the error.
func TestHomeShelfIsReadAgainAfterATimeout(t *testing.T) {
	svc := &busyLibraryServices{err: context.DeadlineExceeded}
	svc.setLibrary(1, pageOfGames("c", 10, 3)...)
	r := busyLibraryHome(t, svc)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "Trying again soon") })
	stepHomeRetryFor(t, r, 600) // a simulated minute: 2, 5, 10, 30 s
	windows, recents := svc.reads()
	if windows < 4 || windows > 6 || recents < 4 || recents > 6 {
		t.Fatalf("shelf reads = %d, recents reads = %d in a minute, want about 5 each", windows, recents)
	}
	svc.setErr(nil)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 3") })
	windows, recents = svc.reads()
	stepHomeRetryFor(t, r, 400)
	if w, n := svc.reads(); w != windows || n > recents+1 {
		t.Fatalf("read on after the answer: shelf %d to %d, recents %d to %d", windows, w, recents, n)
	}
}

// A reread that times out leaves the games on the shelf, with the selected
// one still selected, and what changed shows once a later read answers.
func TestHomeKeepsTheShelfWhenARereadTimesOut(t *testing.T) {
	svc := &busyLibraryServices{}
	svc.setLibrary(1, pageOfGames("c", 10, 5)...)
	r := busyLibraryHome(t, svc)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 5") })
	r.Hover("cover:3")
	if got := r.Destination().Label; got != "c12" {
		t.Fatalf("selected %q, want c12", got)
	}
	before, _ := svc.reads()
	svc.setErr(context.DeadlineExceeded)
	svc.setLibrary(2, pageOfGames("c", 10, 6)...)
	stepHomeRetryUntil(t, r, func() bool { n, _ := svc.reads(); return n >= before+2 })
	stepHomeRetryFor(t, r, 5)
	if f := r.Frame(); !frameHas(f, "of 5") || r.Destination().Label != "c12" {
		t.Fatalf("destination %+v, shown %q", r.Destination(), frameText(f))
	}
	svc.setErr(nil)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 6") })
	if got := r.Destination().Label; got != "c12" {
		t.Fatalf("after the reread %q is selected, want c12", got)
	}
}

// An error that asking again can't change is said once and left.
func TestHomeShelfDoesNotRetryAPermanentError(t *testing.T) {
	svc := &busyLibraryServices{err: hostclient.APIStatusError(400, nil)}
	svc.setLibrary(1, pageOfGames("c", 10, 3)...)
	r := busyLibraryHome(t, svc)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "read the library right now") })
	stepHomeRetryFor(t, r, 400)
	if n, _ := svc.reads(); n != 1 || frameHas(r.Frame(), "Trying again") {
		t.Fatalf("shelf reads = %d, shown %q", n, frameText(r.Frame()))
	}
}
