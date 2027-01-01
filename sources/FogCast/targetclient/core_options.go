package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreOptions reads or changes the running MiSTer port's settings under an
// already-held kit lease and captured package binding.
func (c *Client) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error) {
	var out protocol.CoreOptions
	if !b.Valid() || b.Stream || !req.Valid() {
		return out, protocol.CoreOptionsRequestError()
	}
	if c == nil {
		return out, ErrKitLeaseLost
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/session/core-options", nil).String(), bytes.NewReader(encoded))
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
		return protocol.CoreOptions{}, err
	}
	if !out.Valid() {
		return protocol.CoreOptions{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "invalid core settings response"}
	}
	return out, nil
}

// SavedCoreOptions reads or changes the settings a MiSTer port's next session
// on this kit starts with. Only a change takes the kit, and gives it back.
func (c *Client) SavedCoreOptions(ctx context.Context, req protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, error) {
	var out protocol.CoreOptions
	if !req.Valid() {
		return out, protocol.CoreOptionsRequestError()
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	path := "/v1/library/core/options/inspect"
	if req.Set != nil {
		path = "/v1/library/core/options"
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(path, nil).String(), bytes.NewReader(encoded))
	if err != nil {
		return out, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	claimed := req.Set != nil && c.kitLease.CurrentToken() == ""
	if req.Set != nil {
		if err := c.authorizeMutation(r); err != nil {
			return out, err
		}
	}
	response, err := c.httpClient.Do(r)
	if err != nil {
		return out, newTransferError(err)
	}
	defer response.Body.Close()
	err = decodeResponse(response, &out)
	if err == nil && !out.Valid() {
		err = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "invalid core settings response"}
	}
	if err := c.finishSettingsLease(ctx, claimed, err, protocol.CodeInternal); err != nil {
		return protocol.CoreOptions{}, err
	}
	return out, nil
}
