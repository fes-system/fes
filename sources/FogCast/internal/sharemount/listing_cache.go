package sharemount

import (
	"context"
	"io/fs"
	"path"
	"sync"
	"time"
)

// listingAge is how long a folder's listing answers for the details of the
// files in it. A listing carries every file's size and date, and asking for
// them one by one costs a round trip each: minutes for a folder of thousands.
const listingAge = 30 * time.Second

// listedTree answers Stat from the listings it has seen. A name no listing
// has, such as a file just copied to the share, is asked for as before.
type listedTree struct {
	tree
	now func() time.Time

	mu       sync.Mutex
	listings map[string]folderListing
	sweep    time.Time // when to drop the old listings
}

type folderListing struct {
	until time.Time
	infos map[string]fs.FileInfo
}

func newListedTree(remote tree) *listedTree {
	return &listedTree{tree: remote, now: time.Now, listings: make(map[string]folderListing)}
}

func splitPath(p string) (folder, name string) {
	folder, name = path.Split(p)
	return path.Clean("/" + folder)[1:], name
}

func (t *listedTree) ReadDir(ctx context.Context, p string) ([]fs.FileInfo, error) {
	infos, err := t.tree.ReadDir(ctx, p)
	if err != nil {
		t.mu.Lock()
		delete(t.listings, p)
		t.mu.Unlock()
		return nil, err
	}
	byName := make(map[string]fs.FileInfo, len(infos))
	for _, info := range infos {
		// A link's entry describes the link, not the file it leads to.
		if info.IsDir() || info.Mode().IsRegular() {
			byName[info.Name()] = info
		}
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if now.After(t.sweep) {
		for folder, listing := range t.listings {
			if now.After(listing.until) {
				delete(t.listings, folder)
			}
		}
		t.sweep = now.Add(listingAge)
	}
	t.listings[p] = folderListing{until: now.Add(listingAge), infos: byName}
	return infos, nil
}

func (t *listedTree) Stat(ctx context.Context, p string) (fs.FileInfo, error) {
	folder, name := splitPath(p)
	t.mu.Lock()
	listing := t.listings[folder]
	info, ok := listing.infos[name]
	t.mu.Unlock()
	if ok && !t.now().After(listing.until) {
		return info, nil
	}
	return t.tree.Stat(ctx, p)
}

// Open drops what a listing said about the file: it may have been replaced
// since, and a reader needs the size it has now.
func (t *listedTree) Open(ctx context.Context, p string) (remoteFile, error) {
	folder, name := splitPath(p)
	t.mu.Lock()
	delete(t.listings[folder].infos, name)
	t.mu.Unlock()
	return t.tree.Open(ctx, p)
}
