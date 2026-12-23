package catalog

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRemoteCoreEntryMigrationAndVisibleDistinctTitles(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	local, err := s.CreateCoreEntry(ctx, "Guess", "fes.zx81", pkg)
	if err != nil {
		t.Fatal(err)
	}
	// Reconstruct a schema-21 catalog containing an existing user title.
	if _, err := s.db.ExecContext(ctx, `PRAGMA foreign_keys = OFF;`+dropRemoteCacheSchemaForTest+`
		DROP TRIGGER IF EXISTS kit_host_media_insert;
		DROP TRIGGER IF EXISTS kit_host_media_update;
		DROP TRIGGER IF EXISTS kit_host_media_delete;
		DROP TRIGGER IF EXISTS remote_core_entry_media_insert;
		DROP TRIGGER IF EXISTS remote_core_entry_media_update;
		DROP TRIGGER IF EXISTS remote_core_entry_media_delete;
		DROP TRIGGER IF EXISTS core_entry_media_set_ends;
		DROP TRIGGER IF EXISTS core_entry_media_set_removed;
		DROP TRIGGER IF EXISTS core_entry_media_set_cache_adopt;
		DROP TRIGGER IF EXISTS kit_host_media_set_insert;
		DROP TRIGGER IF EXISTS kit_host_media_set_delete;
		DROP TABLE IF EXISTS core_entry_media_set;
		DROP TABLE IF EXISTS core_entry_media;
		DROP TRIGGER remote_core_entry_selected;
		DROP TABLE remote_core_entries;
		CREATE TABLE core_entries_v21 (
		  game_id TEXT PRIMARY KEY REFERENCES games(game_id) ON DELETE CASCADE,
		  core_id TEXT NOT NULL,
		  package_id TEXT NOT NULL,
		  media_role TEXT NOT NULL DEFAULT '',
		  media_id TEXT NOT NULL DEFAULT '',
		  firmware_required INTEGER NOT NULL DEFAULT 0,
		  disk_cylinders INTEGER NOT NULL DEFAULT 0,
		  disk_heads INTEGER NOT NULL DEFAULT 0,
		  disk_sectors INTEGER NOT NULL DEFAULT 0,
		  media_name TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO core_entries_v21(game_id, core_id, package_id, firmware_required, disk_cylinders, disk_heads, disk_sectors)
		  SELECT game_id, core_id, package_id, firmware_required, disk_cylinders, disk_heads, disk_sectors FROM core_entries;
		DROP TABLE core_entries;
		ALTER TABLE core_entries_v21 RENAME TO core_entries;
		CREATE INDEX core_entries_core_id ON core_entries(core_id);
		CREATE TRIGGER kit_host_entry_edit AFTER UPDATE ON core_entries BEGIN
		  DELETE FROM kit_host_entries WHERE game_id = NEW.game_id;
		END;
		CREATE TABLE core_firmware (slot TEXT PRIMARY KEY, media_id TEXT NOT NULL REFERENCES core_media(media_id), CHECK (slot = 'firmware'));
		PRAGMA user_version = 21`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.CoreEntry(ctx, local.GameID); err != nil || !reflect.DeepEqual(got, local) {
		t.Fatalf("prior local title = %+v, %v", got, err)
	}
	origin := RemoteCoreEntryOrigin{SourceID: "remote-a", SourceGameID: "source-game", MediaID: strings.Repeat("b", 64), MediaName: "guess.p"}
	first, err := s.CreateRemoteCoreEntry(ctx, "Guess", "fes.zx81", pkg, origin)
	if err != nil {
		t.Fatal(err)
	}
	origin.SourceID = "remote-b"
	second, err := s.CreateRemoteCoreEntry(ctx, "Guess", "fes.zx81", pkg, origin)
	if err != nil {
		t.Fatal(err)
	}
	if first.GameID == local.GameID || first.GameID == second.GameID || second.GameID == local.GameID || first.HasMedia() {
		t.Fatalf("remote entries not distinct or unexpectedly selected: local=%+v first=%+v second=%+v", local, first, second)
	}
	entries, err := s.CoreEntries(ctx)
	if err != nil || len(entries) != 3 {
		t.Fatalf("visible entries = %+v, %v", entries, err)
	}
	page, err := s.QueryGames(ctx, Query{Platforms: []protocol.System{CorePlatform}, Limit: 10})
	if err != nil || len(page.Games) != 3 {
		t.Fatalf("visible games = %+v, %v", page.Games, err)
	}
	machines, err := s.QueryGames(ctx, Query{Platforms: []protocol.System{CorePlatform}, CoreEntryKind: "machine", Limit: 10})
	if err != nil || len(machines.Games) != 1 || machines.Games[0].ID != local.GameID {
		t.Fatalf("machine filter = %+v, %v", machines, err)
	}
	titles, err := s.QueryGames(ctx, Query{Platforms: []protocol.System{CorePlatform}, CoreEntryKind: "title", Limit: 1})
	if err != nil || len(titles.Games) != 1 || titles.NextCursor == "" {
		t.Fatalf("pending remote title filter = %+v, %v", titles, err)
	}
	next, err := s.QueryGames(ctx, Query{Platforms: []protocol.System{CorePlatform}, CoreEntryKind: "title", Limit: 1, Cursor: titles.NextCursor})
	if err != nil || len(next.Games) != 1 || next.NextCursor != "" || next.Games[0].ID == titles.Games[0].ID {
		t.Fatalf("next title page = %+v, %v", next, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gotEntry, gotOrigin, found, err := reopened.RemoteCoreEntryBySource(ctx, "remote-a", "source-game")
	if err != nil || !found || !reflect.DeepEqual(gotEntry, first) || gotOrigin.PackageID != pkg || gotOrigin.MediaID != strings.Repeat("b", 64) || !gotOrigin.Pending {
		t.Fatalf("reopened mapping = %+v, %+v, %v, %v", gotEntry, gotOrigin, found, err)
	}
	for _, item := range []struct {
		id   string
		want bool
	}{{first.GameID, true}, {local.GameID, false}} {
		found, err := reopened.IsRemoteSourceEntry(ctx, item.id)
		if err != nil || found != item.want {
			t.Fatalf("is remote %s = %v, %v", item.id, found, err)
		}
	}
}

func TestRemoteCoreEntryCreatedBeforeLocalSameTitle(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	_, err := s.CreateRemoteCoreEntry(ctx, "Guess", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote-game", MediaID: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCoreEntry(ctx, "Guess", "fes.zx81", pkg); err != nil {
		t.Fatalf("local title after remote: %v", err)
	}
}

func TestRemoteCoreEntryBindAndIdempotentSyncPreservesEdits(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	media, _, err := s.ImportCoreMedia(ctx, []byte("cassette"))
	if err != nil {
		t.Fatal(err)
	}
	origin := RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote-game", MediaID: media.MediaID, MediaName: "guess.p"}
	entry, err := s.CreateRemoteCoreEntry(ctx, "Guess", "fes.zx81", pkg, origin)
	if err != nil {
		t.Fatal(err)
	}
	saved, found, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil || !found || !saved.Pending || saved.PackageID != pkg {
		t.Fatalf("origin = %+v, %v, %v", saved, found, err)
	}
	bound, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, saved)
	if slot, ok := bound.Slot(0); err != nil || !ok || slot.MediaID != media.MediaID || slot.Role != protocol.CassetteRole || slot.Name != "guess.p" {
		t.Fatalf("bound = %+v, %v", bound, err)
	}
	got, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil || got.Pending {
		t.Fatalf("bound origin = %+v, %v", got, err)
	}
	if _, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, saved); !errors.Is(err, ErrCoreEntryConflict) {
		t.Fatalf("replay bind = %v", err)
	}
	// The source may change title, package and content on a later scan. It
	// must not rewrite the existing local title or its provenance snapshot.
	resync := origin
	resync.MediaID = strings.Repeat("c", 64)
	resync.MediaName = "new.p"
	again, err := s.CreateRemoteCoreEntry(ctx, "Renamed", "fes.zx81", strings.Repeat("b", 64), resync)
	if err != nil || !reflect.DeepEqual(again, bound) {
		t.Fatalf("resync = %+v, %v", again, err)
	}
	unchanged, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil || unchanged != got {
		t.Fatalf("origin changed = %+v, %v", unchanged, err)
	}
}

func TestRemoteCoreEntryPendingBindHonorsExplicitNoopSelections(t *testing.T) {
	for _, mode := range []string{"media", "package"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			s, _ := mediaTestStore(t)
			pkg := strings.Repeat("a", 64)
			media, _, err := s.ImportCoreMedia(ctx, []byte("cassette"))
			if err != nil {
				t.Fatal(err)
			}
			entry, err := s.CreateRemoteCoreEntry(ctx, "Guess", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "remote-game", MediaID: media.MediaID})
			if err != nil {
				t.Fatal(err)
			}
			origin, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "media" {
				_, err = s.SelectCoreEntryMedia(ctx, entry.GameID, pkg, 0, "", "", "")
			} else {
				_, err = s.SelectCoreEntry(ctx, entry.GameID, "fes.zx81", pkg, pkg)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, origin); !errors.Is(err, ErrCoreEntryConflict) {
				t.Fatalf("stale bind = %v", err)
			}
			after, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
			if err != nil || after.Pending {
				t.Fatalf("origin after edit = %+v, %v", after, err)
			}
			current, err := s.CoreEntry(ctx, entry.GameID)
			if err != nil || current.HasMedia() {
				t.Fatalf("selection overwritten = %+v, %v", current, err)
			}
		})
	}
}

