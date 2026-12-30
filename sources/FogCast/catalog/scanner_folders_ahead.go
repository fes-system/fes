package catalog

import (
	"context"
	"errors"
	"io/fs"
	"os"
	pathpkg "path"
	"sync"
)

const (
	// foldersAheadLimit is how many folders are listed before the walk gets
	// to them.
	foldersAheadLimit = 64
	// keptEntriesLimit bounds the listings kept for a second walk.
	keptEntriesLimit = 50_000
)

// foldersAhead lists the folders inside the one the walk is in, on several
// goroutines. Listing a folder on a share is four round trips, and a disc
// library has a folder for each game.
type foldersAhead struct {
	ctx     context.Context
	list    func(string) ([]fs.DirEntry, fs.FileInfo, error)
	leftOut func(string) bool // folders the walk does not enter
	workers sync.WaitGroup

	mu     sync.Mutex
	more   *sync.Cond
	next   []string // not listed yet, the walk's next one last
	known  map[string]*folderAhead
	ready  int  // listed, and the walk has not been there
	keep   bool // a second walk of the same folders follows
	kept   int  // entries in the listings kept for it
	closed bool
}

type folderAhead struct {
	started bool
	visited bool
	done    chan struct{}
	entries []fs.DirEntry
	info    fs.FileInfo
	err     error
}

func newFoldersAhead(ctx context.Context, listers int, list func(string) ([]fs.DirEntry, fs.FileInfo, error), leftOut func(string) bool) *foldersAhead {
	a := &foldersAhead{ctx: ctx, list: list, leftOut: leftOut, known: make(map[string]*folderAhead)}
	a.more = sync.NewCond(&a.mu)
	for range listers {
		a.workers.Go(a.work)
	}
	return a
}

func (a *foldersAhead) work() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for {
		for !a.closed && (len(a.next) == 0 || a.ready >= foldersAheadLimit) {
			a.more.Wait()
		}
		if a.closed {
			return
		}
		name := a.next[len(a.next)-1]
		a.next = a.next[:len(a.next)-1]
		folder := a.known[name]
		if folder == nil || folder.started {
			continue // The walk was here first.
		}
		folder.started = true
		a.ready++
		a.mu.Unlock()
		a.read(name, folder)
		a.mu.Lock()
	}
}

func (a *foldersAhead) read(name string, folder *folderAhead) {
	folder.entries, folder.info, folder.err = a.list(name)
	close(folder.done)
}

// folder is the listing of name, for the walk, which goes on to the folders
// in it.
func (a *foldersAhead) folder(name string) ([]fs.DirEntry, fs.FileInfo, error) {
	a.mu.Lock()
	folder := a.known[name]
	if folder == nil {
		folder = &folderAhead{done: make(chan struct{})}
		a.known[name] = folder
	}
	mine := !folder.started
	if !mine && !folder.visited {
		a.ready--
		a.more.Signal()
	}
	folder.started, folder.visited = true, true
	a.mu.Unlock()
	if mine {
		a.read(name, folder)
	}
	select {
	case <-folder.done:
	case <-a.ctx.Done():
		return nil, nil, a.ctx.Err()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.keep && a.kept+len(folder.entries) <= keptEntriesLimit {
		a.kept += len(folder.entries)
	} else {
		delete(a.known, name)
	}
	for i := len(folder.entries) - 1; i >= 0; i-- {
		entry := folder.entries[i]
		inside := pathpkg.Join(name, entry.Name())
		if !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 || a.known[inside] != nil || a.leftOut(inside) {
			continue
		}
		a.known[inside] = &folderAhead{done: make(chan struct{})}
		a.next = append(a.next, inside)
	}
	a.more.Broadcast()
	return folder.entries, folder.info, folder.err
}

// walksAgain says whether the same folders are walked once more after this.
func (a *foldersAhead) walksAgain(again bool) {
	a.mu.Lock()
	a.keep = again
	a.mu.Unlock()
}

// stop ends the listers, and returns once none has a folder open.
func (a *foldersAhead) stop() {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	a.more.Broadcast()
	a.workers.Wait()
}

func (s *scannerTraversalFS) readDirAhead(name string) ([]fs.DirEntry, error) {
	entries, info, err := s.ahead.folder(name)
	if err != nil {
		return nil, err
	}
	// The folder may have been replaced since it was listed.
	current, err := s.validateTraversalPath(name)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(current, info) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.New("directory identity changed after it was listed")}
	}
	return entries, nil
}
