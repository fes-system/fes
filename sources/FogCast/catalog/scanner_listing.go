package catalog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"slices"
	"strings"
)

// scannerListingChunk is how many entries are listed between two looks at
// whether the scan was stopped.
const scannerListingChunk = 256

// ReadDir lists a folder without asking for each file's details. A file
// opened through os.Root looks up every entry it lists, which on a network
// share is one round trip a file: minutes for a folder of 14,000.
func (s *scannerTraversalFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if s.ahead != nil {
		return s.readDirAhead(name)
	}
	entries, _, err := s.list(name)
	return entries, err
}

// list is ReadDir without what is listed ahead, and which folder it was.
func (s *scannerTraversalFS) list(name string) ([]fs.DirEntry, fs.FileInfo, error) {
	file, err := s.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	folder, ok := file.(*os.File)
	if !ok {
		return nil, nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.ErrUnsupported}
	}
	listing, err := plainListing(folder)
	if err != nil {
		return nil, nil, err
	}
	defer listing.Close()
	var entries []fs.DirEntry
	for {
		if err := s.ctx.Err(); err != nil {
			return nil, nil, err
		}
		chunk, err := listing.ReadDir(scannerListingChunk)
		for _, entry := range chunk {
			entries = append(entries, scannerDirEntry{DirEntry: entry, root: s.root, path: pathpkg.Join(name, entry.Name())})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, info, nil
}

// scannerDirEntry looks up its details inside the root, when asked for.
type scannerDirEntry struct {
	fs.DirEntry
	root *os.Root
	path string
}

func (e scannerDirEntry) Info() (fs.FileInfo, error) { return e.root.Lstat(e.path) }
