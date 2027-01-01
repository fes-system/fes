package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	MaxCoreMediaBytes = protocol.MaxStreamContentBytes
	// MaxHardDiskMediaBytes bounds only the hard-disk role's imports (up to
	// 128 GiB less a sector for DE25 cores that take large images); every
	// other role keeps MaxCoreMediaBytes and its own contract limits.
	MaxHardDiskMediaBytes = protocol.AtaDiskLargeMaxBytes
	// MaxCdMediaBytes bounds the cd role's imports (2048 B to 900 MiB for
	// ATAPI CD-ROM images).
	MaxCdMediaBytes        = protocol.AtapiCdMaxBytes
	CoreMediaChunkBytes    = 64 << 10
	legacyCoreMediaBytes   = 16 << 10
	maxRemoteCassetteBytes = 16 << 10
	maxOverrideCylinders   = 16383
)

var (
	ErrInvalidCoreMedia  = errors.New("catalog core media is invalid")
	ErrCoreMediaNotFound = errors.New("catalog core media not found")
	ErrCoreMediaInUse    = errors.New("catalog core media is in use")
)

// CoreMedia describes immutable, content-addressed bytes. It exposes no path.
type CoreMedia struct {
	MediaID string `json:"media_id"`
	Size    int64  `json:"size"`
}

// coreMediaIdentity is used only for the immutable schema 7 seed.
func coreMediaIdentity(data []byte) (CoreMedia, error) {
	if len(data) < 1 || len(data) > legacyCoreMediaBytes {
		return CoreMedia{}, ErrInvalidCoreMedia
	}
	return CoreMedia{MediaID: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}, nil
}

// ImportCoreMedia is the allocating compatibility helper.
func (s *Store) ImportCoreMedia(ctx context.Context, data []byte) (CoreMedia, bool, error) {
	if len(data) < 1 || int64(len(data)) > protocol.MaxContentBytes {
		return CoreMedia{}, false, ErrInvalidCoreMedia
	}
	return s.ImportCoreMediaStream(ctx, int64(len(data)), bytes.NewReader(bytes.Clone(data)))
}

type coreMediaSnapshot struct {
	file     *os.File
	unlinked bool
	once     sync.Once
	closeErr error
}

// memorySnapshotBytes is the largest media copied through the temporary
// directory, which is in RAM on a kit. A larger copy goes to the media files'
// directory: a kit's RAM can't hold a large hard disk image.
const memorySnapshotBytes = 64 << 20

func (s *Store) newCoreMediaSnapshot(size int64) (*coreMediaSnapshot, error) {
	if size <= memorySnapshotBytes || s.mediaDirectory == "" {
		file, err := os.CreateTemp("", "fogcast-core-media-*")
		if err != nil {
			return nil, err
		}
		return &coreMediaSnapshot{file: file}, nil
	}
	if err := os.MkdirAll(s.mediaDirectory, 0o700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(s.mediaDirectory, mediaImportPrefix+"*")
	if err != nil {
		return nil, err
	}
	// Without its name the file goes when it is closed, also in a crash. A
	// system that keeps an open file's name removes it in Close.
	return &coreMediaSnapshot{file: file, unlinked: os.Remove(file.Name()) == nil}, nil
}
func (s *coreMediaSnapshot) Read(p []byte) (int, error) { return s.file.Read(p) }
func (s *coreMediaSnapshot) Close() error {
	s.once.Do(func() {
		s.closeErr = s.file.Close()
		if !s.unlinked {
			s.closeErr = errors.Join(s.closeErr, os.Remove(s.file.Name()))
		}
	})
	return s.closeErr
}

type coreMediaContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r coreMediaContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if canceled := r.ctx.Err(); canceled != nil {
		return n, canceled
	}
	return n, err
}

// ImportCoreMediaStream snapshots and hashes the exact body before reserving a
// database writer. Memory usage is bounded by the chunk size.
func (s *Store) ImportCoreMediaStream(ctx context.Context, size int64, body io.Reader) (CoreMedia, bool, error) {
	return s.importCoreMediaStream(ctx, size, body, MaxCoreMediaBytes, false, nil)
}

// ImportRemoteCassetteStream records provenance only when the verified object
// was newly created by the remote import. Existing bytes may be local imports.
func (s *Store) ImportRemoteCassetteStream(ctx context.Context, size int64, body io.Reader) (CoreMedia, bool, error) {
	return s.importCoreMediaStream(ctx, size, body, maxRemoteCassetteBytes, true, nil)
}

