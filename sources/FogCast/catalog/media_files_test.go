package catalog

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestLargeHardDisksAreFiles(t *testing.T) {
	ctx := context.Background()
	s, age := agedMediaStore(t)
	s.databaseMediaLimit = protocol.AtaDiskMinBytes
	small := bytes.Repeat([]byte{1}, int(protocol.AtaDiskMinBytes))
	if _, _, err := s.ImportHardDiskMediaStream(ctx, int64(len(small)), bytes.NewReader(small)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.mediaDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an image within the limit made %s: %v", s.mediaDirectory, err)
	}

	image := bytes.Repeat([]byte("large"), 2<<20/5+512)[:2<<20]
	media, created, err := s.ImportHardDiskMediaStream(ctx, int64(len(image)), bytes.NewReader(image))
	if err != nil || !created || media.Size != int64(len(image)) {
		t.Fatalf("import %+v %v %v", media, created, err)
	}
	var chunks int
	if err := s.db.QueryRow(`SELECT count(*) FROM core_media_chunks WHERE media_id = ?`, media.MediaID).Scan(&chunks); err != nil || chunks != 0 {
		t.Fatalf("%d chunks in the database, %v", chunks, err)
	}
	read := func() ([]byte, error) {
		got, reader, err := s.OpenCoreMedia(ctx, media.MediaID)
		if err != nil {
			return nil, err
		}
		if got != media {
			t.Fatalf("opened %+v", got)
		}
		data, err := io.ReadAll(reader)
		// A launch closes it after the upload already has.
		return data, errors.Join(err, reader.Close(), reader.Close())
	}
	if got, err := read(); err != nil || !bytes.Equal(got, image) {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
	pkg := strings.Repeat("a", 64)
	entry, err := s.CreateCoreMediaEntry(ctx, "Large", "fes.amiga-1200", pkg, []SlotMedia{{Unit: protocol.AtaDiskUnit, Role: protocol.HardDiskRole, MediaID: media.MediaID}})
	if err != nil {
		t.Fatal(err)
	}

	// A damaged or missing file is an error until the image is imported again.
	path := s.mediaFilePath(media.MediaID)
	if err := os.Truncate(path, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, ErrInvalidCoreMedia) {
		t.Fatalf("short file %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CoreMediaInfo(ctx, media.MediaID); !errors.Is(err, ErrCoreMediaNotFound) {
		t.Fatalf("missing file %v", err)
	}
	if _, created, err := s.ImportHardDiskMediaStream(ctx, int64(len(image)), bytes.NewReader(image)); err != nil || created {
		t.Fatalf("repair %v %v", created, err)
	}
	if got, err := read(); err != nil || !bytes.Equal(got, image) {
		t.Fatalf("repaired %d bytes, %v", len(got), err)
	}

	// A body of another length leaves nothing behind.
	if _, _, err := s.ImportHardDiskMediaStream(ctx, int64(len(image)), bytes.NewReader(image[:1<<20])); !errors.Is(err, ErrInvalidCoreMedia) {
		t.Fatalf("short body %v", err)
	}
	if files, _ := os.ReadDir(s.mediaDirectory); len(files) != 1 {
		t.Fatalf("files %v", files)
	}

	// Cleanup keeps a selected image, a running import and foreign files, and
	// removes an unused image, a file without a row and an abandoned import.
	orphan := s.mediaFilePath(strings.Repeat("b", 64))
	running, abandoned := filepath.Join(s.mediaDirectory, ".import-1"), filepath.Join(s.mediaDirectory, ".import-2")
	foreign := filepath.Join(s.mediaDirectory, "notes.txt")
	for _, name := range []string{orphan, running, abandoned, foreign} {
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * abandonedImportAge)
	if err := os.Chtimes(abandoned, old, old); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool { _, err := os.Stat(name); return err == nil }
	age()
	if _, err := s.RemoveUnusedMedia(ctx); err != nil {
		t.Fatal(err)
	}
	if !exists(path) || !exists(running) || !exists(foreign) || exists(orphan) || exists(abandoned) {
		t.Fatal("cleanup kept or removed the wrong files")
	}
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	if removed, err := s.RemoveUnusedMedia(ctx); err != nil || removed.DeletedBytes != int64(len(image)) || exists(path) {
		t.Fatalf("removed %+v %v", removed, err)
	}
}

// Older hosts kept images of up to 2 GiB in the database. They stay readable,
// and importing one again moves it to a file.
func TestHardDiskFromAnOlderHostMovesToAFile(t *testing.T) {
	ctx := context.Background()
	s, _ := agedMediaStore(t)
	image := bytes.Repeat([]byte("older"), 2<<20/5+512)[:2<<20]
	media, _, err := s.ImportHardDiskMediaStream(ctx, int64(len(image)), bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	s.databaseMediaLimit = protocol.AtaDiskMinBytes
	read := func() {
		t.Helper()
		got, reader, err := s.OpenCoreMedia(ctx, media.MediaID)
		if err != nil || got != media {
			t.Fatalf("open %+v %v", got, err)
		}
		if data, err := io.ReadAll(reader); errors.Join(err, reader.Close()) != nil || !bytes.Equal(data, image) {
			t.Fatalf("read %d bytes, %v", len(data), err)
		}
	}
	read()
	if databaseMediaLimit != 32<<20 {
		t.Fatalf("a kit hashes %d bytes at each selection", databaseMediaLimit)
	}
	if _, created, err := s.ImportHardDiskMediaStream(ctx, int64(len(image)), bytes.NewReader(image)); err != nil || created {
		t.Fatalf("import again %v %v", created, err)
	}
	var chunks int
	if err := s.db.QueryRow(`SELECT count(*) FROM core_media_chunks`).Scan(&chunks); err != nil || chunks != 0 {
		t.Fatalf("%d chunks left, %v", chunks, err)
	}
	if _, err := os.Stat(s.mediaFilePath(media.MediaID)); err != nil {
		t.Fatal(err)
	}
	read()
}

func TestGeometryOverrideOfALargeDisk(t *testing.T) {
	const size = 19914 * 16 * 63 * 512
	if !validDiskGeometryOverride(protocol.DiskGeometry{Cylinders: 16383, Heads: 16, SectorsPerTrack: 63}, size) {
		t.Fatal("16,383 cylinders of a large disk refused")
	}
	if validDiskGeometryOverride(protocol.DiskGeometry{Cylinders: 16384, Heads: 16, SectorsPerTrack: 63}, size) {
		t.Fatal("the core_entries table holds at most 16,383 cylinders")
	}
}
