package targetclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func (c *Client) LoadDevelopmentMedia(ctx context.Context, size int64, body io.Reader, b protocol.DevelopmentMediaBinding) (protocol.Status, error) {
	if !b.Valid() {
		return protocol.Status{}, protocol.DevelopmentMediaRequestError()
	}
	path := "/v1/development/media"
	if b.Stream {
		if size < 1 || size > b.StreamTransportLimit() || body == nil {
			return protocol.Status{}, protocol.DevelopmentMediaRequestError()
		}
		path = "/v1/development/media-stream"
	} else {
		data, apiErr := protocol.ReadDevelopmentMedia(size, body)
		if apiErr != nil {
			return protocol.Status{}, apiErr
		}
		body = bytes.NewReader(data)
	}
	if c.kitLease == nil {
		return protocol.Status{}, ErrKitLeaseLost
	}
	var content io.Reader = http.NoBody
	if !b.Staged {
		content = readOnlyReader{body}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(path, nil).String(), content)
	if err != nil {
		return protocol.Status{}, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if b.Staged {
		request.Header.Set(protocol.StagedMediaHeader, strconv.FormatInt(size, 10))
	} else {
		request.ContentLength = size
	}
	request.Header.Set("Content-Type", "application/octet-stream")
	b.SetHeaders(request.Header)
	if err = c.kitLease.Authorize(request, false); err != nil {
		return protocol.Status{}, err
	}
	client := *c.httpClient
	// A full CD includes network staging and verification on the kit.
	// Keep its HTTP deadline consistent with the CUE launch budget.
	if b.Stream && size > protocol.MaxMediaStreamBytes && client.Timeout < 5*time.Minute {
		client.Timeout = 5 * time.Minute
	}
	response, err := client.Do(request)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return protocol.Status{}, newTransferError(err)
	}
	defer response.Body.Close()
	var status protocol.Status
	if err = decodeResponse(response, &status); err != nil {
		return protocol.Status{}, err
	}
	if !validCorePackageStatus(status) || !b.Matches(status) {
		return protocol.Status{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "media response does not match the active package generation", Phase: "recovery"}
	}
	return status, nil
}
