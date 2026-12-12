package hostclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
