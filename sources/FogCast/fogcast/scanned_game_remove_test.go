package fogcast

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

func scannedGameFixture(t *testing.T, kitHost bool) (*Service, string, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := catalog.Open(filepath.Join(dir, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	users, err := libraryuser.Open(filepath.Join(dir, "user.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = users.Close() })
	games := filepath.Join(dir, "games")
	if err := os.MkdirAll(games, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(games, "Sonic.sms")
	if err := os.WriteFile(file, []byte("sonic"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := catalog.Root{ID: "sms-main", System: "sms", Path: games}
	if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
		t.Fatal(err)
	}
	list, err := store.Games(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("games %+v %v", list, err)
	}
	s := &Service{catalog: store, users: users, plays: map[string]targetPlay{}, kitHost: kitHost,
		roots: []catalog.Root{root}, rootsByID: map[string]catalog.Root{root.ID: root}}
	return s, list[0].ID, file
}

func TestRemoveScannedGameDeletesTheFileAndUserReferences(t *testing.T) {
	ctx := context.Background()
	s, id, file := scannedGameFixture(t, true)
	if err := s.SetFavorite(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	s.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: id}
	var api *protocol.APIError
	revision := s.LibraryScanStatus().LibraryRevision
	if err := s.RemoveScannedGame(ctx, id); !errors.As(err, &api) || api.Code != protocol.CodeBusy {
		t.Fatalf("playing game removal = %v", err)
	}
	if _, err := os.Lstat(file); err != nil {
		t.Fatalf("busy removal deleted the file: %v", err)
	}
	if got := s.LibraryScanStatus().LibraryRevision; got != revision {
		t.Fatalf("a refused removal moved the library revision %d -> %d", revision, got)
	}
	delete(s.plays, "kit")
	if err := s.RemoveScannedGame(ctx, id); err != nil {
		t.Fatal(err)
	}
	// A menu that is open rereads its games.
	if got := s.LibraryScanStatus().LibraryRevision; got == revision {
		t.Fatalf("removal left the library revision at %d", got)
	}
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file survived: %v", err)
	}
	if state, err := s.users.State(ctx, id); err != nil || state.Favorite {
		t.Fatalf("user state %+v %v", state, err)
	}
	if err := s.RemoveScannedGame(ctx, id); err != nil {
		t.Fatalf("second removal = %v", err)
	}
}

// A removal whose user-state commit failed leaves the file and row gone and
// the favourite behind; retrying the same id clears it.
func TestRemoveScannedGameRetryClearsLeftUserReferences(t *testing.T) {
	ctx := context.Background()
	s, id, file := scannedGameFixture(t, true)
	if err := s.SetFavorite(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	root := s.roots[0]
	if err := s.catalog.(scannedGameRemover).RemoveScannedGame(ctx, id, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file survived: %v", err)
	}
	if state, err := s.users.State(ctx, id); err != nil || !state.Favorite {
		t.Fatalf("setup user state %+v %v", state, err)
	}
	if err := s.RemoveScannedGame(ctx, id); err != nil {
		t.Fatalf("retry = %v", err)
	}
	if state, err := s.users.State(ctx, id); err != nil || state.Favorite {
		t.Fatalf("user state after retry %+v %v", state, err)
	}
}

func TestRemoveScannedGameIsKitHostOnly(t *testing.T) {
	s, id, file := scannedGameFixture(t, false)
	var api *protocol.APIError
	if err := s.RemoveScannedGame(context.Background(), id); !errors.As(err, &api) || api.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("desktop host removal = %v", err)
	}
	if _, err := os.Lstat(file); err != nil {
		t.Fatalf("desktop host deleted a file: %v", err)
	}
}
