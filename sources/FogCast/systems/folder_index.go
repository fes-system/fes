package systems

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// A FolderIndex is what a games place holds, folder by folder: how many files
// of each type. It is all MatchFolders needs, so a place can be matched again
// without reading it.
type FolderIndex struct {
	// Folders are in order of path, each after the folder it is in.
	Folders []IndexedFolder `json:"folders"`
	// Complete is set when every folder was listed.
	Complete bool `json:"complete"`
}

// IndexedFolder is one folder of a FolderIndex.
type IndexedFolder struct {
	// Path is relative to the place, with slashes; "" is the place itself.
	Path string `json:"path"`
	// Types counts the files directly in the folder by lower-case file type.
	Types map[string]int `json:"types,omitempty"`
	// NoCore names the system without a FES core that the folder is named
	// for. Nothing below it is listed.
	NoCore string `json:"no_core,omitempty"`
}

// Files counts the files of the index.
func (index FolderIndex) Files() int {
	files := 0
	for _, folder := range index.Folders {
		for _, n := range folder.Types {
			files += n
		}
	}
	return files
}

// notGamesFolders hold what comes with games. They are not listed, nor are
// hidden folders and the ones a file server or system keeps for itself.
var notGamesFolders = []string{"BIOS", "Manuals", "Saves", "Savestates", "Screenshots",
	"System Volume Information", "$RECYCLE.BIN", "lost+found", "@eaDir", "#recycle"}

// SkipsFolder reports whether a folder called name is never looked through
// for games.
func SkipsFolder(name string) bool {
	return strings.HasPrefix(name, ".") || slices.ContainsFunc(notGamesFolders, func(skip string) bool { return strings.EqualFold(name, skip) })
}

const (
	// indexListers folders are listed at once: on a share each listing waits
	// a few round trips, and the share session carries many at a time.
	indexListers = 8
	// indexMaxDepth stops a tree that a file server loops back into itself.
	indexMaxDepth = 24
)

// indexReadDir is os.ReadDir; a test swaps in a listing that stalls.
var indexReadDir = os.ReadDir

// indexStallLimit is how long one listing may give no answer before the disk
// or share counts as gone. It is shorter than sharemount's own wait for a
// server (30 s), whose error would read as an empty folder.
var indexStallLimit = 25 * time.Second

var errListingStalled = errors.New("the folder stopped answering")

// An Indexer lists the folders of a games place.
type Indexer struct {
	Sorter FileSorter
	// Before, when set, runs before each listing and may hold it up.
	Before func(context.Context)
	// OnFiles, when set, gets the number of files seen after each listing.
	OnFiles func(int)

	ctx     context.Context
	stop    context.CancelFunc
	root    string
	readDir func(string) ([]fs.DirEntry, error)
	join    func(root, rel string) string

	mu      sync.Mutex
	wake    *sync.Cond
	queue   []indexJob
	open    int // folders queued or being listed
	folders []IndexedFolder
	files   int
	err     error
}

type indexJob struct {
	path     string
	depth    int
	inSystem bool // in a folder named for a system
}

// Index lists every folder of root. A listing takes as long as the disk or
// share needs, but when one gives no answer for indexStallLimit, fails, or
// ctx ends, no more are listed and the index is not Complete.
func (x *Indexer) Index(ctx context.Context, root string) FolderIndex {
	clean := filepath.Clean(root)
	return x.indexWith(ctx, clean, indexReadDir, func(r, rel string) string {
		return filepath.Join(r, filepath.FromSlash(rel))
	}, x.Sorter.Named(clean))
}

// IndexFS lists every folder of root inside an fs.FS using slash-separated
// paths, sharing the same rules and bounds as Index.
func (x *Indexer) IndexFS(ctx context.Context, fsys fs.FS, root string) FolderIndex {
	clean := cleanFSRoot(root)
	return x.indexWith(ctx, clean, func(d string) ([]fs.DirEntry, error) {
		return fs.ReadDir(fsys, d)
	}, func(r, rel string) string {
		if rel == "" {
			return r
		}
		return path.Join(r, rel)
	}, x.Sorter.Named(clean))
}

