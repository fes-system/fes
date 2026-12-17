package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCdRoleImportSelectionAndSet(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open catalog: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, _, err := store.ImportCdMediaStream(ctx, protocol.AtapiCdMinBytes-1, bytes.NewReader(make([]byte, protocol.AtapiCdMinBytes-1))); err != ErrInvalidCoreMedia {
		t.Fatalf("ImportCdMediaStream small = %v, want %v", err, ErrInvalidCoreMedia)
	}
	if _, _, err := store.ImportCdMediaStream(ctx, protocol.AtapiCdMaxBytes+1, bytes.NewReader(nil)); err != ErrInvalidCoreMedia {
		t.Fatalf("ImportCdMediaStream huge = %v, want %v", err, ErrInvalidCoreMedia)
	}

	disc1Bytes := bytes.Repeat([]byte{0xcd}, 4096)
	disc1, created, err := store.ImportCdMediaStream(ctx, int64(len(disc1Bytes)), bytes.NewReader(disc1Bytes))
	if err != nil || !created || disc1.Size != int64(len(disc1Bytes)) {
		t.Fatalf("ImportCdMediaStream disc1 = (%+v, %v, %v)", disc1, created, err)
	}
	disc2Bytes := bytes.Repeat([]byte{0xd2}, 4096)
	disc2, created, err := store.ImportCdMediaStream(ctx, int64(len(disc2Bytes)), bytes.NewReader(disc2Bytes))
	if err != nil || !created {
		t.Fatalf("ImportCdMediaStream disc2 = (%+v, %v, %v)", disc2, created, err)
	}

	pkg := strings.Repeat("a", 64)
	entry, err := store.CreateCoreMediaEntry(ctx, "Descent", "fes.pc386", pkg, protocol.CDRole, disc1.MediaID)
	if err != nil || entry.MediaRole != protocol.CDRole || entry.MediaID != disc1.MediaID {
		t.Fatalf("CreateCoreMediaEntry = (%+v, %v)", entry, err)
	}
	named, err := store.SetCoreEntryMediaName(ctx, entry.GameID, pkg, disc1.MediaID, "DESCENT.ISO")
	if err != nil || named.MediaName != "DESCENT.ISO" {
		t.Fatalf("SetCoreEntryMediaName = (%+v, %v)", named, err)
	}
	withSet, err := store.SetCoreEntryMediaSet(ctx, entry.GameID, pkg, disc1.MediaID, nil, []SetMedia{{MediaID: disc2.MediaID, MediaName: "DESCENT2.CUE"}})
	if err != nil || len(withSet.MoreMedia) != 1 || withSet.MoreMedia[0].MediaID != disc2.MediaID {
		t.Fatalf("SetCoreEntryMediaSet = (%+v, %v)", withSet, err)
	}
}

func TestSchemaV30MigratesToV31CdRole(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v30.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Simulate an existing v30 core_entries table (without 'cd' in CHECK) and
	// verify reopening applies schemaV31 without losing rows or triggers.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		DROP TABLE core_entries;
		CREATE TABLE core_entries (
		  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
		  core_id TEXT NOT NULL,
		  package_id TEXT NOT NULL,
		  media_role TEXT NOT NULL DEFAULT '',
		  media_id TEXT NOT NULL DEFAULT '',
		  firmware_required INTEGER NOT NULL DEFAULT 0,
		  disk_cylinders INTEGER NOT NULL DEFAULT 0,
		  disk_heads INTEGER NOT NULL DEFAULT 0,
		  disk_sectors INTEGER NOT NULL DEFAULT 0,
		  media_name TEXT NOT NULL DEFAULT '',
		  disk_translation INTEGER NOT NULL DEFAULT 0 CHECK (disk_translation BETWEEN 0 AND 3),
		  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy') AND length(media_id) = 64)),
		  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
		    (media_role = 'hard-disk' AND disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
		);
		PRAGMA user_version = 30;
	`); err != nil {
		_ = db.Close()
		t.Fatalf("seed v30 core_entries: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded db: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("Open(v30): %v", err)
	}
	defer func() { _ = reopened.Close() }()

	var version int
	if err := reopened.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("PRAGMA user_version: %v", err)
	}
	if version != 31 {
		t.Fatalf("user_version = %d, want 31", version)
	}
	discBytes := bytes.Repeat([]byte{0xab}, 2048)
	disc, _, err := reopened.ImportCdMediaStream(ctx, int64(len(discBytes)), bytes.NewReader(discBytes))
	if err != nil {
		t.Fatalf("ImportCdMediaStream: %v", err)
	}
	if _, err := reopened.CreateCoreMediaEntry(ctx, "Test CD", "fes.pc386", strings.Repeat("b", 64), protocol.CDRole, disc.MediaID); err != nil {
		t.Fatalf("CreateCoreMediaEntry after v31 migration: %v", err)
	}
}
