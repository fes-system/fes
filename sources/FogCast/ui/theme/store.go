package theme

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var themeIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

type InstalledTheme struct {
	ID     string
	Name   string
	Path   string
	SHA256 string
	Theme  Theme
}

// InstallTheme validates a bounded TOML or JSON theme pack and atomically
// installs it into dir under <id>.toml or <id>.json.
func InstallTheme(dir, id string, data []byte, ext string) (InstalledTheme, error) {
	if strings.TrimSpace(dir) == "" {
		return InstalledTheme{}, errors.New("theme: missing store directory")
	}
	if !themeIDRE.MatchString(id) {
		return InstalledTheme{}, errors.New("theme: invalid theme id")
	}
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext != ".toml" && ext != ".json" {
		return InstalledTheme{}, fmt.Errorf("theme: unsupported extension %q", ext)
	}
	if len(data) < 1 || len(data) > maxThemeBytes {
		return InstalledTheme{}, errors.New("theme: invalid theme payload size")
	}

	parsed, err := Decode(bytes.NewReader(data), ext)
	if err != nil {
		return InstalledTheme{}, err
	}
	if strings.TrimSpace(parsed.Name) == "" {
		parsed.Name = id
	}
	completed := parsed.Complete()

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return InstalledTheme{}, err
	}

	dest := filepath.Join(dir, id+ext)
	tmp, err := os.CreateTemp(dir, ".theme-*.tmp")
	if err != nil {
		return InstalledTheme{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return InstalledTheme{}, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return InstalledTheme{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return InstalledTheme{}, err
	}
	if err := tmp.Close(); err != nil {
		return InstalledTheme{}, err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return InstalledTheme{}, err
	}
	cleanup = false

	otherExt := ".json"
	if ext == ".json" {
		otherExt = ".toml"
	}
	_ = os.Remove(filepath.Join(dir, id+otherExt))

	sum := sha256.Sum256(data)
	return InstalledTheme{
		ID:     id,
		Name:   completed.Name,
		Path:   dest,
		SHA256: hex.EncodeToString(sum[:]),
		Theme:  completed,
	}, nil
}

// ListInstalled returns valid installed theme packs under dir sorted by ID.
// Missing directories yield an empty slice and nil error.
func ListInstalled(dir string) ([]InstalledTheme, error) {
	if strings.TrimSpace(dir) == "" {
		return []InstalledTheme{}, nil
	}
	return listInstalledFromFS(os.DirFS(dir), func(name string) string {
		return filepath.Join(dir, name)
	})
}

// ListInstalledFS returns valid installed theme packs in fsys sorted by ID.
// A nil or missing filesystem yields an empty slice and nil error.
func ListInstalledFS(fsys fs.FS) ([]InstalledTheme, error) {
	if fsys == nil {
		return []InstalledTheme{}, nil
	}
	return listInstalledFromFS(fsys, func(name string) string {
		return path.Clean(name)
	})
}

func listInstalledFromFS(fsys fs.FS, pathFor func(name string) string) ([]InstalledTheme, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if errors.Is(err, fs.ErrNotExist) {
		return []InstalledTheme{}, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]InstalledTheme, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") {
			continue
		}
		ext := strings.ToLower(path.Ext(name))
		if ext != ".toml" && ext != ".json" {
			continue
		}
		id := strings.TrimSuffix(name, path.Ext(name))
		if !themeIDRE.MatchString(id) {
			continue
		}
		f, err := fsys.Open(name)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxThemeBytes+1))
		_ = f.Close()
		if readErr != nil || len(data) < 1 || len(data) > maxThemeBytes {
			continue
		}
		parsed, err := Decode(bytes.NewReader(data), ext)
		if err != nil {
			continue
		}
		if strings.TrimSpace(parsed.Name) == "" {
			parsed.Name = id
		}
		sum := sha256.Sum256(data)
		items = append(items, InstalledTheme{
			ID:     id,
			Name:   parsed.Name,
			Path:   pathFor(name),
			SHA256: hex.EncodeToString(sum[:]),
			Theme:  parsed.Complete(),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items, nil
}

// RemoveInstalled deletes an installed theme pack by ID.
func RemoveInstalled(dir, id string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("theme: missing store directory")
	}
	if !themeIDRE.MatchString(id) {
		return errors.New("theme: invalid theme id")
	}
	removed := false
	for _, ext := range []string{".toml", ".json"} {
		err := os.Remove(filepath.Join(dir, id+ext))
		if err == nil {
			removed = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !removed {
		return os.ErrNotExist
	}
	return nil
}

// ResolveWithDir resolves installed themes by ID in dir (.toml then .json)
// before built-in themes, then an explicit file path via Load.
func ResolveWithDir(dir, spec string) (Theme, error) {
	spec = strings.TrimSpace(spec)
	if strings.TrimSpace(dir) != "" && themeIDRE.MatchString(spec) {
		for _, ext := range []string{".toml", ".json"} {
			candidate := filepath.Join(dir, spec+ext)
			if t, err := Load(candidate); err == nil {
				return t, nil
			}
		}
	}
	if t, ok := Builtin(spec); ok {
		return t, nil
	}
	return Load(spec)
}
