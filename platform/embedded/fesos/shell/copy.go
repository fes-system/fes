// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

const (
	// DefaultCopyMaxDepth bounds directory nesting during recursive copy.
	DefaultCopyMaxDepth = 32
	// DefaultCopyMaxEntries bounds total files and directories copied in one operation.
	DefaultCopyMaxEntries = 4096
)

// CopyStats summarizes files, directories, and bytes copied by CopyTree.
type CopyStats struct {
	Files int
	Dirs  int
	Bytes int64
}

// CopyTree copies a file (or directory tree when recursive is true) between
// shell-relative VFS paths on fsys. Callers should call fsys.Flush once after
// CopyTree returns nil.
func CopyTree(ctx context.Context, fsys FS, srcFS, dstFS string, maxFileBytes int64, recursive bool) (CopyStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CopyStats{}, err
	}
	if fsys == nil || !fsys.Writable() {
		return CopyStats{}, ErrReadOnly
	}
	srcFS = path.Clean(strings.TrimPrefix(srcFS, "/"))
	dstFS = path.Clean(strings.TrimPrefix(dstFS, "/"))
	if srcFS == "" {
		srcFS = "."
	}
	if dstFS == "" {
		dstFS = "."
	}
	srcInfo, err := fsys.Stat(srcFS)
	if err != nil {
		return CopyStats{}, err
	}
	var stats CopyStats
	if !srcInfo.IsDir() {
		if dstInfo, statErr := fsys.Stat(dstFS); statErr == nil && dstInfo.IsDir() {
			base := path.Base(srcFS)
			if dstFS == "." {
				dstFS = base
			} else {
				dstFS = path.Join(dstFS, base)
			}
		}
		if same, _ := pathsSameOrInside(fsys, srcFS, dstFS); same {
			return CopyStats{}, errors.New("source and destination are the same")
		}
		n, copyErr := copySingleFile(ctx, fsys, srcFS, dstFS, srcInfo.Size(), maxFileBytes)
		if copyErr != nil {
			return CopyStats{}, copyErr
		}
		stats.Files = 1
		stats.Bytes = n
		return stats, nil
	}
	if !recursive {
		return CopyStats{}, errors.New("is a directory (use -r)")
	}
	if srcFS == "." {
		return CopyStats{}, errors.New("refusing to copy / recursively")
	}
	if dstInfo, statErr := fsys.Stat(dstFS); statErr == nil {
		if !dstInfo.IsDir() {
			return CopyStats{}, errors.New("cannot overwrite non-directory with directory")
		}
		base := path.Base(srcFS)
		if dstFS == "." {
			dstFS = base
		} else {
			dstFS = path.Join(dstFS, base)
		}
	}
	if _, inside := pathsSameOrInside(fsys, srcFS, dstFS); inside {
		return CopyStats{}, errors.New("cannot copy directory into itself")
	}
	if err := copyDirRecursive(ctx, fsys, srcFS, dstFS, maxFileBytes, 0, &stats); err != nil {
		return stats, err
	}
	return stats, nil
}

func pathsSameOrInside(fsys FS, srcFS, dstFS string) (same, inside bool) {
	srcNorm, dstNorm := srcFS, dstFS
	if ci, ok := fsys.(interface{ IsCaseInsensitivePath(string) bool }); ok && ci.IsCaseInsensitivePath(srcFS) && ci.IsCaseInsensitivePath(dstFS) {
		srcNorm = strings.ToLower(srcNorm)
		dstNorm = strings.ToLower(dstNorm)
	}
	if srcNorm == dstNorm {
		return true, true
	}
	return false, strings.HasPrefix(dstNorm+"/", srcNorm+"/")
}

func copySingleFile(ctx context.Context, fsys FS, srcFS, dstFS string, knownSize, maxFileBytes int64) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if maxFileBytes > 0 && knownSize > maxFileBytes {
		return 0, ErrTooLarge
	}
	data, err := fsys.ReadFile(srcFS)
	if err != nil {
		return 0, err
	}
	if maxFileBytes > 0 && int64(len(data)) > maxFileBytes {
		return 0, ErrTooLarge
	}
	if dir := path.Dir(dstFS); dir != "." && dir != "" {
		if err := fsys.MkdirAll(ctx, dir); err != nil {
			return 0, err
		}
	}
	if err := fsys.ReplaceFile(ctx, dstFS, data); err != nil {
		return 0, err
	}
	return int64(len(data)), nil
}

func copyDirRecursive(ctx context.Context, fsys FS, srcDir, dstDir string, maxFileBytes int64, depth int, stats *CopyStats) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > DefaultCopyMaxDepth {
		return fmt.Errorf("maximum copy depth exceeded (%d)", DefaultCopyMaxDepth)
	}
	if stats.Files+stats.Dirs >= DefaultCopyMaxEntries {
		return fmt.Errorf("maximum copy entry limit exceeded (%d)", DefaultCopyMaxEntries)
	}
	if err := fsys.MkdirAll(ctx, dstDir); err != nil {
		return err
	}
	stats.Dirs++
	entries, err := fsys.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if name == "." || name == ".." || name == "" {
			continue
		}
		childSrc := path.Join(srcDir, name)
		childDst := path.Join(dstDir, name)
		if entry.IsDir() {
			if err := copyDirRecursive(ctx, fsys, childSrc, childDst, maxFileBytes, depth+1, stats); err != nil {
				return err
			}
			continue
		}
		if stats.Files+stats.Dirs >= DefaultCopyMaxEntries {
			return fmt.Errorf("maximum copy entry limit exceeded (%d)", DefaultCopyMaxEntries)
		}
		var knownSize int64
		if info, infoErr := entry.Info(); infoErr == nil {
			knownSize = info.Size()
		}
		n, err := copySingleFile(ctx, fsys, childSrc, childDst, knownSize, maxFileBytes)
		if err != nil {
			return fmt.Errorf("%s: %w", childSrc, err)
		}
		stats.Files++
		stats.Bytes += n
	}
	return nil
}
