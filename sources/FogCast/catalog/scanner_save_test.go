package catalog

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// savingScanner scans a folder of n games, one a minute, and calls at with
// each game's number before that game is looked at.
func savingScanner(t *testing.T, n int, at func(int)) (Scanner, Root, *int) {
	t.Helper()
	root := Root{ID: "snes", System: "snes", Path: t.TempDir()}
	for i := range n {
		mustWriteScannerFile(t, filepath.Join(root.Path, fmt.Sprintf("game%02d.sfc", i)), []byte{byte(i)})
	}
	clock, seen, opened := time.Unix(0, 0), 0, 0
	return Scanner{
		Store: openScannerStore(t),
		now:   func() time.Time { return clock },
		lstat: func(path string) (fs.FileInfo, error) {
			at(seen)
			seen++
			clock = clock.Add(time.Minute)
			return os.Lstat(path)
		},
		openFile: func(root *os.Root, name string) (scannerSourceFile, error) {
			opened++
			return root.Open(name)
		},
	}, root, &opened
}

func savedScannerGames(t *testing.T, store *Store, state SourceState) int {
	t.Helper()
	var n int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM games g JOIN libraries l ON l.id = g.library_id
		WHERE l.online = 1 AND g.source_state = ?`, state).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestScannerSavesGamesWhileItReadsAFolder(t *testing.T) {
	var store *Store
	scanner, root, _ := savingScanner(t, 5, func(i int) {
		if got := savedScannerGames(t, store, SourceStateAvailable); got != i {
			t.Errorf("before game %d the library lists %d games", i, got)
		}
	})
	store = scanner.Store
	saves, games := 0, 0
	report, err := scanner.ScanWithProgress(context.Background(), []Root{root}, func(p ScanProgress) {
		if p.Saved {
			saves++
			games = p.Games
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if saves != 4 || games != 4 {
		t.Errorf("saves = %d with %d games, want 4 with 4", saves, games)
	}
	if got := report.Roots[0]; got.Added != 5 || got.Unchanged != 0 || got.Updated != 0 || got.Missing != 0 {
		t.Errorf("report = %+v", got)
	}
}

func TestScannerKeepsTheWorkOfAStoppedScan(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stopAt := -1
	scanner, root, opened := savingScanner(t, 6, func(i int) {
		if i == stopAt {
			stop()
		}
	})
	// A game of an earlier scan, last in the folder.
	gone := filepath.Join(root.Path, "zz.sfc")
	mustWriteScannerFile(t, gone, []byte("zz"))
	if _, err := scanner.Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Store.db.Exec(`DELETE FROM games WHERE relative_path <> 'zz.sfc'`); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	*opened, stopAt = 0, 7+3
	if _, err := scanner.Scan(ctx, []Root{root}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan = %v", err)
	}
	if got := savedScannerGames(t, scanner.Store, SourceStateAvailable); got != 4+1 {
		t.Fatalf("a stopped scan left %d games, want the 4 it read and the 1 it did not reach", got)
	}
	report, err := scanner.Scan(context.Background(), []Root{root})
	if err != nil {
		t.Fatal(err)
	}
	if *opened != 6 {
		t.Errorf("opened %d files, want each of the 6 once", *opened)
	}
	if got := report.Roots[0]; got.Added != 2 || got.Unchanged != 4 || got.Missing != 1 {
		t.Errorf("report = %+v", got)
	}
}

// A scan stopped while a save waits for its turn still keeps that save's games.
func TestScannerKeepsTheGamesOfASaveThatWasStopped(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	scanner, root, _ := savingScanner(t, 4, func(int) {})
	scanner.SetAdmissionGate(func(ctx context.Context) (func(), error) {
		stop()
		return func() {}, ctx.Err()
	})
	if _, err := scanner.Scan(ctx, []Root{root}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan = %v", err)
	}
	if got := savedScannerGames(t, scanner.Store, SourceStateAvailable); got != 1 {
		t.Fatalf("%d games were kept, want the 1 it read", got)
	}
}

// A share that fails for a moment must not leave its games marked as bad.
func TestScannerReadsAgainWhatCouldNotBeRead(t *testing.T) {
	root := Root{ID: "snes", System: "snes", Path: t.TempDir()}
	mustWriteScannerFile(t, filepath.Join(root.Path, "a.sfc"), []byte("a"))
	mustWriteScannerZIP(t, filepath.Join(root.Path, "b.zip"), "b.sfc")
	broken := true
	scanner := Scanner{Store: openScannerStore(t), openFile: func(root *os.Root, name string) (scannerSourceFile, error) {
		file, err := root.Open(name)
		if err != nil || !broken {
			return file, err
		}
		if filepath.Ext(name) == ".sfc" {
			_ = file.Close()
			return nil, fs.ErrPermission
		}
		return failingSource{file}, nil
	}}
	for _, want := range []SourceState{SourceStateInvalid, SourceStateAvailable} {
		if _, err := scanner.Scan(context.Background(), []Root{root}); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a.sfc", "b.zip"} {
			if game := scannerGameByPath(t, scanner.Store, name); game.State != want {
				t.Errorf("%s = %s %q, want %s", name, game.State, game.Reason, want)
			}
		}
		broken = false
	}
}

type failingSource struct{ scannerSourceFile }

func (failingSource) ReadAt([]byte, int64) (int, error) { return 0, errors.New("the share is gone") }

func mustWriteScannerZIP(t *testing.T, path, member string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	w := zip.NewWriter(file)
	entry, err := w.Create(member)
	if err == nil {
		_, err = io.WriteString(entry, member)
	}
	if err = errors.Join(err, w.Close()); err != nil {
		t.Fatal(err)
	}
}
