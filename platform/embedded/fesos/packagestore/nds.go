// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"errors"
	"io/fs"
	"path"

	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *Store) ndsGameDirLocked(gameID string) string {
	return path.Join(s.activeCoreDataRootLocked(), protocol.NDSCore, gameID)
}

// LoadNDSBackup reads <core-data-root>/fes.nds/<gameID>/<cardSHA256>.bin.
// Missing files return (nil, nil). Size mismatches return ErrCorruptData.
func (s *Store) LoadNDSBackup(ctx context.Context, gameID, cardSHA256 string, capacity uint32) ([]byte, error) {
	if !protocol.ValidMediaGameID(gameID) || !digest(cardSHA256) || !protocol.ValidNDSSaveBytes(capacity) {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = s.observe() }()
	data, err := fs.ReadFile(s.files, path.Join(s.ndsGameDirLocked(gameID), cardSHA256+".bin"))
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			return nil, s.retire(err)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if uint32(len(data)) != capacity {
		return nil, ErrCorruptData
	}
	return data, nil
}

// SaveNDSBackup atomically writes <core-data-root>/fes.nds/<gameID>/<cardSHA256>.bin.
func (s *Store) SaveNDSBackup(ctx context.Context, gameID, cardSHA256 string, data []byte) error {
	if !protocol.ValidMediaGameID(gameID) || !digest(cardSHA256) || !protocol.ValidNDSSaveBytes(uint32(len(data))) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return err
	}
	w, err := s.writableLibraryFSLocked()
	if err != nil {
		return err
	}
	dir := s.ndsGameDirLocked(gameID)
	s.invalidateCacheLocked()
	if err := w.MkdirAll(ctx, dir); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err := w.ReplaceFile(ctx, path.Join(dir, cardSHA256+".bin"), data); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	if err := s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	return s.observe()
}
