// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/protocol"
)

const discSourceSuffix = ".source"

// ProbeDiscImage reports a staged game disc derived from source, matching
// Linux misterruntime.Runtime.DiscImage.
func (s *Store) ProbeDiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, error) {
	if !digest(source) {
		return protocol.DiskImageStatus{}, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	defer func() { _ = s.observe() }()
	root := s.activeDiskImagesRootLocked()
	entries, err := fs.ReadDir(s.files, root)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return protocol.DiskImageStatus{}, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return protocol.DiskImageStatus{}, nil
		}
		return protocol.DiskImageStatus{}, err
	}
	for _, entry := range entries {
		name := entry.Name()
		imgName, ok := strings.CutSuffix(name, discSourceSuffix)
		if !ok {
			continue
		}
		sha, ok := strings.CutSuffix(imgName, ".img")
		if !ok || !digest(sha) {
			continue
		}
		held, rErr := fs.ReadFile(s.files, path.Join(root, name))
		if rErr != nil || string(held) != source {
			continue
		}
		info, sErr := fs.Stat(s.files, path.Join(root, imgName))
		if sErr != nil || !info.Mode().IsRegular() || !protocol.AdmitDiscImageSize(info.Size()) {
			continue
		}
		return protocol.DiskImageStatus{
			SHA256: sha,
			Size:   info.Size(),
			Staged: true,
		}, nil
	}
	return protocol.DiskImageStatus{}, nil
}

// StageDiscImage streams a game disc onto kit storage, names it by the SHA-256
// of what was written (without boot ROMs in front of the disc), and records its host source key in <sha>.img.source.
func (s *Store) StageDiscImage(ctx context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, error) {
	if !digest(source) || !protocol.AdmitDiscImageSize(size) || body == nil {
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
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, root); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	s.evictDiskImagesLocked(ctx, w, root, "")

	if fb, ok := s.files.(interface {
		FreeBytes(context.Context, string) (uint64, bool)
	}); ok {
		if free, valid := fb.FreeBytes(ctx, root+"/probe"); valid && free < uint64(size)+stagedDiskMinHeadroom {
			return protocol.DiskImageStatus{}, ErrNoSpace
		}
	}

	tmpPath := path.Join(root, fmt.Sprintf(".stage-%d", stageSequence.Add(1)))
	var sha string
	if opener, ok := s.files.(interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	}); ok {
		sha, err = s.stageDiscStreamToTempLocked(ctx, w, opener, tmpPath, size, body)
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			return protocol.DiskImageStatus{}, err
		}
	}
	if sha == "" {
		if size > maxBufferedDiskImageBytes {
			return protocol.DiskImageStatus{}, ErrNoSpace
		}
		buf := make([]byte, int(size))
		n, rErr := readExactStreamBuffer(ctx, body, buf)
		if rErr != nil {
			return protocol.DiskImageStatus{}, errors.Join(ErrTransferFailed, rErr)
		}
		if n < size {
			return protocol.DiskImageStatus{}, ErrTransferFailed
		}
		if n != size {
			return protocol.DiskImageStatus{}, ErrDigestMismatch
		}
		hash := protocol.NewDiscHash()
		_, _ = hash.Write(buf)
		sha = hash.Digest()
		finalPath := path.Join(root, sha+".img")
		if s.isOpenBasePathLocked(finalPath) {
			return protocol.DiskImageStatus{}, ErrBusy
		}
		if err := s.atomicReplaceLocked(ctx, w, root, finalPath, buf); err != nil {
			return protocol.DiskImageStatus{}, err
		}
		if err := s.atomicReplaceLocked(ctx, w, root, finalPath+discSourceSuffix, []byte(source)); err != nil {
			return protocol.DiskImageStatus{}, err
		}
		return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
	}

	finalPath := path.Join(root, sha+".img")
	if s.isOpenBasePathLocked(finalPath) {
		if rm, ok := w.(removableLibraryFS); ok {
			_ = rm.RemoveFile(context.Background(), tmpPath)
			_ = s.flushVolumeLocked()
		}
		return protocol.DiskImageStatus{}, ErrBusy
	}
	if err := renameReplacingLocked(ctx, w, tmpPath, finalPath); err != nil {
		if rm, ok := w.(removableLibraryFS); ok {
			_ = rm.RemoveFile(context.Background(), tmpPath)
			_ = s.flushVolumeLocked()
		}
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if err := s.atomicReplaceLocked(ctx, w, root, finalPath+discSourceSuffix, []byte(source)); err != nil {
		return protocol.DiskImageStatus{}, err
	}
	if err := s.flushVolumeLocked(); err != nil {
		return protocol.DiskImageStatus{}, s.mapStorageWriteErrLocked(err)
	}
	if observed := s.observe(); observed != nil {
		return protocol.DiskImageStatus{}, observed
	}
	return protocol.DiskImageStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func (s *Store) stageDiscStreamToTempLocked(
	ctx context.Context,
	w writableLibraryFS,
	opener interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	},
	tmpPath string,
	size int64,
	body io.Reader,
) (string, error) {
	sf, err := opener.OpenWriteStream(ctx, tmpPath)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return "", err
		}
		return "", s.mapStorageWriteErrLocked(err)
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
	const discStageWriteBytes = 128 << 10
	hash := protocol.NewDiscHash()
	chunk := make([]byte, discStageWriteBytes)
	var total, sinceSync int64
	buffered := 0
	stalled := 0
	flushChunk := func() error {
		if buffered == 0 {
			return nil
		}
		_, _ = hash.Write(chunk[:buffered])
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
			return "", errors.Join(ErrTransferFailed, ctxErr)
		}
		remaining := size + 1 - total
		dst := chunk[buffered:]
		if int64(len(dst)) > remaining {
			dst = dst[:remaining]
		}
		n, readErr := body.Read(dst)
		if n > 0 {
			stalled = 0
			buffered += n
			total += int64(n)
			if total > size {
				return "", ErrDigestMismatch
			}
			if buffered == len(chunk) {
				if err := flushChunk(); err != nil {
					return "", err
				}
			}
		} else if readErr == nil {
			stalled++
			if stalled >= 100 {
				return "", errors.Join(ErrTransferFailed, io.ErrNoProgress)
			}
		}
		if runtime.GOOS == "tamago" {
			runtime.Gosched()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", errors.Join(ErrTransferFailed, readErr)
		}
	}
	if err := flushChunk(); err != nil {
		return "", err
	}
	if total < size {
		return "", ErrTransferFailed
	}
	if err := sf.Sync(); err != nil {
		return "", s.mapStorageWriteErrLocked(err)
	}
	if err := sf.Close(); err != nil {
		sf = nil
		return "", s.mapStorageWriteErrLocked(err)
	}
	sf = nil
	keep = true
	return hash.Digest(), nil
}

