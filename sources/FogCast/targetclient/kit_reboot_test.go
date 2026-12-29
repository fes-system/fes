package targetclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestClientRebootKitAcquiresIdleLease(t *testing.T) {
	t.Parallel()
	var claims, reboots, shutdowns atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatalf("unexpected auth header %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/kit/claim":
			claims.Add(1)
			_ = json.NewEncoder(w).Encode(kitlease.Grant{
				Token: "lease-token-1",
				Status: kitlease.Status{
					State:       "held",
					Owner:       "tests",
					Purpose:     "reboot",
					ExpiresInMS: int64((30 * time.Second).Milliseconds()),
					Generation:  "1",
				},
			})
		case "/v1/kit/reboot":
			if r.Header.Get(targetclient.KitLeaseHeader) != "lease-token-1" {
				t.Fatalf("lease header = %q", r.Header.Get(targetclient.KitLeaseHeader))
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) != 0 {
				t.Fatalf("reboot body = %q err=%v", body, err)
			}
			reboots.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, "{\"rebooting\":true}\n")
		case "/v1/kit/shutdown":
			if r.Header.Get(targetclient.KitLeaseHeader) != "lease-token-1" {
				t.Fatalf("shutdown lease header = %q", r.Header.Get(targetclient.KitLeaseHeader))
			}
			shutdowns.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, "{\"shutting_down\":true}\n")
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	baseURL, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(baseURL, "test-token", server.Client(), "tests", "reboot")
	defer lease.Close(context.Background())

	client := targetclient.NewClient(baseURL, "test-token", server.Client()).WithKitLease(lease)
	if err := client.RebootKit(context.Background()); err != nil {
		t.Fatalf("RebootKit err = %v", err)
	}
	if err := client.ShutDownKit(context.Background()); err != nil {
		t.Fatalf("ShutDownKit err = %v", err)
	}
	if claims.Load() != 1 || reboots.Load() != 1 || shutdowns.Load() != 1 {
		t.Fatalf("claims=%d reboots=%d shutdowns=%d, want 1/1/1", claims.Load(), reboots.Load(), shutdowns.Load())
	}
}

func TestClientRebootKitRefusesForeignLease(t *testing.T) {
	t.Parallel()
	var reboots atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/claim":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(protocol.ErrorEnvelope{
				Error: protocol.APIError{Code: "KIT_LEASE_BUSY", Message: "busy"},
			})
		case "/v1/kit/reboot":
			reboots.Add(1)
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()

	baseURL, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(baseURL, "test-token", server.Client(), "tests", "reboot")
	defer lease.Close(context.Background())

	client := targetclient.NewClient(baseURL, "test-token", server.Client()).WithKitLease(lease)
	err := client.RebootKit(context.Background())
	if err == nil {
		t.Fatal("expected foreign-lease claim failure")
	}
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "KIT_LEASE_BUSY" {
		t.Fatalf("err = %v, want KIT_LEASE_BUSY", err)
	}
	if reboots.Load() != 0 {
		t.Fatalf("reboots = %d, want 0", reboots.Load())
	}
}
