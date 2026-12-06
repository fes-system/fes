package appliancedata

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func copyMissing(src, dst string) error {
	src = filepath.Clean(src)
	dst = filepath.Clean(dst)
	info, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dst, 0o700)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("bind source is not a real directory: %s", src)
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(rel, "..") {
			return fmt.Errorf("refusing path escape from %s", src)
		}
		dest := filepath.Join(dst, rel)
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(dest, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyRegularMissing(path, dest)
	})
}

func migrateGamesOnceWithSync(src, dst, marker string, syncDir func(string) error) error {
	if err := validateGameDestination(filepath.Dir(dst), dst); err != nil {
		return err
	}
	complete, err := migrationComplete(marker)
	if err != nil {
		return err
	}
	if complete {
		info, err := os.Lstat(dst)
		if errors.Is(err, os.ErrNotExist) {
			// Preserve evidence that this is a restoration, so an interrupted
			// copy is retried even though the original migration marker is complete.
			if err := markGamesFallbackWithSync(src, syncDir); err != nil {
				return err
			}
			if err := copyMissing(src, dst); err != nil {
				return err
			}
			if err := validateGameDestination(filepath.Dir(dst), dst); err != nil {
				return err
			}
			return syncDestinationDirectories(src, dst, syncDir)
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("game data root is not a real directory: %s", dst)
		}
		return nil
	}
	if err := copyMissing(src, dst); err != nil {
		return err
	}
	if err := validateGameDestination(filepath.Dir(dst), dst); err != nil {
		return err
	}
	if err := syncDestinationDirectories(src, dst, syncDir); err != nil {
		return err
	}
	if err := copyFileAtomically(strings.NewReader("complete\n"), marker); err != nil {
		return err
	}
	complete, err = migrationComplete(marker)
	if err != nil {
		return err
	}
	if !complete {
		return fmt.Errorf("games migration marker was not published: %s", marker)
	}
	return syncDir(filepath.Dir(marker))
}

func repairGamesOnceWithSync(src, dst, marker string, syncDir func(string) error) error {
	complete, err := migrationComplete(marker)
	if err != nil {
		return err
	}
	if !complete {
		return migrateGamesOnceWithSync(src, dst, marker, syncDir)
	}
	if err := validateGameDestination(filepath.Dir(dst), dst); err != nil {
		return err
	}
	info, err := os.Lstat(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return fmt.Errorf("game data root is not a real directory: %s", dst)
	}
	if err := copyMissing(src, dst); err != nil {
		return err
	}
	if err := validateGameDestination(filepath.Dir(dst), dst); err != nil {
		return err
	}
	return syncDestinationDirectories(src, dst, syncDir)
}

// validateGameDestination checks each existing destination path component
// under the mounted p3 root and walks the game tree without following links.
func validateGameDestination(p3Root, dst string) error {
	p3Root = filepath.Clean(p3Root)
	dst = filepath.Clean(dst)
	rel, err := filepath.Rel(p3Root, dst)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("game data destination is outside FESDATA3: %s", dst)
	}
	rootInfo, err := os.Lstat(p3Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return fmt.Errorf("FESDATA3 game destination root is not a real directory: %s", p3Root)
	}
	current := p3Root
	if rel != "." {
		for _, component := range strings.Split(rel, string(os.PathSeparator)) {
			current = filepath.Join(current, component)
			info, err := os.Lstat(current)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return fmt.Errorf("game data destination is not a real directory: %s", current)
			}
		}
	}
	return filepath.WalkDir(dst, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("game data destination contains a symlink: %s", path)
		}
		return nil
	})
}

func syncDestinationDirectories(src, dst string, syncDir func(string) error) error {
	directories := []string{dst}
	info, err := os.Lstat(src)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return fmt.Errorf("bind source is not a real directory: %s", src)
	}
	if err == nil {
		if err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() && path != src {
				rel, err := filepath.Rel(src, path)
				if err != nil {
					return err
				}
				directories = append(directories, filepath.Join(dst, rel))
			}
			return nil
		}); err != nil {
			return err
		}
	}
	// Sync deepest directories first so both their file entries and the
	// directory entries in their parents are durable before the marker appears.
	for i := len(directories) - 1; i >= 0; i-- {
		if err := syncDir(directories[i]); err != nil {
			return fmt.Errorf("sync game destination directory %s: %w", directories[i], err)
		}
	}
	// copyMissing may have created the destination root itself.
	parent := filepath.Dir(dst)
	if err := syncDir(parent); err != nil {
		return fmt.Errorf("sync game destination parent directory %s: %w", parent, err)
	}
	return nil
}

func migrationComplete(marker string) (bool, error) {
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("games migration marker is not a regular file: %s", marker)
	}
	return true, nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func copyRegularMissing(src, dst string) error {
	info, err := os.Lstat(dst)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return nil
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return nil
	}
	return copyFileAtomically(in, dst)
}

func copyFileAtomically(in io.Reader, dst string) error {
	return copyFileAtomicallyWithPublisher(in, dst, func(temp, dst string) error {
		// Link publishes the complete temporary without replacing an entry that
		// another startup or process may have created after the initial Lstat.
		err := os.Link(temp, dst)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	})
}

func copyMarkerAtomically(in io.Reader, dst string) error {
	return copyMarkerAtomicallyWithOps(in, dst, os.Link, os.Rename)
}

func copyMarkerAtomicallyWithOps(in io.Reader, dst string, link, rename func(string, string) error) error {
	return copyFileAtomicallyWithPublisher(in, dst, func(temp, dst string) error {
		linkErr := link(temp, dst)
		if linkErr == nil || errors.Is(linkErr, os.ErrExist) {
			return nil
		}
		if renameErr := rename(temp, dst); renameErr != nil {
			return errors.Join(fmt.Errorf("link fallback marker: %w", linkErr), fmt.Errorf("rename fallback marker: %w", renameErr))
		}
		// The fallback marker is an idempotent sentinel. A same-directory rename
		// publishes it atomically on filesystems such as VFAT that lack hard links.
		return nil
	})
}

func copyFileAtomicallyWithPublisher(in io.Reader, dst string, publish func(temp, dst string) error) error {
	out, err := os.CreateTemp(filepath.Dir(dst), ".fes-copy-*")
	if err != nil {
		return err
	}
	temp := out.Name()
	defer os.Remove(temp)

	if _, err = io.Copy(out, in); err != nil {
		return errors.Join(err, out.Close())
	}
	if err = out.Sync(); err != nil {
		return errors.Join(err, out.Close())
	}
	if err = out.Close(); err != nil {
		return err
	}
	return publish(temp, dst)
}
