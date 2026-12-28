package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

const (
	defaultBridgeReadyWait = 5 * time.Second
	maxBridgeRequestBytes  = 8 << 10
)

// HTTPBridgeStarter requests a target-owned input bridge through the
// authenticated MiSTer agent API. The target agent owns the uinput device and
// bridge process; the host only owns the session lease and data connection.
type HTTPBridgeStarterConfig struct {
	KitLease     *targetclient.KitLease
	BaseURL      *url.URL
	Token        string
	HTTPClient   *http.Client
	ReadyTimeout time.Duration
	DialTimeout  time.Duration
}

type HTTPBridgeStarter struct {
	mu             sync.Mutex
	kitLease       *targetclient.KitLease
	kitLeaseSource func() *targetclient.KitLease
	baseURL        url.URL
	token          string
	httpClient     *http.Client
	readyTimeout   time.Duration
	dialTimeout    time.Duration
}

func NewHTTPBridgeStarter(config HTTPBridgeStarterConfig) (*HTTPBridgeStarter, error) {
	if config.BaseURL == nil || config.BaseURL.Scheme != "http" || config.BaseURL.Host == "" || config.BaseURL.User != nil || config.BaseURL.Path != "" || config.BaseURL.RawQuery != "" || config.BaseURL.Fragment != "" {
		return nil, ErrRemoteInputInvalid
	}
	if strings.TrimSpace(config.Token) == "" {
		return nil, ErrRemoteInputInvalid
	}
	if config.HTTPClient == nil {
		config.HTTPClient = http.DefaultClient
	}
	if config.ReadyTimeout <= 0 {
		config.ReadyTimeout = defaultBridgeReadyWait
	}
	if config.DialTimeout <= 0 {
		config.DialTimeout = defaultDialTimeout
	}
	baseURL := *config.BaseURL
	return &HTTPBridgeStarter{
		baseURL:      baseURL,
		kitLease:     config.KitLease,
		token:        config.Token,
		httpClient:   config.HTTPClient,
		readyTimeout: config.ReadyTimeout,
		dialTimeout:  config.DialTimeout,
	}, nil
}

func (s *HTTPBridgeStarter) Start(ctx context.Context, spec BridgeSpec) (BridgeHandle, error) {
	if s == nil || ctx == nil || spec.Session == 0 || len(spec.Token) < 16 || validateBridgeCore(spec.Core) != nil {
		return nil, ErrRemoteInputInvalid
	}
	requestBody := struct {
		Session  uint64                         `json:"session"`
		Token    string                         `json:"token"`
		Core     string                         `json:"core"`
		NDSTouch *protocol.RuntimeInputIdentity `json:"nds_touch,omitempty"`
	}{Session: spec.Session, Token: hex.EncodeToString(spec.Token), Core: spec.Core, NDSTouch: spec.NDSTouch}
	var response struct {
		Ready         bool `json:"ready"`
		LocalKeyboard *struct {
			RuntimeInstance string `json:"runtime_instance"`
			PackageID       string `json:"package_id"`
			Generation      uint64 `json:"core_generation"`
		} `json:"local_keyboard"`
	}
	var sentKitToken string
	if err := s.doJSONRequest(ctx, http.MethodPost, "/v1/input/attach", requestBody, &response, "", &sentKitToken); err != nil {
		return nil, remoteInputStartError(err)
	}
	if !response.Ready {
		return nil, ErrRemoteInputInvalid
	}
	localKeyboard := ""
	if offer := response.LocalKeyboard; offer != nil {
		localKeyboard = "unavailable"
		// This optional admission must not consume the deadline for the
		// ordinary remote-input attach. Retry only the exact admitted grant.
		deadline, bounded := ctx.Deadline()
		if sentKitToken != "" && protocol.ValidInputAgentInstance(offer.RuntimeInstance) && offer.PackageID != "" && offer.Generation != 0 {
			request := struct {
				Session         uint64 `json:"session"`
				RuntimeInstance string `json:"runtime_instance"`
				PackageID       string `json:"package_id"`
				Generation      uint64 `json:"core_generation"`
			}{spec.Session, offer.RuntimeInstance, offer.PackageID, offer.Generation}
			for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
				budget := time.Second
				if bounded {
					remaining := time.Until(deadline) - 500*time.Millisecond
					if remaining <= 0 {
						break
					}
					if remaining < budget {
						budget = remaining
					}
				}
				grantCtx, cancel := context.WithTimeout(ctx, budget)
				var granted struct {
					Ready bool `json:"ready"`
				}
				err := s.doJSONWithToken(grantCtx, http.MethodPost, "/v1/input/local-keyboard", request, &granted, sentKitToken)
				cancel()
				if err == nil && granted.Ready {
					localKeyboard = "ready"
					break
				}
				if attempt == 0 && (!bounded || time.Until(deadline) > 600*time.Millisecond) {
					timer := time.NewTimer(100 * time.Millisecond)
					select {
					case <-timer.C:
					case <-ctx.Done():
						timer.Stop()
					}
				}
			}
		}
		if localKeyboard != "ready" {
			slog.Warn("kit-local physical keyboard admission unavailable for this session")
		}
	}

	handle := &httpBridgeHandle{
		starter:       s,
		localKeyboard: localKeyboard,
		kitToken:      sentKitToken,
		session:       spec.Session,
		ready:         make(chan struct{}),
	}
	close(handle.ready)
	return handle, nil
}

