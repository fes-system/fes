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
			Persona           string `json:"persona,omitempty"`
			RequiresHpsWindow bool   `json:"requires_hps_window,omitempty"`
		}{
			Target:            target,
			Action:            req.Action,
			BundlePath:        req.BundlePath,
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
