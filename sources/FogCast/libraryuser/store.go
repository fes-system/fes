package libraryuser

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	_ "modernc.org/sqlite"
)

const schemaVersion = 3

const schemaV1 = `
CREATE TABLE game_state (
  game_id TEXT PRIMARY KEY,
  favorite INTEGER NOT NULL DEFAULT 0,
  favorited_at INTEGER,
  last_played_at INTEGER,
  play_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX game_state_favorites ON game_state(favorite, favorited_at DESC, game_id);
CREATE INDEX game_state_recents ON game_state(last_played_at DESC, game_id);
PRAGMA user_version = 1;
`

const schemaV2 = `
CREATE TABLE collections (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE collection_membership (
  collection_id TEXT NOT NULL,
  game_id TEXT NOT NULL,
  added_at INTEGER NOT NULL,
  PRIMARY KEY (collection_id, game_id),
  FOREIGN KEY (collection_id) REFERENCES collections(id) ON DELETE CASCADE
);
CREATE INDEX collections_created ON collections(created_at, id);
CREATE INDEX collection_membership_game ON collection_membership(game_id);
CREATE INDEX collection_membership_added ON collection_membership(collection_id, added_at DESC, game_id);
PRAGMA user_version = 2;
`

const schemaV3 = `
CREATE TABLE edition_preference (
  match_key TEXT PRIMARY KEY,
  query TEXT NOT NULL,
  platform TEXT NOT NULL DEFAULT '',
  game_id TEXT NOT NULL,
  chosen_at INTEGER NOT NULL
);
CREATE INDEX edition_preference_chosen ON edition_preference(chosen_at DESC, match_key);
PRAGMA user_version = 3;
`

// hiddenSchema leaves user_version alone: kit software from before it refuses
// a newer version, and has no trouble with a table that it doesn't know.
const hiddenSchema = `
CREATE TABLE IF NOT EXISTS hidden_game (
  core_id TEXT NOT NULL,
  game_id TEXT NOT NULL,
  hidden INTEGER NOT NULL,
  PRIMARY KEY (core_id, game_id)
);
`

type State struct {
	GameID       string
	Favorite     bool
	FavoritedAt  int64
	LastPlayedAt int64
	PlayCount    int64
}

type Store struct {
	db *sql.DB
}

// GameMutation holds the user database's writer reservation. Callers may
// check the catalog while holding it, so another host process cannot write a
// reference between a title's removal and user-state cleanup.
type GameMutation struct{ conn *sql.Conn }

// MutateGame reserves the SQLite writer until fn finishes and commits its
// changes together. The callback must not call Store methods on this store or
// retain the GameMutation after it returns.
func (s *Store) MutateGame(ctx context.Context, fn func(*GameMutation) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect user game mutation: %w", err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin user game mutation: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	if err = fn(&GameMutation{conn: conn}); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, `COMMIT`); err != nil {
		return fmt.Errorf("commit user game mutation: %w", err)
	}
	committed = true
	return nil
}

func Open(path string) (*Store, error) {
	return OpenContext(context.Background(), path)
}

func OpenContext(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open user library: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	connection, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect user library: %w", err)
	}
	defer connection.Close()
	for _, statement := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
	} {
		if _, err := connection.ExecContext(ctx, statement); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure user library: %w", err)
		}
	}
	if err := migrate(ctx, connection); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func migrate(ctx context.Context, connection *sql.Conn) (err error) {
	if _, err := connection.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		return fmt.Errorf("begin user library migration: %w", err)
	}
	defer func() {
		if err != nil {
			_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	var version int
	if err := connection.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read user library schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("user library schema version %d is newer than supported version %d", version, schemaVersion)
	}
	if version == 0 {
		if _, err := connection.ExecContext(ctx, schemaV1); err != nil {
			return fmt.Errorf("apply user library schema: %w", err)
		}
		version = 1
	}
	if version == 1 {
		if _, err := connection.ExecContext(ctx, schemaV2); err != nil {
			return fmt.Errorf("apply user library schema v2: %w", err)
		}
		version = 2
	}
	if version == 2 {
		if _, err := connection.ExecContext(ctx, schemaV3); err != nil {
			return fmt.Errorf("apply user library schema v3: %w", err)
		}
	}
	if _, err := connection.ExecContext(ctx, hiddenSchema); err != nil {
		return fmt.Errorf("apply user library hidden games: %w", err)
	}
	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit user library migration: %w", err)
	}
	return nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// RemoveGameReferences clears only household browsing state for one title.
// Saved media and core data live in their own stores and are not touched.
func (s *Store) RemoveGameReferences(ctx context.Context, gameID string) error {
	return s.MutateGame(ctx, func(m *GameMutation) error { return m.RemoveGameReferences(ctx, gameID) })
}

