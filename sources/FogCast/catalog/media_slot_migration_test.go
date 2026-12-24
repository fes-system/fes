package catalog

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestSchemaV31MigratesToV32SlotMedia(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	importMedia := func(tag string) string {
		t.Helper()
		m, _, err := s.ImportCoreMedia(ctx, []byte(tag))
		if err != nil {
			t.Fatal(err)
		}
		return m.MediaID
	}
	specDisk1 := importMedia("spec-disk-1")
	specDisk2 := importMedia("spec-disk-2")
	pcFloppy := importMedia("pc-floppy-a")
	pcCD1 := importMedia("pc-cd-1")
	pcCD2 := importMedia("pc-cd-2")
	pcHDD := importMedia("pc-hdd")
	zxTape := importMedia("zx-tape")
	kitIdent := strings.Repeat("b", 64)

	specID, err := s.CreateCoreEntry(ctx, "Spectrum Plus3", "fes.spectrum-plus3", pkg)
	if err != nil {
		t.Fatal(err)
	}
	pcFloppyID, err := s.CreateCoreEntry(ctx, "PC Floppy", "fes.pc386", pkg)
	if err != nil {
		t.Fatal(err)
	}
	pcCDID, err := s.CreateCoreEntry(ctx, "PC CD", "fes.pc386", pkg)
	if err != nil {
		t.Fatal(err)
	}
	pcHDDID, err := s.CreateCoreEntry(ctx, "PC HDD", "fes.pc386", pkg)
	if err != nil {
		t.Fatal(err)
	}
	zxID, err := s.CreateCoreEntry(ctx, "ZX81 Remote Kit", "fes.zx81", pkg)
	if err != nil {
		t.Fatal(err)
	}
	bareID, err := s.CreateCoreEntry(ctx, "Bare Machine", "fes.pong", pkg)
	if err != nil {
		t.Fatal(err)
	}

	// Rewind to schema v31 with legacy single-slot core_entries & core_entry_media_set.
	rewind := `PRAGMA foreign_keys = OFF;` + dropSchemaV32ForTest + `
CREATE TABLE core_entries_v31 (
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
  CHECK ((media_role = '' AND media_id = '') OR (media_role IN ('blob', 'disk', 'cassette', 'hard-disk', 'floppy', 'cd') AND length(media_id) = 64)),
  CHECK ((disk_cylinders = 0 AND disk_heads = 0 AND disk_sectors = 0) OR
    (media_role = 'hard-disk' AND disk_cylinders BETWEEN 1 AND 16383 AND disk_heads BETWEEN 1 AND 16 AND disk_sectors BETWEEN 1 AND 63))
);
INSERT INTO core_entries_v31(game_id, core_id, package_id, firmware_required)
  SELECT game_id, core_id, package_id, firmware_required FROM core_entries;
DROP TABLE core_entries;
ALTER TABLE core_entries_v31 RENAME TO core_entries;
CREATE INDEX core_entries_core_id ON core_entries(core_id);
CREATE TABLE core_entry_media_set (
  game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (position BETWEEN 2 AND 16),
  media_id TEXT NOT NULL REFERENCES core_media(media_id),
  media_name TEXT NOT NULL CHECK (media_name <> ''),
  PRIMARY KEY (game_id, position),
  UNIQUE (game_id, media_id)
);
CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id, media_role, media_id ON core_entries BEGIN
  UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id;
END;
CREATE TRIGGER local_entry_cache_adopt_insert AFTER INSERT ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER local_entry_cache_adopt_update AFTER UPDATE OF media_id ON core_entries
WHEN NEW.media_id <> '' BEGIN
  DELETE FROM remote_cached_media WHERE media_id = NEW.media_id;
END;
CREATE TRIGGER shelf_disks_entry_removed AFTER DELETE ON core_entries BEGIN
  DELETE FROM shelf_disks WHERE game_id = OLD.game_id;
END;
CREATE TRIGGER core_entry_media_set_ends AFTER UPDATE OF media_role, media_id ON core_entries
WHEN NEW.media_id <> OLD.media_id OR NEW.media_role <> OLD.media_role BEGIN
  DELETE FROM core_entry_media_set WHERE game_id = NEW.game_id;
END;
PRAGMA user_version = 31;
PRAGMA foreign_keys = ON;`
	if _, err := s.db.ExecContext(ctx, rewind); err != nil {
		t.Fatalf("rewind to v31: %v", err)
	}

	// Seed every legacy v31 row shape.
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE core_entries SET media_role='disk', media_id=?, media_name='D1.DSK' WHERE game_id=?`, []any{specDisk1, specID.GameID}},
		{`INSERT INTO core_entry_media_set(game_id,position,media_id,media_name) VALUES (?,2,?,'D2.DSK')`, []any{specID.GameID, specDisk2}},
		{`UPDATE core_entries SET media_role='floppy', media_id=?, media_name='BOOT.IMG' WHERE game_id=?`, []any{pcFloppy, pcFloppyID.GameID}},
		{`UPDATE core_entries SET media_role='cd', media_id=?, media_name='CD1.ISO' WHERE game_id=?`, []any{pcCD1, pcCDID.GameID}},
		{`INSERT INTO core_entry_media_set(game_id,position,media_id,media_name) VALUES (?,2,?,'CD2.ISO')`, []any{pcCDID.GameID, pcCD2}},
		{`UPDATE core_entries SET media_role='hard-disk', media_id=?, disk_cylinders=64, disk_heads=16, disk_sectors=63, disk_translation=1 WHERE game_id=?`, []any{pcHDD, pcHDDID.GameID}},
		{`UPDATE core_entries SET media_role='cassette', media_id=?, media_name='MAZE.P' WHERE game_id=?`, []any{zxTape, zxID.GameID}},
		{`INSERT INTO remote_core_entries(game_id,source_id,source_game_id,package_id,media_id,media_name,pending) VALUES (?,'home','zx',?,?,'MAZE.P',0)`, []any{zxID.GameID, pkg, zxTape}},
		{`INSERT INTO kit_host_entries(identity,game_id) VALUES (?,?)`, []any{kitIdent, zxID.GameID}},
	} {
		if _, err := s.db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed v31: %s: %v", stmt.sql, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("migrate v31->v32: %v", err)
	}
	defer reopened.Close()

	var version int
	if err := reopened.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("user_version=%d err=%v, want %d", version, err, schemaVersion)
	}
	fkRows, err := reopened.db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		t.Fatal("v31->v32 migration broke foreign keys")
	}

	// Verify Spectrum +3 disk -> unit 1 with unit 1 set.
	gotSpec, err := reopened.CoreEntry(ctx, specID.GameID)
	wantSpec := []SlotMedia{{Unit: protocol.SpectrumDiskUnit, Role: protocol.DiskRole, MediaID: specDisk1, Name: "D1.DSK", More: []SetMedia{{MediaID: specDisk2, MediaName: "D2.DSK"}}}}
	if err != nil || !reflect.DeepEqual(gotSpec.Media, wantSpec) {
		t.Fatalf("spectrum +3: got=%+v want=%+v err=%v", gotSpec.Media, wantSpec, err)
	}
	// Verify pc386 floppy -> unit 1.
	gotFloppy, err := reopened.CoreEntry(ctx, pcFloppyID.GameID)
	wantFloppy := []SlotMedia{{Unit: protocol.PcFloppyUnitA, Role: protocol.FloppyRole, MediaID: pcFloppy, Name: "BOOT.IMG"}}
	if err != nil || !reflect.DeepEqual(gotFloppy.Media, wantFloppy) {
		t.Fatalf("pc386 floppy: got=%+v want=%+v err=%v", gotFloppy.Media, wantFloppy, err)
	}
	// Verify pc386 cd -> unit 3 with unit 3 set.
	gotCD, err := reopened.CoreEntry(ctx, pcCDID.GameID)
	wantCD := []SlotMedia{{Unit: protocol.AtapiCdUnit, Role: protocol.CDRole, MediaID: pcCD1, Name: "CD1.ISO", More: []SetMedia{{MediaID: pcCD2, MediaName: "CD2.ISO"}}}}
	if err != nil || !reflect.DeepEqual(gotCD.Media, wantCD) {
		t.Fatalf("pc386 cd: got=%+v want=%+v err=%v", gotCD.Media, wantCD, err)
	}
	// Verify pc386 hard-disk -> unit 0 with geometry preserved.
	gotHDD, err := reopened.CoreEntry(ctx, pcHDDID.GameID)
	wantGeom := &protocol.DiskGeometry{Cylinders: 64, Heads: 16, SectorsPerTrack: 63, Translation: 1}
	wantHDD := []SlotMedia{{Unit: protocol.AtaDiskUnit, Role: protocol.HardDiskRole, MediaID: pcHDD}}
	if err != nil || !reflect.DeepEqual(gotHDD.Media, wantHDD) || !reflect.DeepEqual(gotHDD.DiskGeometry, wantGeom) {
		t.Fatalf("pc386 hdd: got=%+v geom=%+v err=%v", gotHDD.Media, gotHDD.DiskGeometry, err)
	}
	// Verify ZX81 cassette -> unit 0 with name, remote origin, and kit-host entry preserved.
	gotZX, err := reopened.CoreEntry(ctx, zxID.GameID)
	wantZX := []SlotMedia{{Unit: 0, Role: protocol.CassetteRole, MediaID: zxTape, Name: "MAZE.P"}}
	if err != nil || !reflect.DeepEqual(gotZX.Media, wantZX) {
		t.Fatalf("zx81: got=%+v want=%+v err=%v", gotZX.Media, wantZX, err)
	}
	if _, found, err := reopened.RemoteCoreEntry(ctx, zxID.GameID); err != nil || !found {
		t.Fatalf("remote origin lost: found=%v err=%v", found, err)
	}
	if _, found, err := reopened.KitHostEntry(ctx, kitIdent); err != nil || !found {
		t.Fatalf("kit-host entry lost: found=%v err=%v", found, err)
	}
	// Verify bare machine has empty media.
	gotBare, err := reopened.CoreEntry(ctx, bareID.GameID)
	if err != nil || gotBare.HasMedia() {
		t.Fatalf("bare machine: %+v err=%v", gotBare, err)
	}
	// Confirm legacy columns were dropped from core_entries.
	var colName string
	err = reopened.db.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('core_entries') WHERE name IN ('media_role','media_id','media_name')`).Scan(&colName)
	if err != sql.ErrNoRows {
		t.Fatalf("legacy column %q still present (err=%v)", colName, err)
	}
}

