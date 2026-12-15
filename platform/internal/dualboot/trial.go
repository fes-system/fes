// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	TrialRelPath        = "FES/TRIAL.CFG"
	BackupRelPath       = "FES/UPLOAD.BAK"
	TrialMaxBytes       = 256
	MaxTrialAttempts    = 3
	TrialStatePending   = "pending"
	TrialStateArmed     = "armed"
	TrialStateRolledBack = "rolled_back"
)

// ErrInvalidTrial indicates malformed or inconsistent FES/TRIAL.CFG contents.
var ErrInvalidTrial = errors.New("dualboot: invalid trial config")

// TrialConfig holds parsed FES/TRIAL.CFG state.
type TrialConfig struct {
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	SHA256   string `json:"sha256"`
}

// TrialStatus describes A/B upload trial state reported by dualboot.Status.
type TrialStatus struct {
	State    string `json:"state,omitempty"`
	Attempts int    `json:"attempts,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Error    string `json:"error,omitempty"`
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

// ParseTrial decodes FES/TRIAL.CFG text according to the shared selector contract.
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
	if cfg.State == TrialStatePending && cfg.Attempts == 0 {
		return TrialConfig{}, fmt.Errorf("%w: pending trial requires attempts >= 1", ErrInvalidTrial)
	}
	if cfg.State == TrialStateRolledBack && cfg.Attempts != 0 {
		return TrialConfig{}, fmt.Errorf("%w: rolled_back trial requires attempts == 0", ErrInvalidTrial)
	}
	return cfg, nil
}

// ReadTrialFile reads FES/TRIAL.CFG beneath bootDir if present.
func ReadTrialFile(bootDir string) (TrialConfig, bool, error) {
	trialPath := filepath.Join(bootDir, "FES", "TRIAL.CFG")
	info, err := os.Stat(trialPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TrialConfig{}, false, nil
		}
		return TrialConfig{}, true, err
	}
	if !info.Mode().IsRegular() {
		return TrialConfig{}, true, fmt.Errorf("%w: %s is not a regular file", ErrInvalidTrial, TrialRelPath)
	}
	if info.Size() <= 0 || info.Size() > TrialMaxBytes {
		return TrialConfig{}, true, fmt.Errorf("%w: size %d outside [1, %d]", ErrInvalidTrial, info.Size(), TrialMaxBytes)
	}
	raw, err := os.ReadFile(trialPath)
	if err != nil {
		return TrialConfig{}, true, err
	}
	cfg, err := ParseTrial(raw)
	if err != nil {
		return TrialConfig{}, true, err
	}
	return cfg, true, nil
}

// RemoveTrialFile removes FES/TRIAL.CFG beneath bootDir if present.
func RemoveTrialFile(bootDir string) (bool, error) {
	trialPath := filepath.Join(bootDir, "FES", "TRIAL.CFG")
	err := os.Remove(trialPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
