package catalog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestScannerListsAFolderAsTheRootDoes(t *testing.T) {
	dir := t.TempDir()
	for i := range scannerListingChunk + 40 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("Game %04d.nes", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "Folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("Folder", filepath.Join(dir, "Link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	want, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	got, err := newScannerTraversalFS(t.Context(), root).ReadDir(".")
	if err != nil || len(got) != len(want) {
		t.Fatalf("listed %d entries, want %d (%v)", len(got), len(want), err)
	}
	for i := range want {
		info, err := got[i].Info()
		if got[i].Name() != want[i].Name() || got[i].Type() != want[i].Type() || err != nil || info.Mode().Type() != want[i].Type() {
			t.Fatalf("entry %d = %v (%v), want %v", i, got[i], err, want[i])
		}
	}

	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := newScannerTraversalFS(stopped, root).ReadDir("."); !errors.Is(err, context.Canceled) {
		t.Fatalf("listing for a stopped scan = %v", err)
	}
}
