package catalog

import (
	"context"
	"database/sql"
	"errors"
	"github.com/fes-system/fes/sources/software/protocol"
	"io"
	"strings"
)

var ErrInvalidCoreROM = errors.New("catalog ROM selection is invalid")

type CoreEntryROM struct {
	GameID         string `json:"game_id"`
	PackageID      string `json:"package_id,omitempty"`
	ROMID          string `json:"rom_id,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	SourceSize     int64  `json:"source_size,omitempty"`
	BundledDefault bool   `json:"bundled_default,omitempty"`
}

func (s *Store) CoreEntryROM(ctx context.Context, gameID, romID string) (CoreEntryROM, error) {
	if protocol.ValidateGameID(gameID) != nil || strings.TrimSpace(romID) == "" {
		return CoreEntryROM{}, ErrInvalidCoreEntry
	}
	result := CoreEntryROM{GameID: gameID}
	err := s.db.QueryRowContext(ctx, `SELECT package_id,rom_id,media_id,source_size FROM core_entry_roms WHERE game_id=? AND rom_id=?`, gameID, romID).Scan(&result.PackageID, &result.ROMID, &result.MediaID, &result.SourceSize)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	return result, err
}

// CoreFirmware is the media last chosen for romID, sourceSize bytes long, in
// any title of coreID, or "". The rowid orders the choices: selectCoreEntryROM
// writes a changed choice as a new row.
func (s *Store) CoreFirmware(ctx context.Context, coreID, romID string, sourceSize int64) (string, error) {
	var mediaID string
	err := s.db.QueryRowContext(ctx, `SELECT r.media_id FROM core_entry_roms r
		JOIN core_entries e ON e.game_id = r.game_id
		WHERE e.core_id = ? AND r.rom_id = ? AND r.source_size = ?
		ORDER BY r.rowid DESC LIMIT 1`, coreID, romID, sourceSize).Scan(&mediaID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return mediaID, err
}

// SelectCoreEntryROM binds an existing immutable binary to an exact package and
// named requirement. The expected digest prevents overwriting concurrent edits.
func (s *Store) SelectCoreEntryROM(ctx context.Context, gameID, packageID, romID string, sourceSize int64, expected, mediaID string) (CoreEntryROM, error) {
	return s.selectCoreEntryROM(ctx, gameID, packageID, romID, sourceSize, expected, mediaID, false)
}

// SelectCoreEntryFirmware is SelectCoreEntryROM for a machine's firmware.
// Firmware completes an entry the kit host made for a folder game rather
// than editing it, so the entry stays the kit host's: the game's next start
// finds it, with its firmware and saves, instead of making a new one.
func (s *Store) SelectCoreEntryFirmware(ctx context.Context, gameID, packageID, romID string, sourceSize int64, expected, mediaID string) (CoreEntryROM, error) {
	return s.selectCoreEntryROM(ctx, gameID, packageID, romID, sourceSize, expected, mediaID, true)
}

func (s *Store) selectCoreEntryROM(ctx context.Context, gameID, packageID, romID string, sourceSize int64, expected, mediaID string, firmware bool) (CoreEntryROM, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(packageID) != nil || strings.TrimSpace(romID) == "" || sourceSize < 1 || sourceSize > MaxCoreMediaBytes || (expected != "" && protocol.ValidateDigest(expected) != nil) || (mediaID != "" && protocol.ValidateDigest(mediaID) != nil) {
		return CoreEntryROM{}, ErrInvalidCoreROM
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreEntryROM{}, err
	}
	defer tx.Rollback()
	var selected string
	err = tx.QueryRowContext(ctx, `SELECT package_id FROM core_entries WHERE game_id=?`, gameID).Scan(&selected)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreEntryROM{}, ErrCoreEntryNotFound
	}
	if err != nil {
		return CoreEntryROM{}, err
	}
	if selected != packageID {
		return CoreEntryROM{}, ErrCoreEntryConflict
	}
	current := ""
	err = tx.QueryRowContext(ctx, `SELECT media_id FROM core_entry_roms WHERE game_id=? AND rom_id=?`, gameID, romID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CoreEntryROM{}, err
	}
	if current != expected {
		return CoreEntryROM{}, ErrCoreEntryConflict
	}
	identity, source := "", ""
	if firmware {
		err = tx.QueryRowContext(ctx, `SELECT identity, source_game_id FROM kit_host_entries WHERE game_id=?`, gameID).Scan(&identity, &source)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CoreEntryROM{}, err
		}
	}
	result := CoreEntryROM{GameID: gameID}
	if mediaID == "" {
		_, err = tx.ExecContext(ctx, `DELETE FROM core_entry_roms WHERE game_id=? AND rom_id=?`, gameID, romID)
	} else {
		media, verifyErr := s.verifyCoreMedia(ctx, tx, mediaID, io.Discard)
		if verifyErr != nil {
			return CoreEntryROM{}, verifyErr
		}
		if media.Size != sourceSize {
			return CoreEntryROM{}, ErrInvalidCoreROM
		}
		if current != "" && current != mediaID {
			// A new row makes this the core's latest choice (CoreFirmware).
			if _, err = tx.ExecContext(ctx, `DELETE FROM core_entry_roms WHERE game_id=? AND rom_id=?`, gameID, romID); err != nil {
				return CoreEntryROM{}, err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO core_entry_roms(game_id,package_id,rom_id,media_id,source_size) VALUES(?,?,?,?,?) ON CONFLICT(game_id,rom_id) DO UPDATE SET package_id=excluded.package_id,media_id=excluded.media_id,source_size=excluded.source_size`, gameID, packageID, romID, mediaID, sourceSize)
		result = CoreEntryROM{GameID: gameID, PackageID: packageID, ROMID: romID, MediaID: mediaID, SourceSize: sourceSize}
	}
	if err != nil {
		return CoreEntryROM{}, err
	}
	if identity != "" {
		// The write's trigger took the mapping away, as for a user's edit.
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO kit_host_entries(identity,game_id,source_game_id) VALUES (?,?,?)`, identity, gameID, source); err != nil {
			return CoreEntryROM{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return CoreEntryROM{}, err
	}
	return result, nil
}
