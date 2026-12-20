package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// MidiSettings reads the host's PC MIDI synth preference.
func (c *Client) MidiSettings(ctx context.Context) (protocol.MidiSettings, error) {
	var out protocol.MidiSettings
	req, err := c.NewRequest(ctx, http.MethodGet, "/api/v1/settings/midi", nil)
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

// SetMidiEnabled updates the host's PC MIDI synth preference for subsequent pc386 launches.
func (c *Client) SetMidiEnabled(ctx context.Context, enabled bool) (protocol.MidiSettings, error) {
	var out protocol.MidiSettings
	payload, err := json.Marshal(protocol.MidiSettings{Enabled: enabled})
	if err != nil {
		return out, err
	}
	req, err := c.NewRequest(ctx, http.MethodPut, "/api/v1/settings/midi", bytes.NewReader(payload))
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
