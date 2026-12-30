package fogcast

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBrowseFolderListsFoldersInsideTheGamesPlacesOnly(t *testing.T) {
	base := t.TempDir()
	other := t.TempDir()
	for _, dir := range []string{"NES", "Mega Drive/Sonic", "Mega Drive/bios", "PS3/Set", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"PS3/game.iso", "PS3/Set/two.iso", "NES/a.nes", "NES/b.nes", "Mega Drive/c.md", "loose.zip", "Mega Drive/Sonic/s.md", "Mega Drive/Sonic/s.zip", "Mega Drive/Sonic/s.txt", "Mega Drive/bios/b.md"} {
		if err := os.WriteFile(filepath.Join(base, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(base, "out")); err != nil {
		t.Fatal(err)
	}
	bases := []string{base}
	listing, err := browseFolder(t.Context(), bases, base)
	if err != nil {
		t.Fatal(err)
	}
	// loose.zip is in no system's folder.
	if listing.Files != 1 || listing.Usable != 0 || len(listing.Folders) != 3 {
		t.Fatalf("listing %+v", listing)
	}
	if md := listing.Folders[0]; md.Name != "Mega Drive" || md.Folders != 1 || md.Files != 4 || md.Usable != 3 || md.More {
		t.Fatalf("Mega Drive %+v", md)
	}
	if nes := listing.Folders[1]; nes.Name != "NES" || nes.Files != 2 || nes.Usable != 2 || nes.Path != filepath.Join(base, "NES") {
		t.Fatalf("NES %+v", nes)
	}
	if ps3 := listing.Folders[2]; ps3.NoCore != "PlayStation 3" || ps3.Files != 1 || ps3.Usable != 0 {
		t.Fatalf("PS3 %+v", ps3)
	}
	for _, dir := range []string{other, filepath.Join(base, "out"), filepath.Join(base, "NES", "..", ".."), "relative"} {
		if _, err := browseFolder(t.Context(), bases, dir); !errors.Is(err, ErrBrowseOutside) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if _, err := browseFolder(t.Context(), bases, filepath.Join(base, "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing folder: %v", err)
	}
}

func TestBrowseFolderListsFoldersItRanOutOfTimeToCount(t *testing.T) {
	base := t.TempDir()
	for _, dir := range []string{"NES/Slow", "PSX"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "NES", "a.nes"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stall := make(chan struct{})
	defer close(stall)
	list, budget, deep := browseListFolder, browseCountBudget, browseDeepBudget
	browseListFolder = func(dir string, each func([]fs.DirEntry) bool) error {
		if name := filepath.Base(dir); name == "PSX" || name == "Slow" {
			<-stall // a share folder that doesn't answer
		}
		return list(dir, each)
	}
	browseCountBudget, browseDeepBudget = 400*time.Millisecond, 100*time.Millisecond
	defer func() { browseListFolder, browseCountBudget, browseDeepBudget = list, budget, deep }()
	start := time.Now()
	listing, err := browseFolder(t.Context(), []string{base}, base)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("listing waited %v for a stalled count", took)
	}
	if len(listing.Folders) != 2 {
		t.Fatalf("listing %+v", listing)
	}
	if nes := listing.Folders[0]; nes.Uncounted || nes.Files != 1 || !nes.More {
		t.Fatalf("NES %+v", nes)
	}
	if psx := listing.Folders[1]; !psx.Uncounted || psx.Name != "PSX" {
		t.Fatalf("PSX %+v", psx)
	}
}
