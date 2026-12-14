// SPDX-License-Identifier: GPL-3.0-or-later

// Package bootconfig parses and updates FES/BOOT.CFG for DE25-Nano dual-boot.
package bootconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

const (
	ConfigPath = "FES/BOOT.CFG"
	MaxBytes   = 256
	OSLinux    = "linux"
	OSTamago   = "tamago"
)

var (
	ErrInvalidTarget = errors.New("bootconfig: invalid boot target")
	ErrInvalidConfig = errors.New("bootconfig: invalid boot config")
)

type Config struct {
	Default string `json:"default"`
	Next    string `json:"next"`
}

// WritableFS captures the storage operations needed to create or replace
// FES/BOOT.CFG on the dual-boot FAT volume.
type WritableFS interface {
	fs.FS
	CreateFile(ctx context.Context, name string, data []byte) error
	ReplaceFile(ctx context.Context, name string, data []byte) error
	MkdirAll(ctx context.Context, name string) error
}

// ValidTarget reports whether target is one of the supported dual-boot OS names.
func ValidTarget(target string) bool {
	return target == OSLinux || target == OSTamago
}

// Parse decodes raw FES/BOOT.CFG bytes according to the shared selector contract.
func Parse(raw []byte) (Config, error) {
	if len(raw) == 0 || len(raw) > MaxBytes {
		return Config{}, fmt.Errorf("%w: length %d outside [1, %d]", ErrInvalidConfig, len(raw), MaxBytes)
	}
	for i, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\r' && b != '\n') || b >= 0x7f {
			return Config{}, fmt.Errorf("%w: non-ASCII byte at offset %d", ErrInvalidConfig, i)
		}
	}
	var cfg Config
	seen := map[string]bool{}
	lines := strings.Split(string(raw), "\n")
	for _, line := range lines {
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

// Encode renders canonical FES/BOOT.CFG text.
func Encode(cfg Config) ([]byte, error) {
	if !ValidTarget(cfg.Default) {
		return nil, fmt.Errorf("%w: invalid default target %q", ErrInvalidTarget, cfg.Default)
	}
	if cfg.Next != "" && !ValidTarget(cfg.Next) {
		return nil, fmt.Errorf("%w: invalid next target %q", ErrInvalidTarget, cfg.Next)
	}
	encoded := fmt.Sprintf("format=1\ndefault=%s\nnext=%s\n", cfg.Default, cfg.Next)
	if len(encoded) > MaxBytes {
		return nil, fmt.Errorf("%w: encoded config exceeds %d bytes", ErrInvalidConfig, MaxBytes)
	}
	return []byte(encoded), nil
}

// Load reads FES/BOOT.CFG from fsys, failing closed to default=linux when
// missing ("default") or invalid ("fallback").
func Load(fsys fs.FS) (Config, string, error) {
	fallback := Config{Default: OSLinux}
	if fsys == nil {
		return fallback, "fallback", fmt.Errorf("%w: nil filesystem", ErrInvalidConfig)
	}
	f, err := fsys.Open(ConfigPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fallback, "default", nil
		}
		return fallback, "fallback", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return fallback, "fallback", err
	}
	if len(raw) > MaxBytes {
		return fallback, "fallback", fmt.Errorf("%w: config exceeds %d bytes", ErrInvalidConfig, MaxBytes)
	}
	cfg, err := Parse(raw)
	if err != nil {
		return fallback, "fallback", err
	}
	return cfg, "file", nil
}

// Save encodes cfg cleanly and writes it to FES/BOOT.CFG on fsys.
func Save(ctx context.Context, fsys WritableFS, cfg Config) error {
	if ctx == nil || fsys == nil {
		return fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := Encode(cfg)
	if err != nil {
		return err
	}
	f, err := fsys.Open(ConfigPath)
	if err == nil {
		_ = f.Close()
		return fsys.ReplaceFile(ctx, ConfigPath, raw)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := fsys.MkdirAll(ctx, "FES"); err != nil {
		return err
	}
	return fsys.CreateFile(ctx, ConfigPath, raw)
}

// ClearNextIfTarget clears next=<target> at startup when FES/BOOT.CFG is
// present, valid, and matches target. Missing or corrupt configs are left
// untouched without error.
func ClearNextIfTarget(ctx context.Context, fsys WritableFS, target string) (bool, error) {
	if !ValidTarget(target) {
		return false, fmt.Errorf("%w: %q", ErrInvalidTarget, target)
	}
	if ctx == nil || fsys == nil {
		return false, fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	cfg, source, err := Load(fsys)
	if err != nil || source != "file" || cfg.Next != target {
		return false, nil
	}
	cfg.Next = ""
	if err := Save(ctx, fsys, cfg); err != nil {
		return false, err
	}
	return true, nil
}

// SelectOS updates FES/BOOT.CFG for either a persistent default change or a
// one-shot next-boot override.
func SelectOS(ctx context.Context, fsys WritableFS, target string, persist bool) (Config, error) {
	if !ValidTarget(target) {
		return Config{}, fmt.Errorf("%w: %q", ErrInvalidTarget, target)
	}
	if ctx == nil || fsys == nil {
		return Config{}, fmt.Errorf("bootconfig: context and writable filesystem required")
	}
	cfg, _, loadErr := Load(fsys)
	if loadErr != nil && !errors.Is(loadErr, ErrInvalidConfig) {
		return Config{}, loadErr
	}
	if persist {
		cfg.Default = target
		cfg.Next = ""
	} else {
		cfg.Next = target
	}
	if err := Save(ctx, fsys, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
