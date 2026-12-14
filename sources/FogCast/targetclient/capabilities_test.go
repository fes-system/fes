package targetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestCapabilitiesClientDecodesAndValidates(t *testing.T) {
	want := protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1"},
		ABIs: []protocol.RuntimeABI{{
			ID:         "fes.application",
			Major:      1,
			Minor:      0,
			Interfaces: []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
		}},
	}
	reply := want
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/capabilities" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer server.Close()

	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(serverURL, "test-token", server.Client())
	got, err := client.Capabilities(context.Background())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Capabilities = %+v, err=%v", got, err)
	}

	reply = protocol.TargetCapabilities{}
	if _, err := client.Capabilities(context.Background()); err == nil {
		t.Fatal("expected incomplete capabilities response to fail")
	}
}
