package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxHdmiPrShellArchiveSize = 64 << 20

// HdmiPrShell queries or controls the opt-in DE25 persistent HDMI+PR shell
// session on the target agent. Mutations require a held kit lease (`start`
// acquires if free; subsequent transitions reuse the held grant).
func (c *Client) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	var out protocol.HdmiPrShellStatus
	if !req.Valid() {
		return out, protocol.HdmiPrShellRequestError()
	}
	if c == nil {
		return out, ErrKitLeaseLost
	}
	var r *http.Request
	var err error
	if req.Action == "status" {
		r, err = http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/v1/session/hdmi-pr-shell", nil).String(), nil)
		if err != nil {
			return out, err
		}
		r.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		if c.kitLease == nil {
			return out, ErrKitLeaseLost
		}
		encoded, err := json.Marshal(req)
		if err != nil {
			return out, err
		}
		r, err = http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/session/hdmi-pr-shell", nil).String(), bytes.NewReader(encoded))
		if err != nil {
			return out, err
		}
		r.Header.Set("Authorization", "Bearer "+c.token)
		r.Header.Set("Content-Type", "application/json")
		if err := c.kitLease.Authorize(r, req.Action == "start"); err != nil {
			return out, err
		}
	}
	response, err := c.httpClient.Do(r)
	if err != nil {
		return out, newTransferError(err)
	}
	defer response.Body.Close()
	if err := decodeResponse(response, &out); err != nil {
		return protocol.HdmiPrShellStatus{}, err
	}
	if !out.Valid() {
		return protocol.HdmiPrShellStatus{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "invalid HDMI+PR shell status response"}
	}
	return out, nil
}

// ListHdmiPrShells returns installed and factory shell bundles without claiming the kit.
func (c *Client) ListHdmiPrShells(ctx context.Context) (protocol.KitHdmiPrShellInventory, error) {
	var out protocol.KitHdmiPrShellInventory
	if c == nil {
		return out, fmt.Errorf("target client is nil")
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v1/hdmi-pr-shells", nil, &out); err != nil {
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

// InstallHdmiPrShell streams a .fhshell tar archive to the target agent's verified store.
func (c *Client) InstallHdmiPrShell(ctx context.Context, size int64, content io.Reader) (protocol.KitHdmiPrShellInstall, error) {
	var out protocol.KitHdmiPrShellInstall
	if c == nil || size < 1 || size > maxHdmiPrShellArchiveSize || content == nil {
		return out, fmt.Errorf("invalid HDMI+PR shell upload input")
	}
	if err := c.corePackageRequest(ctx, http.MethodPost, "/v1/hdmi-pr-shells", "application/octet-stream", size, content, &out); err != nil {
		return out, err
	}
	if !lowerHex(out.Bundle.PackageID, 64) {
		return protocol.KitHdmiPrShellInstall{}, fmt.Errorf("invalid HDMI+PR shell install response")
	}
	return out, nil
}

// SelectHdmiPrShell sets the active persistent shell bundle selection by package_id.
func (c *Client) SelectHdmiPrShell(ctx context.Context, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	var out protocol.HdmiPrShellBundleInfo
	if c == nil || !lowerHex(packageID, 64) {
		return out, fmt.Errorf("invalid HDMI+PR shell package_id")
	}
	body, err := json.Marshal(protocol.KitHdmiPrShellSelectionRequest{PackageID: packageID})
	if err != nil {
		return out, err
	}
	if err := c.corePackageRequest(ctx, http.MethodPut, "/v1/hdmi-pr-shells/selection", "application/json", int64(len(body)), bytes.NewReader(body), &out); err != nil {
		return out, err
	}
	if out.PackageID != packageID {
		return protocol.HdmiPrShellBundleInfo{}, fmt.Errorf("selected HDMI+PR shell identity mismatch")
	}
	return out, nil
}

// DeleteHdmiPrShell deletes an unselected, non-active installed shell bundle.
func (c *Client) DeleteHdmiPrShell(ctx context.Context, packageID string) error {
	if c == nil || !lowerHex(packageID, 64) {
		return fmt.Errorf("invalid HDMI+PR shell package_id")
	}
	return c.corePackageRequest(ctx, http.MethodDelete, "/v1/hdmi-pr-shells/"+packageID, "", 0, nil, nil)
}
