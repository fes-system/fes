package hostclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

// MaxBIOSFileBytes bounds one file for AddBIOSFile: a plain file or a ZIP
// such as MAME's neogeo.zip.
const MaxBIOSFileBytes = 64 << 20

// BIOSFile is one BIOS or firmware file an installed core takes, and the
// files FES has for it.
type BIOSFile struct {
	CoreID string          `json:"core_id"`
	Core   string          `json:"core"`
	System protocol.System `json:"system"`
	ROMID  string          `json:"rom_id"`
	Sizes  []int64         `json:"sizes"`
	Files  []string        `json:"files"`
	Label  string          `json:"label"`
	Names  []string        `json:"names"`
	// Auto is set for a file FES takes from the BIOS folder by itself.
	Auto     bool `json:"auto"`
	Optional bool `json:"optional"`
}

// BIOSFiles is GET /api/v1/library/bios. Reading is true while network
// folders are still being read, so a file may yet turn up.
type BIOSFiles struct {
	Files   []BIOSFile `json:"bios"`
	Reading bool       `json:"reading"`
}

// BIOSFiles lists the BIOS files the installed cores take. Only a kit host
// has the list.
func (c *Client) BIOSFiles(ctx context.Context) (BIOSFiles, error) {
	var result BIOSFiles
	err := c.doJSONWith(ctx, c.launchHTTP, http.MethodGet, "/api/v1/library/bios", nil, &result, http.StatusOK)
	return result, err
}

// AddBIOSFile keeps a file in the BIOS folder of the system coreIDs play.
// The host works out which of their files it is, and returns the names it
// kept.
func (c *Client) AddBIOSFile(ctx context.Context, coreIDs []string, name string, size int64, content io.Reader) ([]string, error) {
	query := url.Values{"core": coreIDs, "name": {name}}
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/library/bios?"+query.Encode(), content)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	resp, err := c.launchHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, APIStatusError(resp.StatusCode, body)
	}
	var result struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("add BIOS file: %w", err)
	}
	return result.Names, nil
}
