package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fes-system/fes/sources/software/protocol"
)

// KitHostEntry returns a previously generated entry for the given identity.
func (s *Store) KitHostEntry(ctx context.Context, identity string) (CoreEntry, bool, error) {
	if protocol.ValidateDigest(identity) != nil {
		return CoreEntry{}, false, ErrInvalidCoreEntry
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT game_id FROM kit_host_entries WHERE identity = ?`, identity).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreEntry{}, false, nil
	}
	if err != nil {
		return CoreEntry{}, false, err
	}
	entry, err := s.CoreEntry(ctx, id)
	return entry, err == nil, err
}

// ForgetKitHostEntry removes only the mapping still pointing to gameID.
func (s *Store) ForgetKitHostEntry(ctx context.Context, identity, gameID string) error {
	if protocol.ValidateDigest(identity) != nil || protocol.ValidateGameID(gameID) != nil {
		return ErrInvalidCoreEntry
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM kit_host_entries WHERE identity = ? AND game_id = ?`, identity, gameID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrCoreEntryConflict
	}
	return nil
}

// NameKitHostEntryMedia records the file name of a generated entry's medium.
// The entry stays a generated one, which any other edit ends.
func (s *Store) NameKitHostEntryMedia(ctx context.Context, identity, gameID, name string) (CoreEntry, error) {
	if !AdmitSlotMediaName("blob", name) {
		return CoreEntry{}, ErrInvalidCoreMedia
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreEntry{}, err
	}
	defer tx.Rollback()
	var source string
	err = tx.QueryRowContext(ctx, `SELECT source_game_id FROM kit_host_entries WHERE identity = ? AND game_id = ?`, identity, gameID).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreEntry{}, ErrCoreEntryConflict
	}
	if err != nil {
		return CoreEntry{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE core_entry_media SET media_name = ? WHERE game_id = ? AND unit = 0`, name, gameID); err != nil {
		return CoreEntry{}, err
	}
	// The update took the mapping away, as for a user's edit.
	if _, err := tx.ExecContext(ctx, `INSERT INTO kit_host_entries(identity,game_id,source_game_id) VALUES (?,?,?)`, identity, gameID, source); err != nil {
		return CoreEntry{}, err
	}
	entry, err := scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
	if err != nil {
		return CoreEntry{}, err
	}
	return entry, tx.Commit()
}

// KitHostPlaySource maps a generated cartridge helper to its scanned title.
// An empty source means a generated bare core has no ordinary library row.
func (s *Store) KitHostPlaySource(ctx context.Context, gameID string) (string, bool, error) {
	var source string
	err := s.db.QueryRowContext(ctx, `SELECT source_game_id FROM kit_host_entries WHERE game_id = ?`, gameID).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return source, err == nil, err
}

// CoreEntryFolderDisc is the scanned disc that an entry starts from its games
// folder, or "" for an entry without one.
func (s *Store) CoreEntryFolderDisc(ctx context.Context, gameID string) (string, error) {
	var source string
	err := s.db.QueryRowContext(ctx, `SELECT source_game_id FROM core_entry_folder_discs WHERE game_id = ?`, gameID).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return source, err
}

// DetachKitHostEntry makes a helper a normal user entry before a settings edit.
func (s *Store) DetachKitHostEntry(ctx context.Context, gameID string) error {
	if protocol.ValidateGameID(gameID) != nil {
		return ErrInvalidCoreEntry
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM kit_host_entries WHERE game_id = ?`, gameID)
	return err
}
