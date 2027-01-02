package fogcast

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

type placesFixture struct {
	t     *testing.T
	paths Paths
	drive string
	*Service
}

// newPlacesFixture opens a host with no games folders beside a drive that
// holds files.
func newPlacesFixture(t *testing.T, files ...string) *placesFixture {
	t.Helper()
	dir := t.TempDir()
	f := &placesFixture{t: t, drive: filepath.Join(t.TempDir(), "drive"),
		paths: Paths{Config: filepath.Join(dir, "config.toml"), Index: filepath.Join(dir, "state", "library.sqlite3"), Staging: filepath.Join(dir, "staging")}}
	if err := os.WriteFile(f.paths.Config, []byte("base_url=\"http://fogcast.invalid\"\ntoken=\"synthetic-token\"\nrequest_timeout_seconds=1\nupload_timeout_seconds=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.write(files...)
	f.open()
	t.Cleanup(func() { _ = f.Service.Close() })
	return f
}

func (f *placesFixture) open() {
	f.t.Helper()
	service, err := Open(context.Background(), f.paths, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.Service = service
	service.StartGamesPlaces(context.Background())
}

func (f *placesFixture) write(files ...string) {
	f.t.Helper()
	for _, file := range files {
		path := filepath.Join(f.drive, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("game "+file), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *placesFixture) add(path string) {
	f.t.Helper()
	if _, err := f.AddGamesPlace(path); err != nil {
		f.t.Fatal(err)
	}
}

// folders are the library's games folders, as "path=system" on the drive.
func (f *placesFixture) folders() []string {
	out := []string{}
	for _, root := range f.LibrarySettings().Libraries {
		rel, _ := filepath.Rel(f.drive, root.Path)
		out = append(out, rel+"="+string(root.System))
	}
	slices.Sort(out)
	return out
}

func (f *placesFixture) games() []string {
	f.t.Helper()
	games, err := f.Games(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	out := []string{}
	for _, game := range games {
		if game.LibraryID != catalog.BuiltinLibraryID && game.State == catalog.SourceStateAvailable {
			out = append(out, string(game.System)+":"+game.Title)
		}
	}
	slices.Sort(out)
	return out
}

func (f *placesFixture) settled() bool {
	list, err := f.ListGamesPlaces()
	if err != nil {
		f.t.Fatal(err)
	}
	return !f.LibraryScanStatus().Running && !slices.ContainsFunc(list.Places, func(p GamesPlace) bool { return p.State == "waiting" || p.State == "listing" })
}

func (f *placesFixture) want(folders, games []string) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if f.settled() && slices.Equal(f.folders(), folders) && slices.Equal(f.games(), games) {
			return
		}
		if time.Now().After(deadline) {
			list, _ := f.ListGamesPlaces()
			f.t.Fatalf("folders %q, want %q\ngames %q, want %q\nplaces %+v", f.folders(), folders, f.games(), games, list)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *placesFixture) rescan() {
	f.t.Helper()
	if _, err := f.StartLibraryScan(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

// A place is given once. Its systems come and go with its folders, and a
// folder that stays keeps its games.
func TestGamesPlaceKeepsTheLibraryInStep(t *testing.T) {
	f := newPlacesFixture(t, "Games/NES/Mario.nes", "Games/Old/SNES/Zelda.sfc", "Games/Notes/a.txt", "Games/PS3/a.iso", "Games/PC Engine CD/a.7z")
	f.add(f.drive)
	f.want([]string{"Games/NES=nes", "Games/Old/SNES=snes"}, []string{"nes:Mario", "snes:Zelda"})
	list, _ := f.ListGamesPlaces()
	place := list.Places[0]
	if len(list.Places) != 1 || place.State != "ready" || place.Files != 4 || place.ListedAt == nil || place.Systems[0].RootID == "" {
		t.Fatalf("places = %+v", list)
	}
	if len(place.NoCore) != 1 || place.NoCore[0].Name != "PlayStation 3" || len(place.Left) != 1 || place.Left[0].System != "pcecd" {
		t.Fatalf("left %+v, no core %+v", place.Left, place.NoCore)
	}
	mario := f.LibrarySettings().Libraries[0]

	f.write("Games/Game Boy/Tetris.gb")
	if err := os.RemoveAll(filepath.Join(f.drive, "Games/Old")); err != nil {
		t.Fatal(err)
	}
	f.rescan()
	f.want([]string{"Games/Game Boy=gb", "Games/NES=nes"}, []string{"gb:Tetris", "nes:Mario"})
	if !slices.Contains(f.LibrarySettings().Libraries, mario) {
		t.Fatalf("the NES folder changed: %+v", f.LibrarySettings().Libraries)
	}

	// All of it is there after a restart, and nothing goes while the drive
	// is away or empty.
	if err := f.Service.Close(); err != nil {
		t.Fatal(err)
	}
	away := f.drive + "-away"
	if err := os.Rename(f.drive, away); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.want([]string{"Games/Game Boy=gb", "Games/NES=nes"}, []string{"gb:Tetris", "nes:Mario"})
	if list, _ := f.ListGamesPlaces(); list.Places[0].State != "offline" || len(list.Places[0].Systems) != 2 {
		t.Fatalf("places = %+v", list)
	}
	if err := os.Mkdir(f.drive, 0o755); err != nil {
		t.Fatal(err)
	}
	f.rescan()
	f.wantState("offline")
	if got := f.folders(); len(got) != 2 {
		t.Fatalf("an empty drive left %v", got)
	}

	if err := f.RemoveGamesPlace(t.Context(), f.drive); err != nil {
		t.Fatal(err)
	}
	f.want([]string{}, []string{})
}

func (f *placesFixture) wantState(state string) {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		list, _ := f.ListGamesPlaces()
		if f.settled() && list.Places[0].State == state {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("places = %+v, want %s", list, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// What the player chose stays: their own folder, and what they took out.
func TestGamesPlaceLeavesThePlayersChoicesAlone(t *testing.T) {
	f := newPlacesFixture(t, "NES/Mario.nes", "SNES/Zelda.sfc", "Stuff/Sonic.md", "Genesis/Streets.md")
	mine := catalog.Root{ID: "mine", System: "megadrive", Path: filepath.Join(f.drive, "Genesis")}
	if err := f.SetLibrarySettings(t.Context(), LibraryConfig{Libraries: []catalog.Root{mine}, AttractIdleSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	f.add(f.drive)
	all := []string{"Genesis=megadrive", "NES=nes", "SNES=snes", "Stuff=megadrive"}
	f.want(all, []string{"megadrive:Sonic", "megadrive:Streets", "nes:Mario", "snes:Zelda"})
	if !slices.Contains(f.LibrarySettings().Libraries, mine) {
		t.Fatalf("the player's folder changed: %+v", f.LibrarySettings().Libraries)
	}

	without := slices.DeleteFunc(f.LibrarySettings().Libraries, func(root catalog.Root) bool { return root.System == "snes" })
	if err := f.PatchLibrarySettings(t.Context(), LibraryConfigPatch{Libraries: &without}); err != nil {
		t.Fatal(err)
	}
	f.rescan()
	kept := []string{"megadrive:Sonic", "megadrive:Streets", "nes:Mario"}
	f.want([]string{"Genesis=megadrive", "NES=nes", "Stuff=megadrive"}, kept)
	list, _ := f.ListGamesPlaces()
	if at := slices.IndexFunc(list.Places[0].Systems, func(m GamesPlaceMatched) bool { return m.System == "snes" }); at < 0 || list.Places[0].Systems[at].RootID != "" {
		t.Fatalf("places = %+v", list)
	}

	// Their own folder stays without its place, and picking the drive again
	// brings the other one back.
	if err := f.RemoveGamesPlace(t.Context(), f.drive); err != nil {
		t.Fatal(err)
	}
	f.want([]string{"Genesis=megadrive"}, []string{"megadrive:Streets"})
	f.add(f.drive)
	f.want(all, []string{"megadrive:Sonic", "megadrive:Streets", "nes:Mario", "snes:Zelda"})
}

// For a system the player picks folders for, FES adds none; for the others it
// goes on, and handing the system back finds its folders again.
func TestGamesPlaceAddsNoFoldersForAChosenSystem(t *testing.T) {
	f := newPlacesFixture(t, "NES/Mario.nes", "SNES/Zelda.sfc")
	if err := f.SetGamesFoldersAutomatic(t.Context(), "nope", false); !errors.Is(err, ErrGamesSystem) {
		t.Fatalf("an unknown system: %v", err)
	}
	f.add(f.drive)
	f.want([]string{"NES=nes", "SNES=snes"}, []string{"nes:Mario", "snes:Zelda"})
	if err := f.SetGamesFoldersAutomatic(t.Context(), "nes", false); err != nil {
		t.Fatal(err)
	}
	f.write("Famicom/Kirby.nes", "Genesis/Sonic.md")
	f.rescan()
	f.want([]string{"Genesis=megadrive", "NES=nes", "SNES=snes"}, []string{"megadrive:Sonic", "nes:Mario", "snes:Zelda"})
	if list, _ := f.ListGamesPlaces(); !slices.Equal(list.Chosen, []protocol.System{"nes"}) {
		t.Fatalf("chosen = %v", list.Chosen)
	}

	// The folder is the player's now, so it stays when its place goes.
	without := slices.DeleteFunc(f.LibrarySettings().Libraries, func(root catalog.Root) bool { return root.System != "megadrive" })
	if err := f.PatchLibrarySettings(t.Context(), LibraryConfigPatch{Libraries: &without}); err != nil {
		t.Fatal(err)
	}
	f.want([]string{"Genesis=megadrive"}, []string{"megadrive:Sonic"})
	if err := f.SetGamesFoldersAutomatic(t.Context(), "nes", true); err != nil {
		t.Fatal(err)
	}
	f.want([]string{"Famicom=nes", "Genesis=megadrive", "NES=nes"}, []string{"megadrive:Sonic", "nes:Kirby", "nes:Mario"})
}

// A folder FES can't sort is no longer listed once the player ignores it or
// gives it a system, and scanning its place finds what is new.
func TestGamesPlaceFoldersThePlayerSorts(t *testing.T) {
	f := newPlacesFixture(t, "NES/Mario.nes", "Mixed/a.7z", "Other/b.7z")
	left := func() []string {
		list, _ := f.ListGamesPlaces()
		out := []string{}
		for _, folder := range list.Places[0].Left {
			out = append(out, folder.Path)
		}
		slices.Sort(out)
		return out
	}
	f.add(f.drive)
	f.want([]string{"NES=nes"}, []string{"nes:Mario"})
	if got := left(); !slices.Equal(got, []string{"Mixed", "Other"}) {
		t.Fatalf("not sorted: %v", got)
	}
	if err := f.IgnoreGamesFolder(filepath.Join(f.drive, "Mixed")); err != nil {
		t.Fatal(err)
	}
	if err := f.IgnoreGamesFolder(filepath.Dir(f.drive)); !errors.Is(err, ErrGamesPlace) {
		t.Fatalf("ignoring a folder outside: %v", err)
	}
	roots := append(f.LibrarySettings().Libraries, catalog.Root{System: "snes", Path: filepath.Join(f.drive, "Other")})
	if err := f.PatchLibrarySettings(t.Context(), LibraryConfigPatch{Libraries: &roots}); err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) != 0 {
		t.Fatalf("not sorted: %v", got)
	}

	f.write("NES/Kirby.nes", "Genesis/Sonic.md")
	if err := f.ScanGamesPlace(t.Context(), "/elsewhere"); !errors.Is(err, ErrUnknownGamesPlace) {
		t.Fatalf("scanning another folder: %v", err)
	}
	if err := f.ScanGamesPlace(t.Context(), f.drive); err != nil {
		t.Fatal(err)
	}
	f.want([]string{"Genesis=megadrive", "NES=nes", "Other=snes"}, []string{"megadrive:Sonic", "nes:Kirby", "nes:Mario"})
}

func TestGamesPlacesOfferTheFolderAroundThePlayersOwn(t *testing.T) {
	f := newPlacesFixture(t, "Games/NES/Mario.nes", "Games/SNES/Zelda.sfc", "Other/Genesis/a.md")
	var roots []catalog.Root
	for system, dir := range map[protocol.System]string{"nes": "Games/NES", "snes": "Games/SNES", "megadrive": "Other/Genesis"} {
		roots = append(roots, catalog.Root{ID: string(system), System: system, Path: filepath.Join(f.drive, dir)})
	}
	if err := f.SetLibrarySettings(t.Context(), LibraryConfig{Libraries: roots, AttractIdleSeconds: 60}); err != nil {
		t.Fatal(err)
	}
	list, _ := f.ListGamesPlaces()
	if want := []string{filepath.Join(f.drive, "Games")}; !slices.Equal(list.Offers, want) {
		t.Fatalf("offers %v, want %v", list.Offers, want)
	}
	f.add(list.Offers[0])
	f.want([]string{"Games/NES=nes", "Games/SNES=snes", "Other/Genesis=megadrive"}, []string{"megadrive:a", "nes:Mario", "snes:Zelda"})
	if list, _ = f.ListGamesPlaces(); len(list.Offers) != 0 {
		t.Fatalf("offers %v", list.Offers)
	}
}

// An FES set up before there were places kept the folders its setup sorted:
// the first start makes a place of the folder they sit in, so games for a
// core installed later are there too. It does so once.
func TestGamesPlacesAdoptTheFolderAroundTheFirstSetupsOwn(t *testing.T) {
	f := newPlacesFixture(t, "Games/NES/Quest.nes", "Games/SNES/Star.sfc", "Games/Amiga/Turrican.adf")
	own := []catalog.Root{{System: "nes", Path: filepath.Join(f.drive, "Games/NES")}, {System: "snes", Path: filepath.Join(f.drive, "Games/SNES")}}
	if err := f.PatchLibrarySettings(t.Context(), LibraryConfigPatch{Libraries: &own}); err != nil {
		t.Fatal(err)
	}
	restart := func(fixed string) {
		t.Helper()
		if err := f.Service.Close(); err != nil {
			t.Fatal(err)
		}
		service, err := Open(context.Background(), f.paths, nil)
		if err != nil {
			t.Fatal(err)
		}
		if service.gamesPlaces, err = readGamesPlaces(service, service.gamesPlaces.dir, fixed); err != nil {
			t.Fatal(err)
		}
		f.Service = service
		service.StartGamesPlaces(context.Background())
	}
	// FES may have run with places before it did this: the file is there then.
	f.gamesPlaces.mu.Lock()
	err := f.gamesPlaces.saveLocked()
	f.gamesPlaces.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	card := t.TempDir()
	restart(card)
	f.want([]string{"Games/Amiga=amiga", "Games/NES=nes", "Games/SNES=snes"}, []string{"amiga:Turrican", "nes:Quest", "snes:Star"})
	if err := f.RemoveGamesPlace(t.Context(), filepath.Join(f.drive, "Games")); err != nil {
		t.Fatal(err)
	}
	restart(card)
	f.want([]string{"Games/NES=nes", "Games/SNES=snes"}, []string{"nes:Quest", "snes:Star"})
}

// An FES that knew .ipf as an Amiga type alone took an Atari ST folder of them
// for an Amiga folder. The folder's name puts that right at the next start,
// but not a folder the player gave to the Amiga.
func TestGamesPlacePutsAFolderRightThatOlderSoftwareTookForAnotherSystem(t *testing.T) {
	f := newPlacesFixture(t, "Atari ST/a.ipf", "ST/Disks/b.ipf", "Amiga/c.ipf", "Arcade/Neo Geo/d.neo", "Arcade/e.zip")
	f.add(f.drive)
	want := []string{"Amiga=amiga", "Arcade/Neo Geo=neogeo", "Arcade=arcade", "Atari ST=atari-st", "ST=atari-st"}
	wait := func(want []string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !f.settled() || !slices.Equal(f.folders(), want); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("folders %v, want %v", f.folders(), want)
			}
		}
	}
	wait(want)
	older := func(automatic bool) {
		t.Helper()
		p := f.gamesPlaces
		p.halt()
		p.wait()
		roots := f.libraryRootsSnapshot()
		for i, root := range roots {
			if root.System != "atari-st" {
				continue
			}
			roots[i].ID, roots[i].System = "", "amiga"
			if filepath.Base(root.Path) == "ST" {
				roots[i].Path = filepath.Join(root.Path, "Disks")
			}
			roots = assignLibraryRootIDs(roots)
			delete(p.state.Automatic, root.ID)
			if automatic {
				p.state.Automatic[roots[i].ID] = placedFolder{"amiga", roots[i].Path}
			}
		}
		if err := f.changeLibraryRoots(t.Context(), func([]catalog.Root) ([]catalog.Root, error) { return roots, p.saveLocked() }); err != nil {
			t.Fatal(err)
		}
		if err := f.Service.Close(); err != nil {
			t.Fatal(err)
		}
		f.open()
	}
	older(true)
	wait(want)
	older(false)
	wait([]string{"Amiga=amiga", "Arcade/Neo Geo=neogeo", "Arcade=arcade", "Atari ST=amiga", "ST/Disks=amiga", "ST=atari-st"})
}

func TestGamesPlacesNeverOfferTheFolderOfAllShares(t *testing.T) {
	p := &gamesPlaces{}
	offers := p.offersLocked([]catalog.Root{
		{System: "nes", Path: catalog.NetworkShareMountDir + "/a"}, {System: "snes", Path: catalog.NetworkShareMountDir + "/b"},
		{System: "nes", Path: catalog.USBGamesMountDir + "/a"}, {System: "snes", Path: catalog.USBGamesMountDir + "/b"},
	})
	if len(offers) != 0 {
		t.Fatalf("offers = %q", offers)
	}
}

func TestGamesPlacesRefuseWhatIsNoFolder(t *testing.T) {
	f := newPlacesFixture(t, "NES/Mario.nes", "NES/A/b.nes")
	for _, bad := range []string{"", "relative", "/", filepath.Join(f.drive, "gone"), filepath.Join(f.drive, "NES", "Mario.nes")} {
		if _, err := f.AddGamesPlace(bad); !errors.Is(err, ErrGamesPlace) {
			t.Errorf("AddGamesPlace(%q) = %v", bad, err)
		}
	}
	if err := f.RemoveGamesPlace(t.Context(), f.drive); !errors.Is(err, ErrUnknownGamesPlace) {
		t.Errorf("RemoveGamesPlace = %v", err)
	}
	// A place around another takes it over, and one inside is part of it.
	f.add(filepath.Join(f.drive, "NES"))
	f.want([]string{"NES=nes"}, []string{"nes:Mario", "nes:b"})
	f.add(f.drive)
	f.add(filepath.Join(f.drive, "NES", "A"))
	f.want([]string{"NES=nes"}, []string{"nes:Mario", "nes:b"})
	if list, _ := f.ListGamesPlaces(); len(list.Places) != 1 || list.Places[0].Path != f.drive {
		t.Fatalf("places = %+v", list)
	}
}

// A folder picked on a share or drive that is gone by then is kept, and
// read once it is back.
func TestGamesPlacesKeepAFolderPickedOnAShareThatIsGone(t *testing.T) {
	retry := placeRetry
	placeRetry = 20 * time.Millisecond
	f := newPlacesFixture(t, "NES/Mario.nes")
	t.Cleanup(func() { _ = f.Service.Close(); placeRetry = retry })
	folder := filepath.Join(f.drive, "Games")
	var mounted atomic.Bool
	f.gamesPlaces.remote = func(path string) (bool, bool) { return insideFolder(f.drive, path), mounted.Load() }

	if _, err := f.AddGamesPlace(filepath.Join(t.TempDir(), "gone")); !errors.Is(err, ErrGamesPlace) {
		t.Errorf("a folder on no share: %v", err)
	}
	mounted.Store(true)
	if _, err := f.AddGamesPlace(folder); !errors.Is(err, ErrGamesPlace) {
		t.Errorf("a folder that is not on the mounted share: %v", err)
	}
	mounted.Store(false)
	f.add(folder)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		list, err := f.ListGamesPlaces()
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Places) == 1 && list.Places[0].Path == folder && list.Places[0].State == "offline" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("places = %+v", list.Places)
		}
	}
	f.write("Games/SNES/Zelda.sfc")
	mounted.Store(true)
	f.want([]string{"Games/SNES=snes"}, []string{"snes:Zelda"})
}

// What a look at a folder on a mounted share answers says if it is gone.
func TestAGamesPlaceIsAwayWhenItsShareCannotBeRead(t *testing.T) {
	for _, test := range []struct {
		remembered, mounted bool
		err                 error
		away                bool
	}{
		{true, true, syscall.EIO, true}, {true, true, syscall.ENOTCONN, true}, {true, false, syscall.ENOENT, true},
		{true, true, syscall.ENOENT, false}, {true, true, syscall.EACCES, false}, {true, true, syscall.ENOTDIR, false},
		{false, false, syscall.EIO, false},
	} {
		p := &gamesPlaces{remote: func(string) (bool, bool) { return test.remembered, test.mounted }}
		if got := p.away("/share/Games", &os.PathError{Op: "stat", Path: "/share/Games", Err: test.err}); got != test.away {
			t.Errorf("%+v: away = %v", test, got)
		}
	}
}

// Folders are added while a big place is still being listed.
func TestGamesPlaceAddsFoldersWhileItIsListed(t *testing.T) {
	old := placeFirstMatch
	placeFirstMatch = 20 * time.Millisecond
	t.Cleanup(func() { placeFirstMatch = old })
	files := []string{"NES/Mario.nes"}
	for i := range 30 {
		files = append(files, fmt.Sprintf("SNES/%s/Zelda%d.sfc", strings.Repeat("d/", 1+i%5), i))
	}
	f := newPlacesFixture(t, files...)
	f.gamesPlaces.quiet = func() bool { return len(f.LibrarySettings().Libraries) == 0 && f.listedFiles() > 0 }
	f.add(f.drive)
	deadline := time.Now().Add(4 * time.Second) // waitQuiet looks every 5 s
	for len(f.folders()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no folder was added before the listing went on")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *placesFixture) listedFiles() int {
	list, _ := f.ListGamesPlaces()
	return list.Places[0].Files
}

// A host that stops while it tries an offline place again stops at once.
func TestGamesPlacesStopWhileAnOfflinePlaceIsDue(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	p := &gamesPlaces{fixed: missing, state: placesState{Adopted: true}, quiet: func() bool { return false }, live: map[string]*livePlace{missing: {state: "offline", due: time.Now()}}, again: map[string]bool{}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() { p.run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still listing the place")
	}
}
