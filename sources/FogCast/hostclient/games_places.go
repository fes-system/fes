package hostclient

import (
	"context"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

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
