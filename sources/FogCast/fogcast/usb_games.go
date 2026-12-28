package fogcast

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/usbgames"
	"github.com/fes-system/fes/sources/software/storage"
)

// A kit host remembers the USB drives chosen for games on FESDATA3 and
// mounts each read-only under /run/fogcast/usb/<uuid> while it is plugged
// in. Kit facts, not config keys, like the network shares.
const (
	kitUSBGamesStateDir = "/run/fogcast/fesdata3/usb-games"
	kitUSBGamesMountDir = "/run/fogcast/usb"
)

// ErrUSBGamesUnavailable means this host does not mount USB drives for
// games: it is not a kit host.
var ErrUSBGamesUnavailable = errors.New("this host does not open USB drives for games")

func (s *Service) openUSBGameDrives(ctx context.Context) error {
	manager, err := usbgames.Open(kitUSBGamesStateDir, kitUSBGamesMountDir, storage.New("").Backend)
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
}

// GamesFolderListing is GET /api/v1/library/browse: a folder's folders.
type GamesFolderListing struct {
	Path    string             `json:"path"`
	Folders []GamesFolderEntry `json:"folders"`
	// Files is how many files the folder itself holds.
	Files int `json:"files"`
}

// browseCountLimit bounds how many entries a folder count reads, so a huge
// folder on a slow share answers quickly.
const browseCountLimit = 5000

// ErrBrowseOutside is a path outside the places a person picks games from.
var ErrBrowseOutside = errors.New("pick a folder on a network share, a USB drive or the card's games folder")

// kitBrowseBases are where a kit's games can be: the card's games folder,
// mounted network shares and USB drives (and drives the BIOS & media
// browser mounted).
var kitBrowseBases = []string{appliancedata.DefaultLibraryFATRoot, kitNetworkShareMountDir, kitUSBGamesMountDir, "/run/fogcast/drives"}

// BrowseGamesFolder lists the folders in dir, which must be inside one of
// the kit's games places, so the TV can walk to a games folder with a pad.
func (s *Service) BrowseGamesFolder(dir string) (GamesFolderListing, error) {
	if s.networkShares == nil && s.usbGames == nil {
		return GamesFolderListing{}, ErrUSBGamesUnavailable
	}
	return browseFolder(kitBrowseBases, dir)
}

func browseFolder(bases []string, dir string) (GamesFolderListing, error) {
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
	listing := GamesFolderListing{Path: dir, Folders: []GamesFolderEntry{}}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() {
			if entry.Type().IsRegular() {
				listing.Files++
			}
			continue
		}
		path := filepath.Join(dir, entry.Name())
		folders, files := countFolder(path)
		listing.Folders = append(listing.Folders, GamesFolderEntry{Name: entry.Name(), Path: path, Folders: folders, Files: files})
	}
	sort.Slice(listing.Folders, func(i, j int) bool {
		return strings.ToLower(listing.Folders[i].Name) < strings.ToLower(listing.Folders[j].Name)
	})
	return listing, nil
}

func countFolder(dir string) (folders, files int) {
	f, err := os.Open(dir)
	if err != nil {
		return 0, 0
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
		}
	}
	return folders, files
}

func withinAny(bases []string, path string) bool {
	for _, base := range bases {
		if path == base || strings.HasPrefix(path, base+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
