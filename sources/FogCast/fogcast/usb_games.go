package fogcast

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"github.com/fes-system/fes/sources/software/storage"
)

// A kit host remembers the USB drives chosen for games on FESDATA3 and
// mounts each read-only under /run/fogcast/usb/<uuid> while it is plugged
// in. Kit facts, not config keys, like the network shares.
const (
	kitUSBGamesStateDir = "/run/fogcast/fesdata3/usb-games"
)

// ErrUSBGamesUnavailable means this host does not mount USB drives for
// games: it is not a kit host.
var ErrUSBGamesUnavailable = errors.New("this host does not open USB drives for games")

func (s *Service) openUSBGameDrives(ctx context.Context) error {
	manager, err := usbgames.Open(kitUSBGamesStateDir, catalog.USBGamesMountDir, storage.New("").Backend)
	if err != nil {
		return err
	}
	// A drive plugged back in has games the last scan could not see.
	manager.OnMount = func() { _, _ = s.StartLibraryScan(context.Background()) }
	s.usbGames = manager
	manager.Start(ctx)
	return nil
}

// USBGameDrives lists the plugged-in USB drives and those chosen for games.
func (s *Service) USBGameDrives(ctx context.Context) ([]usbgames.Drive, error) {
	if s.usbGames == nil {
		return nil, ErrUSBGamesUnavailable
	}
	s.usbGames.Refresh(ctx)
	return s.usbGames.List(), nil
}

// UseUSBGameDrive mounts a plugged-in drive for games and remembers it. Its
// folders can then be sorted and added like any other games folder.
func (s *Service) UseUSBGameDrive(ctx context.Context, id string) (usbgames.Drive, error) {
	if s.usbGames == nil {
		return usbgames.Drive{}, ErrUSBGamesUnavailable
	}
	return s.usbGames.Use(ctx, id)
}

// ForgetUSBGameDrive stops using a drive for games. Games folders on it
// stay and show as offline until they are removed too.
func (s *Service) ForgetUSBGameDrive(id string) error {
	if s.usbGames == nil {
		return ErrUSBGamesUnavailable
	}
	return s.usbGames.Forget(id)
}

// GamesFolderEntry is one folder in GET /api/v1/library/browse.
type GamesFolderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Folders and Files count what the folder holds directly, hidden
	// entries left out; a count stops at browseCountLimit.
	Folders int `json:"folders"`
	Files   int `json:"files"`
	// Usable is how many of Files FES can sort into a system: a type some
	// system reads, or a zip in a folder named for a system.
	Usable int `json:"usable"`
	// Uncounted is set when the listing ran out of time before it had
	// counted this folder; the counts are then 0.
	Uncounted bool `json:"uncounted,omitempty"`
}

// GamesFolderListing is GET /api/v1/library/browse: a folder's folders.
type GamesFolderListing struct {
	Path    string             `json:"path"`
	Folders []GamesFolderEntry `json:"folders"`
	// Files is how many files the folder itself holds, and Usable how many
	// of them FES can sort into a system.
	Files  int `json:"files"`
	Usable int `json:"usable"`
}

// browseCountLimit bounds how many entries a folder count reads, so a huge
// folder on a slow share answers quickly.
const browseCountLimit = 5000

// browseCountWorkers folders are counted at once: on a share each count
// waits a few round trips, and the share session carries many at a time.
const browseCountWorkers = 8

// browseCountBudget is how long a listing spends counting what its folders
// hold; folders not counted by then are listed without counts.
var browseCountBudget = 20 * time.Second

// ErrBrowseOutside is a path outside the places a person picks games from.
var ErrBrowseOutside = errors.New("pick a folder on a network share, a USB drive or the card's games folder")

// kitBrowseBases are where a kit's games can be: the card's games folder,
// mounted network shares and USB drives (and drives the BIOS & media
// browser mounted).
var kitBrowseBases = []string{appliancedata.DefaultLibraryFATRoot, catalog.NetworkShareMountDir, catalog.USBGamesMountDir, "/run/fogcast/drives"}

// BrowseGamesFolder lists the folders in dir, which must be inside one of
// the kit's games places, so the TV can walk to a games folder with a pad.
func (s *Service) BrowseGamesFolder(ctx context.Context, dir string) (GamesFolderListing, error) {
	if s.networkShares == nil && s.usbGames == nil {
		return GamesFolderListing{}, ErrUSBGamesUnavailable
	}
	return browseFolder(ctx, kitBrowseBases, dir)
}

func browseFolder(ctx context.Context, bases []string, dir string) (GamesFolderListing, error) {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || !withinAny(bases, dir) {
		return GamesFolderListing{}, ErrBrowseOutside
	}
	// A link can't lead out of the place either.
	if real, err := filepath.EvalSymlinks(dir); err != nil {
		return GamesFolderListing{}, err
	} else if !withinAny(bases, real) {
		return GamesFolderListing{}, ErrBrowseOutside
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return GamesFolderListing{}, err
	}
	order, exts := gameFileTypes()
	sorter := systems.NewFileSorter(order, exts)
	usable := sorter.Usable(dir)
	listing := GamesFolderListing{Path: dir, Folders: []GamesFolderEntry{}}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() {
			if entry.Type().IsRegular() {
				listing.Files++
				if usable(entry.Name()) {
					listing.Usable++
				}
			}
			continue
		}
		path := filepath.Join(dir, entry.Name())
		listing.Folders = append(listing.Folders, GamesFolderEntry{Name: entry.Name(), Path: path})
	}
	countFolders(ctx, listing.Folders, sorter)
	sort.Slice(listing.Folders, func(i, j int) bool {
		return strings.ToLower(listing.Folders[i].Name) < strings.ToLower(listing.Folders[j].Name)
	})
	return listing, nil
}

// countFolders fills in what each folder holds, several at a time, until
// ctx ends or browseCountBudget passes; a count still running then is left
// to finish by itself and its folder is marked Uncounted.
func countFolders(ctx context.Context, entries []GamesFolderEntry, sorter systems.FileSorter) {
	if len(entries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, browseCountBudget)
	defer cancel()
	count := browseCount
	type counted struct{ i, folders, files, usable int }
	jobs := make(chan int)
	results := make(chan counted, len(entries))
	paths := make([]string, len(entries))
	for i := range entries {
		paths[i] = entries[i].Path
		entries[i].Uncounted = true
	}
	for w := 0; w < min(browseCountWorkers, len(entries)); w++ {
		go func() {
			for i := range jobs {
				folders, files, usable := count(paths[i], sorter.Usable(paths[i]))
				results <- counted{i, folders, files, usable}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for i := range paths {
			select {
			case jobs <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for done := 0; done < len(entries); done++ {
		select {
		case r := <-results:
			entries[r.i].Folders, entries[r.i].Files, entries[r.i].Usable, entries[r.i].Uncounted = r.folders, r.files, r.usable, false
		case <-ctx.Done():
			return
		}
	}
}

// browseCount is countFolder; a test swaps in a count that stalls.
var browseCount = countFolder

func countFolder(dir string, canUse func(string) bool) (folders, files, usable int) {
	f, err := os.Open(dir)
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	entries, _ := f.ReadDir(browseCountLimit)
	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry.Name(), "."):
		case entry.IsDir():
			folders++
		case entry.Type()&fs.ModeType == 0:
			files++
			if canUse(entry.Name()) {
				usable++
			}
		}
	}
	return folders, files, usable
}

func withinAny(bases []string, path string) bool {
	for _, base := range bases {
		if path == base || strings.HasPrefix(path, base+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
