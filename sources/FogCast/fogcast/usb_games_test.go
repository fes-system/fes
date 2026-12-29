package fogcast

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBrowseFolderListsFoldersInsideTheGamesPlacesOnly(t *testing.T) {
	base := t.TempDir()
	other := t.TempDir()
	for _, dir := range []string{"NES", "Mega Drive/Sonic", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"NES/a.nes", "NES/b.nes", "Mega Drive/c.md", "loose.zip"} {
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
	if listing.Files != 1 || listing.Usable != 0 || len(listing.Folders) != 2 {
		t.Fatalf("listing %+v", listing)
	}
	if md := listing.Folders[0]; md.Name != "Mega Drive" || md.Folders != 1 || md.Files != 1 || md.Usable != 1 {
		t.Fatalf("Mega Drive %+v", md)
	}
	if nes := listing.Folders[1]; nes.Name != "NES" || nes.Files != 2 || nes.Usable != 2 || nes.Path != filepath.Join(base, "NES") {
		t.Fatalf("NES %+v", nes)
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
	for _, dir := range []string{"NES", "PSX"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "NES", "a.nes"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stall := make(chan struct{})
	defer close(stall)
	browseCount = func(dir string, canUse func(string) bool) (int, int, int) {
		if filepath.Base(dir) == "PSX" {
			<-stall // a share folder that doesn't answer
		}
		return countFolder(dir, canUse)
	}
	budget := browseCountBudget
	browseCountBudget = 200 * time.Millisecond
	defer func() { browseCount, browseCountBudget = countFolder, budget }()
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
	if nes := listing.Folders[0]; nes.Uncounted || nes.Files != 1 {
		t.Fatalf("NES %+v", nes)
	}
	if psx := listing.Folders[1]; !psx.Uncounted || psx.Name != "PSX" {
		t.Fatalf("PSX %+v", psx)
	}
}