// ImportHardDiskMediaStream imports a raw hard-disk image: at least 1 MiB in
// whole 512-byte sectors. Past databaseMediaLimit it becomes a file beside the
// database.
func (s *Store) ImportHardDiskMediaStream(ctx context.Context, size int64, body io.Reader) (CoreMedia, bool, error) {
	if !protocol.AdmitHardDiskImportSize(size) {
		return CoreMedia{}, false, ErrInvalidCoreMedia
	}
	if size > s.databaseMediaLimit {
		return s.importMediaFile(ctx, size, body)
	}
	return s.importCoreMediaStream(ctx, size, body, s.databaseMediaLimit, false, nil)
}

// ImportCdMediaStream imports an ATAPI CD-ROM image (raw .iso or FESCD01 .cue/.bin container): 2048 bytes to 900 MiB.
func (s *Store) ImportCdMediaStream(ctx context.Context, size int64, body io.Reader) (CoreMedia, bool, error) {
	if !protocol.AdmitAtapiCdSize(size) {
		return CoreMedia{}, false, ErrInvalidCoreMedia
	}
	return s.importCoreMediaStream(ctx, size, body, MaxCdMediaBytes, false, validateCdSnapshot)
}

func validateCdSnapshot(file *os.File, size int64) error {
	headLen := min(size, int64(protocol.FesCdHeaderBytes))
	buf := make([]byte, headLen)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.ReadFull(file, buf); err != nil {
		return ErrInvalidCoreMedia
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if len(buf) >= len(protocol.FesCdMagic) && string(buf[:len(protocol.FesCdMagic)]) == protocol.FesCdMagic {
		if protocol.ValidateFesCdHeader(buf, size) != nil {
			return ErrInvalidCoreMedia
		}
		return nil
	}
	if size%int64(protocol.AtapiCdSectorBytes) != 0 {
		return ErrInvalidCoreMedia
	}
	return nil
}

func (s *Store) importCoreMediaStream(ctx context.Context, size int64, body io.Reader, limit int64, remote bool, validate func(*os.File, int64) error) (resultMedia CoreMedia, created bool, err error) {
	if size < 1 || size > limit || body == nil {
		return CoreMedia{}, false, ErrInvalidCoreMedia
	}
	if err := ctx.Err(); err != nil {
		return CoreMedia{}, false, err
	}
	snapshot, err := s.newCoreMediaSnapshot(size)
	if err != nil {
		return CoreMedia{}, false, err
	}
	defer func() { err = errors.Join(err, snapshot.Close()) }()
	hash := sha256.New()
	buffer := make([]byte, CoreMediaChunkBytes)
	n, err := io.CopyBuffer(io.MultiWriter(snapshot.file, hash), io.LimitReader(coreMediaContextReader{ctx, body}, size+1), buffer)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return CoreMedia{}, false, err
		}
		return CoreMedia{}, false, errors.Join(ErrInvalidCoreMedia, err)
	}
	if n != size {
		return CoreMedia{}, false, fmt.Errorf("%w: body length differs from declared size", ErrInvalidCoreMedia)
	}
	if err := ctx.Err(); err != nil {
		return CoreMedia{}, false, err
	}
	media := CoreMedia{MediaID: fmt.Sprintf("%x", hash.Sum(nil)), Size: size}
	if validate != nil {
		if err := validate(snapshot.file, size); err != nil {
			return CoreMedia{}, false, err
		}
	}
	if _, err := snapshot.file.Seek(0, io.SeekStart); err != nil {
		return CoreMedia{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreMedia{}, false, err
	}
	defer tx.Rollback()
	if remote {
		// A second remote fetch is not a local adoption. Checking under the
		// immediate writer reservation avoids firing the local-import trigger
		// for deduplicated remote content. Unknown existing content stays
		// unclassified rather than acquiring remote-only provenance.
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_media WHERE media_id = ?)`, media.MediaID).Scan(&exists); err != nil {
			return CoreMedia{}, false, err
		}
		if exists != 0 {
			if _, err := s.verifyCoreMedia(ctx, tx, media.MediaID, io.Discard); err != nil {
				return CoreMedia{}, false, err
			}
			if err := tx.Commit(); err != nil {
				return CoreMedia{}, false, err
			}
			return media, false, nil
		}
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
		if _, err := s.verifyCoreMedia(ctx, tx, media.MediaID, io.Discard); err != nil {
			return CoreMedia{}, false, err
		}
	} else {
		for index, remaining := 0, size; remaining > 0; index++ {
			if err := ctx.Err(); err != nil {
				return CoreMedia{}, false, err
			}
			count := min(int64(len(buffer)), remaining)
			if _, err := io.ReadFull(snapshot.file, buffer[:count]); err != nil {
				return CoreMedia{}, false, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO core_media_chunks(media_id, chunk_index, data) VALUES (?, ?, ?)`, media.MediaID, index, buffer[:count]); err != nil {
				return CoreMedia{}, false, err
			}
			remaining -= count
		}
	}
	if remote && changed == 1 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO remote_cached_media(media_id) VALUES (?)`, media.MediaID); err != nil {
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

type coreMediaQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// verifyCoreMedia writes only to private sinks. Callers must hold a transaction.
// Every payload expression is bounded in SQL before the driver materializes it.
// A media file is not read: only its presence and size are checked, and dst
// gets nothing.
func (s *Store) verifyCoreMedia(ctx context.Context, q coreMediaQuerier, id string, dst io.Writer) (CoreMedia, error) {
	if protocol.ValidateDigest(id) != nil {
		return CoreMedia{}, ErrInvalidCoreMedia
	}
	var size, legacySize int64
	var legacy []byte
	err := q.QueryRowContext(ctx, `SELECT size,
  CASE WHEN typeof(data) = 'blob' THEN length(data) ELSE -1 END,
  CASE WHEN typeof(data) = 'blob' AND length(data) BETWEEN 1 AND ? AND length(data) = size THEN data ELSE NULL END
  FROM core_media WHERE media_id = ?`, legacyCoreMediaBytes, id).Scan(&size, &legacySize, &legacy)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreMedia{}, ErrCoreMediaNotFound
	}
	if err != nil {
		return CoreMedia{}, err
	}
	if size < 1 || size > MaxHardDiskMediaBytes || legacySize < 0 || legacySize > legacyCoreMediaBytes {
		return CoreMedia{}, ErrInvalidCoreMedia
	}
	if size > s.databaseMediaLimit {
		var chunks bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM core_media_chunks WHERE media_id = ?)`, id).Scan(&chunks); err != nil {
			return CoreMedia{}, err
		}
		if !chunks {
			file, err := s.openMediaFile(id, size)
			if err != nil {
				return CoreMedia{}, err
			}
			return CoreMedia{MediaID: id, Size: size}, file.Close()
		}
	}
	hash := sha256.New()
	sink := io.MultiWriter(dst, hash)
	var total int64
	if legacySize > 0 {
		if int64(len(legacy)) != size {
			return CoreMedia{}, ErrInvalidCoreMedia
		}
		if _, err := sink.Write(legacy); err != nil {
			return CoreMedia{}, err
		}
		total = int64(len(legacy))
	}
	rows, err := q.QueryContext(ctx, `SELECT chunk_index,
  CASE WHEN typeof(data) = 'blob' AND length(data) BETWEEN 1 AND ? THEN data ELSE NULL END
  FROM core_media_chunks WHERE media_id = ? ORDER BY chunk_index`, CoreMediaChunkBytes, id)
	if err != nil {
		return CoreMedia{}, err
	}
	defer rows.Close()
	var index int64
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return CoreMedia{}, err
		}
		var actual int64
		var data []byte
		if err := rows.Scan(&actual, &data); err != nil {
			return CoreMedia{}, err
		}
		expected := min(int64(CoreMediaChunkBytes), size-total)
		if legacySize != 0 || actual != index || len(data) == 0 || int64(len(data)) != expected {
			return CoreMedia{}, ErrInvalidCoreMedia
		}
		if _, err := sink.Write(data); err != nil {
			return CoreMedia{}, err
		}
		total += int64(len(data))
		index++
	}
	if err := rows.Err(); err != nil {
		return CoreMedia{}, err
	}
	if err := ctx.Err(); err != nil {
		return CoreMedia{}, err
	}
	if total != size || fmt.Sprintf("%x", hash.Sum(nil)) != id {
		return CoreMedia{}, ErrInvalidCoreMedia
	}
	return CoreMedia{MediaID: id, Size: size}, nil
}

