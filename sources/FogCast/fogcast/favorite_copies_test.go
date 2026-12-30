package fogcast

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

type favoriteCopiesFixture struct {
	*Service
	store  *catalog.Store
	copies *favoriteCopies
	share  catalog.Root
	free   int64
	ids    map[string]string // by relative path
}

// favoriteCopiesFixtureFor scans a PlayStation folder, which stands in for a
// network share, with one disc of two files and one plain image.
func favoriteCopiesFixtureFor(t *testing.T) *favoriteCopiesFixture {
	t.Helper()
	s, _ := catalogServiceFixture(t)
	users, err := libraryuser.Open(filepath.Join(t.TempDir(), "user.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { users.Close() })
	s.users = users
	f := &favoriteCopiesFixture{Service: s, store: s.catalog.(*catalog.Store), free: 1 << 40, ids: map[string]string{},
		share: catalog.Root{ID: "psx-nas", System: protocol.PsxPlatform, Path: t.TempDir()}}
	writeSized(t, filepath.Join(f.share.Path, "Racer (USA)", "Racer.bin"), 20*2352)
	if err := os.WriteFile(filepath.Join(f.share.Path, "Racer (USA)", "Racer.cue"), []byte("FILE \"Racer.bin\" BINARY\n  TRACK 01 MODE2/2352\n    INDEX 01 00:00:00\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSized(t, filepath.Join(f.share.Path, "Other.chd"), 5000)
	s.roots, s.rootsByID = []catalog.Root{f.share}, map[string]catalog.Root{f.share.ID: f.share}
	f.scan(t)
	f.copies = newFavoriteCopies(s, f.store, filepath.Join(t.TempDir(), ".favorites"))
	f.copies.onShare = func(path string) bool { return path == f.share.Path }
	f.copies.space = func(string) (int64, int64) { return f.free, 1 << 41 }
	s.favoriteCopies = f.copies
	return f
}

func (f *favoriteCopiesFixture) scan(t *testing.T) {
	t.Helper()
	scanner := &catalog.Scanner{Store: f.store, Platforms: catalog.DefaultPlatforms()}
	if _, err := scanner.Scan(t.Context(), []catalog.Root{f.share}); err != nil {
		t.Fatal(err)
	}
	games, err := f.store.Games(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, game := range games {
		if game.LibraryID == f.share.ID {
			f.ids[game.RelativePath] = game.ID
		}
	}
}

func (f *favoriteCopiesFixture) favorite(t *testing.T, id string, on bool) {
	t.Helper()
	if err := f.SetFavorite(t.Context(), id, on); err != nil {
		t.Fatal(err)
	}
	f.copies.sync(t.Context())
}

func (f *favoriteCopiesFixture) source(t *testing.T, id string) string {
	t.Helper()
	game, err := f.store.Game(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	root, _, ok := f.gameSource(game)
	if !ok {
		t.Fatal("game has no source")
	}
	return root.Path
}

func TestAFavoriteOnAShareStartsFromTheCard(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	disc := f.ids["Racer (USA)/Racer.cue"]
	f.favorite(t, disc, true)

	dir := f.copies.gameDir(disc)
	for _, name := range []string{"Racer.cue", "Racer.bin"} {
		want, _ := os.Stat(filepath.Join(f.share.Path, "Racer (USA)", name))
		got, err := os.Stat(filepath.Join(dir, "Racer (USA)", name))
		if err != nil || got.Size() != want.Size() || !got.ModTime().Equal(want.ModTime()) {
			t.Fatalf("%s: %v, %v", name, got, err)
		}
	}
	if got := f.source(t, disc); got != dir {
		t.Fatalf("source = %q, want %q", got, dir)
	}
	if got := f.FavoriteCopy(t.Context(), disc); got.State != FavoriteCopyReady {
		t.Fatalf("state = %+v", got)
	}

	// With the share off the favourite can still start, and nothing else can.
	if _, err := f.store.MarkRootOffline(t.Context(), f.share, "off"); err != nil {
		t.Fatal(err)
	}
	page, err := f.store.QueryGames(t.Context(), catalog.Query{Grouped: true, Availability: catalog.AvailabilityReady, Platforms: []protocol.System{protocol.PsxPlatform}, Limit: 10})
	if err != nil || len(page.Games) != 1 || page.Games[0].ID != disc || !page.Games[0].RootOnline {
		t.Fatalf("ready with the share off = %+v, %v", page.Games, err)
	}
	f.copies.sync(t.Context())
	if got := f.source(t, disc); got != dir {
		t.Fatalf("source with the share off = %q", got)
	}

	// No favourite any more: the copy goes, the share's files stay.
	f.scan(t)
	f.favorite(t, disc, false)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("copy still there: %v", err)
	}
	if got := f.source(t, disc); got != f.share.Path {
		t.Fatalf("source = %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.share.Path, "Racer (USA)", "Racer.bin")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.FavoriteCopies(t.Context()); err != nil || got.Games != 0 || !got.Enabled {
		t.Fatalf("copies = %+v, %v", got, err)
	}
}

func TestAChangedFavoriteIsCopiedAgain(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	game := f.ids["Other.chd"]
	f.favorite(t, game, true)
	writeSized(t, filepath.Join(f.share.Path, "Other.chd"), 6000)
	f.scan(t)
	if copies, err := f.store.LocalCopies(t.Context()); err != nil || len(copies) != 1 || copies[0].Current {
		t.Fatalf("copy of the old file = %+v, %v", copies, err)
	}
	if got := f.source(t, game); got != f.share.Path {
		t.Fatalf("source of a changed file = %q", got)
	}
	f.copies.sync(t.Context())
	if info, err := os.Stat(filepath.Join(f.copies.gameDir(game), "Other.chd")); err != nil || info.Size() != 6000 {
		t.Fatalf("copy = %v, %v", info, err)
	}
	if got, err := f.FavoriteCopies(t.Context()); err != nil || got.Games != 1 || got.Bytes != 6000 {
		t.Fatalf("copies = %+v, %v", got, err)
	}
}

func TestAFavoriteWithoutRoomSaysSo(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	game := f.ids["Other.chd"]
	f.free = favoriteCopiesReserve + 4999
	f.favorite(t, game, true)
	if got := f.FavoriteCopy(t.Context(), game); got.State != FavoriteCopyNoSpace {
		t.Fatalf("state = %+v", got)
	}
	if entries, _ := os.ReadDir(f.copies.dir); len(entries) != 0 {
		t.Fatalf("left behind %v", entries)
	}
	f.free++
	f.copies.sync(t.Context())
	if got := f.FavoriteCopy(t.Context(), game); got.State != FavoriteCopyReady {
		t.Fatalf("state with room = %+v", got)
	}
}

func TestFavoriteCopiesTurnedOff(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	kept, later := f.ids["Other.chd"], f.ids["Racer (USA)/Racer.cue"]
	f.favorite(t, kept, true)
	if got, err := f.SetFavoriteCopies(t.Context(), false); err != nil || got.Enabled {
		t.Fatalf("off = %+v, %v", got, err)
	}
	f.favorite(t, later, true)
	if f.source(t, kept) == f.share.Path || f.source(t, later) != f.share.Path {
		t.Fatal("off keeps the copies there are and makes no more")
	}
	if got := f.FavoriteCopy(t.Context(), later); got.State != "" {
		t.Fatalf("state = %+v", got)
	}
	// The choice outlives a restart, and an unfinished copy does not.
	again := newFavoriteCopies(f.Service, f.store, f.copies.dir)
	if !again.off {
		t.Fatal("the setting was not kept")
	}
	leftover := filepath.Join(f.copies.dir, favoriteCopyTemp+later)
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	again.sync(t.Context())
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("unfinished copy still there: %v", err)
	}
	if got := f.source(t, kept); got == f.share.Path {
		t.Fatal("a kept copy was lost")
	}
}

func TestFavoriteCopiesStopWithTheHost(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.copies.stop = cancel
	go f.copies.run(ctx)
	f.StopReading()
	<-f.copies.done
}

// A track replaced without a change to the sheet makes the copy stale too.
func TestAChangedTrackIsCopiedAgain(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	disc := f.ids["Racer (USA)/Racer.cue"]
	f.favorite(t, disc, true)
	track := filepath.Join(f.share.Path, "Racer (USA)", "Racer.bin")
	if err := os.WriteFile(track, bytes.Repeat([]byte{7}, 20*2352), 0o644); err != nil {
		t.Fatal(err)
	}
	f.copies.sync(t.Context())
	got, err := os.ReadFile(filepath.Join(f.source(t, disc), "Racer (USA)", "Racer.bin"))
	if err != nil || got[0] != 7 || f.source(t, disc) == f.share.Path {
		t.Fatalf("track copied again: %v, from %s", err, f.source(t, disc))
	}
	// With copying off a stale copy is not used, and not replaced.
	if _, err := f.SetFavoriteCopies(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(track, bytes.Repeat([]byte{8}, 20*2352), 0o644); err != nil {
		t.Fatal(err)
	}
	f.copies.sync(t.Context())
	if got := f.source(t, disc); got != f.share.Path {
		t.Fatalf("stale copy still used: %s", got)
	}
}

// A scan that finds a new file of the same size counts at once, before the
// copies are looked at.
func TestAScanEndsTheUseOfAnOldCopy(t *testing.T) {
	f := favoriteCopiesFixtureFor(t)
	game := f.ids["Other.chd"]
	f.favorite(t, game, true)
	if err := os.WriteFile(filepath.Join(f.share.Path, "Other.chd"), bytes.Repeat([]byte{7}, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	f.scan(t)
	if got := f.source(t, game); got != f.share.Path {
		t.Fatalf("source = %q", got)
	}
}
