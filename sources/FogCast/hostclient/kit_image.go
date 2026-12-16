//go:build !tamago

package hostclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
)

// KitImageManifestHeader matches the host API's staged-image manifest header.
const KitImageManifestHeader = "X-FES-Release-Manifest"

// KitImageState reads the kit's release store through the host.
func (c *Client) KitImageState(ctx context.Context) (appliance.ImageState, error) {
	if c == nil {
		return appliance.ImageState{}, fmt.Errorf("host client is nil")
	}
	var result appliance.ImageState
	if err := c.getJSON(ctx, "/api/v1/kit/image", &result); err != nil {
		return appliance.ImageState{}, err
	}
	if !appliance.ValidHash(result.Status.ImageSHA256) {
		return appliance.ImageState{}, fmt.Errorf("kit image status has no booted image")
	}
	return result, nil
}

// StageKitImage uploads one image with its release manifest. Staging never
// changes the boot selection. ctx bounds the whole upload.
func (c *Client) StageKitImage(ctx context.Context, manifest []byte, size int64, content io.Reader) (appliance.ImageState, error) {
	if c == nil {
		return appliance.ImageState{}, fmt.Errorf("host client is nil")
	}
	if len(manifest) == 0 || len(manifest) > appliance.MaxManifestSize || size < 1 || size > appliance.MaxImageSize || content == nil {
		return appliance.ImageState{}, fmt.Errorf("invalid kit image stage input")
	}
	req, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/kit/image/stage", io.NopCloser(content))
	if err != nil {
		return appliance.ImageState{}, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(KitImageManifestHeader, base64.StdEncoding.EncodeToString(manifest))
	resp, err := c.previewHTTP.Do(req)
	if err != nil {
		return appliance.ImageState{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return appliance.ImageState{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return appliance.ImageState{}, APIStatusError(resp.StatusCode, body)
	}
	var result appliance.ImageState
	if err := json.Unmarshal(body, &result); err != nil {
		return appliance.ImageState{}, fmt.Errorf("decode kit image stage response: %w", err)
	}
	return result, nil
}

// kitImageActivateHTTPTimeout outlasts the host's own activation bound.
const kitImageActivateHTTPTimeout = 4 * time.Minute

// ActivateKitImage trial-boots a staged image. The kit reboots; the new
// image's launcher confirms the trial.
func (c *Client) ActivateKitImage(ctx context.Context, image string) error {
	if c == nil {
		return fmt.Errorf("host client is nil")
	}
	if !appliance.ValidHash(image) {
		return fmt.Errorf("invalid kit image")
	}
	var result struct {
		Rebooting bool `json:"rebooting"`
	}
	// The host waits for the kit to select the image and stop what it runs.
	activate := *c
	activateHTTP := *c.launchHTTP
	activateHTTP.Timeout = kitImageActivateHTTPTimeout
	activate.httpClient = &activateHTTP
	return activate.doJSONStatuses(ctx, http.MethodPost, "/api/v1/kit/image/activate", map[string]string{"image_sha256": image}, &result, http.StatusAccepted)
}

// kitImageConfirmHTTPTimeout outlasts the host's own confirmation bound.
const kitImageConfirmHTTPTimeout = 160 * time.Second

// ConfirmKitImage confirms this boot's image trial once the kit is idle.
// The kit hashes the whole image first, so this waits far longer than an
// ordinary request.
func (c *Client) ConfirmKitImage(ctx context.Context) (appliance.BootStatus, error) {
	if c == nil {
		return appliance.BootStatus{}, fmt.Errorf("host client is nil")
	}
	var result appliance.BootStatus
	confirm := *c
	confirmHTTP := *c.launchHTTP
	confirmHTTP.Timeout = kitImageConfirmHTTPTimeout
	confirm.httpClient = &confirmHTTP
	if err := confirm.mutateJSON(ctx, http.MethodPost, "/api/v1/kit/image/confirm", &result); err != nil {
		return appliance.BootStatus{}, err
	}
	return result, nil
}
