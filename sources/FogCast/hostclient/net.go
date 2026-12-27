package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// NetSettings reads the host's DE25 pc386 paravirt Ethernet preference.
func (c *Client) NetSettings(ctx context.Context) (protocol.NetSettings, error) {
	var out protocol.NetSettings
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/settings/net", nil)
	if err != nil {
		return out, err
	}
	resp, err := c.httpClient.Do(req)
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
	if err := json.Unmarshal(body, &out); err != nil {
		return out, err
	}
	return out, nil
}

// SetNetSettings updates the host's DE25 pc386 paravirt Ethernet preference
// for subsequent pc386 launches.
func (c *Client) SetNetSettings(ctx context.Context, settings protocol.NetSettings) (protocol.NetSettings, error) {
	var out protocol.NetSettings
	payload, err := json.Marshal(settings)
	if err != nil {
		return out, err
	}
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/settings/net", bytes.NewReader(payload))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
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
	if err := json.Unmarshal(body, &out); err != nil {
		return out, err
	}
	return out, nil
}
