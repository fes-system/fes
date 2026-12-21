package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Rewinding a test catalog below schema 32 restores single-slot core_entries
// without v32 triggers or per-slot tables.
const dropSchemaV32ForTest = `DROP TRIGGER IF EXISTS kit_host_media_insert; DROP TRIGGER IF EXISTS kit_host_media_update; DROP TRIGGER IF EXISTS kit_host_media_delete; DROP TRIGGER IF EXISTS remote_core_entry_media_insert; DROP TRIGGER IF EXISTS remote_core_entry_media_update; DROP TRIGGER IF EXISTS remote_core_entry_media_delete; DROP TRIGGER IF EXISTS local_entry_cache_adopt_insert; DROP TRIGGER IF EXISTS local_entry_cache_adopt_update; DROP TRIGGER IF EXISTS core_entry_media_set_ends; DROP TRIGGER IF EXISTS core_entry_media_set_removed; DROP TRIGGER IF EXISTS core_entry_media_set_cache_adopt; DROP TRIGGER IF EXISTS kit_host_media_set_insert; DROP TRIGGER IF EXISTS kit_host_media_set_delete; DROP TRIGGER IF EXISTS remote_core_entry_selected; DROP TABLE IF EXISTS core_entry_media_set; DROP TABLE IF EXISTS core_entry_media; ALTER TABLE core_entries ADD COLUMN media_role TEXT NOT NULL DEFAULT ''; ALTER TABLE core_entries ADD COLUMN media_id TEXT NOT NULL DEFAULT ''; ALTER TABLE core_entries ADD COLUMN media_name TEXT NOT NULL DEFAULT ''; CREATE TRIGGER remote_core_entry_selected AFTER UPDATE OF package_id, media_role, media_id ON core_entries BEGIN UPDATE remote_core_entries SET pending = 0 WHERE game_id = NEW.game_id; END; `

// Rewinding a test catalog below schema 24 drops every later object first.
const dropRemoteCacheSchemaForTest = dropSchemaV32ForTest + `DROP TRIGGER IF EXISTS shelf_disks_entry_removed; DROP TABLE IF EXISTS shelf_disks; DROP TRIGGER IF EXISTS core_media_import_protect; DROP TRIGGER IF EXISTS core_entry_roms_cache_adopt_insert; DROP TRIGGER IF EXISTS core_entry_roms_cache_adopt_update; DROP TRIGGER IF EXISTS core_expansions_cache_adopt_insert; DROP TRIGGER IF EXISTS core_expansions_cache_adopt_update; DROP TRIGGER IF EXISTS core_video_parts_cache_adopt_insert; DROP TRIGGER IF EXISTS core_video_parts_cache_adopt_update; DROP TRIGGER IF EXISTS zx81_saves_cache_adopt_insert; DROP TRIGGER IF EXISTS zx81_saves_cache_adopt_update; DROP TABLE IF EXISTS remote_cached_media; `

func remoteCacheImport(t *testing.T, s *Store, value string) CoreMedia {
	t.Helper()
	media, created, err := s.ImportRemoteCassetteStream(context.Background(), int64(len(value)), strings.NewReader(value))
	if err != nil || !created {
		t.Fatalf("remote import: %+v created=%v error=%v", media, created, err)
	}
	return media
}