func TestCoreEntryMultiSlotCRUD(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	importMedia := func(tag string) string {
		t.Helper()
		m, _, err := s.ImportCoreMedia(ctx, []byte(tag))
		if err != nil {
			t.Fatal(err)
		}
		return m.MediaID
	}
	hdd := importMedia("hdd-bytes")
	floppyA1 := importMedia("floppy-a-1")
	floppyA2 := importMedia("floppy-a-2")
	floppyB := importMedia("floppy-b")
	cd1 := importMedia("cd-1")
	cd2 := importMedia("cd-2")

	entry, err := s.CreateCoreMediaEntry(ctx, "Multi PC", "fes.pc386", pkg, []SlotMedia{
		{Unit: 0, Role: protocol.HardDiskRole, MediaID: hdd},
		{Unit: 1, Role: protocol.FloppyRole, MediaID: floppyA1},
		{Unit: 2, Role: protocol.FloppyRole, MediaID: floppyB},
		{Unit: 3, Role: protocol.CDRole, MediaID: cd1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entry.Media) != 4 {
		t.Fatalf("got %d slots: %+v", len(entry.Media), entry.Media)
	}
	// Set geometry on unit 0 (via direct update matching test store bounds).
	if _, err := s.db.ExecContext(ctx, `UPDATE core_entries SET disk_cylinders=40, disk_heads=4, disk_sectors=17 WHERE game_id=?`, entry.GameID); err != nil {
		t.Fatal(err)
	}
	// Set independent names and sets on units 1 and 3.
	if _, err := s.SetCoreEntryMediaName(ctx, entry.GameID, pkg, 1, floppyA1, "A1.IMG"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCoreEntryMediaName(ctx, entry.GameID, pkg, 3, cd1, "CD1.ISO"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCoreEntryMediaSet(ctx, entry.GameID, pkg, 1, floppyA1, nil, []SetMedia{{MediaID: floppyA2, MediaName: "A2.IMG"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCoreEntryMediaSet(ctx, entry.GameID, pkg, 3, cd1, nil, []SetMedia{{MediaID: cd2, MediaName: "CD2.ISO"}}); err != nil {
		t.Fatal(err)
	}
	// Mutate unit 1 independently: must not affect units 0, 2, 3 or unit 0 geometry.
	updated, err := s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 1, floppyA1, protocol.FloppyRole, floppyA2)
	if err != nil {
		t.Fatal(err)
	}
	if s0, ok := updated.Slot(0); !ok || s0.MediaID != hdd || updated.DiskGeometry == nil || updated.DiskGeometry.Cylinders != 40 {
		t.Fatalf("unit 0 or geometry changed: %+v", updated)
	}
	if s1, ok := updated.Slot(1); !ok || s1.MediaID != floppyA2 || s1.Name != "" || len(s1.More) != 0 {
		t.Fatalf("unit 1 not cleanly updated: %+v", s1)
	}
	if s2, ok := updated.Slot(2); !ok || s2.MediaID != floppyB {
		t.Fatalf("unit 2 changed: %+v", s2)
	}
	if s3, ok := updated.Slot(3); !ok || s3.MediaID != cd1 || s3.Name != "CD1.ISO" || len(s3.More) != 1 || s3.More[0].MediaID != cd2 {
		t.Fatalf("unit 3 changed: %+v", s3)
	}
	// Clear unit 1: geometry on unit 0 stays intact.
	cleared1, err := s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 1, floppyA2, "", "")
	if err != nil || cleared1.DiskGeometry == nil || cleared1.DiskGeometry.Cylinders != 40 || len(cleared1.Media) != 3 {
		t.Fatalf("clear unit 1 broke geometry or other slots: %+v err=%v", cleared1, err)
	}
	// Clear unit 0: geometry clears, units 2 and 3 remain intact.
	cleared0, err := s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 0, hdd, "", "")
	if err != nil || cleared0.DiskGeometry != nil || len(cleared0.Media) != 2 {
		t.Fatalf("clear unit 0 did not clear geometry or touched others: %+v err=%v", cleared0, err)
	}
	if _, ok := cleared0.Slot(2); !ok {
		t.Fatalf("unit 2 missing after clearing unit 0: %+v", cleared0.Media)
	}
	if _, ok := cleared0.Slot(3); !ok {
		t.Fatalf("unit 3 missing after clearing unit 0: %+v", cleared0.Media)
	}
}
