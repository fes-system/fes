package tenfoot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// A games folder that holds several systems is named for all of them, not
// "Library · zx81" for an Atari ST's picker; one system's folder has its name.
func TestPickerNamesGamesFoldersBySystem(t *testing.T) {
	dir := t.TempDir()
	parent, zx := filepath.Join(dir, "games"), filepath.Join(dir, "zx81")
	for _, p := range []string{parent, zx} {
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rows := firmwarePickerRoots("", []hostclient.LibraryRoot{
		{ID: "zx81-games", System: "zx81", Root: parent},
		{ID: "st-games", System: "atari-st", Root: parent},
		{ID: "zx81-own", System: "zx81", Root: zx},
	})
	names := map[string]string{}
	for _, r := range rows {
		names[r.Path] = r.Name
	}
	if names[parent] != "Library · Games folder" || names[zx] != "Library · Sinclair ZX81" {
		t.Fatalf("picker roots = %+v", rows)
	}
}
