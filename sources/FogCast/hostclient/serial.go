package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SerialSettings reads the host's DE25 pc386 COM1 serial bridge preference.
func (c *Client) SerialSettings(ctx context.Context) (protocol.SerialSettings, error) {
	var out protocol.SerialSettings
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/settings/serial", nil)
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

// SetSerialSettings updates the host's DE25 pc386 COM1 serial bridge preference
// for subsequent pc386 launches.
func (c *Client) SetSerialSettings(ctx context.Context, settings protocol.SerialSettings) (protocol.SerialSettings, error) {
	var out protocol.SerialSettings
	payload, err := json.Marshal(settings)
	if err != nil {
		return out, err
	}
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/settings/serial", bytes.NewReader(payload))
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