// readCoreMediaSnapshot uses explicit deferred BEGIN: the Store's default
// BeginTx reserves the writer, even for read-only TxOptions with this driver.
func (s *Store) readCoreMediaSnapshot(ctx context.Context, id string, dst io.Writer) (CoreMedia, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return CoreMedia{}, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return CoreMedia{}, err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	media, err := s.verifyCoreMedia(ctx, conn, id, dst)
	if err != nil {
		return CoreMedia{}, err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return CoreMedia{}, err
	}
	return media, nil
}

// CoreMediaInfo verifies all bytes stored in the database without retaining
// them, and a media file's size.
func (s *Store) CoreMediaInfo(ctx context.Context, id string) (CoreMedia, error) {
	return s.readCoreMediaSnapshot(ctx, id, io.Discard)
}

// OpenCoreMedia returns a verified private snapshot positioned at byte zero.
// Close releases the file and removes it. No database cursor escapes. A media
// file is opened in place instead of copied, and is checked only for its size.
func (s *Store) OpenCoreMedia(ctx context.Context, id string) (CoreMedia, io.ReadCloser, error) {
	if protocol.ValidateDigest(id) != nil {
		return CoreMedia{}, nil, ErrInvalidCoreMedia
	}
	if err := ctx.Err(); err != nil {
		return CoreMedia{}, nil, err
	}
	var size int64
	if err := s.db.QueryRowContext(ctx, `SELECT size FROM core_media WHERE media_id = ?`, id).Scan(&size); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CoreMedia{}, nil, err
	}
	snapshot, err := s.newCoreMediaSnapshot(size)
	if err != nil {
		return CoreMedia{}, nil, err
	}
	media, err := s.readCoreMediaSnapshot(ctx, id, snapshot.file)
	var copied int64
	if err == nil {
		copied, err = snapshot.file.Seek(0, io.SeekCurrent)
	}
	if err == nil && copied == 0 {
		// Nothing was copied: it is a media file.
		file, openErr := s.openMediaFile(id, media.Size)
		if err := errors.Join(openErr, snapshot.Close()); err != nil {
			if file != nil {
				_ = file.Close()
			}
			return CoreMedia{}, nil, err
		}
		return media, file, nil
	}
	if err == nil {
		_, err = snapshot.file.Seek(0, io.SeekStart)
	}
	if err != nil {
		return CoreMedia{}, nil, errors.Join(err, snapshot.Close())
	}
	return media, snapshot, nil
}

