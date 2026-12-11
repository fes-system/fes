package hostclient

import (
	"context"
	"net/http"
)

// LibraryStorage is GET /api/v1/library/storage: the library's stored media
// and the space on the volume holding the catalog. Disk figures are zero when
// the host cannot read them. FreeBytes are catalog pages later imports reuse.
type LibraryStorage struct {
	MediaObjects   int64 `json:"media_objects"`
	MediaBytes     int64 `json:"media_bytes"`
	UnusedObjects  int64 `json:"unused_objects"`
	UnusedBytes    int64 `json:"unused_bytes"`
	CatalogBytes   int64 `json:"catalog_bytes"`
	FreeBytes      int64 `json:"free_bytes"`
	DiskFreeBytes  int64 `json:"disk_free_bytes"`
	DiskTotalBytes int64 `json:"disk_total_bytes"`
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

// RemoveUnusedMedia deletes stored media that no title uses.
func (c *Client) RemoveUnusedMedia(ctx context.Context) (UnusedMediaCleanup, error) {
	var result UnusedMediaCleanup
	err := c.libraryOperation().doJSON(ctx, http.MethodPost, "/api/v1/library/storage/unused-media/cleanup", nil, &result)
	return result, err
}

// ContentPage is GET /api/v1/content-page on a kit host's loopback API: the
// port of the LAN page for adding and deleting games, and the PIN it asks
// for.
type ContentPage struct {
	Port int    `json:"port"`
	PIN  string `json:"pin"`
}

// ContentPage reads the kit's LAN games page. A host without one answers 404.
func (c *Client) ContentPage(ctx context.Context) (ContentPage, error) {
	var result ContentPage
	err := c.getJSON(ctx, "/api/v1/content-page", &result)
	return result, err
}
