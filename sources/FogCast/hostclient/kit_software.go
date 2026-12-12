//go:build !tamago

package hostclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
)

// KitSoftwareIDHeader matches the host API's expected-release header.
const KitSoftwareIDHeader = "X-FES-Kit-Software-ID"

// KitSoftwareStatus reads the kit software supervisor's selection, pending
// operation and receipts through the host.
func (c *Client) KitSoftwareStatus(ctx context.Context) (softwarecontrol.Status, error) {
	if c == nil {
		return softwarecontrol.Status{}, fmt.Errorf("host client is nil")
	}
	var result softwarecontrol.Status
	if err := c.getJSON(ctx, "/api/v1/kit/software", &result); err != nil {
		return softwarecontrol.Status{}, err
	}
	if !software.ValidID(result.Selected) {
		return softwarecontrol.Status{}, fmt.Errorf("kit software status has no selected release")
	}
	return result, nil
}

// KitSoftwareReleases lists the releases installed on the kit, the factory
// release included.
func (c *Client) KitSoftwareReleases(ctx context.Context) ([]software.Release, error) {
	if c == nil {
		return nil, fmt.Errorf("host client is nil")
	}
	var result []software.Release
	if err := c.getJSON(ctx, "/api/v1/kit/software/releases", &result); err != nil {
		return nil, err
	}
	for _, release := range result {
		if id, err := release.Manifest.ID(); err != nil || id != release.ID {
			return nil, fmt.Errorf("invalid kit software inventory")
		}
	}
	return result, nil
}

// InstallKitSoftware uploads one bundle. It never selects it; the kit refuses
// a bundle whose identity is not expectedID or that its base image cannot run.
// ctx bounds the whole upload.
func (c *Client) InstallKitSoftware(ctx context.Context, size int64, content io.Reader, expectedID string) (software.Release, error) {
	if c == nil {
		return software.Release{}, fmt.Errorf("host client is nil")
	}
	if size < 1 || size > software.MaxBundleSize || content == nil || !software.ValidID(expectedID) {
		return software.Release{}, fmt.Errorf("invalid kit software install input")
	}
	req, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/kit/software/releases", io.NopCloser(content))
	if err != nil {
		return software.Release{}, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(KitSoftwareIDHeader, expectedID)
	resp, err := c.previewHTTP.Do(req)
	if err != nil {
		return software.Release{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return software.Release{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return software.Release{}, APIStatusError(resp.StatusCode, body)
	}
	var result software.Release
	if err := json.Unmarshal(body, &result); err != nil {
		return software.Release{}, fmt.Errorf("decode kit software install response: %w", err)
	}
	if id, err := result.Manifest.ID(); err != nil || id != result.ID || result.ID != expectedID {
		return software.Release{}, fmt.Errorf("installed kit software identity does not match the requested bundle")
	}
	return result, nil
}

// QueueKitSoftware asks the kit to switch to an installed release at its next
// idle boundary. The host sends the request once with a fresh ID and the
// current generation, and checks that the reply names that operation.
func (c *Client) QueueKitSoftware(ctx context.Context, candidate, requester string) (softwarecontrol.Status, error) {
	if c == nil {
		return softwarecontrol.Status{}, fmt.Errorf("host client is nil")
	}
	if !software.ValidID(candidate) || requester == "" {
		return softwarecontrol.Status{}, fmt.Errorf("invalid kit software activation")
	}
	var result softwarecontrol.Status
	payload := map[string]string{"candidate": candidate, "requester": requester}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/kit/software/activate", payload, &result); err != nil {
		return softwarecontrol.Status{}, err
	}
	// The host matched the response to its own request ID before replying.
	return result, nil
}