// CoreMedia is the allocating compatibility helper.
func (s *Store) CoreMedia(ctx context.Context, id string) (CoreMedia, []byte, error) {
	media, reader, err := s.OpenCoreMedia(ctx, id)
	if err != nil {
		return CoreMedia{}, nil, err
	}
	data, readErr := io.ReadAll(reader)
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return CoreMedia{}, nil, err
	}
	return media, data, nil
}

func validateCoreMediaSelection(role, id string) error {
	if role == "" && id == "" {
		return nil
	}
	if (role != "blob" && role != protocol.DiskRole && role != protocol.CassetteRole && role != protocol.HardDiskRole && role != protocol.FloppyRole && role != protocol.CDRole && role != protocol.CartridgeRole && role != protocol.RomsetRole) || protocol.ValidateDigest(id) != nil {
		return fmt.Errorf("%w: expected blob, disk, cassette, hard-disk, floppy, cd, cartridge or romset role and media digest, or both empty", ErrInvalidCoreMedia)
	}
	return nil
}

// validDiskGeometryOverride also holds the 16,383-cylinder limit of the
// core_entries table. Larger disks take the geometry their size implies.
func validDiskGeometryOverride(g protocol.DiskGeometry, size int64) bool {
	return g.Cylinders <= maxOverrideCylinders && g.ValidFor(size, protocol.AtaDiskLargeMaxBytes)
}