func TestRemoteCacheOnlyCollectsProvenRemoteUnreferencedContent(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	removed := remoteCacheImport(t, s, "removed remote cassette")
	selected := remoteCacheImport(t, s, "selected remote cassette")
	saved := remoteCacheImport(t, s, "saved cassette")
	firmware := remoteCacheImport(t, s, "firmware bytes")
	rom := remoteCacheImport(t, s, "ROM bytes")
	expansion := remoteCacheImport(t, s, "expansion bytes")
	video := remoteCacheImport(t, s, "video part bytes")
	pending := remoteCacheImport(t, s, "pending cassette")
	local := remoteCacheImport(t, s, "then imported by a local user")
	if _, created, err := s.ImportCoreMedia(ctx, []byte("then imported by a local user")); err != nil || created {
		t.Fatalf("local reimport: %v %v", created, err)
	}
	unknown, _, err := s.ImportCoreMedia(ctx, []byte("unknown prior object"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := s.CreateCoreMediaEntry(ctx, "Selected", "fes.zx81", pkg, []SlotMedia{{Unit: 0, Role: "cassette", MediaID: selected.MediaID}})
	if err != nil {
		t.Fatal(err)
	}
	retained, err := s.CreateCoreEntry(ctx, "Retained SAVE", "fes.zx81", pkg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO zx81_saves(game_id,media_id,name,created_at) VALUES (?,?,?,1)`, retained.GameID, saved.MediaID, "S"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, retained.GameID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES (?,?,?,?,?)`, entry.GameID, pkg, "firmware", firmware.MediaID, firmware.Size); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES (?,?,?,?,?)`, entry.GameID, pkg, "rom", rom.MediaID, rom.Size); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO core_expansions(expansion_id,media_id,shell_package_id) VALUES (?,?,?)`, strings.Repeat("b", 64), expansion.MediaID, pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO core_video_parts(part_id,media_id,shell_package_id,profile) VALUES (?,?,?,'direct')`, strings.Repeat("c", 64), video.MediaID, pkg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRemoteCoreEntry(ctx, "Pending", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "pending", MediaID: pending.MediaID}); err != nil {
		t.Fatal(err)
	}
	usage, err := s.RemoteCassetteCache(ctx, "", 100)
	if err != nil || usage.ReclaimableObjects != 1 || len(usage.Candidates) != 1 || usage.Candidates[0].MediaID != removed.MediaID {
		t.Fatalf("preview: %+v %v", usage, err)
	}
	ids := []string{removed.MediaID, selected.MediaID, saved.MediaID, firmware.MediaID, rom.MediaID, expansion.MediaID, video.MediaID, pending.MediaID, local.MediaID, unknown.MediaID}
	result, err := s.RemoveRemoteCassetteCache(ctx, ids)
	if err != nil || len(result.Deleted) != 1 || result.Deleted[0].MediaID != removed.MediaID || result.LogicalBytes != removed.Size || len(result.Skipped) != len(ids)-1 {
		t.Fatalf("cleanup: %+v %v", result, err)
	}
	if _, err := s.CoreMediaInfo(ctx, removed.MediaID); !errors.Is(err, ErrCoreMediaNotFound) {
		t.Fatalf("removed content: %v", err)
	}
	for _, id := range ids[1:] {
		if _, err := s.CoreMediaInfo(ctx, id); err != nil {
			t.Fatalf("protected %s: %v", id, err)
		}
	}
	// Explicitly unbind/delete each association. Adoption remains durable even
	// after a firmware ROM binding, saved cassette or local title is later removed.
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DELETE FROM zx81_saves`, `DELETE FROM core_expansions`, `DELETE FROM core_video_parts`,
	} {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	result, err = s.RemoveRemoteCassetteCache(ctx, ids[1:])
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("adopted content became reclaimable after unbinding: %+v %v", result, err)
	}
	if _, err := s.RemoveRemoteCassetteCache(ctx, []string{removed.MediaID}); err != nil {
		t.Fatalf("idempotent cleanup: %v", err)
	}
}

func TestRemoteCacheLocalSelectionAdoptionSurvivesRemoval(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	media := remoteCacheImport(t, s, "remote cassette adopted by local title")
	entry, err := s.CreateCoreEntry(ctx, "Local title", "fes.zx81", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "cassette", media.MediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err := s.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("local adoption lost after removal: %+v %v", result, err)
	}
	if _, err := s.CoreMediaInfo(ctx, media.MediaID); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteCacheRemoteTitleAdoptingOtherMediaSurvivesRemoval(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	original := remoteCacheImport(t, s, "remote origin cassette")
	adopted := remoteCacheImport(t, s, "other cassette selected by user")
	entry, err := s.CreateRemoteCoreEntry(ctx, "Remote title", "fes.zx81", strings.Repeat("a", 64), RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "title", MediaID: original.MediaID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, entry.PackageID, 0, "", "cassette", adopted.MediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err := s.RemoveRemoteCassetteCache(ctx, []string{adopted.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("explicit remote-title adoption lost: %+v %v", result, err)
	}
	if _, err := s.CoreMediaInfo(ctx, adopted.MediaID); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteCachePreviewPaginationAndValidation(t *testing.T) {
	s, _ := mediaTestStore(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		remoteCacheImport(t, s, fmt.Sprintf("remote %d", i))
	}
	var ids []string
	after := ""
	for {
		page, err := s.RemoteCassetteCache(ctx, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if page.TrackedObjects != 3 || page.ReclaimableObjects != 3 || len(page.Candidates) != 1 {
			t.Fatalf("page: %+v", page)
		}
		ids = append(ids, page.Candidates[0].MediaID)
		if page.NextAfter == "" {
			break
		}
		after = page.NextAfter
	}
	if len(ids) != 3 || !(ids[0] < ids[1] && ids[1] < ids[2]) {
		t.Fatalf("pagination: %v", ids)
	}
	for _, bad := range [][]string{nil, {"bad"}, {ids[0], ids[0]}} {
		if _, err := s.RemoveRemoteCassetteCache(ctx, bad); !errors.Is(err, ErrInvalidCoreMedia) {
			t.Fatalf("bad ids %v: %v", bad, err)
		}
	}
	if _, err := s.RemoteCassetteCache(ctx, "bad", 1); !errors.Is(err, ErrInvalidCoreMedia) {
		t.Fatalf("bad cursor: %v", err)
	}
}

func TestRemoteCacheDoesNotClaimPreviouslyImportedLocalContent(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	data := []byte("local before remote")
	local, _, err := s.ImportCoreMedia(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	_, created, err := s.ImportRemoteCassetteStream(ctx, int64(len(data)), bytes.NewReader(data))
	if err != nil || created {
		t.Fatalf("dedup: %v %v", created, err)
	}
	result, err := s.RemoveRemoteCassetteCache(ctx, []string{local.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("protected local: %+v %v", result, err)
	}
}

func TestRemoteCacheOldStyleDuplicateImportWinsBeforeCleanup(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	remote := remoteCacheImport(t, s, "old client content")
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// A client from before schema 24 uses this exact INSERT ... DO NOTHING.
	// Hold its transaction while cleanup starts on a separate Store.
	tx, err := other.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO core_media(media_id,size,data) VALUES (?,?,X'') ON CONFLICT(media_id) DO NOTHING`, remote.MediaID, remote.Size); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		result, e := s.RemoveRemoteCassetteCache(ctx, []string{remote.MediaID})
		if e == nil && len(result.Deleted) != 0 {
			e = errors.New("removed imported object")
		}
		done <- e
	}()
	select {
	case err := <-done:
		t.Fatalf("cleanup passed writer before import committed: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup blocked after commit")
	}
	if _, err := s.CoreMediaInfo(ctx, remote.MediaID); err != nil {
		t.Fatalf("local import lost: %v", err)
	}
}

func TestRemoteCacheSecondProcessCannotCollectBetweenImportAndBind(t *testing.T) {
	ctx := context.Background()
	writer, path := mediaTestStore(t)
	cleaner, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cleaner.Close()
	payload := []byte("download between import and bind")
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	pkg := strings.Repeat("a", 64)
	entry, err := writer.CreateRemoteCoreEntry(ctx, "Pending", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "remote", SourceGameID: "pending", MediaID: digest})
	if err != nil {
		t.Fatal(err)
	}
	origin, found, err := writer.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil || !found || !origin.Pending {
		t.Fatalf("origin: %+v %v %v", origin, found, err)
	}
	media, created, err := writer.ImportRemoteCassetteStream(ctx, int64(len(payload)), bytes.NewReader(payload))
	if err != nil || !created {
		t.Fatalf("import: %v %v", created, err)
	}
	result, err := cleaner.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("pending import was collected: %+v %v", result, err)
	}
	bound, err := writer.BindRemoteCoreEntryMedia(ctx, entry.GameID, origin)
	if slot, _ := bound.Slot(0); err != nil || slot.MediaID != digest {
		t.Fatalf("bind after cleanup: %+v %v", bound, err)
	}
	if _, err := writer.CoreMediaInfo(ctx, digest); err != nil {
		t.Fatal(err)
	}
	if err := writer.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err = cleaner.RemoveRemoteCassetteCache(ctx, []string{digest})
	if err != nil || len(result.Deleted) != 1 {
		t.Fatalf("after explicit removal: %+v %v", result, err)
	}
	if _, err := writer.BindRemoteCoreEntryMedia(ctx, entry.GameID, origin); err == nil {
		t.Fatal("removed origin unexpectedly bound")
	}
}

func TestRemoteCacheMigrationLeavesSchema22ContentUnclassified(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	old := remoteCacheImport(t, s, "pre-migration unknown")
	if _, err := s.db.ExecContext(ctx, dropRemoteCacheSchemaForTest+`CREATE TABLE core_firmware (slot TEXT PRIMARY KEY, media_id TEXT NOT NULL REFERENCES core_media(media_id), CHECK(slot='firmware')); PRAGMA user_version=22`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	usage, err := upgraded.RemoteCassetteCache(ctx, "", 100)
	if err != nil || usage.TrackedObjects != 0 || usage.ReclaimableObjects != 0 {
		t.Fatalf("migration inferred unknown provenance: %+v %v", usage, err)
	}
	result, err := upgraded.RemoveRemoteCassetteCache(ctx, []string{old.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("migration removed unknown: %+v %v", result, err)
	}
	if _, err := upgraded.CoreMediaInfo(ctx, old.MediaID); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteCachePreviewDoesNotReserveWriter(t *testing.T) {
	s, path := mediaTestStore(t)
	remoteCacheImport(t, s, "preview while another writer holds reservation")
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
	usage, err := s.RemoteCassetteCache(ctx, "", 100)
	if err != nil || usage.ReclaimableObjects != 1 {
		t.Fatalf("read-only preview blocked by writer: %+v %v", usage, err)
	}
}

func TestRemoteCacheRecognizesEverySchemaForeignKeyToMedia(t *testing.T) {
	s, _ := mediaTestStore(t)
	ctx := context.Background()
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	// core_media_chunks, the provenance marker and the import time are storage owned by the
	// candidate itself. Every other FK requires an explicit protection rule.
	want := map[string]bool{"core_media_chunks": true, "remote_cached_media": true, "core_media_imports": true, "core_entry_roms": true, "core_expansions": true, "core_video_parts": true, "zx81_saves": true, "core_entry_media": true, "core_entry_media_set": true}
	for _, table := range tables {
		quoted := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
		fk, err := s.db.QueryContext(ctx, `PRAGMA foreign_key_list(`+quoted+`)`)
		if err != nil {
			t.Fatal(err)
		}
		for fk.Next() {
			var id, seq int
			var ref, from, to, update, del, match string
			if err := fk.Scan(&id, &seq, &ref, &from, &to, &update, &del, &match); err != nil {
				t.Fatal(err)
			}
			if ref == "core_media" && !want[table] {
				t.Errorf("new %s.%s reference to core_media needs cleanup protection", table, from)
			}
		}
		if err := errors.Join(fk.Err(), fk.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemoteCacheNonCassetteUpdateAdoptionSurvivesUnbinding(t *testing.T) {
	for _, tc := range []struct {
		name, insert, update, remove string
		args                         func(string, string, string) []any
	}{
		{"firmware ROM", `INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES (?,?,'firmware',?,1)`, `UPDATE core_entry_roms SET media_id=? WHERE rom_id='firmware'`, `DELETE FROM core_entry_roms WHERE rom_id='firmware'`, func(old, game, pkg string) []any { return []any{game, pkg, old} }},
		{"rom", `INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES (?,?, 'rom',?,1)`, `UPDATE core_entry_roms SET media_id=?`, `DELETE FROM core_entry_roms`, func(old, game, pkg string) []any { return []any{game, pkg, old} }},
		{"expansion", `INSERT INTO core_expansions(expansion_id,media_id,shell_package_id) VALUES (?,?,?)`, `UPDATE core_expansions SET media_id=?`, `DELETE FROM core_expansions`, func(old, _, pkg string) []any { return []any{strings.Repeat("b", 64), old, pkg} }},
		{"video", `INSERT INTO core_video_parts(part_id,media_id,shell_package_id,profile) VALUES (?,?,?,'direct')`, `UPDATE core_video_parts SET media_id=?`, `DELETE FROM core_video_parts`, func(old, _, pkg string) []any { return []any{strings.Repeat("c", 64), old, pkg} }},
		{"save", `INSERT INTO zx81_saves(game_id,media_id,name,created_at) VALUES (?,?,'S',1)`, `UPDATE zx81_saves SET media_id=?`, `DELETE FROM zx81_saves`, func(old, game, _ string) []any { return []any{game, old} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := mediaTestStore(t)
			pkg := strings.Repeat("a", 64)
			entry, err := s.CreateCoreEntry(ctx, "Local", "fes.zx81", pkg)
			if err != nil {
				t.Fatal(err)
			}
			old, _, err := s.ImportCoreMedia(ctx, []byte("old local bytes"))
			if err != nil {
				t.Fatal(err)
			}
			remote := remoteCacheImport(t, s, "new remote "+tc.name)
			if _, err := s.db.ExecContext(ctx, tc.insert, tc.args(old.MediaID, entry.GameID, pkg)...); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, tc.update, remote.MediaID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.ExecContext(ctx, tc.remove); err != nil {
				t.Fatal(err)
			}
			result, err := s.RemoveRemoteCassetteCache(ctx, []string{remote.MediaID})
			if err != nil || len(result.Deleted) != 0 {
				t.Fatalf("updated adoption removed: %+v %v", result, err)
			}
			if _, err := s.CoreMediaInfo(ctx, remote.MediaID); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRemoteCacheExplicitOriginalSelectionProtectsAfterRemoval(t *testing.T) {
	for _, afterBind := range []bool{false, true} {
		t.Run(fmt.Sprintf("after-bind-%v", afterBind), func(t *testing.T) {
			ctx := context.Background()
			s, _ := mediaTestStore(t)
			media := remoteCacheImport(t, s, "explicitly selected original")
			pkg := strings.Repeat("a", 64)
			entry, err := s.CreateRemoteCoreEntry(ctx, "Remote title", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "title", MediaID: media.MediaID})
			if err != nil {
				t.Fatal(err)
			}
			prior := ""
			if afterBind {
				origin, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
				if err != nil {
					t.Fatal(err)
				}
				bound, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, origin)
				if err != nil {
					t.Fatal(err)
				}
				slot, _ := bound.Slot(0)
				prior = slot.MediaID
			}
			if _, err := s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 0, prior, "cassette", media.MediaID); err != nil {
				t.Fatal(err)
			}
			if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
				t.Fatal(err)
			}
			result, err := s.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
			if err != nil || len(result.Deleted) != 0 {
				t.Fatalf("explicit original selection lost: %+v %v", result, err)
			}
		})
	}
}

func TestRemoteCacheDuplicateFetchKeepsRemoteOwnership(t *testing.T) {
	ctx := context.Background()
	first, path := mediaTestStore(t)
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	payload := []byte("same fetched remote cassette")
	result := make(chan error, 2)
	for _, s := range []*Store{first, second} {
		go func(s *Store) {
			_, _, err := s.ImportRemoteCassetteStream(ctx, int64(len(payload)), bytes.NewReader(payload))
			result <- err
		}(s)
	}
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	usage, err := first.RemoteCassetteCache(ctx, "", 100)
	if err != nil || usage.TrackedObjects != 1 || usage.ReclaimableObjects != 1 {
		t.Fatalf("duplicate fetch lost remote provenance: %+v %v", usage, err)
	}
}

func TestRemoteCacheFailedAutomaticBindRollsBackProvenance(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	media := remoteCacheImport(t, s, "failed automatic bind")
	entry, err := s.CreateRemoteCoreEntry(ctx, "Remote", "fes.zx81", strings.Repeat("a", 64), RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote", MediaID: media.MediaID, MediaName: "original.p"})
	if err != nil {
		t.Fatal(err)
	}
	origin, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil {
		t.Fatal(err)
	}
	stale := origin
	stale.MediaName = "changed.p"
	if _, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, stale); !errors.Is(err, ErrCoreEntryConflict) {
		t.Fatalf("stale bind: %v", err)
	}
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err := s.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
	if err != nil || len(result.Deleted) != 1 {
		t.Fatalf("failed bind changed provenance: %+v %v", result, err)
	}
}

func TestRemoteCacheLegacyAutomaticBindIsConservativelyProtected(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	media := remoteCacheImport(t, s, "legacy automatic bind")
	entry, err := s.CreateRemoteCoreEntry(ctx, "Remote", "fes.zx81", strings.Repeat("a", 64), RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote", MediaID: media.MediaID})
	if err != nil {
		t.Fatal(err)
	}
	// A schema-31 process already running at migration can issue its old
	// automatic INSERT without the provenance restoration.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO core_entry_media(game_id,unit,media_role,media_id) VALUES (?,0,'cassette',?)`, entry.GameID, media.MediaID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err := s.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
	if err != nil || len(result.Deleted) != 0 {
		t.Fatalf("legacy ambiguous bind collected: %+v %v", result, err)
	}
}

func TestRemoteCacheCleanupCannotInterleaveAutomaticBindingTransaction(t *testing.T) {
	ctx := context.Background()
	writer, path := mediaTestStore(t)
	cleaner, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cleaner.Close()
	media := remoteCacheImport(t, writer, "binding writer transaction")
	entry, err := writer.CreateRemoteCoreEntry(ctx, "Remote", "fes.zx81", strings.Repeat("a", 64), RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote", MediaID: media.MediaID})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := writer.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// Simulate the automatic bind while its selection trigger has removed the
	// provenance marker but before the same writer restores and commits it.
	var tracked int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_cached_media WHERE media_id=?)`, media.MediaID).Scan(&tracked); err != nil || tracked != 1 {
		t.Fatalf("tracked=%d err=%v", tracked, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO core_entry_media(game_id,unit,media_role,media_id) VALUES (?,0,'cassette',?)`, entry.GameID, media.MediaID); err != nil {
		t.Fatal(err)
	}
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		result, e := cleaner.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
		if e == nil && len(result.Deleted) != 0 {
			e = errors.New("cleanup interleaved bind")
		}
		done <- e
	}()
	<-started
	select {
	case e := <-done:
		t.Fatalf("cleanup passed open writer: %v", e)
	case <-time.After(30 * time.Millisecond):
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO remote_cached_media(media_id) VALUES (?)`, media.MediaID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup remained blocked")
	}
	if err := writer.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	result, err := cleaner.RemoveRemoteCassetteCache(ctx, []string{media.MediaID})
	if err != nil || len(result.Deleted) != 1 {
		t.Fatalf("completed automatic bind lost provenance: %+v %v", result, err)
	}
}