func TestRemoteCoreEntryRejectsInvalidOriginAndMissingMedia(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	pkg := strings.Repeat("a", 64)
	for _, origin := range []RemoteCoreEntryOrigin{
		{SourceID: "../bad", SourceGameID: "game", MediaID: strings.Repeat("b", 64)},
		{SourceID: "home", SourceGameID: "game", MediaID: "bad"},
		{SourceID: "home", SourceGameID: "game", MediaID: strings.Repeat("b", 64), MediaName: "../game.p"},
		{SourceID: "home", SourceGameID: "game", MediaID: strings.Repeat("b", 64), PackageID: strings.Repeat("c", 64)},
	} {
		if _, err := s.CreateRemoteCoreEntry(ctx, "Game", "fes.zx81", pkg, origin); !errors.Is(err, ErrInvalidCoreEntry) {
			t.Fatalf("origin %+v: %v", origin, err)
		}
	}
	entry, err := s.CreateRemoteCoreEntry(ctx, "Game", "fes.zx81", pkg, RemoteCoreEntryOrigin{SourceID: "home", SourceGameID: "game", MediaID: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	origin, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindRemoteCoreEntryMedia(ctx, entry.GameID, origin); err == nil {
		t.Fatal("bound nonexistent media")
	}
	after, _, err := s.RemoteCoreEntry(ctx, entry.GameID)
	if err != nil || !after.Pending {
		t.Fatalf("failed bind changed origin = %+v, %v", after, err)
	}
}

func TestCoreEntriesByIDsReturnsOnlyRequestedAtLargeBatch(t *testing.T) {
	ctx := context.Background()
	s, _ := mediaTestStore(t)
	defer s.Close()
	pkg := strings.Repeat("a", 64)
	wanted, err := s.CreateCoreEntry(ctx, "Wanted", "fes.zx81", pkg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCoreEntry(ctx, "Unrequested", "fes.zx81", pkg); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 2502)
	for i := 0; i < 2500; i++ {
		ids = append(ids, fmt.Sprintf("fpga-fake-%d", i))
	}
	ids = append(ids, wanted.GameID, wanted.GameID)
	got, err := s.CoreEntriesByIDs(ctx, ids)
	if err != nil || len(got) != 1 || got[0].GameID != wanted.GameID {
		t.Fatalf("batch got=%+v err=%v", got, err)
	}
	empty, err := s.CoreEntriesByIDs(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty got=%+v err=%v", empty, err)
	}
}