// SetCoreEntryDiskGeometry overrides, or with nil clears, the CHS geometry of
// an entry's selected hard-disk image, conditional on the observed package and
// media. Selecting other media clears it.
func (s *Store) SetCoreEntryDiskGeometry(ctx context.Context, gameID, expectedPackageID, expectedMediaID string, geometry *protocol.DiskGeometry) (CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackageID) != nil || protocol.ValidateDigest(expectedMediaID) != nil {
		return CoreEntry{}, fmt.Errorf("%w: invalid geometry identity", ErrInvalidCoreEntry)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("begin core entry geometry: %w", err)
	}
	defer tx.Rollback()
	entry, err := scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreEntry{}, ErrCoreEntryNotFound
	}
	if err != nil {
		return CoreEntry{}, fmt.Errorf("read core entry geometry: %w", err)
	}
	if entry.PackageID != expectedPackageID {
		return CoreEntry{}, ErrCoreEntryConflict
	}
	slot, ok := entry.Slot(protocol.AtaDiskUnit)
	if !ok || slot.MediaID != expectedMediaID {
		return CoreEntry{}, ErrCoreEntryConflict
	}
	if slot.Role != protocol.HardDiskRole {
		return CoreEntry{}, fmt.Errorf("%w: geometry needs a hard-disk selection", ErrInvalidCoreEntry)
	}
	var value protocol.DiskGeometry
	if geometry != nil {
		media, err := s.verifyCoreMedia(ctx, tx, expectedMediaID, io.Discard)
		if err != nil {
			return CoreEntry{}, err
		}
		if !validDiskGeometryOverride(*geometry, media.Size) {
			return CoreEntry{}, fmt.Errorf("%w: geometry exceeds the image", ErrInvalidCoreEntry)
		}
		value = *geometry
	}
	if _, err := tx.ExecContext(ctx, `UPDATE core_entries SET disk_cylinders = ?, disk_heads = ?, disk_sectors = ?, disk_translation = ? WHERE game_id = ?`,
		value.Cylinders, value.Heads, value.SectorsPerTrack, value.Translation, gameID); err != nil {
		return CoreEntry{}, fmt.Errorf("update core entry geometry: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CoreEntry{}, fmt.Errorf("commit core entry geometry: %w", err)
	}
	entry.DiskGeometry = nil
	if geometry != nil {
		entry.DiskGeometry = &value
	}
	return entry, nil
}