func (m *GameMutation) RemoveGameReferences(ctx context.Context, gameID string) error {
	if err := protocol.ValidateGameID(gameID); err != nil {
		return err
	}
	for _, query := range []string{
		`DELETE FROM game_state WHERE game_id = ?`,
		`DELETE FROM collection_membership WHERE game_id = ?`,
		`DELETE FROM edition_preference WHERE game_id = ?`,
		`DELETE FROM hidden_game WHERE game_id = ?`,
	} {
		if _, err := m.conn.ExecContext(ctx, query, gameID); err != nil {
			return fmt.Errorf("clear user game references: %w", err)
		}
	}
	return nil
}

func (s *Store) State(ctx context.Context, gameID string) (State, error) {
	if err := protocol.ValidateGameID(gameID); err != nil {
		return State{}, err
	}
	var state State
	var favorite int
	var favoritedAt, lastPlayed sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT game_id, favorite, favorited_at, last_played_at, play_count
		FROM game_state WHERE game_id = ?`, gameID,
	).Scan(&state.GameID, &favorite, &favoritedAt, &lastPlayed, &state.PlayCount)
	if err != nil {
		if err == sql.ErrNoRows {
			return State{GameID: gameID}, nil
		}
		return State{}, fmt.Errorf("read user library state: %w", err)
	}
	state.Favorite = favorite != 0
	state.FavoritedAt = favoritedAt.Int64
	state.LastPlayedAt = lastPlayed.Int64
	return state, nil
}

func (s *Store) SetFavorite(ctx context.Context, gameID string, favorite bool) error {
	return setFavorite(ctx, s.db, gameID, favorite)
}

func (m *GameMutation) SetFavorite(ctx context.Context, gameID string, favorite bool) error {
	return setFavorite(ctx, m.conn, gameID, favorite)
}

type gameExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func setFavorite(ctx context.Context, db gameExecer, gameID string, favorite bool) error {
	if err := protocol.ValidateGameID(gameID); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if favorite {
		_, err := db.ExecContext(ctx, `
			INSERT INTO game_state(game_id, favorite, favorited_at)
			VALUES(?, 1, ?)
			ON CONFLICT(game_id) DO UPDATE SET favorite = 1, favorited_at = excluded.favorited_at`,
			gameID, now,
		)
		return err
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO game_state(game_id, favorite, favorited_at)
		VALUES(?, 0, NULL)
		ON CONFLICT(game_id) DO UPDATE SET favorite = 0, favorited_at = NULL`,
		gameID,
	)
	return err
}

func (s *Store) RecordPlay(ctx context.Context, gameID string) error {
	return recordPlay(ctx, s.db, gameID)
}

func (m *GameMutation) RecordPlay(ctx context.Context, gameID string) error {
	return recordPlay(ctx, m.conn, gameID)
}

func recordPlay(ctx context.Context, db gameExecer, gameID string) error {
	if err := protocol.ValidateGameID(gameID); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	_, err := db.ExecContext(ctx, `
		INSERT INTO game_state(game_id, last_played_at, play_count)
		VALUES(?, ?, 1)
		ON CONFLICT(game_id) DO UPDATE SET
		  last_played_at = excluded.last_played_at,
		  play_count = game_state.play_count + 1`,
		gameID, now,
	)
	return err
}

func (s *Store) PlayedIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT game_id FROM game_state
		WHERE last_played_at IS NOT NULL
		ORDER BY game_id`)
	if err != nil {
		return nil, fmt.Errorf("list played games: %w", err)
	}
	defer rows.Close()
	return scanIDs(rows)
}

func (s *Store) FavoriteIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT game_id FROM game_state
		WHERE favorite = 1
		ORDER BY favorited_at DESC, game_id`)
	if err != nil {
		return nil, fmt.Errorf("list favorites: %w", err)
	}
	defer rows.Close()
	return scanIDs(rows)
}

func (s *Store) RecentIDs(ctx context.Context, limit int) ([]string, error) {
	query := `
		SELECT game_id FROM game_state
		WHERE last_played_at IS NOT NULL
		ORDER BY last_played_at DESC, game_id`
	args := make([]any, 0, 1)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list recents: %w", err)
	}
	defer rows.Close()
	return scanIDs(rows)
}

func (s *Store) States(ctx context.Context, ids []string) (map[string]State, error) {
	result := make(map[string]State, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = id
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT game_id, favorite, favorited_at, last_played_at, play_count
		FROM game_state WHERE game_id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("list user library states: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state State
		var favorite int
		var favoritedAt, lastPlayed sql.NullInt64
		if err := rows.Scan(&state.GameID, &favorite, &favoritedAt, &lastPlayed, &state.PlayCount); err != nil {
			return nil, err
		}
		state.Favorite = favorite != 0
		state.FavoritedAt = favoritedAt.Int64
		state.LastPlayedAt = lastPlayed.Int64
		result[state.GameID] = state
	}
	return result, rows.Err()
}

func scanIDs(rows *sql.Rows) ([]string, error) {
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
