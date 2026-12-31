package catalog

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

func migrateCoreMedia(ctx context.Context, connection *sql.Conn) error {
	if _, err := connection.ExecContext(ctx, schemaV7); err != nil {
		return err
	}
	data, err := hex.DecodeString(strings.Join(strings.Fields(legacyColecoMediaHex), ""))
	if err != nil {
		return fmt.Errorf("decode legacy Coleco media: %w", err)
	}
	media, err := coreMediaIdentity(data)
	if err != nil {
		return err
	}
	if media.MediaID != "ef9443c2787cd02b6d78d233d015b0bbf3fb21d53d1a5890497cdbb7897f053c" {
		return fmt.Errorf("%w: legacy Coleco seed digest mismatch", ErrInvalidCoreMedia)
	}
	if _, err := connection.ExecContext(ctx, `INSERT INTO core_media(media_id, size, data) VALUES (?, ?, ?)`, media.MediaID, media.Size, data); err != nil {
		return err
	}
	_, err = connection.ExecContext(ctx, `UPDATE core_entries SET media_role = 'blob', media_id = ? WHERE core_id = 'fes.coleco'`, media.MediaID)
	return err
}

func migrate(ctx context.Context, connection *sql.Conn) (err error) {
	// A table rebuild must not cascade deletes into child selections. The
	// foreign-key mode can change only outside a transaction, so it is
	// disabled for this connection when a rebuild may be needed and restored
	// afterwards; the migration verifies integrity before it commits.
	var current int
	if err := connection.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("read catalog schema version: %w", err)
	}
	if current < 33 {
		if _, err := connection.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
			return fmt.Errorf("prepare catalog migration: %w", err)
		}
		defer func() {
			if _, restoreErr := connection.ExecContext(context.Background(), "PRAGMA foreign_keys = ON"); restoreErr != nil && err == nil {
				err = fmt.Errorf("restore catalog foreign keys: %w", restoreErr)
			}
		}()
	}
	if _, err := connection.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		return fmt.Errorf("begin catalog migration: %w", err)
	}
	defer func() {
		if err != nil {
			_, _ = connection.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	var version int
	if err := connection.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read catalog schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("catalog schema version %d is newer than supported version %d", version, schemaVersion)
	}
	if version == 0 {
		if _, err := connection.ExecContext(ctx, schemaV1); err != nil {
			return fmt.Errorf("apply catalog schema version 1: %w", err)
		}
		version = 1
	}
	if version == 1 {
		if _, err := connection.ExecContext(ctx, schemaV2); err != nil {
			return fmt.Errorf("apply catalog schema version 2: %w", err)
		}
		version = 2
	}
	if version == 2 {
		if _, err := connection.ExecContext(ctx, schemaV3); err != nil {
			return fmt.Errorf("apply catalog schema version 3: %w", err)
		}
		if err := rewriteSearchText(ctx, connection); err != nil {
			return fmt.Errorf("fold catalog search text: %w", err)
		}
		version = 3
	}
	if version == 3 {
		if _, err := connection.ExecContext(ctx, schemaV4); err != nil {
			return fmt.Errorf("apply catalog schema version 4: %w", err)
		}
		if err := rewriteDumpFields(ctx, connection); err != nil {
			return fmt.Errorf("backfill catalog dump fields: %w", err)
		}
		version = 4
	}
	if version == 4 {
		if _, err := connection.ExecContext(ctx, schemaV5); err != nil {
			return fmt.Errorf("apply catalog schema version 5: %w", err)
		}
		version = 5
	}
	if version == 5 {
		if _, err := connection.ExecContext(ctx, schemaV6); err != nil {
			return fmt.Errorf("apply catalog schema version 6: %w", err)
		}
		version = 6
	}
	if version == 6 {
		if err := migrateCoreMedia(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 7: %w", err)
		}
		version = 7
	}
	if version == 7 {
		if _, err := connection.ExecContext(ctx, schemaV8); err != nil {
			return fmt.Errorf("apply catalog schema version 8: %w", err)
		}
		version = 8
	}
	if version == 8 {
		if _, err := connection.ExecContext(ctx, schemaV9); err != nil {
			return fmt.Errorf("apply catalog schema version 9: %w", err)
		}
		version = 9
	}
	if version == 9 {
		if _, err := connection.ExecContext(ctx, schemaV10); err != nil {
			return fmt.Errorf("apply catalog schema version 10: %w", err)
		}
		version = 10
	}
	if version == 10 {
		if _, err := connection.ExecContext(ctx, schemaV11); err != nil {
			return fmt.Errorf("apply catalog schema version 11: %w", err)
		}
		version = 11
	}
	if version == 11 {
		if _, err := connection.ExecContext(ctx, schemaV12); err != nil {
			return fmt.Errorf("apply catalog schema version 12: %w", err)
		}
		version = 12
	}
	if version == 12 {
		if _, err := connection.ExecContext(ctx, schemaV13); err != nil {
			return fmt.Errorf("apply catalog schema version 13: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 13: %w", err)
		}
		version = 13
	}
	if version == 13 {
		if _, err := connection.ExecContext(ctx, schemaV14); err != nil {
			return fmt.Errorf("apply catalog schema version 14: %w", err)
		}
		version = 14
	}
	if version == 14 {
		if _, err := connection.ExecContext(ctx, schemaV15); err != nil {
			return fmt.Errorf("apply catalog schema version 15: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 15: %w", err)
		}
		version = 15
	}
	if version == 15 {
		if _, err := connection.ExecContext(ctx, schemaV16); err != nil {
			return fmt.Errorf("apply catalog schema version 16: %w", err)
		}
		version = 16
	}
	if version == 16 {
		if _, err := connection.ExecContext(ctx, schemaV17); err != nil {
			return fmt.Errorf("apply catalog schema version 17: %w", err)
		}
		version = 17
	}
	if version == 17 {
		if _, err := connection.ExecContext(ctx, schemaV18); err != nil {
			return fmt.Errorf("apply catalog schema version 18: %w", err)
		}
		version = 18
	}
	if version == 18 {
		if _, err := connection.ExecContext(ctx, schemaV19); err != nil {
			return fmt.Errorf("apply catalog schema version 19: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 19: %w", err)
		}
		version = 19
	}
	if version == 19 {
		if _, err := connection.ExecContext(ctx, schemaV20); err != nil {
			return fmt.Errorf("apply catalog schema version 20: %w", err)
		}
		version = 20
	}
	if version == 20 {
		if _, err := connection.ExecContext(ctx, schemaV21); err != nil {
			return fmt.Errorf("apply catalog schema version 21: %w", err)
		}
		version = 21
	}
	if version == 21 {
		if _, err := connection.ExecContext(ctx, schemaV22); err != nil {
			return fmt.Errorf("apply catalog schema version 22: %w", err)
		}
		version = 22
	}
	if version == 22 {
		if _, err := connection.ExecContext(ctx, schemaV23); err != nil {
			return fmt.Errorf("apply catalog schema version 23: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 23: %w", err)
		}
		version = 23
	}
	if version == 23 {
		if _, err := connection.ExecContext(ctx, schemaV24); err != nil {
			return fmt.Errorf("apply catalog schema version 24: %w", err)
		}
		version = 24
	}
	if version == 24 {
		if _, err := connection.ExecContext(ctx, schemaV25); err != nil {
			return fmt.Errorf("apply catalog schema version 25: %w", err)
		}
		version = 25
	}
	if version == 25 {
		if _, err := connection.ExecContext(ctx, schemaV26); err != nil {
			return fmt.Errorf("apply catalog schema version 26: %w", err)
		}
		version = 26
	}
	if version == 26 {
		if _, err := connection.ExecContext(ctx, schemaV27); err != nil {
			return fmt.Errorf("apply catalog schema version 27: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 27: %w", err)
		}
		version = 27
	}
	if version == 27 {
		if _, err := connection.ExecContext(ctx, schemaV28); err != nil {
			return fmt.Errorf("apply catalog schema version 28: %w", err)
		}
		version = 28
	}
	if version == 28 {
		if _, err := connection.ExecContext(ctx, schemaV29); err != nil {
			return fmt.Errorf("apply catalog schema version 29: %w", err)
		}
		version = 29
	}
	if version == 29 {
		if err := migrateGameKeys(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 30: %w", err)
		}
		version = 30
	}
	if version == 30 {
		if _, err := connection.ExecContext(ctx, schemaV31); err != nil {
			return fmt.Errorf("apply catalog schema version 31: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 31: %w", err)
		}
		version = 31
	}
	if version == 31 {
		if _, err := connection.ExecContext(ctx, schemaV32); err != nil {
			return fmt.Errorf("apply catalog schema version 32: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 32: %w", err)
		}
		version = 32
	}
	if version == 32 {
		if _, err := connection.ExecContext(ctx, schemaV33); err != nil {
			return fmt.Errorf("apply catalog schema version 33: %w", err)
		}
		if err := foreignKeyCheck(ctx, connection); err != nil {
			return fmt.Errorf("apply catalog schema version 33: %w", err)
		}
		version = 33
	}
	if version == 33 {
		if _, err := connection.ExecContext(ctx, schemaV34); err != nil {
			return fmt.Errorf("apply catalog schema version 34: %w", err)
		}
		version = 34
	}
	if version == 34 {
		if _, err := connection.ExecContext(ctx, schemaV35); err != nil {
			return fmt.Errorf("apply catalog schema version 35: %w", err)
		}
	}
	if _, err := connection.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit catalog migration: %w", err)
	}
	return nil
}

