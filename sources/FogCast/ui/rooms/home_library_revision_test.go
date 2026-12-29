package rooms

import (
	"context"
	"path/filepath"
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
