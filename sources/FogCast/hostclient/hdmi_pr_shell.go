package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// HdmiPrShell queries or controls the opt-in DE25 persistent HDMI+PR shell
// session through the host API (`/api/v1/session/hdmi-pr-shell`).
func (c *Client) HdmiPrShell(ctx context.Context, target string, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	var out protocol.HdmiPrShellStatus
	if !req.Valid() {
		return out, protocol.HdmiPrShellRequestError()
	}
	target = strings.TrimSpace(target)
	var httpReq *http.Request
	var err error
	if req.Action == "status" {
		route := "/api/v1/session/hdmi-pr-shell"
		if target != "" {
			route += "?target=" + url.QueryEscape(target)
		}
		httpReq, err = c.NewRequest(ctx, http.MethodGet, route, nil)
		if err != nil {
			return out, err
		}
	} else {
		body := struct {
			Target            string `json:"target,omitempty"`
			Action            string `json:"action"`
			BundlePath        string `json:"bundle_path,omitempty"`
			PackageID         string `json:"package_id,omitempty"`
			Persona           string `json:"persona,omitempty"`
			RequiresHpsWindow bool   `json:"requires_hps_window,omitempty"`
		}{
			Target:            target,
			Action:            req.Action,
			BundlePath:        req.BundlePath,
			PackageID:         req.PackageID,
			Persona:           req.Persona,
			RequiresHpsWindow: req.RequiresHpsWindow,
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return out, err
		}
		httpReq, err = c.NewRequest(ctx, http.MethodPost, "/api/v1/session/hdmi-pr-shell", bytes.NewReader(payload))
		if err != nil {
			return out, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
	}
	client := c.httpClient
	if req.Action != "status" && c.launchHTTP != nil {
		client = c.launchHTTP
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		return out, APIStatusError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil || !out.Valid() {
		return protocol.HdmiPrShellStatus{}, fmt.Errorf("invalid HDMI+PR shell response")
	}
	return out, nil
}

const maxHdmiPrShellArchiveSize = 64 << 20

// ListHdmiPrShells reads the target's verified HDMI+PR shell inventory via the host API.
func (c *Client) ListHdmiPrShells(ctx context.Context, target string) (protocol.KitHdmiPrShellInventory, error) {
	var out protocol.KitHdmiPrShellInventory
	route := "/api/v1/session/hdmi-pr-shells"
	if t := strings.TrimSpace(target); t != "" {
		route += "?target=" + url.QueryEscape(t)
	}
	if err := c.getJSON(ctx, route, &out); err != nil {
		return out, err
	}
	if out.Bundles == nil {
		out.Bundles = []protocol.HdmiPrShellBundleInfo{}
	}
	if out.TrustedKeyIDs == nil {
		out.TrustedKeyIDs = []string{}
	}
	return out, nil
}

// InstallHdmiPrShell uploads a .fhshell tar archive through POST /api/v1/session/hdmi-pr-shells.
func (c *Client) InstallHdmiPrShell(ctx context.Context, target string, archive []byte) (protocol.KitHdmiPrShellInstall, error) {
	var out protocol.KitHdmiPrShellInstall
	if c == nil {
		return out, fmt.Errorf("host client is nil")
	}
	if len(archive) < 1 || int64(len(archive)) > maxHdmiPrShellArchiveSize {
		return out, fmt.Errorf("HDMI+PR shell archive size %d out of range", len(archive))
	}
	route := "/api/v1/session/hdmi-pr-shells"
	if t := strings.TrimSpace(target); t != "" {
		route += "?target=" + url.QueryEscape(t)
	}
	req, err := c.NewRequest(ctx, http.MethodPost, route, bytes.NewReader(archive))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = int64(len(archive))
	client := c.httpClient
	if c.launchHTTP != nil {
		client = c.launchHTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return out, APIStatusError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return protocol.KitHdmiPrShellInstall{}, err
	}
	return out, nil
}

// SelectHdmiPrShell selects a verified HDMI+PR shell bundle via PUT /api/v1/session/hdmi-pr-shells/selection.
func (c *Client) SelectHdmiPrShell(ctx context.Context, target, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	var out protocol.HdmiPrShellBundleInfo
	if protocol.ValidateDigest(packageID) != nil {
		return out, fmt.Errorf("invalid HDMI+PR shell package_id")
	}
	payload, err := json.Marshal(struct {
		Target    string `json:"target,omitempty"`
		PackageID string `json:"package_id"`
	}{
		Target:    strings.TrimSpace(target),
		PackageID: packageID,
	})
	if err != nil {
		return out, err
	}
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/session/hdmi-pr-shells/selection", bytes.NewReader(payload))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		return out, APIStatusError(resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return protocol.HdmiPrShellBundleInfo{}, err
	}
	return out, nil
}

// DeleteHdmiPrShell removes an unselected, non-active shell bundle via DELETE /api/v1/session/hdmi-pr-shells/{package_id}.
func (c *Client) DeleteHdmiPrShell(ctx context.Context, target, packageID string) error {
	if protocol.ValidateDigest(packageID) != nil {
		return fmt.Errorf("invalid HDMI+PR shell package_id")
	}
	route := "/api/v1/session/hdmi-pr-shells/" + url.PathEscape(packageID)
	if t := strings.TrimSpace(target); t != "" {
		route += "?target=" + url.QueryEscape(t)
	}
	req, err := c.NewRequest(ctx, http.MethodDelete, route, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return APIStatusError(resp.StatusCode, raw)
	}
	return nil
}
