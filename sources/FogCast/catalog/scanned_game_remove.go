package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

var (
	// ErrScannedGameNotFound is a game that is not a scanned file of root.
	ErrScannedGameNotFound = errors.New("catalog scanned game not found")
	// ErrScannedGameChanged is a source file that differs from the catalog's
	// record of it; a rescan settles which file the game is.
	ErrScannedGameChanged = errors.New("catalog scanned game source changed since the last scan")
	// ErrScannedGameShared is a cue or gdi companion that another sheet in the
	// library also names, so deleting it would break that game.
	ErrScannedGameShared = errors.New("catalog scanned game shares a file with another game")
)

// RemoveScannedGame deletes a scanned game's source file and its catalog row.
// For a cue or gdi sheet it first deletes the companion files the sheet names.
// It holds the root's scan lease so no scan of that root runs meanwhile, and
// it deletes only regular files whose size and modification time still match
// the last scan.
func (s *Store) RemoveScannedGame(ctx context.Context, gameID string, root Root) (err error) {
	release, err := s.acquireRootScanLease(ctx, root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()

	var system protocol.System
	var relativePath, kind string
	var size, modified int64
	err = s.db.QueryRowContext(ctx, `
		SELECT g.system, g.relative_path, g.source_kind, g.source_size, g.modified_ns
		FROM games AS g JOIN libraries AS l ON l.id = g.library_id
		WHERE g.game_id = ? AND g.source_kind IN ('raw', 'zip')
		  AND l.id = ? AND l.system = ? AND l.root = ?`,
		gameID, root.ID, root.System, root.Path).Scan(&system, &relativePath, &kind, &size, &modified)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrScannedGameNotFound
	}
	if err != nil {
		return fmt.Errorf("find scanned game: %w", err)
	}
	relativePath, err = NormalizeRelativePath(relativePath)
	if err != nil {
		return ErrScannedGameNotFound
	}
	if system == protocol.Model3Platform {
		if strings.Contains(relativePath, "#") {
			if _, set := SplitModel3Path(relativePath); set != nil {
				return ErrScannedGameShared
			}
		}
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(relativePath)
		var childCount int
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM games
			WHERE library_id = ? AND relative_path LIKE ? ESCAPE '\'`,
			root.ID, escaped+"#%").Scan(&childCount); err != nil {
			return fmt.Errorf("check merged games: %w", err)
		}
		if childCount > 0 {
			return ErrScannedGameShared
		}
	}
	directory, err := os.OpenRoot(root.Path)
	if err != nil {
		return fmt.Errorf("open library root: %w", err)
	}
	defer directory.Close()

	info, err := directory.Lstat(relativePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Already gone: only the row is left to remove.
	case err != nil:
		return fmt.Errorf("check scanned game source: %w", err)
	case !info.Mode().IsRegular() || info.Size() != size || info.ModTime().UnixNano() != modified:
		return ErrScannedGameChanged
	default:
		var companions []string
		if kind == string(SourceKindRaw) {
			if companions, err = sheetCompanions(directory, relativePath); err != nil {
				return err
			}
		}
		for _, companion := range companions {
			if err := directory.Remove(companion); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("delete scanned game companion: %w", err)
			}
		}
		if err := directory.Remove(relativePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("delete scanned game source: %w", err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM games WHERE game_id = ? AND library_id = ?`, gameID, root.ID); err != nil {
		return fmt.Errorf("remove scanned game: %w", err)
	}
	return nil
}

// sheetCompanions lists the regular files a cue or gdi sheet names, and
// refuses when another sheet anywhere in the library names one of them.
func sheetCompanions(directory *os.Root, sheet string) ([]string, error) {
	switch strings.ToLower(path.Ext(sheet)) {
	case ".cue", ".gdi":
	default:
		return nil, nil
	}
	read := func(name string) ([]string, error) {
		file, err := directory.Open(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return ParseReferencedMedia(name, file)
	}
	names, err := read(sheet)
	if err != nil {
		return nil, fmt.Errorf("read scanned game sheet: %w", err)
	}
	folder := path.Dir(sheet)
	join := func(name string) string {
		if folder == "." {
			return name
		}
		return path.Join(folder, name)
	}
	mine := map[string]bool{}
	var companions []string
	for _, name := range names {
		companion, err := NormalizeRelativePath(join(name))
		if err != nil || mine[companion] {
			continue
		}
		info, err := directory.Lstat(companion)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		mine[companion] = true
		companions = append(companions, companion)
	}
	if len(companions) == 0 {
		return nil, nil
	}
	// A sheet anywhere under the root may name one of these files through a
	// subfolder or parent path, so every other sheet in the library is read.
	err = fs.WalkDir(directory.FS(), ".", func(other string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		extension := strings.ToLower(path.Ext(other))
		if other == sheet || !entry.Type().IsRegular() || (extension != ".cue" && extension != ".gdi") {
			return nil
		}
		names, err := read(other)
		if err != nil {
			// An unreadable sheet might name our files; keep them.
			return ErrScannedGameShared
		}
		for _, name := range names {
			companion, err := NormalizeRelativePath(path.Join(path.Dir(other), name))
			if err == nil && mine[companion] {
				return ErrScannedGameShared
			}
		}
		return nil
	})
	if errors.Is(err, ErrScannedGameShared) {
		return nil, ErrScannedGameShared
	}
	if err != nil {
		return nil, fmt.Errorf("check scanned game sheets: %w", err)
	}
	return companions, nil
}
