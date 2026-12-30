package fogcast

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/systems"
)

// browseCountChunk is how many entries a count reads between two looks at
// whether its time is up.
const browseCountChunk = 1024

// browseCountWorkers folders are listed at once: on a share each listing
// waits a few round trips, and the share session carries many at a time.
const browseCountWorkers = 8

// browseCountBudget is how long a listing waits for the folders themselves;
// one not counted by then is listed without a count. browseDeepBudget is how
// long it goes on into the folders below them, which a large collection has
// thousands of; what is counted by then is shown as "at least".
var (
	browseCountBudget = 20 * time.Second
	browseDeepBudget  = 3 * time.Second
)

// browseListFolder lists a folder in chunks; a test swaps in one that stalls.
var browseListFolder = func(dir string, each func([]fs.DirEntry) bool) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(browseCountChunk)
		if !each(entries) || err != nil {
			return nil // The end, or a folder that failed halfway.
		}
	}
}

// folderCounter counts what the folders of a listing hold, all of the listed
// ones before any folder below them, so each gets a count.
type folderCounter struct {
	sorter systems.FileSorter
	read   func(string, func([]fs.DirEntry) bool) error

	mu      sync.Mutex
	wake    *sync.Cond
	entries []GamesFolderEntry
	queue   []countedFolder
	open    []int // per entry, its folders not counted yet
	left    int   // folders not counted yet, over all entries
	tops    int   // entries not counted yet themselves
	ended   bool  // the counts are taken; late ones are dropped
}

type countedFolder struct {
	entry int
	path  string
	named bool // it, or a folder above it, is named for a system
	top   bool
}

// countFolders fills in what each folder holds, until ctx ends or the time
// for it is up. A listing that does not answer is left to finish by itself.
func countFolders(ctx context.Context, entries []GamesFolderEntry, sorter systems.FileSorter) {
	if len(entries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, browseCountBudget)
	defer cancel()
	c := &folderCounter{sorter: sorter, read: browseListFolder, entries: append([]GamesFolderEntry(nil), entries...),
		open: make([]int, len(entries)), left: len(entries), tops: len(entries)}
	c.wake = sync.NewCond(&c.mu)
	above := sorter.Named(filepath.Dir(entries[0].Path))
	for i := range c.entries {
		c.entries[i].Uncounted, c.open[i] = true, 1
		c.queue = append(c.queue, countedFolder{entry: i, path: entries[i].Path, named: above || sorter.Names(entries[i].Name), top: true})
	}
	deep := time.NewTimer(browseDeepBudget)
	defer deep.Stop()
	deepOver := false
	progress := make(chan struct{}, 1)
	for range browseCountWorkers {
		go c.work(progress)
	}
	for {
		c.mu.Lock()
		if c.left == 0 || ctx.Err() != nil || deepOver && c.tops == 0 {
			for i := range c.entries {
				c.entries[i].More = !c.entries[i].Uncounted && c.open[i] > 0
			}
			copy(entries, c.entries)
			c.ended = true
			c.wake.Broadcast()
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
		select {
		case <-progress:
		case <-deep.C:
			deepOver = true
		case <-ctx.Done():
		}
	}
}

func (c *folderCounter) work(progress chan<- struct{}) {
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && c.left > 0 && !c.ended {
			c.wake.Wait()
		}
		if c.ended || c.left == 0 {
			c.mu.Unlock()
			return
		}
		folder := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()
		c.list(folder)
		select {
		case progress <- struct{}{}:
		default:
		}
	}
}

func (c *folderCounter) list(folder countedFolder) {
	usable := c.sorter.Usable(folder.named)
	_ = c.read(folder.path, func(entries []fs.DirEntry) bool {
		var below []countedFolder
		files, sortable := 0, 0
		for _, entry := range entries {
			name := entry.Name()
			switch {
			case strings.HasPrefix(name, "."):
			case entry.IsDir():
				if !strings.EqualFold(name, catalog.BIOSFolder) {
					below = append(below, countedFolder{entry: folder.entry, path: filepath.Join(folder.path, name), named: folder.named || c.sorter.Names(name)})
				}
			case entry.Type()&fs.ModeType == 0:
				files++
				if usable(name) {
					sortable++
				}
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.ended {
			return false
		}
		at := &c.entries[folder.entry]
		if at.NoCore != "" {
			// Nothing in it plays: leave the time to the other folders.
			at.Folders += len(below)
			at.Files += files
			return true
		}
		at.Files += files
		at.Usable += sortable
		if folder.top {
			at.Folders += len(below)
		}
		c.queue = append(c.queue, below...)
		c.open[folder.entry] += len(below)
		c.left += len(below)
		c.wake.Broadcast()
		return true
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return
	}
	c.open[folder.entry]--
	c.left--
	if folder.top {
		c.entries[folder.entry].Uncounted = false
		c.tops--
	}
	c.wake.Broadcast()
}
