package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type captureHTTPController struct {
	fakeController
	peer string
}

func (c *captureHTTPController) NativeCapture(ctx context.Context, r protocol.NativeCaptureRequest, peer string) (protocol.NativeCaptureResult, *protocol.APIError) {
	if !kitlease.Admitted(ctx) || kitlease.LeaseLifetime(ctx) == nil {
		panic("capture without lease admission")
	}
	c.peer = peer
	return protocol.NativeCaptureResult{CaptureID: r.CaptureID, CaptureState: "running"}, nil
}

func TestNativeCaptureRouteRequiresLeaseAndRealPrivatePeer(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	controller := &captureHTTPController{}
	handler := httpapi.New(controller, "secret", "test", nil, httpapi.WithKitLease(manager))
	id := strings.Repeat("c", 64)
	raw, _ := json.Marshal(protocol.NativeCaptureRequest{Action: "start", CaptureID: id, PackageID: strings.Repeat("6", 64), CoreGeneration: 4, Port: 4321, Ticket: strings.Repeat("b", 64)})
	valid := string(raw)
	for _, tc := range []struct {
		name, peer, token, bearer, body string
		code                            int
	}{
		{"valid", "192.168.1.60:9999", grant.Token, "secret", valid, 200},
		{"unauthenticated", "192.168.1.60:9999", grant.Token, "wrong", valid, 401},
		{"foreign lease", "192.168.1.60:9999", "unknown", "secret", valid, 403},
		{"public ipv4", "8.8.8.8:443", grant.Token, "secret", valid, 403},
		{"loopback", "127.0.0.1:443", grant.Token, "secret", valid, 403},
		{"extra destination", "10.0.0.2:222", grant.Token, "secret", strings.Replace(valid, "{", `{"address":"10.2.3.12",`, 1), 400},
		{"duplicate", "10.0.0.2:222", grant.Token, "secret", strings.Replace(valid, "{", `{"action":"abort",`, 1), 400},
		{"start fields on stop", "10.0.0.2:222", grant.Token, "secret", strings.Replace(valid, `"start"`, `"stop"`, 1), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/v1/session/recording", strings.NewReader(tc.body))
			request.RemoteAddr = tc.peer
			request.Header.Set("Authorization", "Bearer "+tc.bearer)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Forwarded-For", "10.200.0.9")
			request.Header.Set(httpapi.KitLeaseHeader, tc.token)
			w := httptest.NewRecorder()
			controller.peer = ""
			handler.ServeHTTP(w, request)
			if w.Code != tc.code || (tc.code == 200 && controller.peer != "192.168.1.60") || (tc.code != 200 && controller.peer != "") {
				t.Fatalf("status %d: %s (peer %q)", w.Code, w.Body, controller.peer)
			}
		})
	}
}
