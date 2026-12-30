// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/model3loader"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	model3BackupRAMFile = "backup_ram.bin"
	model3EEPROMFile    = "eeprom.bin"
)

// OpenStagedDiskImage opens a staged disk image by lowercase SHA-256 for
// read-only random access while retaining the path open against eviction or
// deletion until the returned io.Closer is closed.
func (s *Store) OpenStagedDiskImage(ctx context.Context, sha string) (io.ReaderAt, int64, io.Closer, error) {
	if !digest(sha) {
		return nil, 0, nil, ErrState
	}
	s.mu.Lock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		s.mu.Unlock()
		return nil, 0, nil, err
	}
	target := s.activeDiskImagesRootLocked() + "/" + sha + ".img"
	info, err := fs.Stat(s.files, target)
	if err != nil {
		if errors.Is(err, fat.ErrMutation) {
			err = s.retire(err)
		}
		s.mu.Unlock()
		return nil, 0, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		s.mu.Unlock()
		return nil, 0, nil, errors.New("package store: staged disk image is not a regular file")
	}
	size := info.Size()
	s.mu.Unlock()
	ra, closer, err := s.openBaseFile(ctx, target, size)
	if err != nil {
		return nil, 0, nil, err
	}
	return ra, size, closer, nil
}

// LoadModel3Persistence loads backup_ram.bin and eeprom.bin from
// <core-data-root>/fes.model3/<gameID>/. Returns (nil, nil) when neither exists.
func (s *Store) LoadModel3Persistence(ctx context.Context, gameID string) (*model3loader.Persistence, error) {
	if !protocol.ValidMediaGameID(gameID) {
		return nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureActiveLocked(ctx); err != nil {
		return nil, err
	}
	defer func() { _ = s.observe() }()

	dir := s.activeCoreDataRootLocked() + "/" + protocol.Model3Core + "/" + gameID
	var out model3loader.Persistence

	bramBytes, present, invalid, err := s.readRecordFileLocked(ctx, dir+"/"+model3BackupRAMFile, int64(cg.FesDe25Model3LoaderBackupRamBytes))
	if err != nil {
		return nil, err
	}
	if invalid || (present && len(bramBytes) != int(cg.FesDe25Model3LoaderBackupRamBytes)) {
		return nil, fmt.Errorf("%w: Model 3 backup_ram.bin has unexpected size", ErrCorruptData)
	}
	if present {
		copy(out.BackupRAM[:], bramBytes)
		out.HasBackupRAM = true
	}

	eepSize := int(cg.FesDe25Model3LoaderEepromWords) * 2
	eepBytes, present, invalid, err := s.readRecordFileLocked(ctx, dir+"/"+model3EEPROMFile, int64(eepSize))
	if err != nil {
		return nil, err
	}
	if invalid || (present && len(eepBytes) != eepSize) {
		return nil, fmt.Errorf("%w: Model 3 eeprom.bin has unexpected size", ErrCorruptData)
	}
	if present {
		for i := range out.EEPROM {
			out.EEPROM[i] = binary.LittleEndian.Uint16(eepBytes[i*2:])
		}
		out.HasEEPROM = true
	}

	if !out.HasBackupRAM && !out.HasEEPROM {
		return nil, nil
	}
	return &out, nil
}

// SaveModel3Persistence atomically persists backup_ram.bin and eeprom.bin under
// <core-data-root>/fes.model3/<gameID>/.
func (s *Store) SaveModel3Persistence(ctx context.Context, gameID string, p *model3loader.Persistence) error {
	if !protocol.ValidMediaGameID(gameID) {
		return ErrState
	}
	if p == nil || (!p.HasBackupRAM && !p.HasEEPROM) {
		return nil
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
	dir := s.activeCoreDataRootLocked() + "/" + protocol.Model3Core + "/" + gameID
	if p.HasBackupRAM {
		if err := s.atomicReplaceLocked(ctx, w, dir, dir+"/"+model3BackupRAMFile, p.BackupRAM[:]); err != nil {
			return err
		}
	}
	if p.HasEEPROM {
		raw := make([]byte, int(cg.FesDe25Model3LoaderEepromWords)*2)
		for i, word := range p.EEPROM {
			binary.LittleEndian.PutUint16(raw[i*2:], word)
		}
		if err := s.atomicReplaceLocked(ctx, w, dir, dir+"/"+model3EEPROMFile, raw); err != nil {
			return err
		}
	}
	if err := s.flushVolumeLocked(); err != nil {
		return s.mapStorageWriteErrLocked(err)
	}
	return nil
}
