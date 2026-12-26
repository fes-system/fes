// SPDX-License-Identifier: GPL-3.0-or-later
package atapaged

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// DeltaVolume is the minimal filesystem subset required for copy-on-write
// ATA delta storage (satisfied directly by *fat.Volume).
type DeltaVolume interface {
	Open(name string) (fs.File, error)
	ReplaceFile(ctx context.Context, name string, data []byte) error
	MkdirAll(ctx context.Context, name string) error
}

// FATDeltaStore persists 64 KiB copy-on-write chunks and committed ATA disk
// metadata under a bounded directory inside a FAT volume using ReplaceFile.
type FATDeltaStore struct {
	mu  sync.Mutex
	vol DeltaVolume
	dir string
}

// NewFATDeltaStore constructs a DeltaStore rooted at dir inside vol.
func NewFATDeltaStore(vol DeltaVolume, dir string) (*FATDeltaStore, error) {
	dir = path.Clean(dir)
	if vol == nil || dir == "." || !fs.ValidPath(dir) {
		return nil, fmt.Errorf("%w: invalid delta store directory %q", ErrInvalidImage, dir)
	}
	return &FATDeltaStore{vol: vol, dir: dir}, nil
}

func (s *FATDeltaStore) chunkPath(chunkIndex uint32) string {
	return fmt.Sprintf("%s/C%08X.BIN", s.dir, chunkIndex)
}

func (s *FATDeltaStore) commitPath() string {
	return s.dir + "/COMMIT.JSN"
}

func (s *FATDeltaStore) readRegularFile(ctx context.Context, name string, limit int64) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	f, err := s.vol.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > limit {
		return nil, false, fmt.Errorf("%w: invalid delta file %q size %d", ErrInvalidImage, name, info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) != info.Size() {
		return nil, false, fmt.Errorf("%w: short read on %q", ErrInvalidImage, name)
	}
	return data, true, nil
}

// LoadChunk reads a persisted 64 KiB delta chunk if present.
func (s *FATDeltaStore) LoadChunk(ctx context.Context, chunkIndex uint32) ([]byte, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if chunkIndex >= generated.FesDe25AtaPagedLargeMaxChunks {
		return nil, false, fmt.Errorf("%w: chunk index %d out of range", ErrInvalidImage, chunkIndex)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok, err := s.readRegularFile(ctx, s.chunkPath(chunkIndex), int64(ChunkBytes))
	if err != nil || !ok {
		return nil, ok, err
	}
	if len(data) != ChunkBytes {
		return nil, false, fmt.Errorf("%w: chunk %d length %d != %d", ErrInvalidImage, chunkIndex, len(data), ChunkBytes)
	}
	return data, true, nil
}

// SaveChunk persists one 64 KiB delta chunk using copy-on-write ReplaceFile.
func (s *FATDeltaStore) SaveChunk(ctx context.Context, chunkIndex uint32, data []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if chunkIndex >= generated.FesDe25AtaPagedLargeMaxChunks || len(data) != ChunkBytes {
		return fmt.Errorf("%w: invalid chunk %d length %d", ErrInvalidImage, chunkIndex, len(data))
	}
	copyBuf := bytes.Clone(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.vol.MkdirAll(ctx, s.dir); err != nil {
		return err
	}
	return s.vol.ReplaceFile(ctx, s.chunkPath(chunkIndex), copyBuf)
}

// LoadCommitted loads the persisted ATA geometry/CRC commit record if present.
func (s *FATDeltaStore) LoadCommitted(ctx context.Context) (CommittedState, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok, err := s.readRegularFile(ctx, s.commitPath(), 4096)
	if err != nil || !ok {
		return CommittedState{}, ok, err
	}
	var state CommittedState
	if err := json.Unmarshal(data, &state); err != nil {
		return CommittedState{}, false, err
	}
	return state, true, nil
}

// SaveCommitted persists the ATA geometry/CRC commit record using ReplaceFile.
func (s *FATDeltaStore) SaveCommitted(ctx context.Context, state CommittedState) error {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.vol.MkdirAll(ctx, s.dir); err != nil {
		return err
	}
	return s.vol.ReplaceFile(ctx, s.commitPath(), append(raw, '\n'))
}
