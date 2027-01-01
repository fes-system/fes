package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreOptionsCapable reports an active MiSTer port, whose menu the kit reads.
func CoreOptionsCapable(p *SessionCorePackage) bool {
	return p != nil && protocol.ValidateDigest(p.PackageID) == nil && p.Generation != 0 && p.ABI.ID == "fes.mister-shell"
}

// CoreOptions reads or changes the running MiSTer port's settings, bound to
// prior's captured target, package ID, generation, and session ID.
func (c *Client) CoreOptions(ctx context.Context, prior SessionResult, req protocol.CoreOptionsRequest) (protocol.CoreOptions, error) {
	var out protocol.CoreOptions
	if !req.Valid() || prior.State != "active" || strings.TrimSpace(prior.ID) == "" ||
		strings.TrimSpace(prior.Target) == "" || !CoreOptionsCapable(prior.CorePackage) {
		return out, fmt.Errorf("core settings require an active MiSTer port session")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	httpReq, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/session/core-options", bytes.NewReader(payload))
	if err != nil {
		return out, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(protocol.HostSessionIDHeader, prior.ID)
	binding := protocol.DevelopmentMediaBinding{
		PackageID:  prior.CorePackage.PackageID,
		Generation: prior.CorePackage.Generation,
		Target:     prior.Target,
		TargetID:   prior.TargetID,
	}
	binding.SetHeaders(httpReq.Header)
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		return out, APIStatusError(resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &out); err != nil || !out.Valid() {
		return protocol.CoreOptions{}, fmt.Errorf("invalid core settings response")
	}
	return out, nil
}

// SavedCoreOptions reads or changes the settings a MiSTer port's next session
// starts with, while it is not running.
func (c *Client) SavedCoreOptions(ctx context.Context, req protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, error) {
	var out protocol.CoreOptions
	if !req.Valid() {
		return out, fmt.Errorf("invalid core settings request")
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/library/core-options", req, &out); err != nil {
		return protocol.CoreOptions{}, err
	}
	if !out.Valid() {
		return protocol.CoreOptions{}, fmt.Errorf("invalid core settings response")
	}
	return out, nil
}
