package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// ZX81Save is one BASIC program captured from SAVE and kept for the cassette picker.
type ZX81Save struct {
	GameID    string
	MediaID   string
	Name      string
	Size      int64
	CreatedAt int64
}

// InsertZX81Save records a captured .p for a library machine. Saving the same
// bytes again keeps the first row.
func (s *Store) InsertZX81Save(ctx context.Context, gameID, mediaID, name string) error {
	name = strings.TrimSpace(name)
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(mediaID) != nil || name == "" || len(name) > 80 {
		return fmt.Errorf("%w: ZX81 save identity", ErrInvalidCoreMedia)
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO zx81_saves(game_id, media_id, name, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(game_id, media_id) DO NOTHING`,
		gameID, mediaID, name, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 1 {
		return nil
	}
	var existing string
	err = s.db.QueryRowContext(ctx, `SELECT media_id FROM zx81_saves WHERE game_id = ? AND media_id = ?`, gameID, mediaID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: ZX81 save was not stored", ErrInvalidCoreMedia)
	}
	return err
}

// ListZX81Saves returns captured programs for one machine, oldest first.
func (s *Store) ListZX81Saves(ctx context.Context, gameID string) ([]ZX81Save, error) {
	if protocol.ValidateGameID(gameID) != nil {
		return nil, fmt.Errorf("%w: ZX81 save game", ErrInvalidCoreMedia)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.game_id, s.media_id, s.name, m.size, s.created_at
		FROM zx81_saves s
		JOIN core_media m ON m.media_id = s.media_id
		WHERE s.game_id = ?
		ORDER BY s.created_at, s.media_id`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var saves []ZX81Save
	for rows.Next() {
		var save ZX81Save
		if err := rows.Scan(&save.GameID, &save.MediaID, &save.Name, &save.Size, &save.CreatedAt); err != nil {
			return nil, err
		}
		saves = append(saves, save)
	}
	return saves, rows.Err()
}

// ZX81SaveEntry is a captured program with the title of the machine it
// belongs to, for Settings › Storage.
type ZX81SaveEntry struct {
	ZX81Save
	GameTitle string
}

// ListAllZX81Saves returns every captured program, newest first.
func (s *Store) ListAllZX81Saves(ctx context.Context) ([]ZX81SaveEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.game_id, s.media_id, s.name, m.size, s.created_at, g.title
		FROM zx81_saves s
		JOIN core_media m ON m.media_id = s.media_id
		JOIN games g ON g.game_id = s.game_id
		ORDER BY s.created_at DESC, s.game_id, s.media_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var saves []ZX81SaveEntry
	for rows.Next() {
		var save ZX81SaveEntry
		if err := rows.Scan(&save.GameID, &save.MediaID, &save.Name, &save.Size, &save.CreatedAt, &save.GameTitle); err != nil {
			return nil, err
		}
		saves = append(saves, save)
	}
	return saves, rows.Err()
}

// DeleteZX81Save forgets one captured program. Its bytes go too when nothing
// else uses them and they are past the import grace; otherwise they stay for
// "Files nothing uses" or for whatever still uses them.
func (s *Store) DeleteZX81Save(ctx context.Context, gameID, mediaID string) (UnusedMediaCleanup, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(mediaID) != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("%w: ZX81 save identity", ErrInvalidCoreMedia)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	defer tx.Rollback()
	var size int64
	err = tx.QueryRowContext(ctx, `
		SELECT m.size FROM zx81_saves s JOIN core_media m ON m.media_id = s.media_id
		WHERE s.game_id = ? AND s.media_id = ?`, gameID, mediaID).Scan(&size)
	if errors.Is(err, sql.ErrNoRows) {
		return UnusedMediaCleanup{}, ErrCoreMediaNotFound
	}
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM zx81_saves WHERE game_id = ? AND media_id = ?`, gameID, mediaID); err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("delete ZX81 save: %w", err)
	}
	cutoff := s.graceCutoff()
	deleted, err := tx.ExecContext(ctx, `DELETE FROM core_media AS m WHERE `+mediaUnused+` AND m.media_id = ?2`, cutoff, mediaID)
	if err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("remove ZX81 save media: %w", err)
	}
	var result UnusedMediaCleanup
	if count, err := deleted.RowsAffected(); err != nil {
		return UnusedMediaCleanup{}, err
	} else if count == 1 {
		result.DeletedObjects, result.DeletedBytes = 1, size
	}
	if result.Storage, err = readMediaStorage(ctx, tx, cutoff); err != nil {
		return UnusedMediaCleanup{}, err
	}
	if err := tx.Commit(); err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("commit ZX81 save delete: %w", err)
	}
	return result, s.removeOrphanMediaFiles(ctx)
}
