// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/sources/software/protocol"
)

type stubRemoteInputController struct {
	mu           sync.Mutex
	attachSpec   agentapi.RemoteInputSpec
	grantBinding agentapi.LocalKeyboardBinding
	grantSession uint64
	detachedSess uint64
	session      uint64
	binding      *agentapi.LocalKeyboardBinding
	attachErr    error
	grantErr     error
	detachErr    error
	validateErr  error
	streamErr    error
	streamCh     chan struct{}
	received     []string
}

func (s *stubRemoteInputController) Attach(_ context.Context, spec agentapi.RemoteInputSpec) (*agentapi.LocalKeyboardBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attachSpec = spec
	if s.attachErr != nil {
		return nil, s.attachErr
	}
	s.session = spec.Session
	return s.binding, nil
}

func (s *stubRemoteInputController) GrantLocalKeyboard(_ context.Context, session uint64, binding agentapi.LocalKeyboardBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grantSession = session
	s.grantBinding = binding
	return s.grantErr
}

func (s *stubRemoteInputController) Detach(_ context.Context, session uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detachedSess = session
	if s.detachErr != nil {
		return s.detachErr
	}
	if s.session == session {
		s.session = 0
	}
	return nil
}

func (s *stubRemoteInputController) ValidateStream(session uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.validateErr != nil {
		return s.validateErr
	}
	if s.session == 0 || s.session != session {
		return errors.New("not attached")
	}
	return nil
}

