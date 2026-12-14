package targetclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

func TestHdmiPrShellStoreClientMethods(t *testing.T) {
	pkgID := strings.Repeat("a", 64)
	archive := []byte("fhshell-archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/hdmi-pr-shells":
			_ = json.NewEncoder(w).Encode(protocol.KitHdmiPrShellInventory{
				Bundles:           []protocol.HdmiPrShellBundleInfo{{PackageID: pkgID, Signed: true}},
				SelectedPackageID: pkgID,
				RequireSignature:  true,
				TrustedKeyIDs:     []string{"0123456789abcdef"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/hdmi-pr-shells":
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(body, archive) {
				t.Fatalf("unexpected upload headers/body")
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(protocol.KitHdmiPrShellInstall{Bundle: protocol.HdmiPrShellBundleInfo{PackageID: pkgID, Signed: true}, Created: true})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/hdmi-pr-shells/selection":
			var req protocol.KitHdmiPrShellSelectionRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.PackageID != pkgID {
				t.Fatalf("unexpected select payload: %+v", req)
			}
			_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellBundleInfo{PackageID: pkgID, Signed: true})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/hdmi-pr-shells/"+pkgID:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	client := targetclient.NewClient(base, "bearer", server.Client())

	inv, err := client.ListHdmiPrShells(context.Background())
	if err != nil || len(inv.Bundles) != 1 || inv.SelectedPackageID != pkgID {
		t.Fatalf("List = (%+v, %v)", inv, err)
	}
	inst, err := client.InstallHdmiPrShell(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !inst.Created || inst.Bundle.PackageID != pkgID {
		t.Fatalf("Install = (%+v, %v)", inst, err)
	}
	sel, err := client.SelectHdmiPrShell(context.Background(), pkgID)
	if err != nil || sel.PackageID != pkgID || !sel.Signed {
		t.Fatalf("Select = (%+v, %v)", sel, err)
	}
	if err := client.DeleteHdmiPrShell(context.Background(), pkgID); err != nil {
		t.Fatalf("Delete = %v", err)
	}
}
