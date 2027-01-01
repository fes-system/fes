package fogcast

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Games kept a folder deeper (Games/Sony/PlayStation) still lead to the BIOS
// folder beside Games.
func TestABIOSFolderIsFoundAFewFoldersAboveTheGames(t *testing.T) {
	drive := t.TempDir()
	writePSXBIOS(t, filepath.Join(drive, "BIOS", "PSX", "scph5501.bin"), "3.0 11/18/96 A")
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: filepath.Join(drive, "Games", "Sony", "PlayStation")}}}
	if got := s.psxBIOSFile(); got != filepath.Join(drive, "BIOS", "PSX", "scph5501.bin") {
		t.Fatalf("psxBIOSFile = %q", got)
	}
}

// A BIOS folder the player picks is read wherever it is, at once.
func TestAChosenBIOSFolderIsRead(t *testing.T) {
	games, elsewhere := t.TempDir(), t.TempDir()
	bios := filepath.Join(elsewhere, "Firmware")
	writePSXBIOS(t, filepath.Join(bios, "PSX", "scph5501.bin"), "3.0 11/18/96 A")
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: filepath.Join(games, "PlayStation")}},
		gamesPlaces: &gamesPlaces{dir: t.TempDir()}}
	if got := s.psxBIOSFile(); got != "" {
		t.Fatalf("found %q before the folder was chosen", got)
	}
	if err := s.ChooseBIOSFolder(bios); err != nil {
		t.Fatal(err)
	}
	if got := s.psxBIOSFile(); got != filepath.Join(bios, "PSX", "scph5501.bin") {
		t.Fatalf("psxBIOSFile = %q", got)
	}
	list, err := s.ListBIOSFolders(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(list.Folders, BIOSFolder{Path: bios, Chosen: true, State: "read"}) {
		t.Fatalf("folders = %+v", list.Folders)
	}
	if err := s.ForgetBIOSFolder(bios); err != nil {
		t.Fatal(err)
	}
	if got := s.psxBIOSFile(); got != "" {
		t.Fatalf("still found %q after the folder was dropped", got)
	}
	if err := s.ForgetBIOSFolder(bios); err != ErrUnknownBIOSFolder {
		t.Fatalf("forgetting it twice: %v", err)
	}
}

// A folder named BIOS picked as games becomes a BIOS folder; one a player
// set up that way before is read as one too.
func TestABIOSFolderPickedAsGamesIsReadAsABIOSFolder(t *testing.T) {
	drive := t.TempDir()
	bios := filepath.Join(drive, "BIOS")
	writePSXBIOS(t, filepath.Join(bios, "PSX", "scph5501.bin"), "3.0 11/18/96 A")
	places := &gamesPlaces{dir: t.TempDir(), live: map[string]*livePlace{}, listed: map[string]listedPlace{}, again: map[string]bool{}, kick: make(chan struct{}, 1)}
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: filepath.Join(t.TempDir(), "PlayStation")}}, gamesPlaces: places}
	places.service = s
	if err := places.add(bios); err != nil {
		t.Fatal(err)
	}
	if len(places.state.Places) != 0 || !slices.Equal(places.state.BIOS, []string{bios}) {
		t.Fatalf("state = %+v", places.state)
	}
	if got := s.psxBIOSFile(); got != filepath.Join(bios, "PSX", "scph5501.bin") {
		t.Fatalf("psxBIOSFile = %q", got)
	}

}

// A BIOS folder a player picked as games before such a pick counted as a
// BIOS folder: FES makes it one, and drops the games folders it added from
// it (a Kickstart folder listed as Amiga games).
func TestABIOSPlaceFromBeforeBecomesABIOSFolder(t *testing.T) {
	f := newPlacesFixture(t, "Games/NES/Mario.nes", "BIOS/NES/Tetris.nes")
	f.add(filepath.Join(f.drive, "Games"))
	bios := filepath.Join(f.drive, "BIOS")
	f.want([]string{"Games/NES=nes"}, []string{"nes:Mario"})
	p := f.gamesPlaces
	// The state a player had then: the place, and the games folder FES added
	// from it.
	err := f.changeLibraryRoots(context.Background(), func(roots []catalog.Root) ([]catalog.Root, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		roots = assignLibraryRootIDs(append(slices.Clone(roots), catalog.Root{System: "nes", Path: filepath.Join(bios, "NES")}))
		p.state.Automatic[roots[len(roots)-1].ID] = placedFolder{System: "nes", Path: filepath.Join(bios, "NES")}
		p.state.Places = append(p.state.Places, bios)
		return roots, p.saveLocked()
	})
	if err != nil {
		t.Fatal(err)
	}
	// What FES does when it starts.
	p.moveBIOSPlaces(context.Background())
	f.want([]string{"Games/NES=nes"}, []string{"nes:Mario"})
	p.mu.Lock()
	state := p.state
	p.mu.Unlock()
	if slices.Contains(state.Places, bios) || !slices.Equal(state.BIOS, []string{bios}) {
		t.Fatalf("state = %+v", state)
	}
}

// The BIOS screen asks only for this list, so an old listing of the shares
// is read again from here, or a BIOS folder made on a share later never shows.
func TestTheBIOSListReadsOldShareListingsAgain(t *testing.T) {
	s := &Service{roots: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: catalog.NetworkShareMountDir + "/list-again-test/Games/PlayStation"}},
		gamesPlaces: &gamesPlaces{dir: t.TempDir()}}
	_, far := s.biosPlaces()
	if far.empty() {
		t.Fatal("no places on the share")
	}
	old := time.Now().Add(-2 * sharedBIOSMaxAge)
	c := &s.shareBIOSFolders
	c.key, c.at = far.key(), old
	if _, err := s.ListBIOSFolders(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		at := c.at
		c.mu.Unlock()
		if at.After(old) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the old listing was not read again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
