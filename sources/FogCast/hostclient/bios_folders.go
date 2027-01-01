package hostclient

import (
	"context"
	"net/http"
	"net/url"
)

// BIOSFolders is GET /api/v1/library/bios/folders: the shared BIOS folders
// FES reads, and shares named BIOS it could open on the servers of the open
// shares.
type BIOSFolders struct {
	Folders []BIOSFolder     `json:"folders"`
	Offers  []BIOSShareOffer `json:"offers"`
}

// BIOSFolder is one shared BIOS folder. Chosen: the player picked it, else
// FES found it. State is "read", "reading" or "offline".
type BIOSFolder struct {
	Path   string `json:"path"`
	Chosen bool   `json:"chosen,omitempty"`
	State  string `json:"state"`
}

// BIOSShareOffer is another share of an open share's server, which FES can
// open with the account of the open share From. Look: it isn't named BIOS,
// so FES keeps it only if a folder named BIOS is at its top.
type BIOSShareOffer struct {
	From   string `json:"from"`
	Server string `json:"server"`
	Share  string `json:"share"`
	Look   bool   `json:"look,omitempty"`
}

// SharedBIOSFolders lists the shared BIOS folders; with offers it also asks the
// open shares' servers for a share named BIOS.
func (c *Client) SharedBIOSFolders(ctx context.Context, offers bool) (BIOSFolders, error) {
	path := "/api/v1/library/bios/folders"
	if offers {
		path += "?offers=1"
	}
	var result BIOSFolders
	err := c.doJSONStatuses(ctx, http.MethodGet, path, nil, &result, http.StatusOK)
	return result, err
}

// ChooseBIOSFolder keeps a folder the player picked as a BIOS folder.
func (c *Client) ChooseBIOSFolder(ctx context.Context, path string) (BIOSFolders, error) {
	var result BIOSFolders
	err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/bios/folders", map[string]string{"path": path}, &result, http.StatusCreated)
	return result, err
}

// ForgetBIOSFolder drops a BIOS folder the player picked.
func (c *Client) ForgetBIOSFolder(ctx context.Context, path string) (BIOSFolders, error) {
	var result BIOSFolders
	err := c.doJSONStatuses(ctx, http.MethodDelete, "/api/v1/library/bios/folders?path="+url.QueryEscape(path), nil, &result, http.StatusOK)
	return result, err
}

// UseBIOSShare opens another share of the open share from's server with its
// account: one named BIOS, or one with a folder named BIOS at its top.
func (c *Client) UseBIOSShare(ctx context.Context, from, share string) (NetworkShare, error) {
	var result NetworkShare
	err := c.doJSONStatuses(ctx, http.MethodPost, "/api/v1/library/bios/shares", map[string]string{"from": from, "share": share}, &result, http.StatusCreated)
	return result, err
}
