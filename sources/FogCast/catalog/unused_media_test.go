package catalog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// agedMediaStore imports with a clock UnusedMediaGrace in the past, so the
// objects are old enough to collect when the clock moves back to now.
func agedMediaStore(t *testing.T) (*Store, func()) {
	t.Helper()
	s, _ := mediaTestStore(t)
	now := time.Now()
	s.clock = func() time.Time { return now.Add(-UnusedMediaGrace - time.Minute) }
	return s, func() { s.clock = func() time.Time { return now } }
}

func TestRemoveUnusedMediaKeepsEveryReferenceAndRecentImports(t *testing.T) {
	ctx := context.Background()
	s, age := agedMediaStore(t)
	// A new catalog already holds the historical Coleco seed, used by nothing.
	base, err := s.MediaStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pkg := strings.Repeat("a", 64)
	importMedia := func(value string) CoreMedia {
		t.Helper()
		media, _, err := s.ImportCoreMedia(ctx, []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return media
	}
	removedTitle := importMedia("removed title cartridge")
	orphan := importMedia("picked but never used")
	selected := importMedia("selected cartridge")
	saved := importMedia("saved program")
	rom := importMedia("named ROM")
	expansion := importMedia("expansion card")
	video := importMedia("video part")
	setDisk := importMedia("disk two of a set")
	pending := remoteCacheImport(t, s, "pending remote cassette")

	gone, err := s.CreateCoreMediaEntry(ctx, "Removed", "fes.sms", pkg, []SlotMedia{{Unit: 0, Role: "blob", MediaID: removedTitle.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.CreateCoreMediaEntry(ctx, "Selected", "fes.sms", pkg, []SlotMedia{{Unit: 0, Role: "disk", MediaID: selected.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, gone.GameID); err != nil {
		t.Fatal(err)
	}
	retained, err := s.CreateCoreEntry(ctx, "Retained SAVE", "fes.zx81", pkg)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO zx81_saves(game_id,media_id,name,created_at) VALUES (?,?,?,1)`, []any{retained.GameID, saved.MediaID, "S"}},
		{`INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES (?,?,?,?,?)`, []any{entry.GameID, pkg, "rom", rom.MediaID, rom.Size}},
		{`INSERT INTO core_expansions(expansion_id,media_id,shell_package_id) VALUES (?,?,?)`, []any{strings.Repeat("b", 64), expansion.MediaID, pkg}},
		{`INSERT INTO core_video_parts(part_id,media_id,shell_package_id,profile) VALUES (?,?,?,'direct')`, []any{strings.Repeat("c", 64), video.MediaID, pkg}},
		{`INSERT INTO core_entry_media_set(game_id,unit,position,media_id,media_name) VALUES (?,0,2,?,'Disk 2')`, []any{entry.GameID, setDisk.MediaID}},
	} {
		if _, err := s.db.ExecContext(ctx, statement.sql, statement.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveCoreEntry(ctx, retained.GameID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRemoteCoreEntry(ctx, "Pending", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "pending", MediaID: pending.MediaID}); err != nil {
		t.Fatal(err)
	}
	age()
	recent := importMedia("imported just now")

	usage, err := s.MediaStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := base.UnusedBytes + removedTitle.Size + orphan.Size
	if usage.MediaObjects != base.MediaObjects+10 || usage.UnusedObjects != base.UnusedObjects+2 || usage.UnusedBytes != wantBytes || usage.CatalogBytes <= 0 {
		t.Fatalf("usage: %+v", usage)
	}
	result, err := s.RemoveUnusedMedia(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedObjects != base.UnusedObjects+2 || result.DeletedBytes != wantBytes || result.Storage.MediaObjects != 8 || result.Storage.UnusedObjects != 0 {
		t.Fatalf("cleanup: %+v", result)
	}
	for _, media := range []CoreMedia{removedTitle, orphan} {
		if _, err := s.CoreMediaInfo(ctx, media.MediaID); !errors.Is(err, ErrCoreMediaNotFound) {
			t.Fatalf("%s survived cleanup: %v", media.MediaID, err)
		}
	}
	for _, media := range []CoreMedia{selected, saved, rom, expansion, video, setDisk, pending, recent} {
		if _, err := s.CoreMediaInfo(ctx, media.MediaID); err != nil {
			t.Fatalf("%s was removed: %v", media.MediaID, err)
		}
	}
	var chunks int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM core_media_chunks c WHERE NOT EXISTS (SELECT 1 FROM core_media m WHERE m.media_id = c.media_id)`).Scan(&chunks); err != nil || chunks != 0 {
		t.Fatalf("orphan chunks %d %v", chunks, err)
	}
}

func TestRemoveUnusedMediaObjectRemovesOnlyThatObject(t *testing.T) {
	ctx := context.Background()
	s, age := agedMediaStore(t)
	importMedia := func(value string) CoreMedia {
		t.Helper()
		media, _, err := s.ImportCoreMedia(ctx, []byte(value))
		if err != nil {
			t.Fatal(err)
		}
		return media
	}
	chosen, other, used := importMedia("chosen"), importMedia("also unused"), importMedia("in a title")
	if _, err := s.CreateCoreMediaEntry(ctx, "Title", "fes.sms", strings.Repeat("a", 64), []SlotMedia{{Unit: 0, Role: "blob", MediaID: used.MediaID}}); err != nil {
		t.Fatal(err)
	}
	age()
	recent := importMedia("imported just now")
	before, err := s.MediaStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]error{
		used.MediaID:            ErrCoreMediaInUse,
		recent.MediaID:          ErrCoreMediaInUse,
		strings.Repeat("f", 64): ErrCoreMediaNotFound,
		"":                      ErrCoreMediaNotFound,
	} {
		if _, err := s.RemoveUnusedMediaObject(ctx, id); !errors.Is(err, want) {
			t.Fatalf("%q: %v, want %v", id, err, want)
		}
	}
	result, err := s.RemoveUnusedMediaObject(ctx, chosen.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedObjects != 1 || result.DeletedBytes != chosen.Size || result.Storage.MediaObjects != before.MediaObjects-1 {
		t.Fatalf("removal: %+v", result)
	}
	if _, err := s.CoreMediaInfo(ctx, chosen.MediaID); !errors.Is(err, ErrCoreMediaNotFound) {
		t.Fatalf("chosen object survived: %v", err)
	}
	for _, media := range []CoreMedia{other, used, recent} {
		if _, err := s.CoreMediaInfo(ctx, media.MediaID); err != nil {
			t.Fatalf("%s was removed: %v", media.MediaID, err)
		}
	}
}

func TestReimportRestartsUnusedMediaGrace(t *testing.T) {
	ctx := context.Background()
	s, age := agedMediaStore(t)
	base, err := s.MediaStorage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := s.ImportCoreMedia(ctx, []byte("picked again"))
	if err != nil {
		t.Fatal(err)
	}
	age()
	if _, created, err := s.ImportCoreMedia(ctx, []byte("picked again")); err != nil || created {
		t.Fatalf("reimport: %v %v", created, err)
	}
	result, err := s.RemoveUnusedMedia(ctx)
	if err != nil || result.DeletedObjects != base.UnusedObjects {
		t.Fatalf("cleanup removed a fresh reimport: %+v %v", result, err)
	}
	if _, err := s.CoreMediaInfo(ctx, media.MediaID); err != nil {
		t.Fatal(err)
	}
}

func TestMediaStorageDoesNotReserveWriter(t *testing.T) {
	s, path := mediaTestStore(t)
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.MediaStorage(ctx); err != nil {
		t.Fatalf("storage read blocked by writer: %v", err)
	}
}

// A kit software change copies the whole catalog file, so the pages of a
// removed disk image must not stay in it. A few free pages do stay.
func TestRemovingALargeImageShrinksTheCatalogFile(t *testing.T) {
	ctx := context.Background()
	s, age := agedMediaStore(t)
	path := strings.TrimSuffix(s.mediaDirectory, ".media")
	fileSize := func() int64 {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	kept, _, err := s.ImportCoreMedia(ctx, []byte("kept cartridge"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCoreMediaEntry(ctx, "Kept", "fes.sms", strings.Repeat("a", 64), []SlotMedia{{Unit: 0, Role: "blob", MediaID: kept.MediaID}}); err != nil {
		t.Fatal(err)
	}
	small, _, err := s.ImportCoreMedia(ctx, bytes.Repeat([]byte{1}, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ImportCoreMedia(ctx, bytes.Repeat([]byte{2}, shrinkFreeBytes)); err != nil {
		t.Fatal(err)
	}
	age()
	result, err := s.RemoveUnusedMediaObject(ctx, small.MediaID)
	if err != nil || result.Storage.FreeBytes < 1<<20 {
		t.Fatalf("small removal = %+v, %v", result, err)
	}
	result, err = s.RemoveUnusedMedia(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if size := fileSize(); size > 1<<20 || result.Storage.CatalogBytes != size || result.Storage.FreeBytes != 0 {
		t.Fatalf("catalog file is %d bytes after removal, storage %+v", size, result.Storage)
	}
	if media, data, err := s.CoreMedia(ctx, kept.MediaID); err != nil || string(data) != "kept cartridge" {
		t.Fatalf("kept media = %+v, %v", media, err)
	}
}
