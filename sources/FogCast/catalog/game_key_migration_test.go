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
	// Back to version 29: drop the index and the column it adds.
	if _, err := s.db.ExecContext(ctx, `DROP INDEX games_game_key; ALTER TABLE games DROP COLUMN game_key; PRAGMA user_version = 29`); err != nil {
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
