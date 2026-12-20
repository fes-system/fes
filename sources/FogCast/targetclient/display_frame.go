package targetclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxDisplayFrameResponseBytes = protocol.MaxDisplayFrameBytes + (1 << 20)

// CaptureFrame fetches a single read-only frame from the target agent without
// requiring a kit lease.
func (c *Client) CaptureFrame(ctx context.Context, opts protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return protocol.CapturedFrame{}, protocol.DisplayFrameRequestError(err.Error())
	}
	query := url.Values{}
	query.Set("source", opts.Source)
	query.Set("format", opts.Format)
	if opts.Quality > 0 {
		query.Set("quality", strconv.Itoa(opts.Quality))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/v1/display/frame", query).String(), nil)
	if err != nil {
		return protocol.CapturedFrame{}, fmt.Errorf("create frame request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return protocol.CapturedFrame{}, fmt.Errorf("send frame request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return protocol.CapturedFrame{}, decodeResponse(response, nil)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDisplayFrameResponseBytes+1))
	if err != nil {
		return protocol.CapturedFrame{}, fmt.Errorf("read frame response: %w", err)
	}
	if len(data) > maxDisplayFrameResponseBytes {
		return protocol.CapturedFrame{}, fmt.Errorf("frame response exceeds %d bytes", maxDisplayFrameResponseBytes)
	}
	meta := protocol.ParseDisplayFrameHeaders(response.Header)
	return protocol.CapturedFrame{
		Meta:        meta,
		Data:        data,
		ContentType: response.Header.Get("Content-Type"),
	}, nil
}

// OpenDisplayStream opens a read-only MJPEG or raw FESF display stream from the
// target agent without requiring a kit lease. The caller must close the
// returned response body.
func (c *Client) OpenDisplayStream(ctx context.Context, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return nil, protocol.DisplayFrameRequestError(err.Error())
	}
	query := url.Values{}
	query.Set("source", opts.Source)
	query.Set("format", opts.Format)
	query.Set("fps", strconv.Itoa(opts.FPS))
	if opts.Quality > 0 {
		query.Set("quality", strconv.Itoa(opts.Quality))
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/v1/display/stream", query).String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create stream request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	streamClient := *c.httpClient
	streamClient.Timeout = 0
	response, err := streamClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send stream request: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		defer response.Body.Close()
		return nil, decodeResponse(response, nil)
	}
	return response, nil
}
