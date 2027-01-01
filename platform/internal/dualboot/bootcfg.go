// SPDX-License-Identifier: GPL-3.0-or-later

// Package dualboot manages DE25-Nano Linux/TamaGo dual-boot configuration and payload checks.
package dualboot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	ConfigRelPath  = "FES/BOOT.CFG"
	MaxConfigBytes = 256
	OSLinux        = "linux"
	OSFesOS        = "fesos"
)

var (
	ErrInvalidTarget      = errors.New("dualboot: invalid boot target")
	ErrInvalidConfig      = errors.New("dualboot: invalid boot config")
	ErrPayloadUnavailable = errors.New("dualboot: target boot payload unavailable")
)

type Config struct {
	Default string `json:"default"`
	Next    string `json:"next"`
}

func ValidTarget(target string) bool {
	return target == OSLinux || target == OSFesOS
}

// Parse decodes FES/BOOT.CFG text according to the shared selector contract.
func Parse(raw []byte) (Config, error) {
	if len(raw) == 0 || len(raw) > MaxConfigBytes {
		return Config{}, fmt.Errorf("%w: length %d outside [1, %d]", ErrInvalidConfig, len(raw), MaxConfigBytes)
	}
	for i, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\r' && b != '\n') || b >= 0x7f {
			return Config{}, fmt.Errorf("%w: non-ASCII byte at offset %d", ErrInvalidConfig, i)
		}
	}
	var cfg Config
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			return Config{}, fmt.Errorf("%w: malformed line %q", ErrInvalidConfig, trimmed)
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])
		if seen[key] {
			return Config{}, fmt.Errorf("%w: duplicate key %q", ErrInvalidConfig, key)
		}
		seen[key] = true
		switch key {
		case "format":
			if val != "1" {
				return Config{}, fmt.Errorf("%w: unsupported format %q", ErrInvalidConfig, val)
			}
		case "default":
			if !ValidTarget(val) {
				return Config{}, fmt.Errorf("%w: invalid default target %q", ErrInvalidConfig, val)
			}
			cfg.Default = val
		case "next":
			if val != "" && !ValidTarget(val) {
				return Config{}, fmt.Errorf("%w: invalid next target %q", ErrInvalidConfig, val)
			}
			cfg.Next = val
		default:
			return Config{}, fmt.Errorf("%w: unknown key %q", ErrInvalidConfig, key)
		}
	}
	if !seen["format"] || !seen["default"] {
		return Config{}, fmt.Errorf("%w: missing required format or default key", ErrInvalidConfig)
	}
	return cfg, nil
}

// Encode renders canonical FES/BOOT.CFG bytes.
func Encode(cfg Config) ([]byte, error) {
	if !ValidTarget(cfg.Default) {
		return nil, fmt.Errorf("%w: invalid default target %q", ErrInvalidTarget, cfg.Default)
	}
	if cfg.Next != "" && !ValidTarget(cfg.Next) {
		return nil, fmt.Errorf("%w: invalid next target %q", ErrInvalidTarget, cfg.Next)
	}
	encoded := fmt.Sprintf("format=1\ndefault=%s\nnext=%s\n", cfg.Default, cfg.Next)
	if len(encoded) > MaxConfigBytes {
		return nil, fmt.Errorf("%w: encoded config exceeds %d bytes", ErrInvalidConfig, MaxConfigBytes)
	}
	return []byte(encoded), nil
}

// ReadFile reads and validates FES/BOOT.CFG beneath bootDir, falling back to
// default=linux when missing ("default") or invalid ("fallback").
func ReadFile(bootDir string) (Config, string, error) {
	fallback := Config{Default: OSLinux}
	cfgPath := filepath.Join(bootDir, "FES", "BOOT.CFG")
	info, err := os.Stat(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fallback, "default", nil
		}
		return fallback, "fallback", err
	}
	if !info.Mode().IsRegular() {
		return fallback, "fallback", fmt.Errorf("%w: %s is not a regular file", ErrInvalidConfig, ConfigRelPath)
	}
	if info.Size() > MaxConfigBytes {
		return fallback, "fallback", fmt.Errorf("%w: size %d exceeds %d", ErrInvalidConfig, info.Size(), MaxConfigBytes)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fallback, "fallback", err
	}
	cfg, err := Parse(raw)
	if err != nil {
		return fallback, "fallback", err
	}
	return cfg, "file", nil
}

// WriteFileAtomic writes canonical FES/BOOT.CFG beneath bootDir using
// temp-file write + fsync + atomic rename + parent directory sync.
func WriteFileAtomic(bootDir string, cfg Config) error {
	raw, err := Encode(cfg)
	if err != nil {
		return err
	}
	fesDir := filepath.Join(bootDir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		return err
	}
	return writeBootFileAtomic(fesDir, "BOOT.CFG", raw, 0o644)
}

// writeBootFileAtomic replaces fesDir/name as WriteFileAtomic describes.
func writeBootFileAtomic(fesDir, name string, raw []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(fesDir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(fesDir, name)); err != nil {
		return err
	}
	cleanup = false
	if dir, err := os.Open(fesDir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
