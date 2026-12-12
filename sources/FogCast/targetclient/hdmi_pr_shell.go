package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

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