func (x *Indexer) indexWith(ctx context.Context, root string, readDir func(string) ([]fs.DirEntry, error), join func(string, string) string, inSystem bool) FolderIndex {
	x.mu.Lock()
	x.ctx, x.stop = context.WithCancel(ctx)
	defer x.stop()
	x.root = root
	x.readDir = readDir
	x.join = join
	x.wake = sync.NewCond(&x.mu)
	x.queue = []indexJob{{inSystem: inSystem}}
	x.open = 1
	x.mu.Unlock()
	ended := context.AfterFunc(x.ctx, func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.wake.Broadcast()
	})
	defer ended()
	var listers sync.WaitGroup
	for range indexListers {
		listers.Go(x.work)
	}
	listers.Wait()
	index := x.Snapshot()
	x.mu.Lock()
	defer x.mu.Unlock()
	index.Complete = x.open == 0 && x.err == nil
	return index
}

// Err is why the index is not Complete.
func (x *Indexer) Err() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.err
}

// Snapshot is the index as far as it has come.
func (x *Indexer) Snapshot() FolderIndex {
	x.mu.Lock()
	folders := slices.Clone(x.folders)
	x.mu.Unlock()
	sort.Slice(folders, func(i, j int) bool { return folders[i].Path < folders[j].Path })
	return FolderIndex{Folders: folders}
}

func (x *Indexer) work() {
	for {
		x.mu.Lock()
		for len(x.queue) == 0 && x.open > 0 && x.err == nil && x.ctx.Err() == nil {
			x.wake.Wait()
		}
		if x.open == 0 || x.err != nil || x.ctx.Err() != nil {
			x.mu.Unlock()
			return
		}
		job := x.queue[0]
		x.queue = x.queue[1:]
		x.mu.Unlock()
		if x.Before != nil {
			x.Before(x.ctx)
		}
		entries, err := x.list(x.join(x.root, job.path))
		if errors.Is(err, fs.ErrPermission) && job.path != "" {
			entries, err = nil, nil // A folder FES may not read holds no games for it.
		}
		x.add(job, entries, err)
	}
}

func (x *Indexer) add(job indexJob, entries []os.DirEntry, err error) {
	folder := IndexedFolder{Path: job.path}
	var below []IndexedFolder
	var jobs []indexJob
	files := 0
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case strings.HasPrefix(name, "."), entry.Type()&fs.ModeSymlink != 0:
		case entry.IsDir():
			if SkipsFolder(name) || job.depth >= indexMaxDepth {
				continue
			}
			rel := path.Join(job.path, name)
			if label := NoCoreSystem(name); label != "" && !job.inSystem {
				below = append(below, IndexedFolder{Path: rel, NoCore: label})
				continue
			}
			jobs = append(jobs, indexJob{path: rel, depth: job.depth + 1, inSystem: job.inSystem || x.Sorter.Names(name)})
		case entry.Type().IsRegular():
			if folder.Types == nil {
				folder.Types = map[string]int{}
			}
			folder.Types[strings.ToLower(filepath.Ext(name))]++
			files++
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	defer x.wake.Broadcast()
	if err != nil {
		if x.err == nil {
			x.err = err
		}
		x.stop()
		return
	}
	x.folders = append(append(x.folders, folder), below...)
	x.queue = append(x.queue, jobs...)
	x.open += len(jobs) - 1
	x.files += files
	if x.OnFiles != nil {
		x.OnFiles(x.files)
	}
}

// list reads one folder on its own goroutine: when it stalls or the index
// ends, the index goes on without it and the read finishes by itself.
func (x *Indexer) list(dir string) ([]os.DirEntry, error) {
	type result struct {
		entries []os.DirEntry
		err     error
	}
	done := make(chan result, 1)
	read := x.readDir
	go func() {
		entries, err := read(dir)
		done <- result{entries, err}
	}()
	stalled := time.NewTimer(indexStallLimit)
	defer stalled.Stop()
	select {
	case r := <-done:
		return r.entries, r.err
	case <-stalled.C:
		return nil, errListingStalled
	case <-x.ctx.Done():
		return nil, x.ctx.Err()
	}
}
