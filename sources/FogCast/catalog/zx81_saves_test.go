package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func zx81SaveTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "catalog.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	gameID := GameID(CorePlatform, corePackageLibraryID, "fes.zx81", "ZX81")
	if _, err := store.db.ExecContext(ctx, `INSERT INTO libraries(id,system,root,online) VALUES (?,?,?,1)`, corePackageLibraryID, CorePlatform, corePackageRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO games(game_id,library_id,system,relative_path,title,source_kind,source_state,source_size,modified_ns,seen_generation,search_text,group_key,first_seen_ns) VALUES (?,?,?,?,?,?,?,0,0,0,?,?,1)`,
		gameID, corePackageLibraryID, CorePlatform, "fes.zx81", "ZX81", SourceKindCorePackage, SourceStateAvailable, gameID, gameID); err != nil {
		t.Fatal(err)
	}
	return store, gameID
}

func TestZX81SaveRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, gameID := zx81SaveTestStore(t)
	media, _, err := store.ImportCoreMedia(ctx, []byte{0x00, 0x0a, 0x76})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertZX81Save(ctx, gameID, media.MediaID, "Saved program"); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertZX81Save(ctx, gameID, media.MediaID, "Saved program again"); err != nil {
		t.Fatal(err)
	}
	saves, err := store.ListZX81Saves(ctx, gameID)
	if err != nil || len(saves) != 1 || saves[0].MediaID != media.MediaID || saves[0].Name != "Saved program" || saves[0].Size != 3 {
		t.Fatalf("saves = %+v %v", saves, err)
	}
	if _, err := store.ListZX81Saves(ctx, "Bad Game"); err == nil {
		t.Fatal("invalid game id was accepted")
	}
	if err := store.InsertZX81Save(ctx, gameID, strings.Repeat("ab", 32), "Saved program"); err == nil {
		t.Fatal("missing media was stored")
	}
}

// Deleting a saved program drops its row and, past the import grace, its
// bytes; a second delete finds nothing.
func TestDeleteZX81SaveForgetsTheProgramAndItsBytes(t *testing.T) {
	ctx := context.Background()
	store, gameID := zx81SaveTestStore(t)
	now := time.Now()
	store.clock = func() time.Time { return now }
	kept, _, err := store.ImportCoreMedia(ctx, []byte{0x00, 0x0a, 0x76})
	if err != nil {
		t.Fatal(err)
	}
	gone, _, err := store.ImportCoreMedia(ctx, []byte{0x00, 0x0a, 0x76, 0x76})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{kept.MediaID, gone.MediaID} {
		if err := store.InsertZX81Save(ctx, gameID, id, "Saved program "+id[:4]); err != nil {
			t.Fatal(err)
		}
	}
	all, err := store.ListAllZX81Saves(ctx)
	if err != nil || len(all) != 2 || all[0].GameTitle != "ZX81" {
		t.Fatalf("all saves = %+v %v", all, err)
	}
	now = now.Add(UnusedMediaGrace + time.Minute)
	result, err := store.DeleteZX81Save(ctx, gameID, gone.MediaID)
	if err != nil || result.DeletedObjects != 1 || result.DeletedBytes != 4 {
		t.Fatalf("delete = %+v %v", result, err)
	}
	saves, err := store.ListZX81Saves(ctx, gameID)
	if err != nil || len(saves) != 1 || saves[0].MediaID != kept.MediaID {
		t.Fatalf("saves after delete = %+v %v", saves, err)
	}
	var left int
	if err := store.db.QueryRowContext(ctx, `SELECT count(*) FROM core_media WHERE media_id = ?`, gone.MediaID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("deleted program's bytes left = %d %v", left, err)
	}
	if _, err := store.DeleteZX81Save(ctx, gameID, gone.MediaID); !errors.Is(err, ErrCoreMediaNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}
