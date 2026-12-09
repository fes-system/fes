package catalog

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func scannedGameID(t *testing.T, s *Store, root Root, relativePath string) string {
	t.Helper()
	games, err := s.Games(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, game := range games {
		if game.LibraryID == root.ID && game.RelativePath == relativePath {
			return game.ID
		}
	}
	t.Fatalf("no game for %s in %+v", relativePath, games)
	return ""
}

func gameGone(t *testing.T, s *Store, id string) bool {
	t.Helper()
	_, err := s.Game(context.Background(), id)
	return err != nil
}

func TestRemoveScannedGameDeletesFileAndRow(t *testing.T) {
	ctx := context.Background()
	s := openScannerStore(t)
	dir := t.TempDir()
	mustWriteScannerFile(t, filepath.Join(dir, "Sonic.sms"), []byte("sonic"))
	mustWriteScannerFile(t, filepath.Join(dir, "Alex Kidd.zip"), nil)
	root := Root{ID: "sms-main", System: "sms", Path: dir}
	if _, err := (Scanner{Store: s}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	id := scannedGameID(t, s, root, "Sonic.sms")
	if err := s.RemoveScannedGame(ctx, id, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "Sonic.sms")); !errors.Is(err, fs.ErrNotExist) || !gameGone(t, s, id) {
		t.Fatalf("file or row survived: %v", err)
	}
	if err := s.RemoveScannedGame(ctx, id, root); !errors.Is(err, ErrScannedGameNotFound) {
		t.Fatalf("second removal: %v", err)
	}
	other := Root{ID: "other", System: "sms", Path: t.TempDir()}
	zip := scannedGameID(t, s, root, "Alex Kidd.zip")
	if err := s.RemoveScannedGame(ctx, zip, other); !errors.Is(err, ErrScannedGameNotFound) {
		t.Fatalf("wrong root: %v", err)
	}
}

func TestRemoveScannedGameRefusesAChangedFile(t *testing.T) {
	ctx := context.Background()
	s := openScannerStore(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "Sonic.sms")
	mustWriteScannerFile(t, file, []byte("sonic"))
	root := Root{ID: "sms-main", System: "sms", Path: dir}
	if _, err := (Scanner{Store: s}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	id := scannedGameID(t, s, root, "Sonic.sms")
	mustWriteScannerFile(t, file, []byte("a different dump"))
	if err := s.RemoveScannedGame(ctx, id, root); !errors.Is(err, ErrScannedGameChanged) {
		t.Fatalf("changed file: %v", err)
	}
	if _, err := os.Lstat(file); err != nil || gameGone(t, s, id) {
		t.Fatalf("changed file was removed: %v", err)
	}
}

func TestRemoveScannedGameRemovesAMissingFilesRow(t *testing.T) {
	ctx := context.Background()
	s := openScannerStore(t)
	dir := t.TempDir()
	mustWriteScannerFile(t, filepath.Join(dir, "Sonic.sms"), []byte("sonic"))
	root := Root{ID: "sms-main", System: "sms", Path: dir}
	if _, err := (Scanner{Store: s}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	id := scannedGameID(t, s, root, "Sonic.sms")
	if err := os.Remove(filepath.Join(dir, "Sonic.sms")); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveScannedGame(ctx, id, root); err != nil || !gameGone(t, s, id) {
		t.Fatalf("missing file row: %v", err)
	}
}

func TestRemoveScannedGameDeletesSheetCompanionsUnlessShared(t *testing.T) {
	ctx := context.Background()
	s := openScannerStore(t)
	dir := t.TempDir()
	sheet := func(track string) []byte {
		return []byte("FILE \"" + track + "\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n")
	}
	mustWriteScannerFile(t, filepath.Join(dir, "Solo", "Track 01.bin"), []byte("audio"))
	mustWriteScannerFile(t, filepath.Join(dir, "Solo", "Solo.cue"), sheet("Track 01.bin"))
	mustWriteScannerFile(t, filepath.Join(dir, "Pair", "Shared.bin"), []byte("audio"))
	mustWriteScannerFile(t, filepath.Join(dir, "Pair", "One.cue"), sheet("Shared.bin"))
	mustWriteScannerFile(t, filepath.Join(dir, "Pair", "Two.cue"), sheet("Shared.bin"))
	// A sheet in a parent folder names a track that a subfolder's sheet names too.
	mustWriteScannerFile(t, filepath.Join(dir, "Nested", "Tracks", "Common.bin"), []byte("audio"))
	mustWriteScannerFile(t, filepath.Join(dir, "Nested", "Outer.cue"), sheet("Tracks/Common.bin"))
	mustWriteScannerFile(t, filepath.Join(dir, "Nested", "Tracks", "Inner.cue"), sheet("Common.bin"))
	root := Root{ID: "lib-pcecd", System: protocol.PceCDPlatform, Path: dir}
	if _, err := (Scanner{Store: s}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	solo := scannedGameID(t, s, root, "Solo/Solo.cue")
	if err := s.RemoveScannedGame(ctx, solo, root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Solo/Solo.cue", "Solo/Track 01.bin"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s survived: %v", name, err)
		}
	}
	one := scannedGameID(t, s, root, "Pair/One.cue")
	if err := s.RemoveScannedGame(ctx, one, root); !errors.Is(err, ErrScannedGameShared) {
		t.Fatalf("shared companion: %v", err)
	}
	outer := scannedGameID(t, s, root, "Nested/Outer.cue")
	if err := s.RemoveScannedGame(ctx, outer, root); !errors.Is(err, ErrScannedGameShared) {
		t.Fatalf("companion shared across folders: %v", err)
	}
	for _, name := range []string{"Pair/One.cue", "Pair/Shared.bin", "Nested/Outer.cue", "Nested/Tracks/Common.bin"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s removed: %v", name, err)
		}
	}
}

func TestRemoveScannedGameWaitsForTheRootsScanLease(t *testing.T) {
	ctx := context.Background()
	s := openScannerStore(t)
	dir := t.TempDir()
	mustWriteScannerFile(t, filepath.Join(dir, "Sonic.sms"), []byte("sonic"))
	root := Root{ID: "sms-main", System: "sms", Path: dir}
	if _, err := (Scanner{Store: s}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	id := scannedGameID(t, s, root, "Sonic.sms")
	release, err := s.acquireRootScanLease(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err := s.RemoveScannedGame(short, id, root); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("removal did not wait for the scan lease: %v", err)
	}
}