func (s *HTTPBridgeStarter) doJSONWithToken(ctx context.Context, method, path string, body any, result any, kitToken string) error {
	return s.doJSONRequest(ctx, method, path, body, result, kitToken, nil)
}
func (s *HTTPBridgeStarter) doJSONRequest(ctx context.Context, method, path string, body any, result any, kitToken string, sentKitToken *string) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if len(encoded) > maxBridgeRequestBytes {
		return ErrRemoteInputInvalid
	}
	request, err := http.NewRequestWithContext(ctx, method, s.endpoint(path).String(), bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	_, token, lease := s.currentOrigin()
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	if kitToken != "" {
		if err := lease.AuthorizeExisting(request, kitToken); err != nil {
			return err
		}
	} else if err := lease.Authorize(request, path == "/v1/input/attach"); err != nil {
		return err
	}
	// Bind an input handle to the exact grant used for dispatch, even when
	// another session replaces ownership while the response is in flight.
	if sentKitToken != nil {
		*sentKitToken = request.Header.Get(targetclient.KitLeaseHeader)
	}
	response, err := s.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBridgeRequestBytes+1))
	if err != nil || len(data) > maxBridgeRequestBytes {
		return ErrRemoteInputInvalid
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		var envelope protocol.ErrorEnvelope
		if json.Unmarshal(data, &envelope) == nil && ((response.StatusCode == http.StatusForbidden && envelope.Error.Code == protocol.CodeKitLeaseDenied) || (response.StatusCode == http.StatusConflict && envelope.Error.Code == protocol.CodeKitLeaseBusy)) {
			return remoteInputStartError(&envelope.Error)
		}
		return ErrRemoteInputInvalid
	}
	if err := json.Unmarshal(data, result); err != nil {
		return err
	}
	return nil
}

func (s *HTTPBridgeStarter) currentOrigin() (url.URL, string, *targetclient.KitLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lease := s.kitLease
	if s.kitLeaseSource != nil {
		if current := s.kitLeaseSource(); current != nil {
			lease = current
		}
	}
	return s.baseURL, s.token, lease
}

func (s *HTTPBridgeStarter) endpoint(path string) *url.URL {
	baseURL, _, lease := s.currentOrigin()
	endpoint := baseURL
	if lease != nil {
		endpoint = *lease.Endpoint()
	}
	endpoint.Path = path
	endpoint.RawPath = ""
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	return &endpoint
}

type httpBridgeHandle struct {
	localKeyboard string
	kitToken      string
	starter       *HTTPBridgeStarter
	session       uint64
	ready         chan struct{}
	mu            sync.Mutex
	stopped       bool
}

func (h *httpBridgeHandle) LocalKeyboardAdmission() string { return h.localKeyboard }

func (h *httpBridgeHandle) Ready() <-chan struct{} { return h.ready }
func (h *httpBridgeHandle) Endpoint() string       { return h.starter.endpoint("").Host }

// Dial opens an authenticated CONNECT stream through the already-managed
// agent tunnel. The target API proxies the stream to its target-owned bridge.
func (h *httpBridgeHandle) Dial(ctx context.Context) (net.Conn, error) {
	if h == nil || h.starter == nil || ctx == nil {
		return nil, ErrRemoteInputInvalid
	}
	h.mu.Lock()
	stopped := h.stopped
	h.mu.Unlock()
	if stopped {
		return nil, ErrRemoteInputClosed
	}
	dialer := net.Dialer{Timeout: h.starter.dialTimeout}
	dialCtx, cancel := context.WithTimeout(ctx, h.starter.dialTimeout)
	defer cancel()
	conn, err := dialer.DialContext(dialCtx, "tcp", h.starter.endpoint("").Host)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, ErrRemoteInputNoStream
	}
	request := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Path: "/v1/input/stream"},
		Host:   h.starter.endpoint("").Host,
		Header: make(http.Header),
	}
	_, token, lease := h.starter.currentOrigin()
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-FogCast-Input-Session", strconv.FormatUint(h.session, 10))
	if err := lease.AuthorizeExisting(request, h.kitToken); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := request.Write(conn); err != nil {
		_ = conn.Close()
		return nil, ErrRemoteInputInvalid
	}
	// A revoked grant answers before the stream is hijacked. Bound the read so
	// a non-200 body cannot stall the input lock for the reconnect grace.
	deadline := time.Now().Add(h.starter.dialTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, ErrRemoteInputInvalid
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		_ = conn.Close()
		return nil, ErrRemoteInputInvalid
	}
	if response.StatusCode != http.StatusOK {
		ownership := connectOwnershipError(response)
		closeConnectResponse(conn, response)
		if ownership != nil {
			return nil, ownership
		}
		return nil, ErrRemoteInputNoStream
	}
	if response.Body != nil {
		_ = response.Body.Close()
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, ErrRemoteInputInvalid
	}
	return conn, nil
}

