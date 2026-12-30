package hostclient

import (
	"context"
	"net/http"
	"net/url"
)

// DataPartitionStatus reports whether the appliance data partition (FESDATA3)
// has trailing unallocated space on the disk that can be expanded or created.
type DataPartitionStatus struct {
	Available       bool   `json:"available"`
	Action          string `json:"action"`
	CanExpand       bool   `json:"can_expand"`
	BlockedReason   string `json:"blocked_reason,omitempty"`
	Reason          string `json:"reason,omitempty"`
	PartitionIndex  int    `json:"partition_index,omitempty"`
	CurrentBytes    uint64 `json:"current_bytes"`
	TargetBytes     uint64 `json:"target_bytes"`
	DiskBytes       uint64 `json:"disk_bytes"`
	ExpandableBytes uint64 `json:"expandable_bytes"`
	DiskFreeBytes   uint64 `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes  uint64 `json:"disk_total_bytes,omitempty"`
}

// LibraryStorage is GET /api/v1/library/storage: the library's stored media
// and the space on the volume holding the catalog. Disk figures are zero when
// the host cannot read them. FreeBytes are catalog pages later imports reuse.
type LibraryStorage struct {
	MediaObjects   int64                `json:"media_objects"`
	MediaBytes     int64                `json:"media_bytes"`
	UnusedObjects  int64                `json:"unused_objects"`
	UnusedBytes    int64                `json:"unused_bytes"`
	CatalogBytes   int64                `json:"catalog_bytes"`
	FreeBytes      int64                `json:"free_bytes"`
	DiskFreeBytes  int64                `json:"disk_free_bytes"`
	DiskTotalBytes int64                `json:"disk_total_bytes"`
	DataPartition  *DataPartitionStatus `json:"data_partition,omitempty"`
}

// DataPartitionExpandResult is POST /api/v1/library/storage/expand.
type DataPartitionExpandResult struct {
	Action         string         `json:"action"`
	RebootRequired bool           `json:"reboot_required,omitempty"`
	Storage        LibraryStorage `json:"storage"`
}

// UnusedMediaCleanup is what a cleanup removed and the storage after it.
type UnusedMediaCleanup struct {
	DeletedObjects int64          `json:"deleted_objects"`
	DeletedBytes   int64          `json:"deleted_bytes"`
	Storage        LibraryStorage `json:"storage"`
}

// LibraryStorage reads the host's library storage.
func (c *Client) LibraryStorage(ctx context.Context) (LibraryStorage, error) {
	var result LibraryStorage
	err := c.getJSON(ctx, "/api/v1/library/storage", &result)
	return result, err
}

// ExpandDataPartition expands or creates the appliance data partition to fill the disk.
func (c *Client) ExpandDataPartition(ctx context.Context) (DataPartitionExpandResult, error) {
	var result DataPartitionExpandResult
	err := c.libraryOperation().doJSON(ctx, http.MethodPost, "/api/v1/library/storage/expand", nil, &result)
	return result, err
}

// RemoveUnusedMedia deletes stored media that no title uses.
func (c *Client) RemoveUnusedMedia(ctx context.Context) (UnusedMediaCleanup, error) {
	var result UnusedMediaCleanup
	err := c.libraryOperation().doJSON(ctx, http.MethodPost, "/api/v1/library/storage/unused-media/cleanup", nil, &result)
	return result, err
}

// SavedProgram is a program the ZX81's SAVE kept on this host.
type SavedProgram struct {
	GameID    string `json:"game_id"`
	MediaID   string `json:"media_id"`
	Name      string `json:"name"`
	Machine   string `json:"machine"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

// SavedPrograms lists every saved ZX81 program, newest first.
func (c *Client) SavedPrograms(ctx context.Context) ([]SavedProgram, error) {
	var result struct {
		Programs []SavedProgram `json:"programs"`
	}
	err := c.getJSON(ctx, "/api/v1/library/storage/zx81-saves", &result)
	return result.Programs, err
}

// DeleteSavedProgram forgets one saved program and frees its file when
// nothing else uses it.
func (c *Client) DeleteSavedProgram(ctx context.Context, program SavedProgram) (UnusedMediaCleanup, error) {
	var result UnusedMediaCleanup
	path := "/api/v1/library/storage/zx81-saves/" + url.PathEscape(program.GameID) + "/" + url.PathEscape(program.MediaID)
	err := c.libraryOperation().doJSON(ctx, http.MethodDelete, path, nil, &result)
	return result, err
}

// ContentPage is GET /api/v1/content-page on a kit host's loopback API: the
// port of the LAN page for adding and deleting games, and the PIN it asks
// for.
type ContentPage struct {
	Port int    `json:"port"`
	PIN  string `json:"pin"`
	// PINRequired is false when the person turned the PIN off. A host that
	// cannot turn it off leaves it out.
	PINRequired *bool `json:"pin_required,omitempty"`
}

// ContentPage reads the kit's LAN games page. A host without one answers 404.
func (c *Client) ContentPage(ctx context.Context) (ContentPage, error) {
	var result ContentPage
	err := c.getJSON(ctx, "/api/v1/content-page", &result)
	return result, err
}

// SetContentPagePIN turns the kit's LAN games page PIN on or off.
func (c *Client) SetContentPagePIN(ctx context.Context, required bool) (ContentPage, error) {
	var result ContentPage
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/content-page", map[string]bool{"pin_required": required}, &result)
	return result, err
}

// SetContentPageSystems tells the kit's LAN games page which systems its
// installed cores play, so the page offers only those, and the system each
// installed core's catalog entry names (core id -> system), for its BIOS
// part.
func (c *Client) SetContentPageSystems(ctx context.Context, systems []string, coreSystems map[string]string) error {
	if systems == nil {
		systems = []string{}
	}
	body := struct {
		Systems     []string          `json:"systems"`
		CoreSystems map[string]string `json:"core_systems,omitempty"`
	}{systems, coreSystems}
	var result ContentPage
	return c.doJSON(ctx, http.MethodPut, "/api/v1/content-page", body, &result)
}

// FavoriteCopies is GET /api/v1/library/favorite-copies: the favourites on
// network shares that the kit keeps on its card too.
type FavoriteCopies struct {
	Enabled bool  `json:"enabled"`
	Games   int   `json:"games"`
	Bytes   int64 `json:"bytes"`
	Copying *struct {
		GameID     string `json:"game_id"`
		DoneBytes  int64  `json:"done_bytes"`
		TotalBytes int64  `json:"total_bytes"`
	} `json:"copying,omitempty"`
	Problems []struct {
		GameID string `json:"game_id"`
		Title  string `json:"title"`
		Reason string `json:"reason"`
	} `json:"problems"`
}

// FavoriteCopies reads the copied favourites. A host that can't open network
// shares answers 501.
func (c *Client) FavoriteCopies(ctx context.Context) (FavoriteCopies, error) {
	var result FavoriteCopies
	err := c.getJSON(ctx, "/api/v1/library/favorite-copies", &result)
	return result, err
}

// SetFavoriteCopies turns the copying of favourites on or off.
func (c *Client) SetFavoriteCopies(ctx context.Context, enabled bool) (FavoriteCopies, error) {
	var result FavoriteCopies
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/library/favorite-copies", map[string]bool{"enabled": enabled}, &result)
	return result, err
}
