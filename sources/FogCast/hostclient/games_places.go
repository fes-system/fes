package hostclient

import (
	"context"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

// GamesPlaces is GET /api/v1/library/places: the folders FES keeps looking
// through for games. Offers are folders that hold several of the player's own
// games folders and are in no place yet.
type GamesPlaces struct {
	Places []GamesPlace `json:"places"`
	Offers []string     `json:"offers"`
	// Chosen are the systems FES adds no folders for by itself.
	Chosen []string `json:"chosen"`
}

// GamesPlace is one games place and what FES found in it. State is "waiting",
// "listing", "ready" or "offline". Fixed is set for the card's own folder.
type GamesPlace struct {
	Path     string             `json:"path"`
	Fixed    bool               `json:"fixed,omitempty"`
	State    string             `json:"state"`
	Files    int                `json:"files"`
	ListedAt string             `json:"listed_at,omitempty"`
	Systems  []GamesPlaceSystem `json:"systems"`
	Left     []GamesPlaceLeft   `json:"left"`
	NoCore   []GamesPlaceNoCore `json:"no_core"`
}

// GamesPlaceSystem is one system's folder in a place, with its path below
// the place. RootID is the library's games folder with its games, or "" when
// the player took it out. Loose: its files' type names the system, not its name.
type GamesPlaceSystem struct {
	System string `json:"system"`
	Path   string `json:"path"`
	Files  int    `json:"files"`
	Loose  bool   `json:"loose,omitempty"`
	RootID string `json:"root_id"`
}

// GamesPlaceLeft is a folder with files FES could not match. System is set
// when it is named for a system that reads none of them.
type GamesPlaceLeft struct {
	Path   string   `json:"path"`
	System string   `json:"system,omitempty"`
	Files  int      `json:"files"`
	Types  []string `json:"types"`
}

// GamesPlaceNoCore is a folder named for a system FES has no core for.
type GamesPlaceNoCore struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

// GamesPlaces loads GET /api/v1/library/places.
func (c *Client) GamesPlaces(ctx context.Context) (GamesPlaces, error) {
	var result GamesPlaces
	err := c.getJSON(ctx, "/api/v1/library/places", &result)
	return result, err
}

// AddGamesPlace makes a folder a games place: FES lists it, adds the systems
// it finds and keeps them in step. A folder inside a place lists that again.
func (c *Client) AddGamesPlace(ctx context.Context, path string) (GamesPlaces, error) {
	var result GamesPlaces
	err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/places", map[string]string{"path": path}, &result, http.StatusCreated)
	return result, err
}

// RemoveGamesPlace forgets a place and the games folders FES added from it.
func (c *Client) RemoveGamesPlace(ctx context.Context, path string) error {
	return c.doJSONStatuses(ctx, http.MethodDelete, "/api/v1/library/places?path="+url.QueryEscape(path), nil, nil, http.StatusNoContent)
}

// ScanGamesPlace lists a place again and scans the games folders in it.
func (c *Client) ScanGamesPlace(ctx context.Context, path string) (GamesPlaces, error) {
	return c.changeGamesPlaces(ctx, http.MethodPost, "scan", map[string]string{"path": path})
}

// IgnoreGamesFolder leaves a folder in a place out for every system.
func (c *Client) IgnoreGamesFolder(ctx context.Context, path string) (GamesPlaces, error) {
	return c.changeGamesPlaces(ctx, http.MethodPost, "ignore", map[string]string{"path": path})
}

// SetGamesFoldersAutomatic says whether FES adds the folders it finds for a
// system, or only the player does.
func (c *Client) SetGamesFoldersAutomatic(ctx context.Context, system string, automatic bool) (GamesPlaces, error) {
	return c.changeGamesPlaces(ctx, http.MethodPut, "systems/"+url.PathEscape(system), map[string]bool{"automatic": automatic})
}

func (c *Client) changeGamesPlaces(ctx context.Context, method, what string, body any) (GamesPlaces, error) {
	var result GamesPlaces
	err := c.doJSONStatuses(ctx, method, "/api/v1/library/places/"+what, body, &result, http.StatusOK)
	return result, err
}

// USBGameDrive is a plugged-in USB drive or one the kit uses for games.
// Path is where it is mounted while Mounted; games folders on it are added
// with that path.
type USBGameDrive struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Mounted bool   `json:"mounted"`
	Present bool   `json:"present"`
	Games   bool   `json:"games"`
	Error   string `json:"error,omitempty"`
}

