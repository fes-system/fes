// SPDX-License-Identifier: GPL-3.0-or-later

package bootconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
)

const (
	TrialPath           = "FES/TRIAL.CFG"
	TrialMaxBytes       = 256
	TrialStatePending   = "pending"
	TrialStateArmed     = "armed"
	TrialStateRolledBack = "rolled_back"
	TrialStateConfirmed = "confirmed"
	DefaultTrialAttempts = 1
	MaxTrialAttempts    = 3
)

// ErrInvalidTrial indicates malformed or inconsistent FES/TRIAL.CFG contents.
var ErrInvalidTrial = errors.New("bootconfig: invalid trial config")

// TrialConfig holds the persistent dual-boot A/B upload trial state in FES/TRIAL.CFG.
type TrialConfig struct {
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	SHA256   string `json:"sha256"`
}

// TrialFS extends WritableFS with deletion so confirmed or restored trials can remove FES/TRIAL.CFG.
type TrialFS interface {
	WritableFS
	RemoveFile(ctx context.Context, name string) error
}

func isValidTrialState(state string) bool {
	return state == TrialStatePending || state == TrialStateArmed || state == TrialStateRolledBack
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validateTrialInvariants(t TrialConfig) error {
	if !isValidTrialState(t.State) {
		return fmt.Errorf("%w: invalid trial state %q", ErrInvalidTrial, t.State)
	}
	if t.Attempts < 0 || t.Attempts > MaxTrialAttempts {
		return fmt.Errorf("%w: attempts %d outside [0, %d]", ErrInvalidTrial, t.Attempts, MaxTrialAttempts)
	}
	if t.State == TrialStatePending && t.Attempts == 0 {
		return fmt.Errorf("%w: pending trial requires attempts >= 1", ErrInvalidTrial)
	}
	if t.State == TrialStateRolledBack && t.Attempts != 0 {
		return fmt.Errorf("%w: rolled_back trial requires attempts == 0", ErrInvalidTrial)
	}
	if !isLowerHex64(t.SHA256) {
		return fmt.Errorf("%w: invalid sha256 digest", ErrInvalidTrial)
	}
	return nil
}

// ParseTrial decodes raw FES/TRIAL.CFG bytes according to the shared selector contract.
func ParseTrial(raw []byte) (TrialConfig, error) {
	if len(raw) == 0 || len(raw) > TrialMaxBytes {
		return TrialConfig{}, fmt.Errorf("%w: length %d outside [1, %d]", ErrInvalidTrial, len(raw), TrialMaxBytes)
	}
	for i, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\r' && b != '\n') || b >= 0x7f {
			return TrialConfig{}, fmt.Errorf("%w: non-ASCII byte at offset %d", ErrInvalidTrial, i)
		}
	}
	var cfg TrialConfig
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			return TrialConfig{}, fmt.Errorf("%w: malformed line %q", ErrInvalidTrial, trimmed)
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])
		if seen[key] {
			return TrialConfig{}, fmt.Errorf("%w: duplicate key %q", ErrInvalidTrial, key)
		}
		seen[key] = true
		switch key {
		case "format":
			if val != "1" {
				return TrialConfig{}, fmt.Errorf("%w: unsupported format %q", ErrInvalidTrial, val)
			}
		case "state":
			if !isValidTrialState(val) {
				return TrialConfig{}, fmt.Errorf("%w: invalid trial state %q", ErrInvalidTrial, val)
			}
			cfg.State = val
		case "attempts":
			if len(val) != 1 || val[0] < '0' || val[0] > '0'+MaxTrialAttempts {
				return TrialConfig{}, fmt.Errorf("%w: invalid attempts %q", ErrInvalidTrial, val)
			}
			n, _ := strconv.Atoi(val)
			cfg.Attempts = n
		case "sha256":
			if !isLowerHex64(val) {
				return TrialConfig{}, fmt.Errorf("%w: invalid sha256 %q", ErrInvalidTrial, val)
			}
			cfg.SHA256 = val
		default:
			return TrialConfig{}, fmt.Errorf("%w: unknown key %q", ErrInvalidTrial, key)
		}
	}
	if !seen["format"] || !seen["state"] || !seen["attempts"] || !seen["sha256"] {
		return TrialConfig{}, fmt.Errorf("%w: missing required trial field", ErrInvalidTrial)
	}
	if err := validateTrialInvariants(cfg); err != nil {
		return TrialConfig{}, err
	}
	return cfg, nil
}

// EncodeTrial renders canonical FES/TRIAL.CFG bytes.
func EncodeTrial(t TrialConfig) ([]byte, error) {
	if err := validateTrialInvariants(t); err != nil {
		return nil, err
	}
	encoded := fmt.Sprintf("format=1\nstate=%s\nattempts=%d\nsha256=%s\n", t.State, t.Attempts, t.SHA256)
	if len(encoded) > TrialMaxBytes {
		return nil, fmt.Errorf("%w: encoded trial exceeds %d bytes", ErrInvalidTrial, TrialMaxBytes)
	}
	return []byte(encoded), nil
}

// LoadTrial reads and validates FES/TRIAL.CFG from fsys.
// The boolean result reports whether FES/TRIAL.CFG exists on fsys.
func LoadTrial(fsys fs.FS) (TrialConfig, bool, error) {
	if fsys == nil {
		return TrialConfig{}, false, fmt.Errorf("%w: nil filesystem", ErrInvalidTrial)
	}
	f, err := fsys.Open(TrialPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return TrialConfig{}, false, nil
		}
		return TrialConfig{}, true, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, TrialMaxBytes+1))
	if err != nil {
		return TrialConfig{}, true, err
	}
	if len(raw) > TrialMaxBytes {
		return TrialConfig{}, true, fmt.Errorf("%w: trial config exceeds %d bytes", ErrInvalidTrial, TrialMaxBytes)
	}
	cfg, err := ParseTrial(raw)
	if err != nil {
		return TrialConfig{}, true, err
	}
	return cfg, true, nil
}

// SaveTrial writes canonical FES/TRIAL.CFG bytes to fsys.
func SaveTrial(ctx context.Context, fsys WritableFS, t TrialConfig) error {
	if ctx == nil || fsys == nil {
		return fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := EncodeTrial(t)
	if err != nil {
		return err
	}
	f, err := fsys.Open(TrialPath)
	if err == nil {
		_ = f.Close()
		return fsys.ReplaceFile(ctx, TrialPath, raw)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := fsys.MkdirAll(ctx, "FES"); err != nil {
		return err
	}
	return fsys.CreateFile(ctx, TrialPath, raw)
}

// ClearTrial removes FES/TRIAL.CFG from fsys if present.
func ClearTrial(ctx context.Context, fsys TrialFS) (bool, error) {
	if ctx == nil || fsys == nil {
		return false, fmt.Errorf("bootconfig: context and trial filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	err := fsys.RemoveFile(ctx, TrialPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
