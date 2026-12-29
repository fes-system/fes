// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"runtime"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
)

const (
	DefaultCoreDataRoot          = "FES/COREDATA"
	DefaultMediaDataRoot         = "FES/COREDATA/MEDIA"
	DefaultStagedDiskImagesRoot  = "FES/DISKIMG"
	DefaultSoundFontsRoot        = "FES/SNDFONT"
	FESData3CoreDataRoot         = "fesdata3/core-data"
	FESData3MediaDataRoot        = "fesdata3/core-data/media"
	FESData3StagedDiskImagesRoot = "fesdata3/staged-disk-images"
	FESData3SoundFontsRoot       = "fesdata3/soundfonts"
)

var (
	// ErrCorruptData indicates a checksum or structural envelope failure on a stored record.
	ErrCorruptData = errors.New("package store: corrupt data record")
	// ErrIncompatibleData indicates a valid record bound to a different identity or layout.
	ErrIncompatibleData = errors.New("package store: incompatible data record")
	// ErrStaleRevision indicates a compare-and-swap revision mismatch.
	ErrStaleRevision = errors.New("package store: stale data revision")
	// ErrTransferFailed indicates a truncated or interrupted upload stream.
	ErrTransferFailed = errors.New("package store: transfer did not complete")
	// ErrDigestMismatch indicates payload bytes did not match the declared SHA-256 digest.
	ErrDigestMismatch = errors.New("package store: digest differs from expected")
	// ErrNoSpace indicates insufficient writable storage space.
	ErrNoSpace = errors.New("package store: insufficient storage space")
	// ErrBusy indicates a resource is currently mounted/open and cannot be evicted or overwritten.
	ErrBusy = errors.New("package store: resource is currently in use")
	// ErrInvalidSoundFont indicates a file lacks a valid RIFF/sfbk SoundFont 2 header.
	ErrInvalidSoundFont = errors.New("package store: invalid RIFF sfbk SoundFont")
)

type writableLibraryFS interface {
	fs.FS
	ReplaceFile(ctx context.Context, name string, data []byte) error
	MkdirAll(ctx context.Context, name string) error
}

type removableLibraryFS interface {
	RemoveFile(ctx context.Context, name string) error
}

// SetLibraryDataRoots overrides the relative roots used for canonical core data,
// media records, and staged hard-disk/floppy/CD base images (e.g. under fesdata3/).
// Empty strings leave the corresponding root at its default.
func (s *Store) SetLibraryDataRoots(coreData, mediaData, diskImages string) error {
	if s == nil {
		return ErrState
	}
	for _, p := range []string{coreData, mediaData, diskImages} {
		if p != "" && !pathOK(p) {
			return ErrState
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.coreDataRoot = coreData
	s.mediaDataRoot = mediaData
	s.diskImagesRoot = diskImages
	return nil
}

func (s *Store) activeCoreDataRootLocked() string {
	if s.coreDataRoot != "" {
		return s.coreDataRoot
	}
	return DefaultCoreDataRoot
}

func (s *Store) activeMediaDataRootLocked() string {
	if s.mediaDataRoot != "" {
		return s.mediaDataRoot
	}
	return DefaultMediaDataRoot
}

func (s *Store) activeDiskImagesRootLocked() string {
	if s.diskImagesRoot != "" {
		return s.diskImagesRoot
	}
	return DefaultStagedDiskImagesRoot
}

// SetSoundFontsRoot overrides the relative root used for General MIDI SoundFont
// (.sf2) files (e.g. fesdata3/soundfonts, shared with Linux).
func (s *Store) SetSoundFontsRoot(root string) error {
	if s == nil || (root != "" && !pathOK(root)) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.soundFontsRoot = root
	return nil
}

func (s *Store) activeSoundFontsRootLocked() string {
	if s.soundFontsRoot != "" {
		return s.soundFontsRoot
	}
	return DefaultSoundFontsRoot
}

func (s *Store) ensureActiveLocked(ctx context.Context) error {
	if s == nil || ctx == nil {
		return ErrState
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.observe(); err != nil {
		return err
	}
	if !s.last.Active || !s.last.Prepared {
		return ErrState
	}
	return nil
}

func (s *Store) writableLibraryFSLocked() (writableLibraryFS, error) {
	if w, ok := s.files.(writableLibraryFS); ok {
		return w, nil
	}
	return nil, block.ErrReadOnly
}

func (s *Store) removableLibraryFSLocked() (removableLibraryFS, error) {
	if r, ok := s.files.(removableLibraryFS); ok {
		return r, nil
	}
	return nil, block.ErrReadOnly
}

func (s *Store) flushVolumeLocked() error {
	if f, ok := s.files.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

func isBenignStorageRefusal(err error) bool {
	return preferenceRefusal(
		err,
		block.ErrReadOnly,
		fat.ErrCapacity,
		fat.ErrNoSpace,
		ext4.ErrNoSpace,
		fs.ErrPermission,
		fs.ErrNotExist,
		storagepolicy.ErrWriteProtected,
	)
}

func (s *Store) mapStorageWriteErrLocked(err error) error {
	if err == nil {
		return nil
	}
	if observed := s.observe(); observed != nil {
		return errors.Join(err, observed)
	}
	if errors.Is(err, fat.ErrNoSpace) || errors.Is(err, fat.ErrCapacity) || errors.Is(err, ext4.ErrNoSpace) {
		return errors.Join(ErrNoSpace, err)
	}
	if !isBenignStorageRefusal(err) {
		return s.retire(err)
	}
	return err
}

// readRecordFileLocked reads an optional record file under s.mu.
// present=false means file/dir does not exist.
// invalidRegular=true means the file exists as a non-regular or oversized entry (reported as corrupt with 0 bytes).
func (s *Store) readRecordFileLocked(ctx context.Context, name string, maxBytes int64) (raw []byte, present bool, invalidRegular bool, err error) {
	f, err := s.files.Open(name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, false, false, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, false, nil
		}
		return nil, false, false, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, false, false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > maxBytes {
		return nil, true, true, ErrCorruptData
	}
	size := int(info.Size())
	raw = make([]byte, size)
	offset, stalled := 0, 0
	for offset < size {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, true, false, ctxErr
		}
		n, readErr := f.Read(raw[offset:min(offset+(64<<10), size)])
		if n < 0 || n > size-offset {
			return nil, true, false, ErrCorruptData
		}
		offset += n
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			if errors.Is(readErr, fat.ErrMutation) {
				return nil, true, false, s.retire(readErr)
			}
			return nil, true, false, readErr
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, true, false, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if offset != size {
		return nil, true, false, ErrCorruptData
	}
	var extra [1]byte
	if n, _ := f.Read(extra[:]); n != 0 {
		return nil, true, false, ErrCorruptData
	}
	return raw, true, false, nil
}

func (s *Store) atomicReplaceLocked(ctx context.Context, w writableLibraryFS, dir, target string, payload []byte) error {
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, dir); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err := w.ReplaceFile(context.Background(), target, payload); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err := s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if observed := s.observe(); observed != nil {
		return observed
	}
	return nil
}

func (s *Store) atomicRemoveRecordLocked(w removableLibraryFS, dir, target string) error {
	s.invalidateCacheLocked()
	if err := w.RemoveFile(context.Background(), target); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if rmDir, ok := w.(interface{ RemoveDir(context.Context, string) error }); ok {
		// Removing an emptied namespace directory is best-effort once the canonical
		// record unlink has succeeded.
		_ = rmDir.RemoveDir(context.Background(), dir)
	}
	if err := s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if observed := s.observe(); observed != nil {
		return observed
	}
	return nil
}
