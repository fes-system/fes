package fogcast

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/systems"
)

func normalizeCatalogRoots(raw []catalog.Root) ([]catalog.Root, error) {
	encoded := make([]fileLibrary, 0, len(raw))
	for _, root := range raw {
		encoded = append(encoded, fileLibrary{ID: root.ID, System: root.System, Root: root.Path})
	}
	return normalizeLibraries(encoded)
}

const (
	// DefaultFolderWatchRoot is the confirmed SMB library share root.
	DefaultFolderWatchRoot = systems.DefaultSMBShareRoot
)

func resolveFolderWatchRoot(raw *fileLibrarySettings, libraries []catalog.Root) (string, *catalog.Root, error) {
	if raw != nil && strings.TrimSpace(raw.WatchRoot) != "" {
		root, err := normalizeWatchRoot(raw.WatchRoot)
		if err != nil {
			return "", nil, err
		}
		if parent, row, ok := mappedFolderParent(root); ok {
			if !isUNCWatchRoot(strings.ReplaceAll(root, `\`, "/")) {
				legacy := catalog.Root{ID: legacyFolderWatchLibraryID(root), System: row.PlatformID, Path: root}
				for _, library := range libraries {
					if library.Path == root {
						if library.System == row.PlatformID {
							return parent, nil, nil
						}
						return "", nil, fmt.Errorf("legacy mapped folder conflicts with [[libraries]] root %q", library.ID)
					}
					if library.ID == legacy.ID {
						return "", nil, fmt.Errorf("legacy mapped folder id conflicts with [[libraries]] root %q", library.ID)
					}
				}
				return parent, &legacy, nil
			}
			return parent, nil, nil
		}
		if !isUNCWatchRoot(strings.ReplaceAll(root, `\`, "/")) && len(libraries) == 0 {
			return "", nil, fmt.Errorf("local share root requires an explicit [[libraries]] mapping")
		}
		return root, nil, nil
	}
	root, err := normalizeWatchRoot(DefaultFolderWatchRoot)
	return root, nil, err
}

func mappedFolderParent(root string) (string, systems.Row, bool) {
	unified := strings.ReplaceAll(strings.TrimSpace(root), `\`, "/")
	leaf := filepath.Base(filepath.FromSlash(unified))
	for _, row := range systems.Rows() {
		if row.FolderAlias != "" && strings.EqualFold(leaf, row.FolderAlias) {
			separator := strings.LastIndex(unified, "/")
			if separator == 0 {
				return "/", row, true
			}
			if separator <= 1 {
				return "", systems.Row{}, false
			}
			return unified[:separator], row, true
		}
	}
	return "", systems.Row{}, false
}

func legacyFolderWatchLibraryID(root string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(root)))
	return "folder-watch-" + hex.EncodeToString(digest[:6])
}

func normalizeWatchRoot(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("must not be empty")
	}
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", fmt.Errorf("must not contain a NUL byte")
	}
	unified := strings.ReplaceAll(trimmed, `\`, "/")
	if isUNCWatchRoot(unified) {
		return normalizeUNCWatchRoot(unified)
	}
	return normalizeRoot(trimmed)
}

func isUNCWatchRoot(path string) bool {
	if !strings.HasPrefix(path, "//") || strings.HasPrefix(path, "///") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "//"), "/")
	return len(parts) >= 2 && parts[0] != "" && parts[1] != ""
}

func normalizeUNCWatchRoot(path string) (string, error) {
	rest := path[2:]
	for strings.Contains(rest, "//") {
		rest = strings.ReplaceAll(rest, "//", "/")
	}
	rest = strings.TrimSuffix(rest, "/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("must be a //server/share path")
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("must be a clean UNC path")
		}
	}
	return "//" + strings.Join(parts, "/"), nil
}

// FolderWatchRoots returns every configured local root whose system row owns
// an SMB folder alias. Adding a future mapping is table data, not watcher code.
func FolderWatchRoots(libraries []catalog.Root) []catalog.Root {
	out := make([]catalog.Root, 0, len(libraries))
	for _, library := range libraries {
		if systems.Mapped(library.System) {
			out = append(out, library)
		}
	}
	return out
}

func normalizeRoot(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("must not be empty")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("must be absolute")
	}
	if filepath.Clean(raw) != raw {
		return "", fmt.Errorf("must be a clean absolute path")
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)
	if info, err := os.Lstat(root); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("must not be a symbolic link; configure the real absolute directory")
	}
	return root, nil
}
