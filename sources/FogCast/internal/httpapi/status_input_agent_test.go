package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/protocol"
)

type agentInstanceInput struct {
	id  string
	err error
}

func (x agentInstanceInput) LocalAgentInstance() (string, error)    { return x.id, x.err }
func (agentInstanceInput) Attach(context.Context, input.Spec) error { return nil }
func (agentInstanceInput) Detach(context.Context, uint64) error     { return nil }
func (agentInstanceInput) OpenStream(context.Context, uint64) (net.Conn, error) {
	return nil, errors.New("unused")
}
func (agentInstanceInput) Close() error { return nil }

// staleAgentDisplayController reports an input agent instance of its own,
// which a reply must never pass on.
type staleAgentDisplayController struct{ liveMediaHTTPController }

func (c *staleAgentDisplayController) SetSessionDisplay(context.Context, protocol.SessionDisplay, protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	return protocol.Status{State: protocol.StateActive, Development: true, InputAgentInstance: strings.Repeat("c", 32)}, nil
}

// Tenfoot applies mutation replies as session observations and treats a
// different input agent instance as a different play. Every status reply
// therefore names the same fresh, validated instance GET /v1/status does.
func TestStatusRepliesCarryTheFreshInputAgentInstance(t *testing.T) {
	binding := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}
	for _, route := range []struct {
		name, method, path, contentType, body string
	}{
		{"status", http.MethodGet, "/v1/status", "", ""},
		{"session display", http.MethodPost, "/v1/session/display", "application/json", `{"visible":true,"focus":"launcher"}`},
		{"live media", http.MethodPost, "/v1/development/live-media", "application/octet-stream", "raw"},
		{"clear media", http.MethodPost, "/v1/development/clear-media", "", ""},
	} {
		for _, tc := range []struct {
			name string
			in   agentInstanceInput
			want string
		}{
			{"valid", agentInstanceInput{id: strings.Repeat("a", 32)}, strings.Repeat("a", 32)},
			{"invalid", agentInstanceInput{id: "invalid"}, ""},
			{"unavailable", agentInstanceInput{id: strings.Repeat("b", 32), err: errors.New("unavailable")}, ""},
		} {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				handler := httpapi.New(&fakeController{}, "bearer", "test", nil,
					httpapi.WithDevelopment(&staleAgentDisplayController{}), httpapi.WithInput(tc.in))
				r := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				r.Header.Set("Authorization", "Bearer bearer")
				if route.contentType != "" {
					r.Header.Set("Content-Type", route.contentType)
				}
				binding.SetHeaders(r.Header)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				var status protocol.Status
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.InputAgentInstance != tc.want {
					t.Fatalf("status=%d body=%s want instance %q", w.Code, w.Body, tc.want)
				}
			})
		}
	}
}

// Without an input controller the agent has no input authority to name.
func TestStatusRepliesOmitInputAgentInstanceWithoutInput(t *testing.T) {
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(&staleAgentDisplayController{}))
	r := httptest.NewRequest(http.MethodPost, "/v1/session/display", strings.NewReader(`{"visible":true}`))
	r.Header.Set("Authorization", "Bearer bearer")
	r.Header.Set("Content-Type", "application/json")
	(protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}).SetHeaders(r.Header)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var status protocol.Status
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.InputAgentInstance != "" {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}

// Naming the input agent on replies must not hide the matched route from the
// request log.
func TestStatusInputAgentKeepsRequestLogRoute(t *testing.T) {
	var logs strings.Builder
	handler := httpapi.New(&fakeController{}, "bearer", "test", slog.New(slog.NewJSONHandler(&logs, nil)),
		httpapi.WithDevelopment(&staleAgentDisplayController{}), httpapi.WithInput(agentInstanceInput{id: strings.Repeat("a", 32)}))
	r := httptest.NewRequest(http.MethodPost, "/v1/session/display", strings.NewReader(`{"visible":true}`))
	r.Header.Set("Authorization", "Bearer bearer")
	r.Header.Set("Content-Type", "application/json")
	(protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}).SetHeaders(r.Header)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(logs.String(), `"route":"/v1/session/display"`) {
		t.Fatalf("status=%d logs=%s", w.Code, logs.String())
	}
}
