// SPDX-License-Identifier: GPL-3.0-or-later
package storagepolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"

	"github.com/fes-system/fes/platform/embedded/fesos/fat"
)

const (
	// DevModePath matches sources/FogCast/internal/kitdev.DefaultPath on the card FAT.
	DevModePath = "fogcast/dev-mode.json"
	// MaxDevModeBytes bounds fogcast/dev-mode.json reads.
	MaxDevModeBytes = 4096
)

var (
	// ErrDevModeOff reports a hold request when developer mode is disabled.
	ErrDevModeOff = errors.New("the kit is not in developer mode")
	// ErrInvalidDevMode reports malformed or oversized developer mode JSON.
	ErrInvalidDevMode = errors.New("storage policy: invalid developer mode")
)

// DevModeSettings matches sources/FogCast/internal/kitdev.Settings.
type DevModeSettings struct {
	Enabled bool `json:"enabled"`
	Hold    bool `json:"hold"`
}

// ParseDevMode parses fogcast/dev-mode.json strictly without clearing Hold,
// so API callers sending {"enabled":false,"hold":true} reach EncodeDevMode and
// receive ErrDevModeOff. ReadDevMode clears Hold when enabled is false to match
// kitdev.Store.State().
func ParseDevMode(raw []byte) (DevModeSettings, error) {
	if len(raw) == 0 || len(raw) > MaxDevModeBytes {
		return DevModeSettings{}, ErrInvalidDevMode
	}
	var s DevModeSettings
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return DevModeSettings{}, ErrInvalidDevMode
	}
	seen := make(map[string]bool, 2)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return DevModeSettings{}, ErrInvalidDevMode
		}
		seen[name] = true
		switch name {
		case "enabled":
			err = d.Decode(&s.Enabled)
		case "hold":
			err = d.Decode(&s.Hold)
		default:
			return DevModeSettings{}, ErrInvalidDevMode
		}
		if err != nil {
			return DevModeSettings{}, ErrInvalidDevMode
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return DevModeSettings{}, ErrInvalidDevMode
	}
	if _, err := d.Token(); err != io.EOF {
		return DevModeSettings{}, ErrInvalidDevMode
	}
	return s, nil
}

// ReadDevMode reads fogcast/dev-mode.json from fsys. A missing file leaves
// developer mode off with no error. Any read or parse failure fails closed.
// When enabled is false, Hold is cleared to match kitdev.Store.State().
func ReadDevMode(fsys fs.FS) (DevModeSettings, error) {
	if fsys == nil {
		return DevModeSettings{}, nil
	}
	raw, err := fs.ReadFile(fsys, DevModePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DevModeSettings{}, nil
		}
		return DevModeSettings{}, err
	}
	s, err := ParseDevMode(raw)
	if err != nil {
		return DevModeSettings{}, err
	}
	if !s.Enabled {
		s.Hold = false
	}
	return s, nil
}

// EncodeDevMode validates and encodes fogcast/dev-mode.json.
func EncodeDevMode(s DevModeSettings) ([]byte, error) {
	if s.Hold && !s.Enabled {
		return nil, ErrDevModeOff
	}
	if !s.Enabled {
		s.Hold = false
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, ErrInvalidDevMode
	}
	return append(data, '\n'), nil
}

// WriteDevMode atomically writes only fogcast/dev-mode.json while keeping all
// other fogcast/* files write-protected under DualBootAppliancePolicy().
func (v *Volume) WriteDevMode(ctx context.Context, s DevModeSettings) (DevModeSettings, error) {
	if v == nil || v.Volume == nil {
		return DevModeSettings{}, errors.New("storage policy: missing checked volume")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	data, err := EncodeDevMode(s)
	if err != nil {
		return DevModeSettings{}, err
	}
	if !s.Enabled {
		s.Hold = false
	}
	err = v.Volume.ReplaceFile(ctx, DevModePath, data)
	if !errors.Is(err, fat.ErrMutation) && errors.Is(err, fs.ErrNotExist) {
		if mkErr := v.Volume.Mkdir(ctx, "fogcast"); mkErr == nil || errors.Is(mkErr, fs.ErrExist) {
			err = v.Volume.ReplaceFile(ctx, DevModePath, data)
		} else {
			err = mkErr
		}
	}
	if err != nil {
		return DevModeSettings{}, err
	}
	if err := v.Flush(); err != nil {
		return DevModeSettings{}, err
	}
	return s, nil
}
