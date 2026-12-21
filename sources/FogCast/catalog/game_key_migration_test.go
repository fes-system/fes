package catalog

import (
	"context"
	"testing"
)

func TestGameKeyMigrationFillsExistingRows(t *testing.T) {
	ctx := context.Background()
	s, path := mediaTestStore(t)
	entry, err := s.CreateCoreEntry(ctx, "Manic Miner (1983)(Bug-Byte)", "fes.spectrum", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	// Back to version 29: restore pre-v32 single-slot core_entries, core_entry_media_set, and drop game_key.
	if _, err := s.db.ExecContext(ctx, dropSchemaV32ForTest+`CREATE TABLE core_entry_media_set (game_id TEXT NOT NULL REFERENCES core_entries(game_id) ON DELETE CASCADE, position INTEGER NOT NULL CHECK (position BETWEEN 2 AND 16), media_id TEXT NOT NULL REFERENCES core_media(media_id), media_name TEXT NOT NULL CHECK (media_name <> ''), PRIMARY KEY (game_id, position), UNIQUE (game_id, media_id)); DROP INDEX games_game_key; ALTER TABLE games DROP COLUMN game_key; PRAGMA user_version = 29`); err != nil {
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
	game, err := s.Game(ctx, entry.GameID)
	if err != nil {
		t.Fatal(err)
	}
	if game.GameKey != "manic miner" {
		t.Fatalf("migrated game key = %q", game.GameKey)
	}
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("version = %d, %v", version, err)
	}
}
