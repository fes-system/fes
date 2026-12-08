package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SessionDisplayCapable recognizes an active simple-computer, fes.computer or
// fes.application generation that reports the session-display plane and HPS
// DDR. A package name alone cannot grant HDMI controls.
func SessionDisplayCapable(p *SessionCorePackage) bool {
	if p == nil || p.Generation == 0 || protocol.ValidateDigest(p.PackageID) != nil {
		return false
	}
	status := &protocol.CorePackageStatus{PackageID: p.PackageID, Generation: p.Generation, ABI: protocol.RuntimeContract{ID: p.ABI.ID, Major: p.ABI.Major, Minor: p.ABI.Minor}}
	for _, i := range p.ActiveInterfaces {
		status.ActiveInterfaces = append(status.ActiveInterfaces, protocol.RuntimeInterface{ID: i.ID, Major: i.Major, Minor: i.Minor})
	}
	return protocol.SessionDisplayCapable(status)
}

// SetSessionDisplayForSession shows, focuses or closes the kit display plane for
// the captured session. It does not look up a new foreground session or
// start/stop a core.
func (c *Client) SetSessionDisplayForSession(ctx context.Context, prior SessionResult, display protocol.SessionDisplay) (SessionResult, error) {
	if !display.Valid() || prior.State != "active" || strings.TrimSpace(prior.ID) == "" || strings.TrimSpace(prior.Target) == "" || !SessionDisplayCapable(prior.CorePackage) {
		return SessionResult{}, fmt.Errorf("session HDMI controls are unavailable")
	}
	binding := protocol.DevelopmentMediaBinding{PackageID: prior.CorePackage.PackageID, Generation: prior.CorePackage.Generation, Target: prior.Target, TargetID: prior.TargetID}
	if !binding.Valid() {
		return SessionResult{}, fmt.Errorf("session HDMI display identity is invalid")
	}
	payload, err := json.Marshal(protocol.NewSessionDisplayRequest(display))
	if err != nil {
		return SessionResult{}, err
	}
	log.Printf("tenfoot: POST /api/v1/session/display target=%s package=%s generation=%d payload=%s", prior.Target, binding.PackageID, binding.Generation, payload)
	req, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/session/display", bytes.NewReader(payload))
	if err != nil {
		return SessionResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(protocol.HostSessionIDHeader, prior.ID)
	binding.SetHeaders(req.Header)
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return SessionResult{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return SessionResult{HTTPStatus: resp.StatusCode}, err
	}
	result, err := DecodeSession(resp.StatusCode, body)
	if err != nil {
		return result, fmt.Errorf("session display response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || result.ErrorCode != "" {
		return result, APIStatusError(resp.StatusCode, body)
	}
	if result.State != "active" || result.ID != prior.ID || result.Target != prior.Target || result.TargetID != prior.TargetID ||
		result.GameID != prior.GameID || result.FlightID != prior.FlightID || result.CorePackage == nil ||
		result.CorePackage.PackageID != binding.PackageID || result.CorePackage.Generation != binding.Generation {
		return result, fmt.Errorf("running machine changed during session display request")
	}
	return result, nil
}
