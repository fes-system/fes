package catalog

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

// Schema 27 rebuilds core_entries for the floppy role. A version-26 catalog
// keeps its entries, names, geometry and disk sets, and every trigger on
// core_entries that an earlier version created exists again.
func TestFloppyRoleMigrationKeepsEntriesSetsAndTriggers(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	disk1, _, err := s.ImportCoreMedia(ctx, []byte("disk one"))
	if err != nil {
		t.Fatal(err)
	}
	disk2, _, err := s.ImportCoreMedia(ctx, []byte("disk two"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.CreateCoreMediaEntry(ctx, "Two Sides", "fes.atari-st", pkg, []SlotMedia{{Unit: 0, Role: protocol.DiskRole, MediaID: disk1.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCoreEntryMediaSet(ctx, entry.GameID, pkg, 0, disk1.MediaID, nil, []SetMedia{{MediaID: disk2.MediaID, MediaName: "SIDE2.ST"}}); err != nil {
		t.Fatal(err)
	}
	// Back to version 26: legacy single-slot core_entries and core_entry_media_set.
	if _, err := s.db.ExecContext(ctx, `
		PRAGMA foreign_keys = OFF;
		DROP TRIGGER IF EXISTS kit_host_media_insert;
		DROP TRIGGER IF EXISTS kit_host_media_update;
		DROP TRIGGER IF EXISTS kit_host_media_delete;
		DROP TRIGGER IF EXISTS remote_core_entry_media_insert;
		DROP TRIGGER IF EXISTS remote_core_entry_media_update;
		DROP TRIGGER IF EXISTS remote_core_entry_media_delete;
		DROP TRIGGER IF EXISTS local_entry_cache_adopt_insert;
		DROP TRIGGER IF EXISTS local_entry_cache_adopt_update;
		DROP TRIGGER IF EXISTS core_entry_media_set_ends;
		DROP TRIGGER IF EXISTS core_entry_media_set_removed;
		DROP TRIGGER IF EXISTS core_entry_media_set_cache_adopt;
		DROP TRIGGER IF EXISTS kit_host_media_set_insert;
		DROP TRIGGER IF EXISTS kit_host_media_set_delete;
		CREATE TABLE core_entries_v26 (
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
		  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk') AND length(media_id) = 64))
		);
		INSERT INTO core_entries_v26 SELECT e.game_id, e.core_id, e.package_id,
		  coalesce(em.media_role, ''), coalesce(em.media_id, ''), e.firmware_required,
		  e.disk_cylinders, e.disk_heads, e.disk_sectors, coalesce(em.media_name, '')
		FROM core_entries e LEFT JOIN core_entry_media em ON em.game_id = e.game_id;
		CREATE TABLE core_entry_media_set_v26 (
		  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
		  position INTEGER NOT NULL CHECK (position BETWEEN 2 AND 16),
		  media_id TEXT NOT NULL REFERENCES core_media(media_id),
		  media_name TEXT NOT NULL CHECK (media_name <> ''),
		  PRIMARY KEY (game_id, position),
		  UNIQUE (game_id, media_id)
		);
		INSERT INTO core_entry_media_set_v26 SELECT game_id, position, media_id, media_name FROM core_entry_media_set;
		DROP TABLE core_entry_media_set;
		ALTER TABLE core_entry_media_set_v26 RENAME TO core_entry_media_set;
		DROP TABLE core_entry_media;
		DROP TABLE core_entries;
		ALTER TABLE core_entries_v26 RENAME TO core_entries;
		CREATE INDEX core_entries_core_id ON core_entries(core_id);
		PRAGMA user_version = 26;
	`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	migrated, err := s.CoreEntry(ctx, entry.GameID)
	if slot, ok := migrated.Slot(0); err != nil || !ok || slot.MediaID != disk1.MediaID || slot.Role != protocol.DiskRole ||
		len(slot.More) != 1 || slot.More[0].MediaName != "SIDE2.ST" {
		t.Fatalf("migrated %+v %v", migrated, err)
	}
	// Every trigger created by v32 on core_entries, core_entry_media and core_entry_media_set exists.
	created := regexp.MustCompile(`CREATE TRIGGER (\w+) [^;]*?ON (core_entries|core_entry_media|core_entry_media_set)\b`)
	want := map[string]bool{}
	for _, m := range created.FindAllStringSubmatch(schemaV32, -1) {
		want[m[1]] = true
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name IN ('core_entries', 'core_entry_media', 'core_entry_media_set')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Fatalf("missing after migration: %v", want)
	}
	// The set still ends when disk 1 changes, and the floppy role is admitted.
	floppy, _, err := s.ImportCoreMedia(ctx, []byte("floppy"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 0, disk1.MediaID, protocol.FloppyRole, floppy.MediaID); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.CoreEntry(ctx, entry.GameID); err != nil {
		t.Fatalf("after disk 1 changed: %v", err)
	} else if slot, ok := changed.Slot(0); !ok || slot.Role != protocol.FloppyRole || len(slot.More) != 0 {
		t.Fatalf("after disk 1 changed %+v", changed)
	}
}
