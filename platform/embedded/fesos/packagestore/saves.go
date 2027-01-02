// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"sync"

	"github.com/fes-system/fes/platform/de25runtime/atapaged"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
)

const (
	SavesRoot          = "FES/SAVES"
	FESData3SavesRoot  = "fesdata3/saves"
	MaxSavedMediaBytes = 16 << 20
	MaxSavedWords      = 4096
)

// SetSavesRoot overrides the destination directory used by SaveMedia,
// SaveMachineWords, and OpenATADeltaStore. An empty root resets to SavesRoot.
// Reads continue to fall back to SavesRoot if no file exists in the override.
func (s *Store) SetSavesRoot(root string) error {
	if s == nil {
		return ErrState
	}
	if root != "" && !pathOK(root) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.savesRoot = root
	return nil
}

func (s *Store) activeSavesRootLocked() string {
	if s.savesRoot != "" {
		return s.savesRoot
	}
	return SavesRoot
}

func ValidSaveKey(key string) bool {
	if len(key) < 1 || len(key) > 64 || key[0] == '.' {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func validateRegularSize(ctx context.Context, files fs.FS, path string, wantSize int64) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	f, err := files.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		if e := f.Close(); e != nil {
			err = errors.Join(err, e)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != wantSize {
		return fmt.Errorf("package store: selected image size %d != %d or not regular", info.Size(), wantSize)
	}
	return ctx.Err()
}

type fsBaseImage struct {
	mu     sync.Mutex
	store  *Store
	path   string
	file   fs.File
	ra     io.ReaderAt
	rs     io.ReadSeeker
	size   int64
	lazy   bool
	closed bool
}

func (b *fsBaseImage) openLazyLocked() error {
	if b.closed {
		return fs.ErrClosed
	}
	if b.store == nil {
		return ErrState
	}
	f, err := b.store.files.Open(b.path)
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || info.Size() != b.size {
		_ = f.Close()
		if statErr != nil {
			return statErr
		}
		return errors.New("package store: base disk size differs or is not regular")
	}
	b.file = f
	b.ra, _ = f.(io.ReaderAt)
	b.rs, _ = f.(io.ReadSeeker)
	return nil
}

func (b *fsBaseImage) readCurrentLocked(p []byte, off int64) (int, error) {
	if b.ra != nil {
		return b.ra.ReadAt(p, off)
	}
	if b.rs != nil {
		if _, err := b.rs.Seek(off, io.SeekStart); err != nil {
			return 0, err
		}
		return readExactAt(b.rs, p)
	}
	// Stream-only fs.File fallback (used by mock wrappers without Seek/ReadAt).
	if b.store == nil {
		return 0, io.ErrUnexpectedEOF
	}
	f, err := b.store.files.Open(b.path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if off > 0 {
		if _, err := io.CopyN(io.Discard, f, off); err != nil {
			return 0, err
		}
	}
	return readExactAt(f, p)
}

func (b *fsBaseImage) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= b.size {
		return 0, io.EOF
	}
	if int64(len(p)) > b.size-off {
		p = p[:b.size-off]
	}
	if !b.lazy && b.ra != nil {
		return b.ra.ReadAt(p, off)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, fs.ErrClosed
	}
	if b.lazy {
		if b.file == nil {
			if err := b.openLazyLocked(); err != nil {
				return 0, err
			}
		}
		n, err := b.readCurrentLocked(p, off)
		if err != nil && !errors.Is(err, io.EOF) {
			if b.file != nil {
				_ = b.file.Close()
				b.file, b.ra, b.rs = nil, nil, nil
			}
			if reopenErr := b.openLazyLocked(); reopenErr != nil {
				return n, errors.Join(err, reopenErr)
			}
			return b.readCurrentLocked(p, off)
		}
		return n, err
	}
	return b.readCurrentLocked(p, off)
}

func readExactAt(r io.Reader, p []byte) (int, error) {
	total := 0
	for total < len(p) {
		n, err := r.Read(p[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrNoProgress
		}
	}
	return total, nil
}

func (b *fsBaseImage) Size() int64 { return b.size }
func (b *fsBaseImage) Close() error {
	return b.closeWith(b.store.releaseOpenBasePath)
}

func (b *fsBaseImage) closeLocked() error {
	return b.closeWith(b.store.releaseOpenBasePathLocked)
}

func (b *fsBaseImage) closeWith(release func(string)) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	file := b.file
	b.file, b.ra, b.rs = nil, nil, nil
	b.mu.Unlock()
	var err error
	if file != nil {
		err = file.Close()
	}
	release(b.path)
	return err
}

// OpenBaseImage opens a validated demand-paged ATA or streaming ATAPI CD base
// image under an active SD lease without reading the full disk image into RAM.
func (s *Store) OpenBaseImage(ctx context.Context, req TapeRequest) (img atapaged.BaseImage, closer io.Closer, err error) {
	if s == nil || ctx == nil || (req.Format != AtaDiskFormat && req.Format != AtapiCdFormat) || req.Validate() != nil {
		return nil, nil, ErrState
	}
	return s.openBaseFile(ctx, req.Path, req.Size)
}

// OpenDeferredBaseImage registers a demand-paged ATA or streaming ATAPI CD base
// image whose backing file (such as an /smb0 share) may be temporarily unreachable
// while Ethernet is paused during core launch. The file is opened and size-checked
// on the first ReadAt, and reopened once if a read fails after resume.
func (s *Store) OpenDeferredBaseImage(ctx context.Context, req TapeRequest) (img atapaged.BaseImage, closer io.Closer, err error) {
	if s == nil || ctx == nil || (req.Format != AtaDiskFormat && req.Format != AtapiCdFormat) || req.Validate() != nil {
		return nil, nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err = s.observe(); err != nil {
		return nil, nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, nil, ErrState
	}
	s.retainOpenBasePathLocked(req.Path)
	wrapped := &fsBaseImage{store: s, path: req.Path, size: req.Size, lazy: true}
	return wrapped, wrapped, nil
}

// OpenDiscTrack gives a running drive read-only random access to a track
// checked against its retained GDI geometry. Reconfiguration pauses SD, so
// the caller opens the track only after resuming shared storage.
func (s *Store) OpenDiscTrack(ctx context.Context, name string, size int64) (io.ReaderAt, io.Closer, error) {
	if s == nil || ctx == nil || !s.Shared() || !pathOK(name) || size <= 0 {
		return nil, nil, ErrState
	}
	return s.openBaseFile(ctx, name, size)
}

func (s *Store) openBaseFile(ctx context.Context, name string, size int64) (img atapaged.BaseImage, closer io.Closer, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err = s.observe(); err != nil {
		return nil, nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, nil, ErrState
	}
	defer func() {
		if e := s.observe(); e != nil {
			if bi, ok := closer.(*fsBaseImage); ok && bi != nil {
				_ = bi.closeLocked()
			} else if closer != nil {
				_ = closer.Close()
			}
			img, closer, err = nil, nil, errors.Join(err, e)
		}
	}()
	f, err := s.files.Open(name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, nil, s.retire(err)
		}
		return nil, nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || info.Size() != size {
		_ = f.Close()
		if statErr != nil {
			return nil, nil, statErr
		}
		return nil, nil, errors.New("package store: base disk size differs or is not regular")
	}
	ra, _ := f.(io.ReaderAt)
	rs, _ := f.(io.ReadSeeker)
	s.retainOpenBasePathLocked(name)
	wrapped := &fsBaseImage{store: s, path: name, file: f, ra: ra, rs: rs, size: info.Size()}
	return wrapped, wrapped, nil
}

type fallbackDeltaStore struct {
	primary atapaged.DeltaStore
	legacy  atapaged.DeltaStore
}

func (f fallbackDeltaStore) LoadChunk(ctx context.Context, chunkIndex uint32) ([]byte, bool, error) {
	data, ok, err := f.primary.LoadChunk(ctx, chunkIndex)
	if err != nil || ok {
		return data, ok, err
	}
	return f.legacy.LoadChunk(ctx, chunkIndex)
}

func (f fallbackDeltaStore) SaveChunk(ctx context.Context, chunkIndex uint32, data []byte) error {
	return f.primary.SaveChunk(ctx, chunkIndex, data)
}

func (f fallbackDeltaStore) LoadCommitted(ctx context.Context) (atapaged.CommittedState, bool, error) {
	state, ok, err := f.primary.LoadCommitted(ctx)
	if err != nil || ok {
		return state, ok, err
	}
	return f.legacy.LoadCommitted(ctx)
}

func (f fallbackDeltaStore) SaveCommitted(ctx context.Context, state atapaged.CommittedState) error {
	return f.primary.SaveCommitted(ctx, state)
}

// OpenATADeltaStore opens a persistent copy-on-write ATA delta store under
// <savesRoot>/<key> while this store holds an active writable lease. When
// savesRoot differs from SavesRoot (such as FESDATA3), reads fall back to
// SavesRoot/<key> while writes go only to <savesRoot>/<key>.
func (s *Store) OpenATADeltaStore(ctx context.Context, key string) (store atapaged.DeltaStore, err error) {
	if s == nil || ctx == nil || !ValidSaveKey(key) {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = s.observe(); err != nil {
		return nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, ErrState
	}
	vol, ok := s.files.(atapaged.DeltaVolume)
	if !ok {
		return nil, block.ErrReadOnly
	}
	root := s.activeSavesRootLocked()
	primary, err := atapaged.NewFATDeltaStore(vol, root+"/"+key)
	if err != nil || root == SavesRoot {
		return primary, err
	}
	legacy, err := atapaged.NewFATDeltaStore(vol, SavesRoot+"/"+key)
	if err != nil {
		return nil, err
	}
	return fallbackDeltaStore{primary: primary, legacy: legacy}, nil
}

func (s *Store) readSaveFile(ctx context.Context, name string, maxBytes int64) (data []byte, ok bool, err error) {
	if s == nil || ctx == nil || maxBytes < 1 || maxBytes > MaxSavedMediaBytes {
		return nil, false, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, false, err
	}
	if err = s.observe(); err != nil {
		return nil, false, err
	}
	if !s.last.Active || !s.last.Prepared {
		return nil, false, ErrState
	}
	defer func() {
		if e := s.observe(); e != nil {
			data, ok, err = nil, false, errors.Join(err, e)
		}
	}()
	f, err := s.files.Open(name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, false, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			data, ok, err = nil, false, errors.Join(err, e)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxBytes {
		return nil, false, errors.New("package store: invalid saved state file size")
	}
	data = make([]byte, int(info.Size()))
	offset, stalled := 0, 0
	for offset < len(data) {
		if err = ctx.Err(); err != nil {
			return nil, false, err
		}
		n, e := f.Read(data[offset:min(offset+(64<<10), len(data))])
		if n < 0 || n > len(data)-offset {
			return nil, false, errors.New("package store: invalid saved state reader count")
		}
		offset += n
		runtime.Gosched()
		if e != nil && !errors.Is(e, io.EOF) {
			return nil, false, e
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, false, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if errors.Is(e, io.EOF) {
			break
		}
	}
	if offset != len(data) {
		return nil, false, errors.New("package store: saved state length changed during read")
	}
	return data, true, nil
}

func (s *Store) writeSaveFile(ctx context.Context, suffix string, data []byte) error {
	if s == nil || ctx == nil || len(data) < 1 || len(data) > MaxSavedMediaBytes {
		return ErrState
	}
	payload := bytes.Clone(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.observe(); err != nil {
		return err
	}
	if !s.last.Active || !s.last.Prepared {
		return ErrState
	}
	vol, ok := s.files.(atapaged.DeltaVolume)
	if !ok {
		return block.ErrReadOnly
	}
	root := s.activeSavesRootLocked()
	name := root + "/" + suffix
	s.invalidateCacheLocked()
	if err := vol.MkdirAll(ctx, root); err != nil {
		if observed := s.observe(); observed != nil {
			return errors.Join(err, observed)
		}
		if !preferenceRefusal(err, block.ErrReadOnly, fat.ErrCapacity, fat.ErrNoSpace, ext4.ErrNoSpace, fs.ErrPermission) {
			return s.retire(err)
		}
		return err
	}
	err := vol.ReplaceFile(context.Background(), name, payload)
	if observed := s.observe(); observed != nil {
		return errors.Join(err, observed)
	}
	if err != nil && !preferenceRefusal(err, block.ErrReadOnly, fat.ErrCapacity, fat.ErrNoSpace, ext4.ErrNoSpace, fs.ErrPermission) {
		return s.retire(err)
	}
	return err
}

func (s *Store) activeSavesRoot() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeSavesRootLocked()
}

// SaveMedia persists writable unit media (tape, floppy, or D64) under <savesRoot>/<key>.BIN.
func (s *Store) SaveMedia(ctx context.Context, key string, data []byte) error {
	if !ValidSaveKey(key) {
		return ErrState
	}
	return s.writeSaveFile(ctx, key+".BIN", data)
}

// LoadSavedMedia reads persisted unit media from the active saves root, falling
// back read-only to SavesRoot when using a secondary mount such as FESDATA3.
func (s *Store) LoadSavedMedia(ctx context.Context, key string, maxBytes int64) ([]byte, bool, error) {
	if !ValidSaveKey(key) {
		return nil, false, ErrState
	}
	root := s.activeSavesRoot()
	data, ok, err := s.readSaveFile(ctx, root+"/"+key+".BIN", maxBytes)
	if err == nil && !ok && root != SavesRoot {
		return s.readSaveFile(ctx, SavesRoot+"/"+key+".BIN", maxBytes)
	}
	return data, ok, err
}

// SaveMachineWords persists 16-bit persistence words under <savesRoot>/<key>.WDS.
func (s *Store) SaveMachineWords(ctx context.Context, key string, words []uint16) error {
	if !ValidSaveKey(key) || len(words) < 1 || len(words) > MaxSavedWords {
		return ErrState
	}
	raw := make([]byte, len(words)*2)
	for i, w := range words {
		binary.LittleEndian.PutUint16(raw[i*2:], w)
	}
	return s.writeSaveFile(ctx, key+".WDS", raw)
}

// LoadMachineWords reads persisted 16-bit persistence words from the active
// saves root, falling back read-only to SavesRoot when using a secondary mount.
func (s *Store) LoadMachineWords(ctx context.Context, key string, count int) ([]uint16, bool, error) {
	if !ValidSaveKey(key) || count < 1 || count > MaxSavedWords {
		return nil, false, ErrState
	}
	root := s.activeSavesRoot()
	raw, ok, err := s.readSaveFile(ctx, root+"/"+key+".WDS", int64(count*2))
	if err == nil && !ok && root != SavesRoot {
		raw, ok, err = s.readSaveFile(ctx, SavesRoot+"/"+key+".WDS", int64(count*2))
	}
	if err != nil || !ok {
		return nil, ok, err
	}
	if len(raw) != count*2 {
		return nil, false, errors.New("package store: saved machine words length mismatch")
	}
	words := make([]uint16, count)
	for i := range words {
		words[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return words, true, nil
}
