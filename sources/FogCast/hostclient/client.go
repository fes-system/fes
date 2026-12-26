// Package hostclient contains the UI-independent client for FogCast's public
// host API.
package hostclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultAPIBase     = "http://127.0.0.1:8787"
	defaultPageLimit   = 200
	defaultMaxGames    = 10000
	maxResponseBytes   = 16 << 20
	maxArtworkBytes    = 8 << 20
	maxVideoBytes      = 128 << 20
	defaultHTTPTimeout = 15 * time.Second
	launchHTTPTimeout  = 60 * time.Second
	// diskLaunchTimeout lets the first launch of a core entry with a large
	// hard disk copy the image to the kit: 10 GB take about 8 minutes at an SD
	// card's 22 MB/s. The host stops a stuck copy on its own budget.
	diskLaunchTimeout = 2 * time.Hour
	stopHTTPTimeout   = 60 * time.Second
	videoHTTPTimeout  = 120 * time.Second
	// libraryOperationTimeout bounds a library change, which can take far
	// longer than an ordinary request: a new ST shelf disk took 27 s on
	// Kit B's own host.
	libraryOperationTimeout = 120 * time.Second
)

// ClientStamp is a transport-neutral client wall/monotonic clock stamp.
// Sofa-specific flight bookkeeping remains in ui/tenfoot.
type ClientStamp struct {
	TsUTC    string
	MonoMS   int64
	FlightID string
}

var processStart = time.Now()

// ClientStampNow records UTC wall time and process-monotonic milliseconds.
func ClientStampNow() ClientStamp {
	return ClientStamp{
		TsUTC:  time.Now().UTC().Format(time.RFC3339Nano),
		MonoMS: time.Since(processStart).Milliseconds(),
	}
}

func applyClientStamp(req *http.Request, stamp ClientStamp) {
	if req == nil {
		return
	}
	if stamp.TsUTC == "" && stamp.MonoMS == 0 && stamp.FlightID == "" {
		stamp = ClientStampNow()
	}
	if stamp.TsUTC != "" {
		req.Header.Set("X-FogCast-Client-Ts-Utc", stamp.TsUTC)
	}
	req.Header.Set("X-FogCast-Client-Mono-Ms", strconv.FormatInt(stamp.MonoMS, 10))
	if id := strings.TrimSpace(stamp.FlightID); id != "" {
		req.Header.Set("X-FogCast-Flight-Id", id)
	}
}

// Client owns the public host transport and library/session requests. The
// specialized clients retain the historical per-operation deadlines.
type Client struct {
	baseURL     string
	httpClient  *http.Client
	launchHTTP  *http.Client
	stopHTTP    *http.Client
	stopSession *stopSessionObservation
	videoHTTP   *http.Client
	previewHTTP *http.Client
}

// NewClient builds a host API client. It preserves the caller's transport,
// redirect policy, cookie jar, and other http.Client settings.
func NewClient(baseURL string, httpClient *http.Client) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DefaultAPIBase
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	launchHTTP := *httpClient
	if launchHTTP.Timeout == 0 || launchHTTP.Timeout < launchHTTPTimeout {
		launchHTTP.Timeout = launchHTTPTimeout
	}
	stopHTTP := *httpClient
	if stopHTTP.Timeout == 0 || stopHTTP.Timeout < stopHTTPTimeout {
		stopHTTP.Timeout = stopHTTPTimeout
	}
	videoHTTP := *httpClient
	if videoHTTP.Timeout != 0 && videoHTTP.Timeout < videoHTTPTimeout {
		videoHTTP.Timeout = videoHTTPTimeout
	}
	previewHTTP := *httpClient
	previewHTTP.Timeout = 0
	return &Client{
		baseURL:     baseURL,
		httpClient:  httpClient,
		launchHTTP:  &launchHTTP,
		stopHTTP:    &stopHTTP,
		stopSession: &stopSessionObservation{},
		videoHTTP:   &videoHTTP,
		previewHTTP: &previewHTTP,
	}
}

// libraryOperation returns a copy of c whose ordinary requests may run for
// libraryOperationTimeout, for library changes the host writes on a kit.
func (c *Client) libraryOperation() *Client {
	operationHTTP := *c.launchHTTP
	if operationHTTP.Timeout < libraryOperationTimeout {
		operationHTTP.Timeout = libraryOperationTimeout
	}
	operation := *c
	operation.httpClient = &operationHTTP
	return &operation
}

// BaseURL returns the normalized host API base URL.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.baseURL
}

// HTTPClient returns the normal polling/client transport.
func (c *Client) HTTPClient() *http.Client {
	if c == nil {
		return nil
	}
	return c.httpClient
}

// LaunchHTTPClient returns the long-deadline launch transport.
func (c *Client) LaunchHTTPClient() *http.Client {
	if c == nil {
		return nil
	}
	return c.launchHTTP
}

// StopHTTPClient returns the long-deadline stop transport.
func (c *Client) StopHTTPClient() *http.Client {
	if c == nil {
		return nil
	}
	return c.stopHTTP
}

// VideoHTTPClient returns the artwork/video transport.
func (c *Client) VideoHTTPClient() *http.Client {
	if c == nil {
		return nil
	}
	return c.videoHTTP
}

// PreviewHTTPClient returns the no-client-timeout preview transport.
func (c *Client) PreviewHTTPClient() *http.Client {
	if c == nil {
		return nil
	}
	return c.previewHTTP
}

// NewRequest builds a request against the configured host API. The caller
// owns the returned request and response lifecycle.
func (c *Client) NewRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	if c == nil {
		return nil, fmt.Errorf("host client is nil")
	}
	return http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
}

// WithAPIHost returns a client that sends Host: host while keeping the
// connection URL and all caller transport/client settings unchanged.
func (c *Client) WithAPIHost(host string) *Client {
	host = strings.TrimSpace(host)
	if c == nil || host == "" {
		return c
	}
	wrap := func(src *http.Client) *http.Client {
		if src == nil {
			src = &http.Client{Timeout: defaultHTTPTimeout}
		}
		clone := *src
		base := clone.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		clone.Transport = apiHostTransport{base: base, host: host}
		return &clone
	}
	out := *c
	out.httpClient = wrap(c.httpClient)
	out.launchHTTP = wrap(c.launchHTTP)
	out.stopHTTP = wrap(c.stopHTTP)
	out.videoHTTP = wrap(c.videoHTTP)
	out.previewHTTP = wrap(c.previewHTTP)
	return &out
}

type apiHostTransport struct {
	base http.RoundTripper
	host string
}

func (t apiHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Host = t.host
	return t.base.RoundTrip(clone)
}
