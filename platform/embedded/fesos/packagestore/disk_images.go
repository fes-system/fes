// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// StagedDiskImagesKept bounds retained staged hard-disk/floppy/CD base images.
	StagedDiskImagesKept      = 4
	stagedDiskSyncInterval    = 16 << 20
	stagedDiskMinHeadroom     = 16 << 20
	maxBufferedDiskImageBytes = 16 << 20
)

var stageSequence atomic.Uint64

// DiskImagePath returns the storage path for a staged disk image by lowercase SHA-256.
func (s *Store) DiskImagePath(sha string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeDiskImagesRootLocked() + "/" + sha + ".img"
}

func admitStagedImageSize(size int64) bool {
	return protocol.AdmitStagedDiskImageSize(size) || protocol.AdmitNDSCardSize(size)
}

// ProbeDiskImage reports whether a valid staged image matching sha exists.
func (s *Store) ProbeDiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, error) {
	if !digest(sha) {
		return protocol.DiskImageStatus{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	defer func() { _ = s.observe() }()
	info, err := fs.Stat(s.files, s.activeDiskImagesRootLocked()+"/"+sha+".img")
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return protocol.DiskImageStatus{}, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return protocol.DiskImageStatus{SHA256: sha}, nil
		}
		return protocol.DiskImageStatus{}, err
	}
	if !info.Mode().IsRegular() || !admitStagedImageSize(info.Size()) {
		return protocol.DiskImageStatus{SHA256: sha}, nil
	}
	return protocol.DiskImageStatus{
		SHA256: sha,
		Size:   info.Size(),
		Staged: true,
	}, nil
}

// RemoveStagedDiskImage deletes a staged image (e.g. after detecting digest corruption at launch).
func (s *Store) RemoveStagedDiskImage(ctx context.Context, sha string) error {
	if !digest(sha) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	w, err := s.removableLibraryFSLocked()
	if err != nil {
		return err
	}
	target := s.activeDiskImagesRootLocked() + "/" + sha + ".img"
	if s.isOpenBasePathLocked(target) {
		return ErrBusy
	}
	s.invalidateCacheLocked()
	if err := w.RemoveFile(ctx, target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s.mapStorageWriteErrLocked(err)
	}
	_ = s.flushVolumeLocked()
	return nil
}

// ReadStagedDiskImage reads and SHA-256 verifies a small staged image (such as a PC floppy).
// If the staged file does not exist, it returns fs.ErrNotExist. If its size/digest differs,
// it removes the corrupt copy (when writable) and returns ErrDigestMismatch.
func (s *Store) ReadStagedDiskImage(ctx context.Context, sha string, maxBytes int64) ([]byte, error) {
	data, _, err := s.inspectStagedDiskImage(ctx, sha, maxBytes, true)
	return data, err
}

// VerifyStagedDiskImage streams and SHA-256 verifies a staged image without buffering it in RAM.
// If its size/digest differs, it removes the corrupt copy (when writable) and returns ErrDigestMismatch.
func (s *Store) VerifyStagedDiskImage(ctx context.Context, sha string) (int64, error) {
	_, size, err := s.inspectStagedDiskImage(ctx, sha, 0, false)
	return size, err
}

func (s *Store) inspectStagedDiskImage(ctx context.Context, sha string, maxBytes int64, collect bool) ([]byte, int64, error) {
	if !digest(sha) || (collect && maxBytes <= 0) {
		return nil, 0, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return nil, 0, err
	}
	defer func() { _ = s.observe() }()
	target := s.activeDiskImagesRootLocked() + "/" + sha + ".img"
	f, err := s.files.Open(target)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, 0, s.retire(err)
		}
		return nil, 0, err
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || (collect && info.Size() > maxBytes) {
		_ = f.Close()
		s.removeCorruptStagedLocked(ctx, target)
		return nil, 0, ErrDigestMismatch
	}
	var out []byte
	if collect {
		out = make([]byte, 0, int(info.Size()))
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var total int64
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = f.Close()
			return nil, 0, ctxErr
		}
		n, rErr := f.Read(buf)
		if n > 0 {
			total += int64(n)
			if collect && total > maxBytes {
				_ = f.Close()
				s.removeCorruptStagedLocked(ctx, target)
				return nil, 0, ErrDigestMismatch
			}
			_, _ = h.Write(buf[:n])
			if collect {
				out = append(out, buf[:n]...)
			}
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			_ = f.Close()
			return nil, 0, rErr
		}
	}
	_ = f.Close()
	if total != info.Size() || hex.EncodeToString(h.Sum(nil)) != sha {
		s.removeCorruptStagedLocked(ctx, target)
		return nil, 0, ErrDigestMismatch
	}
	return out, total, nil
}

