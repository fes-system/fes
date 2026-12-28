package fogcast

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	listing, err := browseFolder(bases, base)
	if err != nil {
		t.Fatal(err)
	}
	if listing.Files != 1 || len(listing.Folders) != 2 {
		t.Fatalf("listing %+v", listing)
	}
	if md := listing.Folders[0]; md.Name != "Mega Drive" || md.Folders != 1 || md.Files != 1 {
		t.Fatalf("Mega Drive %+v", md)
	}
	if nes := listing.Folders[1]; nes.Name != "NES" || nes.Files != 2 || nes.Path != filepath.Join(base, "NES") {
		t.Fatalf("NES %+v", nes)
	}
	for _, dir := range []string{other, filepath.Join(base, "out"), filepath.Join(base, "NES", "..", ".."), "relative"} {
		if _, err := browseFolder(bases, dir); !errors.Is(err, ErrBrowseOutside) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if _, err := browseFolder(bases, filepath.Join(base, "gone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing folder: %v", err)
	}
}
