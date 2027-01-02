// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package backupstore provides an atomic durable filesystem store backing
// de25engine.Config.SaveBackup on DE25 Linux (ADR 0019 Stage 2c).
package backupstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// MaxBackupBytes bounds a single persisted backup payload.
const MaxBackupBytes = 32 * 1024 * 1024

var (
	// ErrInvalidArgument reports invalid root, coreID, packageID, generation, or payload size.
	ErrInvalidArgument = errors.New("backupstore: invalid argument")
)

// Info describes a stored backup entry returned by Inspect.
type Info struct {
	Exists  bool
	Size    int64
	SHA256  string
	ModTime time.Time
}

// Store persists core backup RAM images atomically beneath root.
type Store struct {
	mu   sync.Mutex
	root string
}

// New opens or creates a backup store rooted at root (absolute, clean path).
func New(root string) (*Store, error) {
	if root == "" || !filepath.IsAbs(root) || strings.ContainsRune(root, 0) {
		return nil, fmt.Errorf("%w: root must be a non-empty absolute path", ErrInvalidArgument)
	}
	clean := filepath.Clean(root)
	if err := ensureDirSynced(clean); err != nil {
		return nil, fmt.Errorf("backupstore: mkdir root: %w", err)
	}
	return &Store{root: clean}, nil
}

func isValidCoreID(id string) bool {
	if len(id) == 0 || len(id) > 128 || id == "." || id == ".." || strings.Contains(id, "..") {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (s *Store) pathFor(coreID, packageID string, unit uint8) (string, string, error) {
	if !isValidCoreID(coreID) {
		return "", "", fmt.Errorf("%w: invalid core ID", ErrInvalidArgument)
	}
	if !isLowerHex64(packageID) {
		return "", "", fmt.Errorf("%w: invalid package ID", ErrInvalidArgument)
	}
	dir := filepath.Join(s.root, coreID, packageID)
	final := filepath.Join(dir, fmt.Sprintf("unit-%d.bin", unit))
	return dir, final, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func ensureDirSynced(path string) error {
	clean := filepath.Clean(path)
	if _, err := os.Stat(clean); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(clean)
	if parent != clean {
		if err := ensureDirSynced(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(clean, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if parent != clean {
		return syncDir(parent)
	}
	return nil
}

// SaveBackup atomically writes data for (coreID, packageID, unit) and fsyncs
// both the file and its parent directory. It matches de25engine.Config.SaveBackup.
func (s *Store) SaveBackup(ctx context.Context, coreID, packageID string, generation uint64, unit uint8, data []byte) (protocol.MediaUnitStatus, error) {
	if err := ctx.Err(); err != nil {
		return protocol.MediaUnitStatus{}, err
	}
	if generation == 0 {
		return protocol.MediaUnitStatus{}, fmt.Errorf("%w: generation must be nonzero", ErrInvalidArgument)
	}
	if len(data) == 0 || len(data) > MaxBackupBytes {
		return protocol.MediaUnitStatus{}, fmt.Errorf("%w: data size %d outside [1, %d]", ErrInvalidArgument, len(data), MaxBackupBytes)
	}
	dir, finalPath, err := s.pathFor(coreID, packageID, unit)
	if err != nil {
		return protocol.MediaUnitStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return protocol.MediaUnitStatus{}, err
	}
	if err := ensureDirSynced(dir); err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: mkdir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".save-*.tmp")
	if err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: create temp: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	written := 0
	for written < len(data) {
		n, wErr := tmp.Write(data[written:])
		if wErr != nil {
			_ = tmp.Close()
			return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: write temp: %w", wErr)
		}
		written += n
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: close temp: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: chmod temp: %w", err)
	}
	if err := os.Rename(tmpName, finalPath); err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: rename temp: %w", err)
	}
	committed = true
	if err := syncDir(dir); err != nil {
		return protocol.MediaUnitStatus{}, fmt.Errorf("backupstore: sync dir: %w", err)
	}
	saveable := true
	return protocol.MediaUnitStatus{
		Unit:     unit,
		State:    protocol.MediaUnitReady,
		Saveable: &saveable,
	}, nil
}

// Load reads the persisted backup image for (coreID, packageID, unit).
// Returns os.ErrNotExist when no backup exists.
func (s *Store) Load(coreID, packageID string, unit uint8) ([]byte, error) {
	_, finalPath, err := s.pathFor(coreID, packageID, unit)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.Open(finalPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxBackupBytes+1))
	if err != nil {
		return nil, fmt.Errorf("backupstore: read: %w", err)
	}
	if len(data) > MaxBackupBytes {
		return nil, fmt.Errorf("%w: stored backup exceeds %d bytes", ErrInvalidArgument, MaxBackupBytes)
	}
	return data, nil
}

// Inspect returns existence, size, SHA-256 hex digest, and modification time
// for (coreID, packageID, unit).
func (s *Store) Inspect(coreID, packageID string, unit uint8) (Info, error) {
	_, finalPath, err := s.pathFor(coreID, packageID, unit)
	if err != nil {
		return Info{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := os.Stat(finalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Info{Exists: false}, nil
		}
		return Info{}, err
	}
	if st.Size() > MaxBackupBytes {
		return Info{}, fmt.Errorf("%w: stored backup exceeds %d bytes", ErrInvalidArgument, MaxBackupBytes)
	}
	f, err := os.Open(finalPath)
	if err != nil {
		return Info{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, MaxBackupBytes+1)); err != nil {
		return Info{}, err
	}
	return Info{
		Exists:  true,
		Size:    st.Size(),
		SHA256:  hex.EncodeToString(h.Sum(nil)),
		ModTime: st.ModTime(),
	}, nil
}

// Discard deletes the stored backup for (coreID, packageID, unit) and fsyncs
// its directory. Missing backups return nil.
func (s *Store) Discard(coreID, packageID string, unit uint8) error {
	dir, finalPath, err := s.pathFor(coreID, packageID, unit)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Remove(finalPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncDir(dir)
}