func (s *Store) removeCorruptStagedLocked(ctx context.Context, target string) {
	if s.isOpenBasePathLocked(target) {
		return
	}
	w, err := s.removableLibraryFSLocked()
	if err != nil {
		return
	}
	s.invalidateCacheLocked()
	_ = w.RemoveFile(ctx, target)
	_ = s.flushVolumeLocked()
}

// StageDiskImage streams a hard-disk, floppy, or CD base image to staged storage,
// verifies exact byte count and SHA-256 digest, and evicts old MRU entries beyond StagedDiskImagesKept.
func (s *Store) StageDiskImage(ctx context.Context, sha string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	if !digest(sha) || !admitStagedImageSize(size) || body == nil {
		return protocol.DiskImageStatus{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return protocol.DiskImageStatus{}, err
	}
	root := s.activeDiskImagesRootLocked()
	finalPath := path.Join(root, sha+".img")
	if s.isOpenBasePathLocked(finalPath) {
		return protocol.DiskImageStatus{}, ErrBusy
	}
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, root); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	s.evictDiskImagesLocked(ctx, w, root, sha)

	if fb, ok := s.files.(interface {
		FreeBytes(context.Context, string) (uint64, bool)
	}); ok {
		if free, valid := fb.FreeBytes(ctx, root+"/probe"); valid && free < uint64(size)+stagedDiskMinHeadroom {
			return protocol.DiskImageStatus{}, ErrNoSpace
		}
	}

	tmpName := fmt.Sprintf(".stage-%d", stageSequence.Add(1))
	tmpPath := path.Join(root, tmpName)

	if opener, ok := s.files.(interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	}); ok {
		st, err := s.stageDiskImageStreamLocked(ctx, w, opener, tmpPath, finalPath, sha, size, body)
		if !errors.Is(err, errors.ErrUnsupported) {
			return st, err
		}
	}

	// Non-streaming filesystem fallback (e.g. FAT32 or test fs.MapFS) capped strictly in RAM.
	if size > maxBufferedDiskImageBytes {
		return protocol.DiskImageStatus{}, ErrNoSpace
	}
	buf := make([]byte, int(size))
	n, err := readExactStreamBuffer(ctx, body, buf)
	if err != nil {
		return protocol.DiskImageStatus{}, errors.Join(ErrTransferFailed, err)
	}
	if n < size {
		return protocol.DiskImageStatus{}, ErrTransferFailed
	}
	if n != size || sha256Hex(buf) != sha {
		return protocol.DiskImageStatus{}, ErrDigestMismatch
	}
	if err := s.atomicReplaceLocked(ctx, w, root, finalPath, buf); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func (s *Store) stageDiskImageStreamLocked(
	ctx context.Context,
	w writableLibraryFS,
	opener interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	},
	tmpPath, finalPath, sha string,
	size int64,
	body io.Reader,
) (protocol.DiskImageStatus, error) {
	sf, err := opener.OpenWriteStream(ctx, tmpPath)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return protocol.DiskImageStatus{}, err
		}
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	keep := false
	defer func() {
		if sf != nil {
			_ = sf.Close()
		}
		if !keep {
			if rm, ok := w.(removableLibraryFS); ok {
				_ = rm.RemoveFile(context.Background(), tmpPath)
				_ = s.flushVolumeLocked()
			}
		}
	}()

	// Coalesce small TCP read chunks into full 256 KiB block-aligned writes so
	// ext4 does not rewrite the inode/superblock and partial 4 KiB blocks for
	// every incoming TCP window.
	const diskStageWriteBytes = 256 << 10
	hash := sha256.New()
	chunk := make([]byte, diskStageWriteBytes)
	var total, sinceSync int64
	buffered := 0
	stalled := 0
	flushChunk := func() error {
		if buffered == 0 {
			return nil
		}
		if _, writeErr := hash.Write(chunk[:buffered]); writeErr != nil {
			return writeErr
		}
		if _, writeErr := sf.Write(chunk[:buffered]); writeErr != nil {
			return s.mapStorageWriteErrLocked(writeErr)
		}
		sinceSync += int64(buffered)
		buffered = 0
		if sinceSync >= stagedDiskSyncInterval {
			sinceSync = 0
			if syncErr := sf.Sync(); syncErr != nil {
				return s.mapStorageWriteErrLocked(syncErr)
			}
		}
		return nil
	}
	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return protocol.DiskImageStatus{}, errors.Join(ErrTransferFailed, ctxErr)
		}
		remaining := size + 1 - total
		dst := chunk[buffered:]
		if int64(len(dst)) > remaining {
			dst = dst[:remaining]
		}
		n, readErr := body.Read(dst)
		if n > 0 {
			stalled = 0
			total += int64(n)
			buffered += n
			if buffered == len(chunk) {
				if err := flushChunk(); err != nil {
					return protocol.DiskImageStatus{}, err
				}
			}
		} else if readErr == nil {
			stalled++
			if stalled >= 100 {
				return protocol.DiskImageStatus{}, errors.Join(ErrTransferFailed, io.ErrNoProgress)
			}
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return protocol.DiskImageStatus{}, errors.Join(ErrTransferFailed, readErr)
		}
		if total > size {
			return protocol.DiskImageStatus{}, ErrDigestMismatch
		}
	}
	if total > size {
		return protocol.DiskImageStatus{}, ErrDigestMismatch
	}
	if err := flushChunk(); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	if total < size {
		return protocol.DiskImageStatus{}, ErrTransferFailed
	}
	if hex.EncodeToString(hash.Sum(nil)) != sha {
		return protocol.DiskImageStatus{}, ErrDigestMismatch
	}
	if err := sf.Sync(); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if err := sf.Close(); err != nil {
		sf = nil
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	sf = nil

	if err := renameReplacingLocked(ctx, w, tmpPath, finalPath); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if err := s.flushVolumeLocked(); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if observed := s.observe(); observed != nil {
		return protocol.DiskImageStatus{}, observed
	}
	keep = true
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func renameReplacingLocked(ctx context.Context, w writableLibraryFS, tmpPath, finalPath string) error {
	renamer, ok := w.(interface {
		Rename(context.Context, string, string) error
	})
	if !ok {
		return block.ErrReadOnly
	}
	err := renamer.Rename(context.Background(), tmpPath, finalPath)
	if err != nil && errors.Is(err, fs.ErrExist) {
		if rm, ok := w.(removableLibraryFS); ok {
			if rmErr := rm.RemoveFile(context.Background(), finalPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				return rmErr
			}
			err = renamer.Rename(context.Background(), tmpPath, finalPath)
		}
	}
	return err
}

func readExactStreamBuffer(ctx context.Context, r io.Reader, dst []byte) (int64, error) {
	var total int64
	stalled := 0
	for total < int64(len(dst)) {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		end := min(len(dst), int(total)+(64<<10))
		n, err := r.Read(dst[int(total):end])
		total += int64(n)
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return total, err
		}
		if n == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			stalled++
			if stalled >= 100 {
				return total, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
	}
	var extra [1]byte
	if n, err := r.Read(extra[:]); n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
		if err != nil && !errors.Is(err, io.EOF) {
			return total, err
		}
		return total + int64(n), nil
	}
	return total, nil
}

