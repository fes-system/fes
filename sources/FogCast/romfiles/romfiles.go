// Package romfiles finds and reads the user's own ROM files, plain or zipped,
// by the sizes a core's ROM requirement takes.
package romfiles

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/storage"
)

// Bounds for one search.
const (
	maxSearchFiles = 2000
	maxFound       = 50
)

// File is one file that fits.
type File struct {
	Path string
	Size int64 // the file's own size, not its zipped ROM's
}

// Find lists the regular files under root that are one of sizes, or are a
// ZIP holding exactly one such file, by name. It skips hidden files.
func Find(ctx context.Context, root string, sizes []int64) []File {
	var found []File
	seen := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || seen >= maxSearchFiles || len(found) >= maxFound {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") && path != root {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		seen++
		info, err := d.Info()
		if err != nil {
			return nil
		}
		fits := slices.Contains(sizes, info.Size())
		if IsZIP(path) {
			// A zip whose own size matches is still a zip.
			fits = zipFits(path, info.Size(), sizes)
		}
		if fits {
			found = append(found, File{Path: path, Size: info.Size()})
		}
		return nil
	})
	sort.Slice(found, func(i, j int) bool {
		return strings.ToLower(filepath.Base(found[i].Path)) < strings.ToLower(filepath.Base(found[j].Path))
	})
	return found
}

// FindFS lists regular files under root in fsys matching sizes, or ZIP files
// holding exactly one such file. Paths in the returned Files use slashes.
func FindFS(ctx context.Context, fsys fs.FS, root string, sizes []int64) []File {
	if len(sizes) == 0 {
		return nil
	}
	cleanRoot := "."
	if root != "" {
		cleanRoot = path.Clean(strings.TrimPrefix(root, "/"))
	}
	var found []File
	seen := 0
	_ = fs.WalkDir(fsys, cleanRoot, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil || seen >= maxSearchFiles || len(found) >= maxFound {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") && p != cleanRoot {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		seen++
		info, err := d.Info()
		if err != nil {
			return nil
		}
		fits := slices.Contains(sizes, info.Size())
		if IsZIP(p) {
			fits = zipFitsFS(fsys, p, info.Size(), sizes)
		}
		if fits {
			found = append(found, File{Path: p, Size: info.Size()})
		}
		return nil
	})
	sort.Slice(found, func(i, j int) bool {
		return strings.ToLower(path.Base(found[i].Path)) < strings.ToLower(path.Base(found[j].Path))
	})
	return found
}

// ReadFS reads a plain ROM or single matching member of a ZIP from fsys,
// validating size against sizes and storage.MaxFileBytes.
func ReadFS(fsys fs.FS, name string, sizes []int64) ([]byte, error) {
	if len(sizes) == 0 {
		return nil, errors.New("no accepted ROM sizes")
	}
	clean := path.Clean(strings.TrimPrefix(name, "/"))
	f, err := fsys.Open(clean)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size < 1 || size > storage.MaxFileBytes {
		return nil, errors.New("this file is too big")
	}
	if IsZIP(clean) {
		return FromZIP(f, size, sizes)
	}
	if !slices.Contains(sizes, size) {
		return nil, errors.New("this file is the wrong size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, fmt.Errorf("couldn't read this file: %w", err)
	}
	return data, nil
}

func zipFitsFS(fsys fs.FS, p string, size int64, sizes []int64) bool {
	if size < 1 || size > storage.MaxFileBytes {
		return false
	}
	f, err := fsys.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	if ra, ok := f.(io.ReaderAt); ok {
		r, err := zip.NewReader(ra, size)
		if err != nil {
			return false
		}
		_, err = member(r, sizes)
		return err == nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || int64(len(raw)) != size {
		return false
	}
	r, err := zip.NewReader(bytes.NewReader(raw), size)
	if err != nil {
		return false
	}
	_, err = member(r, sizes)
	return err == nil
}

// IsZIP reports whether name has a ZIP file's extension.
func IsZIP(name string) bool { return strings.EqualFold(filepath.Ext(name), ".zip") }

func zipFits(path string, size int64, sizes []int64) bool {
	if size > storage.MaxFileBytes {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	r, err := zip.NewReader(f, size)
	if err != nil {
		return false
	}
	_, err = member(r, sizes)
	return err == nil
}

// member is the one file in r that is one of sizes.
func member(r *zip.Reader, sizes []int64) (*zip.File, error) {
	var found *zip.File
	for _, f := range r.File {
		if !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(slices.Max(sizes)) || !slices.Contains(sizes, int64(f.UncompressedSize64)) {
			continue
		}
		if found != nil {
			return nil, errors.New("this zip holds more than one file that fits; unzip it and choose one")
		}
		found = f
	}
	if found == nil {
		return nil, errors.New("this zip holds no file of the right size")
	}
	return found, nil
}

// FromZIP reads the one file of one of sizes out of a ZIP of size bytes.
func FromZIP(f io.Reader, size int64, sizes []int64) ([]byte, error) {
	if size < 1 || size > storage.MaxFileBytes {
		return nil, errors.New("this zip is too big")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, fmt.Errorf("couldn't read this zip: %w", err)
	}
	r, err := zip.NewReader(bytes.NewReader(raw), size)
	if err != nil {
		return nil, fmt.Errorf("this zip is damaged: %w", err)
	}
	m, err := member(r, sizes)
	if err != nil {
		return nil, err
	}
	in, err := m.Open()
	if err != nil {
		return nil, fmt.Errorf("this zip can't be read: %w", err)
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, int64(m.UncompressedSize64)+1))
	if err != nil {
		return nil, fmt.Errorf("this zip is damaged: %w", err)
	}
	if uint64(len(data)) != m.UncompressedSize64 {
		return nil, errors.New("this zip is damaged")
	}
	return data, nil
}
