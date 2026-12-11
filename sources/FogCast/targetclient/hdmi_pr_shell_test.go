package targetclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestHdmiPrShellClientLeaseAndMethods(t *testing.T) {
	claims, getCalls, postCalls := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/claim":
			claims++
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "grant", Status: kitlease.Status{State: "held", Generation: "lease-gen", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		case "/v1/session/hdmi-pr-shell":
			if r.Method == http.MethodGet {
				getCalls++
				_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellStatus{Supported: true})
				return
			}
			postCalls++
			var req protocol.HdmiPrShellRequest
			if r.Header.Get(targetclient.KitLeaseHeader) != "grant" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Valid() {
				t.Errorf("unexpected POST hdmi-pr-shell headers/body")
			}
			_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellStatus{Supported: true, Active: req.Action != "shutdown", ScanoutActive: req.Action != "shutdown", ActivePersona: "idle"})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)

	// Read-only status works without claiming a lease.
	got, err := client.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"})
	if err != nil || !got.Supported || claims != 0 || getCalls != 1 {
		t.Fatalf("status = (%+v, %v) claims=%d getCalls=%d", got, err, claims, getCalls)
	}
	// Non-start mutations refuse if lease is not held yet.
	if _, err := client.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); !errors.Is(err, targetclient.ErrKitLeaseLost) || claims != 0 {
		t.Fatalf("unowned switch err=%v claims=%d", err, claims)
	}
	// Start acquires the kit lease.
	got, err = client.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if err != nil || !got.Active || claims != 1 || postCalls != 1 {
		t.Fatalf("start = (%+v, %v) claims=%d postCalls=%d", got, err, claims, postCalls)
	}
}
