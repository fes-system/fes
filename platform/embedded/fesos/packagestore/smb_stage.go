// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"

	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
)

const smbStageChunkBytes = 128 << 10

// StageDataFile streams srcPath to dstPath under an active writable lease,
// verifying exact wantSize bytes and flushing the volume on success. If the
// underlying volume does not support OpenWriteStream, it falls back to a
// bounded ReplaceFile copy.
func (s *Store) StageDataFile(ctx context.Context, srcPath, dstPath string, wantSize int64) (err error) {
	if s == nil || ctx == nil || !pathOK(srcPath) || !pathOK(dstPath) || wantSize <= 0 {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	if s.isOpenBasePathLocked(dstPath) {
		return ErrBusy
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return err
	}
	src, err := s.files.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != wantSize {
		return fmt.Errorf("package store: stage source %q size %d != %d or not regular", srcPath, info.Size(), wantSize)
	}
	if dir := path.Dir(dstPath); dir != "." && dir != "/" {
		if err = w.MkdirAll(ctx, dir); err != nil {
			return s.mapStorageWriteErrLocked(err)
		}
	}

	if opener, ok := s.files.(interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	}); ok {
		streamErr := s.stageCopyStreamLocked(ctx, w, opener, src, dstPath, wantSize)
		if streamErr == nil {
			if err = s.flushVolumeLocked(); err != nil {
				return s.mapStorageWriteErrLocked(err)
			}
			return s.observe()
		}
		if !errors.Is(streamErr, errors.ErrUnsupported) {
			return streamErr
		}
	}

	// Fallback for filesystems without streaming writes (e.g. FAT32 or test fakes).
	data, err := io.ReadAll(io.LimitReader(src, wantSize+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != wantSize {
		return fmt.Errorf("package store: stage source %q read %d != %d", srcPath, len(data), wantSize)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = w.ReplaceFile(ctx, dstPath, data); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err = s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	return s.observe()
}

func (s *Store) stageCopyStreamLocked(
	ctx context.Context,
	w writableLibraryFS,
	opener interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	},
	src io.Reader,
	dstPath string,
	wantSize int64,
) error {
	sf, err := opener.OpenWriteStream(ctx, dstPath)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return err
		}
		return s.mapStorageWriteErrLocked(err)
	}
	keep := false
	defer func() {
		if sf != nil {
			_ = sf.Close()
		}
		if !keep {
			if rm, ok := w.(removableLibraryFS); ok {
				_ = rm.RemoveFile(context.Background(), dstPath)
				_ = s.flushVolumeLocked()
			}
		}
	}()
	buf := make([]byte, smbStageChunkBytes)
	var total, sinceSync int64
	stalled := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		limit := wantSize + 1 - total
		dst := buf
		if int64(len(dst)) > limit {
			dst = dst[:limit]
		}
		n, readErr := src.Read(dst)
		if n > 0 {
			stalled = 0
			total += int64(n)
			if total > wantSize {
				return fmt.Errorf("package store: staged %q exceeded %d bytes", dstPath, wantSize)
			}
			if _, wErr := sf.Write(dst[:n]); wErr != nil {
				return s.mapStorageWriteErrLocked(wErr)
			}
			sinceSync += int64(n)
			if sinceSync >= stagedDiskSyncInterval {
				sinceSync = 0
				if syncErr := sf.Sync(); syncErr != nil {
					return s.mapStorageWriteErrLocked(syncErr)
				}
			}
		} else if readErr == nil {
			stalled++
			if stalled >= 100 {
				return io.ErrNoProgress
			}
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	if total != wantSize {
		return fmt.Errorf("package store: staged %q short read %d != %d", dstPath, total, wantSize)
	}
	if syncErr := sf.Sync(); syncErr != nil {
		return s.mapStorageWriteErrLocked(syncErr)
	}
	closeErr := sf.Close()
	sf = nil
	if closeErr != nil {
		return s.mapStorageWriteErrLocked(closeErr)
	}
	keep = true
	return nil
}

// WriteDataFile writes a small file (such as a staged GDI descriptor or cache
// manifest) under an active writable lease, creating parent directories first.
func (s *Store) WriteDataFile(ctx context.Context, dstPath string, data []byte) (err error) {
	if s == nil || ctx == nil || !pathOK(dstPath) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	if s.isOpenBasePathLocked(dstPath) {
		return ErrBusy
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return err
	}
	if dir := path.Dir(dstPath); dir != "." && dir != "/" {
		if err = w.MkdirAll(ctx, dir); err != nil {
			return s.mapStorageWriteErrLocked(err)
		}
	}
	if err = w.ReplaceFile(ctx, dstPath, data); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err = s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	return s.observe()
}

// RemoveDataFile deletes targetPath under an active writable lease, ignoring
// fs.ErrNotExist.
func (s *Store) RemoveDataFile(ctx context.Context, targetPath string) (err error) {
	if s == nil || ctx == nil || !pathOK(targetPath) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	if s.isOpenBasePathLocked(targetPath) {
		return ErrBusy
	}
	rm, err := s.removableLibraryFSLocked()
	if err != nil {
		return err
	}
	if err = rm.RemoveFile(ctx, targetPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s.mapStorageWriteErrLocked(err)
	}
	if err = s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	return s.observe()
}
