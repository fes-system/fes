package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// Hard disk images larger than databaseMediaLimit are files in the directory
// <catalog>.media, named <media ID>.img. Their core_media row has no chunks.
// Import checks the digest and the kit checks it again when it stages the
// image, so other reads check only the file's size. Media in the database are
// hashed at each selection and launch, at about 10 MB/s on a kit. Images of up
// to 2 GiB imported by older hosts are still in the database; importing one
// again moves it to a file.
const (
	databaseMediaLimit = MaxCoreMediaBytes
	mediaFileSuffix    = ".img"
	mediaImportPrefix  = ".import-"
	// abandonedImportAge is how long an unfinished import file goes without a
	// write before cleanup takes it for the rest of a crash.
	abandonedImportAge = time.Hour
)

func (s *Store) mediaFilePath(id string) string {
	return filepath.Join(s.mediaDirectory, id+mediaFileSuffix)
}

// mediaFile may be closed twice, like a coreMediaSnapshot: an upload closes its
// request body, and the launch that opened the file closes it again.
type mediaFile struct {
	*os.File
	once sync.Once
	err  error
}

func (f *mediaFile) Close() error {
	f.once.Do(func() { f.err = f.File.Close() })
	return f.err
}

// openMediaFile opens a media file whose length is the recorded one.
func (s *Store) openMediaFile(id string, size int64) (*mediaFile, error) {
	if s.mediaDirectory == "" {
		return nil, ErrCoreMediaNotFound
	}
	file, err := os.Open(s.mediaFilePath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: its file is missing from %s; import the image again", ErrCoreMediaNotFound, s.mediaDirectory)
	}
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && (!info.Mode().IsRegular() || info.Size() != size) {
		err = fmt.Errorf("%w: its file has another size; import the image again", ErrInvalidCoreMedia)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return &mediaFile{File: file}, nil
}

// importMediaFile stores a body as a media file. Importing the same bytes
// again replaces the file, which also repairs a damaged one.
func (s *Store) importMediaFile(ctx context.Context, size int64, body io.Reader) (media CoreMedia, created bool, err error) {
	if s.mediaDirectory == "" {
		return CoreMedia{}, false, fmt.Errorf("%w: an in-memory catalog holds no media files", ErrInvalidCoreMedia)
	}
	if body == nil {
		return CoreMedia{}, false, ErrInvalidCoreMedia
	}
	if err := os.MkdirAll(s.mediaDirectory, 0o700); err != nil {
		return CoreMedia{}, false, err
	}
	if err := s.removeOrphanMediaFiles(ctx); err != nil {
		return CoreMedia{}, false, err
	}
	file, err := os.CreateTemp(s.mediaDirectory, mediaImportPrefix+"*")
	if err != nil {
		return CoreMedia{}, false, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	hash := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(file, hash), io.LimitReader(coreMediaContextReader{ctx, body}, size+1), make([]byte, 1<<20))
	if err != nil {
		return CoreMedia{}, false, err
	}
	if n != size {
		return CoreMedia{}, false, fmt.Errorf("%w: body length differs from declared size", ErrInvalidCoreMedia)
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return CoreMedia{}, false, err
	}
	media = CoreMedia{MediaID: fmt.Sprintf("%x", hash.Sum(nil)), Size: size}
	// The writer reservation keeps cleanup from seeing the file without its row.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreMedia{}, false, err
	}
	defer tx.Rollback()
	if err := os.Rename(file.Name(), s.mediaFilePath(media.MediaID)); err != nil {
		return CoreMedia{}, false, err
	}
	if directory, err := os.Open(s.mediaDirectory); err == nil {
		// Best effort: the renamed file should outlast a power cut like its row.
		_ = directory.Sync()
		_ = directory.Close()
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO core_media(media_id, size, data) VALUES (?, ?, X'') ON CONFLICT(media_id) DO NOTHING`, media.MediaID, size)
	if err != nil {
		return CoreMedia{}, false, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return CoreMedia{}, false, err
	}
	if changed == 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM core_media_chunks WHERE media_id = ?`, media.MediaID); err != nil {
			return CoreMedia{}, false, err
		}
	}
	if err := s.recordMediaImport(ctx, tx, media.MediaID); err != nil {
		return CoreMedia{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return CoreMedia{}, false, err
	}
	return media, changed == 1, nil
}

func (s *Store) recordMediaImport(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO core_media_imports(media_id, imported_ns) VALUES (?, ?)
  ON CONFLICT(media_id) DO UPDATE SET imported_ns = excluded.imported_ns`, id, s.now().UnixNano())
	return err
}

// removeOrphanMediaFiles deletes media files without a row, and imports that
// were abandoned. Rows go first, in a committed transaction, so a crash in
// between leaves a file to delete here and never a row without its file.
func (s *Store) removeOrphanMediaFiles(ctx context.Context) error {
	if s.mediaDirectory == "" {
		return nil
	}
	entries, err := os.ReadDir(s.mediaDirectory)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	// Holds the writer, so no import is between its file and its row.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range entries {
		path := filepath.Join(s.mediaDirectory, entry.Name())
		if strings.HasPrefix(entry.Name(), mediaImportPrefix) {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > abandonedImportAge {
				_ = os.Remove(path)
			}
			continue
		}
		id, ok := strings.CutSuffix(entry.Name(), mediaFileSuffix)
		if !ok || protocol.ValidateDigest(id) != nil {
			continue
		}
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_media WHERE media_id = ?)`, id).Scan(&held); err != nil {
			return err
		}
		if !held {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
