package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CpuHdmi controls the DE25 CPU HDMI capture-to-scanout worker under an
// already-held kit lease and captured package binding.
func (c *Client) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error) {
	var out protocol.CpuHdmiStatus
	if !b.Valid() || b.Stream || !req.Valid() {
		return out, protocol.CpuHdmiRequestError()
	}
	if c == nil {
		return out, ErrKitLeaseLost
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/session/cpu-hdmi", nil).String(), bytes.NewReader(encoded))
	if err != nil {
		return out, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	if err := c.kitLease.Authorize(r, false); err != nil {
		return out, err
	}
	b.SetHeaders(r.Header)
	response, err := c.httpClient.Do(r)
	if err != nil {
		return out, newTransferError(err)
	}
	defer response.Body.Close()
	if err := decodeResponse(response, &out); err != nil {
		return protocol.CpuHdmiStatus{}, err
	}
	if !out.Valid() {
		return protocol.CpuHdmiStatus{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "invalid CPU HDMI status response"}
	}
	return out, nil
}
