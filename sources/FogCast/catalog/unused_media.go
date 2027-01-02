package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UnusedMediaGrace is how long a freshly imported object is kept even though
// no title uses it yet. Importing returns a digest that a separate request
// then binds; cleanup must not remove the bytes in between.
const UnusedMediaGrace = 15 * time.Minute

// mediaUnused holds for an object m that no title, ROM selection, expansion,
// video part, saved program, disk set or remote origin uses, and that was not
// imported within the grace period (?1 is the cutoff in Unix nanoseconds).
const mediaUnused = mediaUnreferenced + `
 AND NOT EXISTS (SELECT 1 FROM core_media_imports i WHERE i.media_id = m.media_id AND i.imported_ns > ?1)`

// MediaStorage is the library's stored media and the catalog file's size.
// Media bytes are logical content sizes. CatalogBytes is the database's page
// total; FreeBytes of it are free pages that later imports reuse first.
// Media files (images over 2 GiB) count only in MediaBytes and UnusedBytes.
type MediaStorage struct {
	MediaObjects  int64 `json:"media_objects"`
	MediaBytes    int64 `json:"media_bytes"`
	UnusedObjects int64 `json:"unused_objects"`
	UnusedBytes   int64 `json:"unused_bytes"`
	CatalogBytes  int64 `json:"catalog_bytes"`
	FreeBytes     int64 `json:"free_bytes"`
}

// UnusedMediaCleanup reports what RemoveUnusedMedia deleted. The database
// keeps a few freed pages for later imports and gives back a large amount, see
// shrinkDatabase. Media files are deleted and do free their disk space.
type UnusedMediaCleanup struct {
	DeletedObjects int64        `json:"deleted_objects"`
	DeletedBytes   int64        `json:"deleted_bytes"`
	Storage        MediaStorage `json:"storage"`
}

// Every change of kit software copies the whole catalog file, free pages too,
// within a fixed time, so the free pages of one large image can make it fail.
// Shrinking copies the pages in use, which the second limit keeps short.
const (
	shrinkFreeBytes = 32 << 20
	shrinkUsedBytes = 64 << 20
)

// shrinkDatabase returns free pages to the file system when there are many and
// little else to copy, and updates usage. The removal before it is committed,
// so a failure, such as another process holding the catalog, changes nothing
// and the next cleanup tries again.
func (s *Store) shrinkDatabase(ctx context.Context, usage *MediaStorage) {
	if usage.FreeBytes < shrinkFreeBytes || usage.CatalogBytes-usage.FreeBytes > shrinkUsedBytes {
		return
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
		return
	}
	// The file itself gets shorter when the write-ahead log is copied into it.
	var busy, frames, copied int
	_ = s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied)
	if after, err := s.MediaStorage(ctx); err == nil {
		*usage = after
	}
}

func (s *Store) graceCutoff() int64 {
	return s.now().Add(-UnusedMediaGrace).UnixNano()
}

func readMediaStorage(ctx context.Context, q coreMediaQuerier, cutoff int64) (MediaStorage, error) {
	var usage MediaStorage
	if err := q.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(size),0) FROM core_media`).Scan(&usage.MediaObjects, &usage.MediaBytes); err != nil {
		return usage, err
	}
	if err := q.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(m.size),0) FROM core_media m WHERE `+mediaUnused, cutoff).Scan(&usage.UnusedObjects, &usage.UnusedBytes); err != nil {
		return usage, err
	}
	var pageSize, pages, free int64
	if err := q.QueryRowContext(ctx, `SELECT page_size FROM pragma_page_size`).Scan(&pageSize); err != nil {
		return usage, err
	}
	if err := q.QueryRowContext(ctx, `SELECT page_count FROM pragma_page_count`).Scan(&pages); err != nil {
		return usage, err
	}
	if err := q.QueryRowContext(ctx, `SELECT freelist_count FROM pragma_freelist_count`).Scan(&free); err != nil {
		return usage, err
	}
	usage.CatalogBytes, usage.FreeBytes = pages*pageSize, free*pageSize
	return usage, nil
}

// MediaStorage reads one consistent snapshot without reserving the writer.
func (s *Store) MediaStorage(ctx context.Context) (usage MediaStorage, err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return usage, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return usage, err
	}
	defer func() {
		if err != nil {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if usage, err = readMediaStorage(ctx, conn, s.graceCutoff()); err != nil {
		return MediaStorage{}, err
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	return usage, err
}

// RemoveUnusedMedia deletes every object that is unused under the writer
// transaction, so a title bound in another process either lands first and
// keeps its bytes or finds them gone and fails its own transaction.
func (s *Store) RemoveUnusedMedia(ctx context.Context) (UnusedMediaCleanup, error) {
	var result UnusedMediaCleanup
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	cutoff := s.graceCutoff()
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(m.size),0) FROM core_media m WHERE `+mediaUnused, cutoff).Scan(&result.DeletedObjects, &result.DeletedBytes); err != nil {
		return UnusedMediaCleanup{}, err
	}
	// Chunks, provenance and import times cascade with their object.
	if _, err := tx.ExecContext(ctx, `DELETE FROM core_media AS m WHERE `+mediaUnused, cutoff); err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("remove unused media: %w", err)
	}
	if result.Storage, err = readMediaStorage(ctx, tx, cutoff); err != nil {
		return UnusedMediaCleanup{}, err
	}
	if err := tx.Commit(); err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("commit unused media cleanup: %w", err)
	}
	s.shrinkDatabase(ctx, &result.Storage)
	return result, s.removeOrphanMediaFiles(ctx)
}

// RemoveUnusedMediaObject deletes one object by its media ID under the same
// rule as RemoveUnusedMedia. An object in use, or imported within the grace
// period, is ErrCoreMediaInUse and stays.
func (s *Store) RemoveUnusedMediaObject(ctx context.Context, mediaID string) (UnusedMediaCleanup, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	defer tx.Rollback()
	result := UnusedMediaCleanup{DeletedObjects: 1}
	err = tx.QueryRowContext(ctx, `SELECT size FROM core_media WHERE media_id = ?`, mediaID).Scan(&result.DeletedBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return UnusedMediaCleanup{}, ErrCoreMediaNotFound
	}
	if err != nil {
		return UnusedMediaCleanup{}, err
	}
	cutoff := s.graceCutoff()
	deleted, err := tx.ExecContext(ctx, `DELETE FROM core_media AS m WHERE `+mediaUnused+` AND m.media_id = ?2`, cutoff, mediaID)
	if err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("remove unused media object: %w", err)
	}
	if count, err := deleted.RowsAffected(); err != nil {
		return UnusedMediaCleanup{}, err
	} else if count == 0 {
		return UnusedMediaCleanup{}, ErrCoreMediaInUse
	}
	if result.Storage, err = readMediaStorage(ctx, tx, cutoff); err != nil {
		return UnusedMediaCleanup{}, err
	}
	if err := tx.Commit(); err != nil {
		return UnusedMediaCleanup{}, fmt.Errorf("commit unused media removal: %w", err)
	}
	s.shrinkDatabase(ctx, &result.Storage)
	return result, s.removeOrphanMediaFiles(ctx)
}
