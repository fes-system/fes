package targetclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestCpuHdmiClientRequiresLeaseAndValidStatus(t *testing.T) {
	claims, calls := 0, 0
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("c", 64), Generation: 11}
	replyState := "running"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/claim":
			claims++
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "grant", Status: kitlease.Status{State: "held", Generation: "lease-generation", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		case "/v1/session/cpu-hdmi":
			calls++
			gotBinding, valid := protocol.DevelopmentMediaHeaders(r.Header)
			var req protocol.CpuHdmiRequest
			if !valid || gotBinding != b || r.Header.Get(targetclient.KitLeaseHeader) != "grant" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Valid() {
				t.Errorf("unexpected cpu-hdmi request binding=%+v valid=%v", gotBinding, valid)
			}
			_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{State: replyState, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)

	req := protocol.CpuHdmiRequest{Action: "start", Mode: "beam", Scale: "bilinear", CRT: "crt_full", Stripes: 8}
	if _, err := client.CpuHdmi(context.Background(), req, b); !errors.Is(err, targetclient.ErrKitLeaseLost) || claims != 0 || calls != 0 {
		t.Fatalf("unowned call err=%v claims=%d calls=%d", err, claims, calls)
	}
	probe, _ := http.NewRequest(http.MethodPost, server.URL+"/v1/development/core", nil)
	if err := lease.Authorize(probe, true); err != nil {
		t.Fatal(err)
	}
	got, err := client.CpuHdmi(context.Background(), req, b)
	if err != nil || got.State != "running" || got.CRT != "crt_full" || calls != 1 {
		t.Fatalf("cpu-hdmi err=%v got=%+v calls=%d", err, got, calls)
	}
	replyState = "bogus"
	if _, err := client.CpuHdmi(context.Background(), req, b); err == nil || claims != 1 {
		t.Fatalf("invalid state response should fail, got %v", err)
	}
}
