package targetclient

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/fes-system/fes/sources/software/protocol"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdoptEndpointDiscardsOldGrantWithoutCleanup(t *testing.T) {
	mutations := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			mutations++
		}
		json.NewEncoder(w).Encode(KitOwnership{State: "free"})
	}))
	defer srv.Close()
	old, _ := url.Parse("http://127.0.0.1:1")
	next, _ := url.Parse(srv.URL)
	lease := NewKitLease(old, "secret", srv.Client(), "host", "test")
	lease.grant.Token = "stale"
	lease.grant.Status.Generation = "old"
	c := NewClient(old, "secret", srv.Client()).WithKitLease(lease)
	ownership, err := c.AdoptEndpoint(context.Background(), next, true)
	if err != nil || ownership.State != "free" {
		t.Fatalf("%+v %v", ownership, err)
	}
	if lease.CurrentToken() != "" || lease.Endpoint().String() != srv.URL {
		t.Fatal("stale lease or endpoint")
	}
	if err := lease.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mutations != 0 {
		t.Fatalf("discovery performed %d mutations", mutations)
	}
}

func TestSameBootEndpointAdoptionValidatesGrantAndMovesInputAndRenewal(t *testing.T) {
	for _, generation := range []string{"same", "different"} {
		t.Run(generation, func(t *testing.T) {
			var renews atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer secret" {
					t.Error("missing bearer")
				}
				switch r.URL.Path {
				case "/v1/kit/lease":
					json.NewEncoder(w).Encode(KitOwnership{State: "held", Generation: generation, Owner: "host"})
				case "/v1/kit/renew":
					renews.Add(1)
					if r.Header.Get(KitLeaseHeader) != "token" {
						t.Error("missing grant")
					}
					json.NewEncoder(w).Encode(kitLeaseGrant{Token: "token", Status: kitLeaseStatus{State: "held", Generation: "same", ExpiresInMS: 60000}})
				default:
					t.Errorf("unexpected mutation %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			old, _ := url.Parse("http://127.0.0.1:1")
			next, _ := url.Parse(srv.URL)
			lease := NewKitLease(old, "secret", srv.Client(), "host", "test")
			lease.grant = kitLeaseGrant{Token: "token", Status: kitLeaseStatus{State: "held", Generation: "same", ExpiresInMS: 60000}}
			lease.localExpiry = time.Now().Add(time.Minute)
			c := NewClient(old, "secret", srv.Client()).WithKitLease(lease)
			ownership, err := c.AdoptEndpoint(context.Background(), next, false)
			if err != nil {
				t.Fatal(err)
			}
			if ownership.Owned != (generation == "same") {
				t.Fatal("incorrect local ownership")
			}
			if lease.Endpoint().Host != next.Host {
				t.Fatal("lease endpoint stale")
			}
			lease.renew(context.Background())
			want := int32(0)
			if generation == "same" {
				want = 1
			}
			if renews.Load() != want {
				t.Fatal("renewal used stale ownership")
			}
		})
	}
}

func TestIdentityProbeDoesNotFollowRedirect(t *testing.T) {
	var redirected atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	base, _ := url.Parse(redirect.URL)
	if _, err := NewClient(base, "secret", redirect.Client()).Health(context.Background()); err == nil {
		t.Fatal("redirect accepted")
	}
	if redirected.Load() != 0 {
		t.Fatal("identity credentials followed redirect")
	}
}

func TestAdoptEndpointAcceptsMaintenanceWithoutOwnership(t *testing.T) {
	for _, state := range []string{"maintenance", "recovery-required"} {
		t.Run(state, func(t *testing.T) {
			var mutations atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					mutations.Add(1)
				}
				if r.URL.Path != "/v1/kit/lease" {
					t.Errorf("path %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(KitOwnership{State: state, Generation: "maint", Owner: "kit-maintainer", Purpose: "replace runtime"})
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			lease := NewKitLease(base, "secret", srv.Client(), "host", "test")
			lease.grant = kitLeaseGrant{Token: "stale", Status: kitLeaseStatus{State: "held", Generation: "old", ExpiresInMS: 60000}}
			lease.localExpiry = time.Now().Add(time.Minute)
			client := NewClient(base, "secret", srv.Client()).WithKitLease(lease)
			ownership, err := client.AdoptEndpoint(context.Background(), base, false)
			if err != nil {
				t.Fatal(err)
			}
			if ownership.Owned || ownership.State != state || lease.CurrentToken() != "" {
				t.Fatalf("ownership=%+v token=%q", ownership, lease.CurrentToken())
			}
			if mutations.Load() != 0 {
				t.Fatalf("mutations %d", mutations.Load())
			}
		})
	}
}

func TestRebootInvalidatesGrantBeforeOwnershipProbeFailure(t *testing.T) {
	var mutations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			mutations.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := NewKitLease(base, "secret", server.Client(), "host", "test")
	lease.grant = kitLeaseGrant{Token: "old", Status: kitLeaseStatus{State: "held", Generation: "old"}}
	lease.localExpiry = time.Now().Add(time.Minute)
	client := NewClient(base, "secret", server.Client()).WithKitLease(lease)
	if _, err := client.AdoptEndpoint(context.Background(), base, true); err == nil {
		t.Fatal("accepted failed ownership probe")
	}
	if client.HasKitGrant() {
		t.Fatal("retained rebooted grant")
	}
	lease.renew(context.Background())
	if err := lease.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mutations.Load() != 0 {
		t.Fatal("stale renewal or release")
	}
}

// Exercise the same client across expiry, a replacement owner, and explicit
// reacquisition. Observation must never dispatch cleanup or replay a mutation.
func TestExpiredClientReconcilesWithoutDisturbingReplacementOwner(t *testing.T) {
	var foreign atomic.Bool
	var claims, launches, stops atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/lease":
			ownership := KitOwnership{State: "free"}
			if foreign.Load() {
				ownership = KitOwnership{State: "held", Generation: "replacement", Owner: "other-host"}
			}
			json.NewEncoder(w).Encode(ownership)
		case "/v1/kit/claim":
			claims.Add(1)
			if foreign.Load() {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(protocol.ErrorEnvelope{Error: protocol.APIError{Code: protocol.CodeKitLeaseDenied, Message: "foreign lease"}})
				return
			}
			json.NewEncoder(w).Encode(kitLeaseGrant{Token: "fresh-token", Status: kitLeaseStatus{State: "held", Generation: "fresh", ExpiresInMS: 60000}})
		case "/v1/launch":
			launches.Add(1)
			if foreign.Load() || r.Header.Get(KitLeaseHeader) != "fresh-token" {
				t.Error("mutation without current ownership")
			}
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive})
		case "/v1/stop", "/v1/kit/release", "/v1/kit/renew":
			stops.Add(1)
			t.Errorf("unexpected cleanup or renewal %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := NewKitLease(base, "secret", srv.Client(), "host-A", "test")
	defer func() { lease.mu.Lock(); lease.invalidateLocked(); lease.mu.Unlock() }()
	client := NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	// Model the local deadline after an old grant was held by this same client.
	lease.grant = kitLeaseGrant{Token: "expired-token", Status: kitLeaseStatus{State: "held", Generation: "expired"}}
	lease.localExpiry = time.Now().Add(-time.Second)
	foreign.Store(true)
	_, err := client.Stop(context.Background())
	var api *protocol.APIError
	if !errors.Is(err, ErrKitLeaseLost) || !errors.As(err, &api) || api.Code != protocol.CodeKitLeaseDenied {
		t.Fatalf("expiry error=%v", err)
	}
	if claims.Load() != 0 || stops.Load() != 0 {
		t.Fatal("expired Stop sent a mutation")
	}
	ownership, err := client.AdoptEndpoint(context.Background(), base, false)
	if err != nil || ownership.Owned || ownership.Generation != "replacement" {
		t.Fatalf("ownership=%+v error=%v", ownership, err)
	}
	if claims.Load() != 0 || stops.Load() != 0 {
		t.Fatal("observation mutated replacement owner")
	}
	// Explicit launch may try one ordinary claim; it cannot take over B.
	err = client.doJSON(context.Background(), http.MethodPost, "/v1/launch", nil, &protocol.Status{})
	if !errors.As(err, &api) || api.Code != protocol.CodeKitLeaseDenied || launches.Load() != 0 || claims.Load() != 1 {
		t.Fatalf("foreign launch=%v claims=%d launches=%d", err, claims.Load(), launches.Load())
	}
	foreign.Store(false)
	if _, err = client.AdoptEndpoint(context.Background(), base, false); err != nil {
		t.Fatal(err)
	}
	if claims.Load() != 1 || launches.Load() != 0 {
		t.Fatal("reconciliation automatically claimed or launched")
	}
	err = client.doJSON(context.Background(), http.MethodPost, "/v1/launch", nil, &protocol.Status{})
	if err != nil || claims.Load() != 2 || launches.Load() != 1 || stops.Load() != 0 {
		t.Fatalf("fresh explicit launch=%v claims=%d launches=%d stops=%d", err, claims.Load(), launches.Load(), stops.Load())
	}
}
