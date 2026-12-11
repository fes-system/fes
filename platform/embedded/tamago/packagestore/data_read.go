// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"runtime"
	"strconv"

	"github.com/fes-system/fes/platform/embedded/tamago/fat"
)

// StatDataFile returns file metadata for path under an active storage lease.
func (s *Store) StatDataFile(ctx context.Context, name string) (info fs.FileInfo, err error) {
	if s == nil || ctx == nil || !pathOK(name) {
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
	defer func() {
		if e := s.observe(); e != nil {
			info, err = nil, errors.Join(err, e)
		}
	}()
	info, err = fs.Stat(s.files, name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, s.retire(err)
		}
		return nil, err
	}
	return info, nil
}

// ReadDataFile reads at most maxBytes from path under an active storage lease.
// It is intended for read-only shared manifests and metadata records.
func (s *Store) ReadDataFile(ctx context.Context, name string, maxBytes int64) (data []byte, err error) {
	if s == nil || ctx == nil || !pathOK(name) || maxBytes <= 0 {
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
	defer func() {
		if e := s.observe(); e != nil {
			data, err = nil, errors.Join(err, e)
		}
	}()
	f, err := s.files.Open(name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, s.retire(err)
		}
		return nil, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			data = nil
			err = errors.Join(err, e)
		}
	}()
	info, statErr := f.Stat()
	if statErr != nil {
		return nil, statErr
	}
	if info.IsDir() || info.Size() < 0 || info.Size() > maxBytes {
		return nil, ErrState
	}
	limited := io.LimitReader(f, maxBytes+1)
	data, err = io.ReadAll(limited)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, s.retire(err)
		}
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrState
	}
	return data, nil
}

// ReadDataDir lists directory entries under name under an active storage lease.
func (s *Store) ReadDataDir(ctx context.Context, name string) (entries []fs.DirEntry, err error) {
	if s == nil || ctx == nil || !pathOK(name) {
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
	defer func() {
		if e := s.observe(); e != nil {
			entries, err = nil, errors.Join(err, e)
		}
	}()
	entries, err = fs.ReadDir(s.files, name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, s.retire(err)
		}
		return nil, err
	}
	return entries, nil
}

// HashDataFile streams at most maxBytes of a regular file under an active
// storage lease and returns its lowercase SHA-256 hex digest and size.
func (s *Store) HashDataFile(ctx context.Context, name string, maxBytes int64) (digestHex string, size int64, err error) {
	return s.digestDataFile(ctx, name, maxBytes, maxBytes, false)
}

// FingerprintDataFile computes a bounded SHA-256 identity over metadata and the
// first prefixBytes of a regular file so multi-megabyte disk images do not need
// full streaming at startup.
func (s *Store) FingerprintDataFile(ctx context.Context, name string, prefixBytes int64) (digestHex string, size int64, err error) {
	return s.digestDataFile(ctx, name, 1<<40, prefixBytes, true)
}

func (s *Store) digestDataFile(ctx context.Context, name string, maxFileSize, readLimit int64, header bool) (digestHex string, size int64, err error) {
	if s == nil || ctx == nil || !pathOK(name) || maxFileSize <= 0 || readLimit <= 0 {
		return "", 0, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return "", 0, err
	}
	if err = s.observe(); err != nil {
		return "", 0, err
	}
	if !s.last.Active || !s.last.Prepared {
		return "", 0, ErrState
	}
	defer func() {
		if e := s.observe(); e != nil {
			digestHex, size, err = "", 0, errors.Join(err, e)
		}
	}()
	f, err := s.files.Open(name)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return "", 0, s.retire(err)
		}
		return "", 0, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			digestHex, size, err = "", 0, errors.Join(err, e)
		}
	}()
	info, statErr := f.Stat()
	if statErr != nil {
		return "", 0, statErr
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxFileSize {
		return "", 0, ErrState
	}
	wantRead := info.Size()
	if readLimit < wantRead {
		wantRead = readLimit
	}
	sum := sha256.New()
	if header {
		sum.Write([]byte("fes-ata-v1\x00"))
		sum.Write([]byte(name))
		sum.Write([]byte{0})
		sum.Write([]byte(strconv.FormatInt(info.Size(), 10)))
		sum.Write([]byte{0})
	}
	buf := make([]byte, 64<<10)
	var total int64
	stalled := 0
	for total < wantRead {
		if err = ctx.Err(); err != nil {
			return "", 0, err
		}
		toRead := len(buf)
		if rem := wantRead - total; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, e := f.Read(buf[:toRead])
		if n < 0 || n > toRead {
			return "", 0, errors.New("package store: invalid data reader count")
		}
		if n > 0 {
			sum.Write(buf[:n])
			total += int64(n)
			stalled = 0
		}
		runtime.Gosched()
		if e != nil && !errors.Is(e, io.EOF) {
			if errors.Is(e, fat.ErrMutation) {
				return "", 0, s.retire(e)
			}
			return "", 0, e
		}
		if errors.Is(e, io.EOF) {
			break
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return "", 0, io.ErrNoProgress
			}
		}
	}
	if total != wantRead {
		return "", 0, errors.New("package store: file length changed during hash")
	}
	return hex.EncodeToString(sum.Sum(nil)), info.Size(), nil
}