// SelectCoreEntryMedia changes one unit's media slot, conditional on the package
// and expected media ID observed by the caller. Empty role and ID clear that slot.
func (s *Store) SelectCoreEntryMedia(ctx context.Context, gameID, expectedPackageID string, unit uint8, expectedMediaID, mediaRole, mediaID string) (CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackageID) != nil || !protocol.ValidMediaUnit(unit) {
		return CoreEntry{}, fmt.Errorf("%w: invalid selection identity", ErrInvalidCoreEntry)
	}
	if expectedMediaID != "" && protocol.ValidateDigest(expectedMediaID) != nil {
		return CoreEntry{}, fmt.Errorf("%w: invalid expected media ID", ErrInvalidCoreMedia)
	}
	if err := validateCoreMediaSelection(mediaRole, mediaID); err != nil {
		return CoreEntry{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("begin core entry media selection: %w", err)
	}
	defer tx.Rollback()
	entry, err := scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreEntry{}, ErrCoreEntryNotFound
	}
	if err != nil {
		return CoreEntry{}, fmt.Errorf("read core entry media selection: %w", err)
	}
	cur, hasCur := entry.Slot(unit)
	if entry.PackageID != expectedPackageID || cur.MediaID != expectedMediaID {
		return CoreEntry{}, ErrCoreEntryConflict
	}
	if mediaID != "" {
		if _, err := s.verifyCoreMedia(ctx, tx, mediaID, io.Discard); err != nil {
			return CoreEntry{}, err
		}
	}
	// A geometry override and a recorded name belong to their image:
	// selecting the same image again keeps them, and any other selection
	// clears them.
	same := hasCur && mediaRole == cur.Role && mediaID == cur.MediaID
	switch {
	case mediaID == "":
		if hasCur {
			if _, err := tx.ExecContext(ctx, `DELETE FROM core_entry_media WHERE game_id = ? AND unit = ?`, gameID, unit); err != nil {
				return CoreEntry{}, fmt.Errorf("clear core entry media selection: %w", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `DELETE FROM kit_host_entries WHERE game_id = ?`, gameID); err != nil {
				return CoreEntry{}, fmt.Errorf("detach kit host entry: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE remote_core_entries SET pending = 0 WHERE game_id = ?`, gameID); err != nil {
				return CoreEntry{}, fmt.Errorf("consume remote entry pending flag: %w", err)
			}
		}
	case same:
		if _, err := tx.ExecContext(ctx, `UPDATE core_entry_media SET media_role = ?, media_id = ? WHERE game_id = ? AND unit = ?`, mediaRole, mediaID, gameID, unit); err != nil {
			return CoreEntry{}, fmt.Errorf("update core entry media selection: %w", err)
		}
	case hasCur:
		if _, err := tx.ExecContext(ctx, `UPDATE core_entry_media SET media_role = ?, media_id = ?, media_name = '' WHERE game_id = ? AND unit = ?`, mediaRole, mediaID, gameID, unit); err != nil {
			return CoreEntry{}, fmt.Errorf("update core entry media selection: %w", err)
		}
	default:
		if _, err := tx.ExecContext(ctx, `INSERT INTO core_entry_media(game_id, unit, media_role, media_id, media_name) VALUES (?, ?, ?, ?, '')`, gameID, unit, mediaRole, mediaID); err != nil {
			return CoreEntry{}, fmt.Errorf("insert core entry media selection: %w", err)
		}
	}
	if !same && unit == protocol.AtaDiskUnit {
		if _, err := tx.ExecContext(ctx, `UPDATE core_entries SET disk_cylinders = 0, disk_heads = 0, disk_sectors = 0, disk_translation = 0 WHERE game_id = ?`, gameID); err != nil {
			return CoreEntry{}, fmt.Errorf("clear core entry disk geometry: %w", err)
		}
	}
	entry, err = scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("read updated core entry media selection: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CoreEntry{}, fmt.Errorf("commit core entry media selection: %w", err)
	}
	return entry, nil
}

// SetCoreEntryMediaName records the basename one unit's selected medium was
// imported under. It writes only while the package, unit and media ID still
// match the caller's selection. The name is display text and never a path; a
// MiSTer port's file is sent as the type its extension names.
func (s *Store) SetCoreEntryMediaName(ctx context.Context, gameID, expectedPackageID string, unit uint8, mediaID, name string) (CoreEntry, error) {
	if protocol.ValidateGameID(gameID) != nil || protocol.ValidateDigest(expectedPackageID) != nil || protocol.ValidateDigest(mediaID) != nil || !protocol.ValidMediaUnit(unit) {
		return CoreEntry{}, fmt.Errorf("%w: invalid media name identity", ErrInvalidCoreEntry)
	}
	if !AdmitSlotMediaName("blob", name) {
		return CoreEntry{}, fmt.Errorf("%w: invalid media name", ErrInvalidCoreMedia)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("begin core entry media name: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE core_entry_media SET media_name = ?
		WHERE game_id = ? AND unit = ? AND media_id = ? AND (? OR media_role IN ('blob', 'cartridge', 'romset', 'cd'))
		AND EXISTS (SELECT 1 FROM core_entries e WHERE e.game_id = core_entry_media.game_id AND e.package_id = ?)`, name, gameID, unit, mediaID, AdmitCoreEntryMediaName(name), expectedPackageID)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("update core entry media name: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return CoreEntry{}, fmt.Errorf("count core entry media name: %w", err)
	}
	if changed != 1 {
		entry, err := scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return CoreEntry{}, ErrCoreEntryNotFound
		} else if err != nil {
			return CoreEntry{}, fmt.Errorf("read core entry after media name selection mismatch: %w", err)
		}
		if slot, ok := entry.Slot(unit); ok && entry.PackageID == expectedPackageID && slot.MediaID == mediaID {
			return CoreEntry{}, fmt.Errorf("%w: invalid media name", ErrInvalidCoreMedia)
		}
		return CoreEntry{}, ErrCoreEntryConflict
	}
	entry, err := scanCoreEntry(tx.QueryRowContext(ctx, coreEntrySelect+` WHERE e.game_id = ?`, gameID).Scan)
	if err != nil {
		return CoreEntry{}, fmt.Errorf("read core entry media name: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return CoreEntry{}, fmt.Errorf("commit core entry media name: %w", err)
	}
	return entry, nil
}

// AdmitCoreEntryMediaName accepts the basename a title's disk or tape was
// imported under: a ZX81 .p or ZX80 .o cassette, or any name a live media
// change takes. A disk set needs it, since a live change picks its path from
// the name.
func AdmitCoreEntryMediaName(name string) bool {
	return plainMediaName(name) && (protocol.AdmitLiveMediaName(name) || protocol.AdmitZx80TapeMediaName(name))
}

// AdmitSlotMediaName also takes any basename with an extension for a file
// sent to the core as it is (role blob): a MiSTer core picks the file's type
// by that extension. A hard disk's name is display text (.img, an Amiga's .hdf).
func AdmitSlotMediaName(role, name string) bool {
	return AdmitCoreEntryMediaName(name) ||
		(role == "blob" || role == protocol.CartridgeRole || role == protocol.RomsetRole || role == protocol.CDRole || role == protocol.HardDiskRole) &&
			plainMediaName(name) && !strings.ContainsAny(name, `/\`) && protocol.MediaExtension(name) != ""
}

func plainMediaName(name string) bool {
	return len(name) <= 255 && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}