// USBGameDrives loads GET /api/v1/library/usb-drives.
func (c *Client) USBGameDrives(ctx context.Context) ([]USBGameDrive, error) {
	var result struct {
		Drives []USBGameDrive `json:"drives"`
	}
	if err := c.getJSON(ctx, "/api/v1/library/usb-drives", &result); err != nil {
		return nil, err
	}
	if result.Drives == nil {
		result.Drives = []USBGameDrive{}
	}
	return result.Drives, nil
}

// UseUSBGameDrive posts /api/v1/library/usb-drives/{id}: the kit mounts
// the drive and remembers it for games.
func (c *Client) UseUSBGameDrive(ctx context.Context, id string) (USBGameDrive, error) {
	var result USBGameDrive
	err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/usb-drives/"+url.PathEscape(id), nil, &result, http.StatusCreated)
	return result, err
}

// ForgetUSBGameDrive stops using a drive for games.
func (c *Client) ForgetUSBGameDrive(ctx context.Context, id string) error {
	return c.doJSONStatuses(ctx, http.MethodDelete, "/api/v1/library/usb-drives/"+url.PathEscape(id), nil, nil, http.StatusNoContent)
}

// GamesFolder is one folder in a GamesFolderListing.
type GamesFolder struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Folders int    `json:"folders"`
	Files   int    `json:"files"`
	// Usable is how many of Files are of a kind FES can sort into a system.
	Usable int `json:"usable"`
	// More: the folder holds at least Files files; the host stopped counting.
	More bool `json:"more,omitempty"`
	// NoCore names the system the folder is for when FES has no core for it.
	NoCore string `json:"no_core,omitempty"`
	// Uncounted: the host ran out of time to count this folder.
	Uncounted bool `json:"uncounted,omitempty"`
}

// GamesFolderListing is GET /api/v1/library/browse: a folder's folders.
type GamesFolderListing struct {
	Path    string        `json:"path"`
	Folders []GamesFolder `json:"folders"`
	Files   int           `json:"files"`
	Usable  int           `json:"usable"`
}

// BrowseGamesFolder loads GET /api/v1/library/browse for one folder on a
// network share, a USB drive or the card's games folder.
func (c *Client) BrowseGamesFolder(ctx context.Context, path string) (GamesFolderListing, error) {
	values := url.Values{}
	values.Set("path", path)
	var result GamesFolderListing
	// Listing a folder on a slow share and counting what its folders hold
	// can take the host up to browseCountBudget and more: wait as long as
	// for a launch.
	if err := c.doJSONWith(ctx, c.launchHTTP, http.MethodGet, "/api/v1/library/browse?"+values.Encode(), nil, &result, http.StatusOK); err != nil {
		return GamesFolderListing{}, err
	}
	if result.Folders == nil {
		result.Folders = []GamesFolder{}
	}
	return result, nil
}

// BIOSFolders loads GET /api/v1/library/bios-folders: the folders on the
// host's disks and shares that hold system's BIOS files.
func (c *Client) BIOSFolders(ctx context.Context, system protocol.System) ([]string, error) {
	var result struct {
		Folders []string `json:"folders"`
	}
	err := c.getJSON(ctx, "/api/v1/library/bios-folders?system="+url.QueryEscape(string(system)), &result)
	return result.Folders, err
}
