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

// CpuHdmiCapable reports an active DE25 session exposing session-display,
// pc386 native capture, and de25-scanout 1.3 on fes.computer 1.1.
func CpuHdmiCapable(p *SessionCorePackage) bool {
	if p == nil || protocol.ValidateDigest(p.PackageID) != nil || p.Generation == 0 {
		return false
	}
	status := &protocol.CorePackageStatus{
		PackageID:  p.PackageID,
		Generation: p.Generation,
		ABI:        protocol.RuntimeContract{ID: p.ABI.ID, Major: p.ABI.Major, Minor: p.ABI.Minor},
	}
	for _, item := range p.ActiveInterfaces {
		status.ActiveInterfaces = append(status.ActiveInterfaces, protocol.RuntimeInterface{
			ID: item.ID, Major: item.Major, Minor: item.Minor,
		})
	}
	return protocol.CpuHdmiCapable(status)
}

// CpuHdmi sends a CPU HDMI capture-to-scanout control command to the host API
// bound to prior's captured target, package ID, generation, and session ID.
func (c *Client) CpuHdmi(ctx context.Context, prior SessionResult, req protocol.CpuHdmiRequest) (protocol.CpuHdmiStatus, error) {
	var out protocol.CpuHdmiStatus
	if !req.Valid() || prior.State != "active" || strings.TrimSpace(prior.ID) == "" ||
		strings.TrimSpace(prior.Target) == "" || !CpuHdmiCapable(prior.CorePackage) {
		return out, fmt.Errorf("CPU HDMI requires an active DE25 capture-capable session")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	httpReq, err := c.NewRequest(ctx, http.MethodPost, "/api/v1/session/cpu-hdmi", bytes.NewReader(payload))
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
		return protocol.CpuHdmiStatus{}, fmt.Errorf("invalid CPU HDMI response")
	}
	return out, nil
}
