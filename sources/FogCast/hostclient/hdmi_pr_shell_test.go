package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestHostClientHdmiPrShellGetAndPost(t *testing.T) {
	var getCalls, postCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/hdmi-pr-shell" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if r.Method == http.MethodGet {
			getCalls++
			if got := r.URL.Query().Get("target"); got != "kit-cbl" {
				t.Fatalf("target=%q want kit-cbl", got)
			}
			_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellStatus{Supported: true})
			return
		}
		postCalls++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["target"] != "kit-cbl" || body["action"] != "switch" || body["persona"] != "486sx" || body["requires_hps_window"] != true {
			t.Fatalf("unexpected post body: %#v", body)
		}
		_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellStatus{
			Supported: true, Active: true, ScanoutActive: true, WindowOpen: true, CoreRunning: true, ActivePersona: "486sx",
		})
	}))
	defer server.Close()

	client := NewClient(server.URL, server.Client())
	st, err := client.HdmiPrShell(context.Background(), "kit-cbl", protocol.HdmiPrShellRequest{Action: "status"})
	if err != nil || !st.Supported || getCalls != 1 {
		t.Fatalf("GET = (%+v, %v) getCalls=%d", st, err, getCalls)
	}
	st, err = client.HdmiPrShell(context.Background(), "kit-cbl", protocol.HdmiPrShellRequest{
		Action: "switch", Persona: "486sx", RequiresHpsWindow: true,
	})
	if err != nil || !st.Active || !st.WindowOpen || st.ActivePersona != "486sx" || postCalls != 1 {
		t.Fatalf("POST = (%+v, %v) postCalls=%d", st, err, postCalls)
	}
}

func TestHostClientHdmiPrShellStoreMethods(t *testing.T) {
	pkgID := strings.Repeat("c", 64)
	archive := []byte("fhshell-archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session/hdmi-pr-shells":
			_ = json.NewEncoder(w).Encode(protocol.KitHdmiPrShellInventory{Bundles: []protocol.HdmiPrShellBundleInfo{{PackageID: pkgID}}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/hdmi-pr-shells":
			raw, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("target") != "kit-cbl" || !bytes.Equal(raw, archive) {
				t.Fatalf("unexpected upload target=%q len=%d", r.URL.Query().Get("target"), len(raw))
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(protocol.KitHdmiPrShellInstall{Bundle: protocol.HdmiPrShellBundleInfo{PackageID: pkgID}, Created: true})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/session/hdmi-pr-shells/selection":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["target"] != "kit-cbl" || body["package_id"] != pkgID {
				t.Fatalf("unexpected select body: %#v", body)
			}
			_ = json.NewEncoder(w).Encode(protocol.HdmiPrShellBundleInfo{PackageID: pkgID, Signed: true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/session/hdmi-pr-shells/"+pkgID:
			if r.URL.Query().Get("target") != "kit-cbl" {
				t.Fatalf("unexpected delete target=%q", r.URL.Query().Get("target"))
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, server.Client())
	if inv, err := client.ListHdmiPrShells(context.Background(), "kit-cbl"); err != nil || len(inv.Bundles) != 1 {
		t.Fatalf("ListHdmiPrShells = (%+v, %v)", inv, err)
	}
	if inst, err := client.InstallHdmiPrShell(context.Background(), "kit-cbl", archive); err != nil || !inst.Created || inst.Bundle.PackageID != pkgID {
		t.Fatalf("InstallHdmiPrShell = (%+v, %v)", inst, err)
	}
	if sel, err := client.SelectHdmiPrShell(context.Background(), "kit-cbl", pkgID); err != nil || !sel.Signed {
		t.Fatalf("SelectHdmiPrShell = (%+v, %v)", sel, err)
	}
	if err := client.DeleteHdmiPrShell(context.Background(), "kit-cbl", pkgID); err != nil {
		t.Fatalf("DeleteHdmiPrShell = %v", err)
	}
}
