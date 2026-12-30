package catalog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func foldersTree(t *testing.T) *os.Root {
	t.Helper()
	directory := t.TempDir()
	for i := range 40 {
		folder := filepath.Join(directory, fmt.Sprintf("%c", 'A'+i%4), fmt.Sprintf("Disc %02d", i))
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "game.cue"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func walked(t *testing.T, traversal *scannerTraversalFS) []string {
	t.Helper()
	var paths []string
	err := fs.WalkDir(traversal, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, path)
		if entry.IsDir() {
			return traversal.rememberDirectory(path, entry)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// Folders listed ahead give the walk the same files in the same order,
// several at once, and a second walk lists none again.
func TestFoldersAreListedAhead(t *testing.T) {
	root := foldersTree(t)
	want := walked(t, newScannerTraversalFS(t.Context(), root))

	traversal := newScannerTraversalFS(t.Context(), root)
	var mu sync.Mutex
	listed, running, most := 0, 0, 0
	traversal.ahead = newFoldersAhead(t.Context(), 8, func(name string) ([]fs.DirEntry, fs.FileInfo, error) {
		mu.Lock()
		listed, running = listed+1, running+1
		most = max(most, running)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		defer func() { mu.Lock(); running--; mu.Unlock() }()
		return traversal.list(name)
	}, Scanner{}.foldersLeftOut(Root{}))
	defer traversal.ahead.stop()
	traversal.ahead.walksAgain(true)
	for i := range 2 {
		if got := walked(t, traversal); !slices.Equal(got, want) {
			t.Fatalf("walk %d = %v, want %v", i, got, want)
		}
		traversal.ahead.walksAgain(false)
	}
	mu.Lock()
	defer mu.Unlock()
	if listed != 45 || most < 4 {
		t.Fatalf("%d listings, %d at once; want 45 and several", listed, most)
	}
	if len(traversal.ahead.known) != 0 || traversal.ahead.ready != 0 {
		t.Fatalf("left behind: %d folders, %d ready", len(traversal.ahead.known), traversal.ahead.ready)
	}
}

// A listing that hangs does not hold the walk of a stopped scan.
func TestFoldersAheadStopsWithTheScan(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	answer, asked := make(chan struct{}), make(chan struct{})
	var once sync.Once
	traversal := newScannerTraversalFS(ctx, foldersTree(t))
	traversal.ahead = newFoldersAhead(ctx, 2, func(name string) ([]fs.DirEntry, fs.FileInfo, error) {
		if name != "." && name != "A" {
			once.Do(func() { close(asked) })
			<-answer
		}
		return traversal.list(name)
	}, Scanner{}.foldersLeftOut(Root{}))
	if _, err := traversal.ReadDir("."); err != nil {
		t.Fatal(err)
	}
	<-asked
	got := make(chan error, 1)
	go func() {
		for _, name := range []string{"B", "C", "D"} {
			if _, err := traversal.ReadDir(name); err != nil {
				got <- err
				return
			}
		}
		got <- nil
	}()
	cancel()
	close(answer)
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("walk ended with %v", err)
	}
	traversal.ahead.stop()
}

// A folder replaced after it was listed ahead ends the walk, like one replaced
// before it is opened: its old listing would mark games as gone.
func TestFolderReplacedAfterItWasListedAheadStopsTheWalk(t *testing.T) {
	for name, replaced := range map[string]string{"the folder": "A/Disc 00", "the one around it": "A"} {
		t.Run(name, func(t *testing.T) {
			root := foldersTree(t)
			traversal := newScannerTraversalFS(t.Context(), root)
			traversal.ahead = newFoldersAhead(t.Context(), 2, traversal.list, Scanner{}.foldersLeftOut(Root{}))
			defer traversal.ahead.stop()
			for _, folder := range []string{".", "A"} {
				if _, err := traversal.ReadDir(folder); err != nil {
					t.Fatal(err)
				}
			}
			for _, folder := range []string{"A", "A/Disc 00"} {
				info, err := root.Lstat(folder)
				if err != nil {
					t.Fatal(err)
				}
				if err := traversal.rememberDirectory(folder, fs.FileInfoToDirEntry(info)); err != nil {
					t.Fatal(err)
				}
			}
			traversal.ahead.mu.Lock()
			listed := traversal.ahead.known["A/Disc 00"].done
			traversal.ahead.mu.Unlock()
			<-listed

			if err := root.Rename(replaced, "moved"); err != nil {
				t.Fatal(err)
			}
			if err := root.MkdirAll("A/Disc 00", 0o755); err != nil {
				t.Fatal(err)
			}
			if entries, err := traversal.ReadDir("A/Disc 00"); err == nil {
				t.Fatalf("listing of the folder that was there before: %v", entries)
			}
		})
	}
}
