// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"runtime"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
)

const (
	PreferencesPath             = "FES/PREFS.JSON"
	FESData3PreferencesPath     = "fesdata3/tamago/prefs.json"
	LinuxTenfootPreferencesPath = "fogcast/state/FogCast/tenfoot.json"
	MaxPreferencesBytes         = 65536
)

// SetPreferencesPath configures the primary preferences file location and
// whether WritePreferences may create parent directories and a new file when
// the target is absent (used on shared dual-boot FESDATA3 mounts).
func (s *Store) SetPreferencesPath(target string, allowCreate bool) error {
	if s == nil {
		return ErrState
	}
	if target != "" && !pathOK(target) {
		return ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prefsPath = target
	s.allowCreatePrefs = allowCreate
	return nil
}

// AllowCreatePreferences reports whether startup may treat an absent
// preferences file as initialized defaults and create it on the next write.
func (s *Store) AllowCreatePreferences() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowCreatePrefs
}

func (s *Store) activePrefsPathLocked() string {
	if s.prefsPath != "" {
		return s.prefsPath
	}
	return PreferencesPath
}

func validPreferences(data []byte) bool {
	data = bytes.TrimSpace(data)
	return len(data) > 0 && len(data) <= MaxPreferencesBytes && data[0] == '{' && json.Valid(data)
}

// ReadPreferences reads one bounded application settings object under this
// store's active lease. It supplies no package metadata or programming grant.
func (s *Store) ReadPreferences(ctx context.Context) (data []byte, err error) {
	if s == nil || ctx == nil {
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
			data = nil
			err = errors.Join(err, e)
		}
	}()
	primary := s.activePrefsPathLocked()
	data, err = s.readPreferencesLocked(ctx, primary)
	if err == nil || !errors.Is(err, fs.ErrNotExist) || primary == PreferencesPath {
		return data, err
	}
	for _, fallback := range []string{PreferencesPath, LinuxTenfootPreferencesPath} {
		if fallbackData, fallbackErr := s.readPreferencesLocked(ctx, fallback); fallbackErr == nil {
			return fallbackData, nil
		}
	}
	return nil, err
}

func (s *Store) readPreferencesLocked(ctx context.Context, target string) (data []byte, err error) {
	f, err := s.files.Open(target)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := f.Close(); e != nil {
			data = nil
			err = errors.Join(err, e)
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > MaxPreferencesBytes {
		return nil, errors.New("package store: invalid bounded preferences file")
	}
	data = make([]byte, int(info.Size())+1)
	offset, stalled := 0, 0
	for offset < len(data) {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		n, e := f.Read(data[offset:])
		if n < 0 || n > len(data)-offset {
			return nil, errors.New("package store: invalid preferences reader count")
		}
		offset += n
		if e != nil && !errors.Is(e, io.EOF) {
			return nil, e
		}
		if errors.Is(e, io.EOF) {
			break
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return nil, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		runtime.Gosched()
	}
	if int64(offset) != info.Size() || !validPreferences(data[:offset]) {
		return nil, errors.New("package store: changed or invalid preferences object")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return data[:offset], nil
}

// preferenceRefusal reports whether err is one of refusals and left the mount
// healthy. fat.ErrMutation never qualifies, whatever its joined cause: FAT
// retires its mount when IO fails after a mutation started, so an sdhci socket
// write-protect refusal between sectors arrives as ErrMutation joined with
// block.ErrReadOnly.
func preferenceRefusal(err error, refusals ...error) bool {
	if errors.Is(err, fat.ErrMutation) {
		return false
	}
	for _, refusal := range refusals {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

// WritePreferences replaces only the existing settings file and serializes
// against retention/containment. The trusted filesystem's copy-on-write
// ReplaceFile commits the update in a single directory-entry write, may grow
// the file beyond its prior allocation and must finish its device flush before
// success. A filesystem without ReplaceFile is read-only. A missing settings
// file is refused, never created.
func (s *Store) WritePreferences(ctx context.Context, data []byte) error {
	if s == nil || ctx == nil {
		return ErrState
	}
	if !validPreferences(data) || len(data) > MaxPreferencesBytes {
		return errors.New("package store: invalid bounded preferences object")
	}
	data = bytes.Clone(data)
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
	replacer, ok := s.files.(interface {
		ReplaceFile(context.Context, string, []byte) error
	})
	if !ok {
		return block.ErrReadOnly
	}
	target := s.activePrefsPathLocked()
	if s.allowCreatePrefs {
		if dir := path.Dir(target); dir != "." && dir != "" {
			if mkder, hasMkdir := s.files.(interface {
				MkdirAll(context.Context, string) error
			}); hasMkdir {
				if mkErr := mkder.MkdirAll(ctx, dir); mkErr != nil {
					if observed := s.observe(); observed != nil {
						return errors.Join(mkErr, observed)
					}
					if !preferenceRefusal(mkErr, block.ErrReadOnly, fat.ErrCapacity, fat.ErrNoSpace, ext4.ErrNoSpace, fs.ErrPermission) {
						return s.retire(mkErr)
					}
					return mkErr
				}
			}
		}
	} else {
		// ReplaceFile creates absent targets, so verify the target already
		// exists as a regular file before writing on non-create stores.
		f, err := s.files.Open(target)
		if err != nil {
			if observed := s.observe(); observed != nil {
				return errors.Join(err, observed)
			}
			if !preferenceRefusal(err, block.ErrReadOnly, fs.ErrNotExist) {
				return s.retire(err)
			}
			return err
		}
		info, statErr := f.Stat()
		closeErr := f.Close()
		if err = errors.Join(statErr, closeErr); err != nil {
			if observed := s.observe(); observed != nil {
				return errors.Join(err, observed)
			}
			return s.retire(err)
		}
		if !info.Mode().IsRegular() {
			return errors.New("package store: invalid bounded preferences file")
		}
	}
	// Once issued, complete the bounded filesystem replace/flush even if the
	// requester disconnects. A context timeout is not evidence of rollback.
	s.invalidateCacheLocked()
	err := replacer.ReplaceFile(context.Background(), target, data)
	if observed := s.observe(); observed != nil {
		return errors.Join(err, observed)
	}
	if err != nil && !preferenceRefusal(err, block.ErrReadOnly, fat.ErrCapacity, fat.ErrNoSpace, ext4.ErrNoSpace, fs.ErrNotExist, fs.ErrPermission) {
		return s.retire(err)
	}
	return err
}