func (s *stubRemoteInputController) ServeStream(ctx context.Context, session uint64, conn net.Conn, buffered *bufio.Reader) error {
	if s.streamErr != nil {
		return s.streamErr
	}
	if buffered == nil {
		buffered = bufio.NewReader(conn)
	}
	line, err := buffered.ReadString('\n')
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.received = append(s.received, strings.TrimSpace(line))
	ch := s.streamCh
	s.mu.Unlock()
	if _, err := io.WriteString(conn, `{"ok":true}`+"\n"); err != nil {
		return err
	}
	if ch != nil {
		close(ch)
	}
	// Echo one MSTR frame if sent.
	f, err := protocol.DecodeInputFrame(buffered, 4096)
	if err != nil {
		return err
	}
	if f.Header.Type == protocol.InputTypePing && f.Header.Session == session {
		f.Header.Type = protocol.InputTypePong
		f.ServerMonoNS = 1234
		wire, _ := protocol.EncodeInputFrame(f)
		_, _ = conn.Write(wire)
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestRemoteInputHTTPLiveLinkConnectHijack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	linkSrv, linkCli, macSrv, _, cleanup := setupTestLinkPair(t)
	defer cleanup()

	const (
		token       = "remote-input-token"
		pkgID       = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		agentInstID = "0123456789abcdef0123456789abcdef"
	)
	baseCtrl := agentapi.NewStateController(agentapi.StateControllerConfig{Board: "test"})
	ctrl := &stubRemoteInputController{
		binding: &agentapi.LocalKeyboardBinding{
			RuntimeInstance: agentInstID,
			PackageID:       pkgID,
			Generation:      9,
		},
		streamCh: make(chan struct{}),
	}

	svc, err := agentapi.NewService(agentapi.ServiceConfig{
		Endpoint:    agentapi.NewLinkEndpoint(linkSrv, macSrv),
		Port:        19099,
		Token:       token,
		Controller:  baseCtrl,
		RemoteInput: ctrl,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = svc.Stop(stopCtx)
	}()

	httpClient, err := network.NewHTTPClient(linkCli, network.TransportConfig{
		DialTimeout:           3 * time.Second,
		ResponseHeaderTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	defer httpClient.CloseIdleConnections()

	doJSON := func(method, path, body string, auth bool) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://192.0.2.10:19099"+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("Do %s %s: %v", method, path, err)
		}
		return resp
	}

	// Unauthenticated attach fails with 401.
	resp := doJSON(http.MethodPost, "/v1/input/attach", `{}`, false)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth attach = %d, want 401", resp.StatusCode)
	}

	// Bad attach lease fails with 400.
	resp = doJSON(http.MethodPost, "/v1/input/attach", `{"session":1,"token":"short","core":"fes.pong"}`, true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad attach token = %d, want 400", resp.StatusCode)
	}

	// Wrong HTTP method on /v1/input/stream returns 405 Method Not Allowed with Allow: CONNECT.
	resp = doJSON(http.MethodGet, "/v1/input/stream", "", true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodConnect {
		t.Fatalf("GET /v1/input/stream = (%d, Allow=%q), want 405 CONNECT", resp.StatusCode, resp.Header.Get("Allow"))
	}

	// Valid POST /v1/input/attach returns ready + local_keyboard offer.
	leaseTokenHex := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))
	attachBody, _ := json.Marshal(map[string]any{
		"session": 42,
		"token":   leaseTokenHex,
		"core":    "fes.spectrum",
	})
	resp = doJSON(http.MethodPost, "/v1/input/attach", string(attachBody), true)
	var attachRes struct {
		Ready         bool                           `json:"ready"`
		LocalKeyboard *agentapi.LocalKeyboardBinding `json:"local_keyboard"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&attachRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !attachRes.Ready || attachRes.LocalKeyboard == nil || attachRes.LocalKeyboard.Generation != 9 {
		t.Fatalf("attach response = (%d, %+v)", resp.StatusCode, attachRes)
	}

	// Valid POST /v1/input/local-keyboard forwards binding to controller.
	lkBody, _ := json.Marshal(map[string]any{
		"session":          42,
		"runtime_instance": agentInstID,
		"package_id":       pkgID,
		"core_generation":  9,
	})
	resp = doJSON(http.MethodPost, "/v1/input/local-keyboard", string(lkBody), true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || ctrl.grantSession != 42 || ctrl.grantBinding.Generation != 9 {
		t.Fatalf("local-keyboard response = (%d, session=%d, binding=%+v)", resp.StatusCode, ctrl.grantSession, ctrl.grantBinding)
	}

	// Live lneto TCP CONNECT /v1/input/stream hijack with pipelined handshake line right after CONNECT headers.
	rawConn, err := linkCli.DialTCP(ctx, netip.MustParseAddrPort("192.0.2.10:19099"))
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	defer func() { _ = rawConn.Close() }()
	_ = rawConn.SetDeadline(time.Now().Add(5 * time.Second))

	helloLine := `{"version":1,"session":42,"core":"fes.spectrum","proof":"` + leaseTokenHex + `"}` + "\n"
	connectReq := "CONNECT /v1/input/stream HTTP/1.1\r\n" +
		"Host: 192.0.2.10:19099\r\n" +
		"Authorization: Bearer " + token + "\r\n" +
		"X-FogCast-Input-Session: 42\r\n\r\n" +
		helloLine
	if _, err := io.WriteString(rawConn, connectReq); err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}

	br := bufio.NewReader(rawConn)
	connectResp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("ReadResponse CONNECT: %v", err)
	}
	if connectResp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", connectResp.StatusCode)
	}
	welcome, err := br.ReadString('\n')
	if err != nil || strings.TrimSpace(welcome) != `{"ok":true}` {
		t.Fatalf("stream welcome = (%q, %v), want {\"ok\":true}", welcome, err)
	}

	// Send an MSTR Ping over the hijacked stream and read Pong.
	pingWire, err := protocol.EncodeInputFrame(protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Session: 42},
		Seq:          1,
		ClientMonoNS: 777,
	})
	if err != nil {
		t.Fatalf("EncodeInputFrame: %v", err)
	}
	if _, err := rawConn.Write(pingWire); err != nil {
		t.Fatalf("write Ping: %v", err)
	}
	pong, err := protocol.DecodeInputFrame(br, 4096)
	if err != nil || pong.Header.Type != protocol.InputTypePong || pong.ServerMonoNS != 1234 {
		t.Fatalf("DecodeInputFrame pong = (%+v, %v)", pong, err)
	}

	// Detach cleanly via HTTP.
	resp = doJSON(http.MethodPost, "/v1/input/detach", `{"session":42,"reason":"done"}`, true)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || ctrl.detachedSess != 42 {
		t.Fatalf("detach = (%d, session=%d)", resp.StatusCode, ctrl.detachedSess)
	}
	_ = httptest.NewRecorder()
}