// connectOwnershipError reads a bounded non-200 CONNECT body. A kit that has
// already revoked or expired the grant returns 403 KIT_LEASE_REQUIRED; that
// is the same sanitized ownership refusal as a local lease loss. Any other
// status, code, or oversized body stays a generic stream failure.
func connectOwnershipError(response *http.Response) error {
	if response == nil || response.Body == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBridgeRequestBytes+1))
	if err != nil || len(data) > maxBridgeRequestBytes {
		return nil
	}
	var envelope protocol.ErrorEnvelope
	if json.Unmarshal(data, &envelope) != nil {
		return nil
	}
	switch {
	case response.StatusCode == http.StatusForbidden && (envelope.Error.Code == protocol.CodeKitLeaseDenied || envelope.Error.Code == "KIT_LEASE_REQUIRED"):
		return remoteInputStartError(&protocol.APIError{Code: protocol.CodeKitLeaseDenied})
	case response.StatusCode == http.StatusConflict && envelope.Error.Code == protocol.CodeKitLeaseBusy:
		return remoteInputStartError(&protocol.APIError{Code: protocol.CodeKitLeaseBusy})
	default:
		return nil
	}
}

func closeConnectResponse(conn net.Conn, response *http.Response) {
	// Close the socket before the body. Body.Close drains a keep-alive
	// response, which would wait out a stalled or oversized payload.
	_ = conn.Close()
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
}

func (h *httpBridgeHandle) Stop(ctx context.Context) error {
	if h == nil || h.starter == nil {
		return nil
	}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return nil
	}
	h.stopped = true
	h.mu.Unlock()
	_, _, lease := h.starter.currentOrigin()
	if lease != nil && lease.CurrentToken() != h.kitToken {
		return targetclient.ErrKitLeaseLost
	}
	requestBody := struct {
		Session uint64 `json:"session"`
		Reason  string `json:"reason"`
	}{Session: h.session, Reason: "detach"}
	if err := h.starter.doJSONWithToken(ctxOrBackground(ctx), http.MethodPost, "/v1/input/detach", requestBody, &struct {
		Ready bool `json:"ready"`
	}{}, h.kitToken); err != nil {
		return ErrRemoteInputInvalid
	}
	return nil
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// BridgeDialer is implemented by target-backed bridge handles. Local loopback
// test handles may omit it and use Endpoint instead.
type BridgeDialer interface {
	Dial(context.Context) (net.Conn, error)
}

var _ BridgeStarter = (*HTTPBridgeStarter)(nil)
var _ BridgeHandle = (*httpBridgeHandle)(nil)
var _ BridgeDialer = (*httpBridgeHandle)(nil)

// WithKitLease must be called at composition time before starting input.
func (s *HTTPBridgeStarter) WithKitLease(lease *targetclient.KitLease) {
	s.mu.Lock()
	s.kitLease = lease
	s.mu.Unlock()
}

// WithKitLeaseSource resolves the current session target's lease at attach time.
func (s *HTTPBridgeStarter) WithKitLeaseSource(source func() *targetclient.KitLease) {
	s.mu.Lock()
	s.kitLeaseSource = source
	s.mu.Unlock()
}

// SetOrigin updates the fallback agent origin used when no kit lease is bound.
func (s *HTTPBridgeStarter) SetOrigin(baseURL *url.URL, token string) error {
	if baseURL == nil || baseURL.Scheme != "http" || baseURL.Host == "" || baseURL.User != nil || baseURL.Path != "" || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return ErrRemoteInputInvalid
	}
	if strings.TrimSpace(token) == "" {
		return ErrRemoteInputInvalid
	}
	copied := *baseURL
	s.mu.Lock()
	s.baseURL = copied
	s.token = token
	s.mu.Unlock()
	return nil
}