// OpenStagedDiscImage opens a previously staged disc image by SHA-256 and exact
// size, pinning it against eviction until the returned closer is called.
func (s *Store) OpenStagedDiscImage(ctx context.Context, sha string, size int64) (io.ReaderAt, io.Closer, error) {
	if !digest(sha) || !protocol.AdmitDiscImageSize(size) {
		return nil, nil, ErrState
	}
	s.mu.Lock()
	target := s.activeDiskImagesRootLocked() + "/" + sha + ".img"
	s.mu.Unlock()
	return s.openBaseFile(ctx, target, size)
}

type tempStreamCloser struct {
	store  *Store
	path   string
	inner  io.Closer
	closed bool
}

func (c *tempStreamCloser) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	err := c.inner.Close()
	c.store.removeTempDiscStream(c.path)
	return err
}

func (s *Store) removeTempDiscStream(target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isOpenBasePathLocked(target) {
		return
	}
	w, err := s.removableLibraryFSLocked()
	if err != nil {
		return
	}
	s.invalidateCacheLocked()
	_ = w.RemoveFile(context.Background(), target)
	_ = s.flushVolumeLocked()
}

// StageTempDiscStream streams a disc upload that names no staged copy
// to a temporary file under the staged images root (falling back to RAM
// only for small images on non-streaming test filesystems). Closing the
// returned closer closes the handle and deletes the temporary file.
func (s *Store) StageTempDiscStream(ctx context.Context, size int64, body io.Reader) (io.ReaderAt, io.Closer, error) {
	if !protocol.AdmitDiscImageSize(size) || body == nil {
		return nil, nil, ErrState
	}
	s.mu.Lock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		s.mu.Unlock()
		return nil, nil, err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, nil, err
	}
	root := s.activeDiskImagesRootLocked()
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, root); err != nil {
		s.mu.Unlock()
		return nil, nil, s.mapStorageWriteErrLocked(err)
	}
	s.evictDiskImagesLocked(ctx, w, root, "")

	if opener, ok := s.files.(interface {
		OpenWriteStream(context.Context, string) (storagepolicy.StreamWriteFile, error)
	}); ok {
		if fb, ok := s.files.(interface {
			FreeBytes(context.Context, string) (uint64, bool)
		}); ok {
			if free, valid := fb.FreeBytes(ctx, root+"/probe"); valid && free < uint64(size)+stagedDiskMinHeadroom {
				s.mu.Unlock()
				return nil, nil, ErrNoSpace
			}
		}
		tmpPath := path.Join(root, fmt.Sprintf(".stream-%d.tmp", stageSequence.Add(1)))
		_, sErr := s.stageDiscStreamToTempLocked(ctx, w, opener, tmpPath, size, body)
		s.mu.Unlock()
		if !errors.Is(sErr, errors.ErrUnsupported) {
			if sErr != nil {
				return nil, nil, sErr
			}
			ra, closer, oErr := s.openBaseFile(ctx, tmpPath, size)
			if oErr != nil {
				s.removeTempDiscStream(tmpPath)
				return nil, nil, oErr
			}
			return ra, &tempStreamCloser{store: s, path: tmpPath, inner: closer}, nil
		}
	} else {
		s.mu.Unlock()
	}

	if size > maxBufferedDiskImageBytes {
		return nil, nil, ErrNoSpace
	}
	buf := make([]byte, int(size))
	n, rErr := readExactStreamBuffer(ctx, body, buf)
	if rErr != nil {
		return nil, nil, errors.Join(ErrTransferFailed, rErr)
	}
	if n != size {
		return nil, nil, ErrTransferFailed
	}
	return bytes.NewReader(buf), io.NopCloser(nil), nil
}
