package targetclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/protocol"
)

// OpenAudioStream opens a read-only 48 kHz stereo PCM, WAV, or FESA audio
// stream from the target agent without requiring a kit lease. The caller must
// close the returned response body.
func (c *Client) OpenAudioStream(ctx context.Context, opts protocol.AudioStreamOptions) (*http.Response, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return nil, protocol.AudioStreamRequestError(err.Error())
	}
	query := url.Values{}
	query.Set("format", opts.Format)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/v1/audio/stream", query).String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create audio stream request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	streamClient := *c.httpClient
	streamClient.Timeout = 0
	response, err := streamClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send audio stream request: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		defer response.Body.Close()
		return nil, decodeResponse(response, nil)
	}
	return response, nil
}
