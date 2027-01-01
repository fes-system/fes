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

func TestCoreOptionsClientRequiresLeaseAndValidSettings(t *testing.T) {
	claims, calls := 0, 0
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("c", 64), Generation: 11}
	reply := protocol.CoreOptions{Options: []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: 1}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/kit/claim":
			claims++
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "grant", Status: kitlease.Status{State: "held", Generation: "lease-generation", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		case "/v1/session/core-options":
			calls++
			gotBinding, valid := protocol.DevelopmentMediaHeaders(r.Header)
			var req protocol.CoreOptionsRequest
			if !valid || gotBinding != b || r.Header.Get(targetclient.KitLeaseHeader) != "grant" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Valid() {
				t.Errorf("unexpected core-options request binding=%+v valid=%v", gotBinding, valid)
			}
			_ = json.NewEncoder(w).Encode(reply)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)

	req := protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: 70, Value: 1}}
	if _, err := client.CoreOptions(context.Background(), req, b); !errors.Is(err, targetclient.ErrKitLeaseLost) || claims != 0 || calls != 0 {
		t.Fatalf("unowned call err=%v claims=%d calls=%d", err, claims, calls)
	}
	probe, _ := http.NewRequest(http.MethodPost, server.URL+"/v1/development/core", nil)
	if err := lease.Authorize(probe, true); err != nil {
		t.Fatal(err)
	}
	got, err := client.CoreOptions(context.Background(), req, b)
	if err != nil || len(got.Options) != 1 || calls != 1 {
		t.Fatalf("core-options err=%v got=%+v calls=%d", err, got, calls)
	}
	reply.Options[0].Values = nil
	if _, err := client.CoreOptions(context.Background(), req, b); err == nil || claims != 1 {
		t.Fatalf("invalid settings should fail, got %v", err)
	}
}

func TestSavedCoreOptionsGiveTheKitBack(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/kit/claim":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "grant", Status: kitlease.Status{State: "held", Generation: "lease-generation", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
		case "/v1/kit/release":
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		default:
			if change := r.URL.Path == "/v1/library/core/options"; change != (r.Header.Get(targetclient.KitLeaseHeader) == "grant") {
				t.Errorf("%s lease %q", r.URL.Path, r.Header.Get(targetclient.KitLeaseHeader))
			}
			_ = json.NewEncoder(w).Encode(protocol.CoreOptions{Options: []protocol.CoreOption{}})
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)
	for _, set := range []*protocol.CoreOptionChange{nil, {ID: 70, Value: 1}} {
		if _, err := client.SavedCoreOptions(context.Background(), protocol.SavedCoreOptionsRequest{CoreID: "mister.pce", Set: set}); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(paths, " "); got != "/v1/library/core/options/inspect /v1/kit/claim /v1/library/core/options /v1/kit/release" {
		t.Fatalf("calls: %s", got)
	}
}