func (s *Store) evictDiskImagesLocked(ctx context.Context, w writableLibraryFS, root, keepSHA string) {
	rm, ok := w.(removableLibraryFS)
	if !ok {
		return
	}
	entries, err := fs.ReadDir(s.files, root)
	if err != nil {
		return
	}
	type stagedEntry struct {
		name    string
		modTime time.Time
	}
	var images []stagedEntry
	protectedCount := 0
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".stage-") {
			_ = rm.RemoveFile(ctx, path.Join(root, name))
			continue
		}
		if strings.HasPrefix(name, ".stream-") && strings.HasSuffix(name, ".tmp") {
			fullPath := path.Join(root, name)
			if !s.isOpenBasePathLocked(fullPath) {
				_ = rm.RemoveFile(ctx, fullPath)
			}
			continue
		}
		entrySHA, ok := strings.CutSuffix(name, ".img")
		if !ok || !digest(entrySHA) || entrySHA == keepSHA {
			continue
		}
		fullPath := path.Join(root, name)
		if s.isOpenBasePathLocked(fullPath) {
			protectedCount++
			continue
		}
		info, infoErr := entry.Info()
		if infoErr == nil && info.Mode().IsRegular() {
			images = append(images, stagedEntry{name: name, modTime: info.ModTime()})
		}
	}
	sort.Slice(images, func(i, j int) bool {
		if !images[i].modTime.Equal(images[j].modTime) {
			return images[i].modTime.After(images[j].modTime)
		}
		return images[i].name < images[j].name
	})
	keepEvictable := max(0, StagedDiskImagesKept-1-protectedCount)
	for i := keepEvictable; i < len(images); i++ {
		imgPath := path.Join(root, images[i].name)
		_ = rm.RemoveFile(ctx, imgPath)
		_ = rm.RemoveFile(ctx, imgPath+discSourceSuffix)
	}
}