func foreignKeyCheck(ctx context.Context, connection *sql.Conn) error {
	rows, err := connection.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("foreign key integrity violated")
	}
	return rows.Err()
}

func rewriteSearchText(ctx context.Context, connection *sql.Conn) error {
	rows, err := connection.QueryContext(ctx, `SELECT game_id, title, system FROM games`)
	if err != nil {
		return err
	}
	type row struct {
		id, title, system string
	}
	games := make([]row, 0)
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.title, &item.system); err != nil {
			_ = rows.Close()
			return err
		}
		games = append(games, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, game := range games {
		if _, err := connection.ExecContext(ctx, `UPDATE games SET search_text = ? WHERE game_id = ?`,
			searchDocument(game.id, game.title, protocol.System(game.system)), game.id); err != nil {
			return err
		}
	}
	return nil
}

func migrateGameKeys(ctx context.Context, connection *sql.Conn) error {
	var present int
	if err := connection.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('games') WHERE name = 'game_key'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := connection.ExecContext(ctx, `ALTER TABLE games ADD COLUMN game_key TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if err := backfillGameKeys(ctx, connection); err != nil {
		return fmt.Errorf("backfill game keys: %w", err)
	}
	_, err := connection.ExecContext(ctx, schemaV30)
	return err
}

func backfillGameKeys(ctx context.Context, connection *sql.Conn) error {
	rows, err := connection.QueryContext(ctx, `SELECT game_id, COALESCE(NULLIF(canonical_title, ''), title) FROM games`)
	if err != nil {
		return err
	}
	type row struct{ id, title string }
	games := make([]row, 0)
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.title); err != nil {
			_ = rows.Close()
			return err
		}
		games = append(games, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, game := range games {
		if _, err := connection.ExecContext(ctx, `UPDATE games SET game_key = ? WHERE game_id = ?`,
			storedGameKey(game.id, game.title), game.id); err != nil {
			return err
		}
	}
	return nil
}

func rewriteDumpFields(ctx context.Context, connection *sql.Conn) error {
	rows, err := connection.QueryContext(ctx, `SELECT game_id, title, system, search_aliases, modified_ns FROM games`)
	if err != nil {
		return err
	}
	type row struct {
		id, title, system, aliases string
		modified                   int64
	}
	games := make([]row, 0)
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.id, &item.title, &item.system, &item.aliases, &item.modified); err != nil {
			_ = rows.Close()
			return err
		}
		games = append(games, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, game := range games {
		dump := ParseDump(game.title)
		system := protocol.System(game.system)
		aliases := SeededSearchAliases(dump.CanonicalTitle, game.title, game.aliases)
		if _, err := connection.ExecContext(ctx, `
			UPDATE games SET canonical_title = ?, region = ?, revision = ?, dump_flags = ?, group_key = ?,
			  first_seen_ns = CASE WHEN first_seen_ns = 0 THEN ? ELSE first_seen_ns END,
			  search_aliases = ?, search_text = ?
			WHERE game_id = ?`,
			dump.CanonicalTitle, dump.Region, dump.Revision, dump.FlagString(), GroupKey(system, dump.CanonicalTitle),
			game.modified, aliases, dumpSearchDocument(game.id, game.title, dump.CanonicalTitle, aliases, system), game.id,
		); err != nil {
			return err
		}
	}
	return nil
}
