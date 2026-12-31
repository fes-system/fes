package catalog

import (
	"path/filepath"
	"slices"
	"testing"
)

// A games folder inside another one's is read for its own system alone, and
// hidden folders are read for none.
func TestScannerLeavesOtherGamesFoldersOut(t *testing.T) {
	outer := Root{ID: "gb", System: "gb", Path: t.TempDir()}
	inner := Root{ID: "disks", System: "gb", Path: filepath.Join(outer.Path, "more", "Disks")}
	for _, file := range []string{"a.gb", "more/b.gb", "more/Disks/c.gb", ".trash/d.gb", "more/.hidden/e.gb", "BIOS/f.gb"} {
		mustWriteScannerFile(t, filepath.Join(outer.Path, file), []byte("x"))
	}
	store := openScannerStore(t)
	scanner := Scanner{Store: store, Configured: func() []Root { return []Root{outer, inner} }}
	if _, err := scanner.Scan(t.Context(), []Root{outer, inner}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, game := range scannerGames(t, store) {
		got = append(got, game.LibraryID+" "+game.RelativePath)
	}
	slices.Sort(got)
	if want := []string{"disks c.gb", "gb a.gb", "gb more/b.gb"}; !slices.Equal(got, want) {
		t.Fatalf("games %v, want %v", got, want)
	}
}
