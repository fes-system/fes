package fogcast

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The menu learns what each system's BIOS folders hold, by file size, so a
// firmware file the host would take at launch is not asked for again.
func TestSystemBIOSFileSizesListsEachSystemsBIOSFiles(t *testing.T) {
	s, _ := catalogServiceFixture(t)
	c64, st := catalog.Root{ID: "c64", System: "c64", Path: t.TempDir()}, catalog.Root{ID: "st", System: "atari-st", Path: t.TempDir()}
	write := func(root catalog.Root, name string, size int) {
		dir := filepath.Join(root.Path, catalog.BIOSFolder)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(c64, "kernal.bin", 20480)
	write(c64, "extra.bin", 512)
	write(c64, ".hidden", 9)
	if err := os.WriteFile(filepath.Join(st.Path, "game.st"), make([]byte, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	s.roots = []catalog.Root{c64, st}
	got := s.SystemBIOSFileSizes()
	if !slices.Equal(got[protocol.System("c64")], []int64{512, 20480}) || len(got[protocol.System("atari-st")]) != 0 {
		t.Fatalf("BIOS sizes = %v", got)
	}
}
