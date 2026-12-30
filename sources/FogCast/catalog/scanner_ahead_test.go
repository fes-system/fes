package catalog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// Files opened ahead give the same library as files opened one by one.
func TestScannerFindsTheSameWhenItOpensFilesAhead(t *testing.T) {
	root := Root{ID: "psx", System: "psx", Path: t.TempDir()}
	for i := range 40 {
		dir := filepath.Join(root.Path, fmt.Sprintf("Disc %02d", i))
		mustWriteScannerFile(t, filepath.Join(dir, "d.cue"), []byte("FILE \"d.bin\" BINARY\n"))
		mustWriteScannerFile(t, filepath.Join(dir, "d.bin"), []byte("x"))
		mustWriteScannerZIP(t, filepath.Join(root.Path, fmt.Sprintf("zip%02d.zip", i)), []string{"a.chd", "a.txt"}[i%2])
	}
	mustWriteScannerFile(t, filepath.Join(root.Path, "bad.zip"), []byte("no zip"))
	var games [2][]string
	var reports [2]RootReport
	for i, openers := range []int{1, 8} {
		store := openScannerStore(t)
		checked := 0
		report, err := (Scanner{Store: store, openers: openers}).ScanWithProgress(t.Context(), []Root{root}, func(p ScanProgress) { checked = max(checked, p.Checked) })
		if err != nil {
			t.Fatal(err)
		}
		reports[i] = report.Roots[0]
		for _, game := range scannerGames(t, store) {
			games[i] = append(games[i], fmt.Sprintf("%s %s %s %s", game.RelativePath, game.Kind, game.State, game.Reason))
		}
		if checked != 81 {
			t.Errorf("%d openers: %d files checked, want 81", openers, checked)
		}
	}
	if len(games[0]) != 81 || !reflect.DeepEqual(games[0], games[1]) || !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatalf("one by one: %+v\n%s\nahead: %+v\n%s", reports[0], strings.Join(games[0], "\n"), reports[1], strings.Join(games[1], "\n"))
	}
}

func TestScannerStopsWithFilesOpenedAhead(t *testing.T) {
	root := Root{ID: "snes", System: "snes", Path: t.TempDir()}
	for i := range 100 {
		mustWriteScannerZIP(t, filepath.Join(root.Path, fmt.Sprintf("%02d.zip", i)), "a.sfc")
	}
	ctx, stop := context.WithCancel(t.Context())
	var opened, late, open atomic.Int32
	scanner := Scanner{Store: openScannerStore(t), openers: 8, openFile: func(root *os.Root, name string) (scannerSourceFile, error) {
		if ctx.Err() != nil {
			late.Add(1)
		}
		if opened.Add(1) == 30 {
			stop()
		}
		file, err := root.Open(name)
		open.Add(1)
		return countedClose{file, &open}, err
	}}
	if _, err := scanner.Scan(ctx, []Root{root}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan = %v", err)
	}
	if left := open.Load(); left != 0 {
		t.Errorf("the scan ended with %d files open", left)
	}
	// Each of the eight may have been about to open one.
	if n := late.Load(); n > 8 {
		t.Errorf("%d files opened after the scan was stopped", n)
	}
	if kept := savedScannerGames(t, scanner.Store, SourceStateAvailable); kept == 0 {
		t.Error("the stopped scan kept none of its games")
	}
}

// A scan that is stopped looks up no more of the files its sheets name.
func TestScannerStopsLookingUpCompanions(t *testing.T) {
	directory := t.TempDir()
	var tracks strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&tracks, "FILE \"%04d.bin\" BINARY\n", i)
	}
	mustWriteScannerFile(t, filepath.Join(directory, "a.cue"), []byte(tracks.String()))
	held, err := openScannerRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer held.directory.Close()
	ctx, stop := context.WithCancel(t.Context())
	walk := func(fsys fs.FS, root string, each fs.WalkDirFunc) error {
		defer stop()
		return fs.WalkDir(fsys, root, each)
	}
	skipped, err := Scanner{}.collectSkippedCompanions(ctx, walk, newScannerTraversalFS(ctx, held.directory), held, Scanner{}.foldersLeftOut(Root{Path: directory}), map[string]struct{}{".cue": {}}, 1)
	if !errors.Is(err, context.Canceled) || len(skipped.paths) != 0 {
		t.Fatalf("%d files looked up, %v", len(skipped.paths), err)
	}
}

type countedClose struct {
	scannerSourceFile
	open *atomic.Int32
}

func (c countedClose) Close() error {
	c.open.Add(-1)
	return c.scannerSourceFile.Close()
}
