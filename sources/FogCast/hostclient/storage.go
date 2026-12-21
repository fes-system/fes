package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/storage"
)

type DriveInventory struct {
	Drives []storage.Drive `json:"drives"`
	Notice string          `json:"notice,omitempty"`
}

func (c *Client) storageJSON(ctx context.Context, method, path string, body, result any) error {
	var input io.Reader = http.NoBody
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, input)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.launchHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("drive request failed (%d): check the drive, share and credentials", resp.StatusCode)
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(result)
}

func (c *Client) StorageDrives(ctx context.Context, discover bool) (DriveInventory, error) {
	path := "/api/v1/storage/drives"
	if discover {
		path += "?discover=true"
	}
	var out DriveInventory
	err := c.storageJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
func (c *Client) SaveStorageDrive(ctx context.Context, d storage.Drive) (storage.Drive, error) {
	var out storage.Drive
	err := c.storageJSON(ctx, http.MethodPut, "/api/v1/storage/drives", d, &out)
	return out, err
}
func (c *Client) ForgetStorageDrive(ctx context.Context, id string) error {
	return c.storageJSON(ctx, http.MethodDelete, "/api/v1/storage/drives/"+url.PathEscape(id), nil, nil)
}
func (c *Client) StorageEntries(ctx context.Context, id, path string) ([]storage.Entry, error) {
	var out struct {
		Entries []storage.Entry `json:"entries"`
	}
	err := c.storageJSON(ctx, http.MethodGet, "/api/v1/storage/drives/"+url.PathEscape(id)+"/entries?path="+url.QueryEscape(path), nil, &out)
	return out.Entries, err
}
func (c *Client) OpenStorageFile(ctx context.Context, id, path string) (io.ReadCloser, int64, error) {
	return c.OpenStorageFileWithLimit(ctx, id, path, storage.MaxFileBytes)
}

func (c *Client) OpenStorageFileWithLimit(ctx context.Context, id, path string, limit int64) (io.ReadCloser, int64, error) {
	if limit < 1 || limit > storage.MaxExtendedFileBytes {
		return nil, 0, fmt.Errorf("drive file limit must be between 1 and %d bytes", storage.MaxExtendedFileBytes)
	}
	query := url.Values{"path": []string{path}}
	if limit != storage.MaxFileBytes {
		query.Set("max_bytes", strconv.FormatInt(limit, 10))
	}
	return c.openStorageFile(ctx, id, query, limit, c.launchHTTP)
}

// OpenStorageHardDisk opts in to the host's bounded raw ATA image read.
func (c *Client) OpenStorageHardDisk(ctx context.Context, id, path string) (io.ReadCloser, int64, error) {
	client := *c.launchHTTP
	client.Timeout = HardDiskImportBudget(protocol.AtaDiskPagedMaxBytes)
	file, size, err := c.openStorageFile(ctx, id, url.Values{"path": []string{path}, "purpose": []string{"hard-disk"}}, protocol.AtaDiskPagedMaxBytes, &client)
	if err == nil && !protocol.AdmitHardDiskImportSize(size) {
		file.Close()
		return nil, 0, fmt.Errorf("hard-disk image must be 1 to 2048 MiB in whole 512-byte sectors")
	}
	return file, size, err
}

// OpenStorageCd opts in to the host's bounded raw ATAPI CD-ROM image read.
func (c *Client) OpenStorageCd(ctx context.Context, id, path string) (io.ReadCloser, int64, error) {
	client := *c.launchHTTP
	client.Timeout = HardDiskImportBudget(protocol.AtapiCdMaxBytes)
	file, size, err := c.openStorageFile(ctx, id, url.Values{"path": []string{path}, "purpose": []string{"cd"}}, protocol.AtapiCdMaxBytes, &client)
	if err == nil && !protocol.AdmitAtapiCdSize(size) {
		file.Close()
		return nil, 0, fmt.Errorf("CD image must be %d bytes to %d MiB", protocol.AtapiCdMinBytes, protocol.AtapiCdMaxBytes>>20)
	}
	return file, size, err
}

func (c *Client) openStorageFile(ctx context.Context, id string, query url.Values, limit int64, client *http.Client) (io.ReadCloser, int64, error) {
	endpoint := c.baseURL + "/api/v1/storage/drives/" + url.PathEscape(id) + "/file?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 1 || resp.ContentLength > limit {
		resp.Body.Close()
		return nil, 0, fmt.Errorf("drive file unavailable or exceeds %d bytes", limit)
	}
	return resp.Body, resp.ContentLength, nil
}
