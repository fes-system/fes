package hostclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func coreOptionsSessionFixture() SessionResult {
	return SessionResult{
		ID: "host-session", State: "active", GameID: "game", Target: "kit-a", TargetID: "target-a",
		CorePackage: &SessionCorePackage{
			PackageID:  strings.Repeat("b", 64),
			Generation: 15,
			ABI:        SessionCoreABI{ID: "fes.mister-shell", Major: 1, Minor: 7},
		},
	}
}

func TestHostClientCoreOptionsCapabilityAndDispatch(t *testing.T) {
	prior := coreOptionsSessionFixture()
	if !CoreOptionsCapable(prior.CorePackage) {
		t.Fatal("MiSTer port rejected")
	}
	missing := coreOptionsSessionFixture()
	missing.CorePackage.ABI.ID = protocol.ComputerABIID
	if CoreOptionsCapable(missing.CorePackage) {
		t.Fatal("a core without a MiSTer menu admitted")
	}

	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/session/core-options" ||
			!valid || binding.PackageID != prior.CorePackage.PackageID ||
			binding.Generation != prior.CorePackage.Generation || binding.Target != prior.Target ||
			r.Header.Get(protocol.HostSessionIDHeader) != prior.ID {
			t.Errorf("unexpected binding/header: %+v valid=%v", binding, valid)
		}
		var req protocol.CoreOptionsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Set == nil || req.Set.ID != 70 {
			t.Errorf("bad body: %+v err=%v", req, err)
		}
		_ = json.NewEncoder(w).Encode(protocol.CoreOptions{Options: []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: 1}}})
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	got, err := client.CoreOptions(context.Background(), prior, protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: 70, Value: 1}})
	if err != nil || len(got.Options) != 1 || calls != 1 {
		t.Fatalf("got=%+v err=%v calls=%d", got, err, calls)
	}
}
