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

func cpuHdmiSessionFixture() SessionResult {
	return SessionResult{
		ID: "host-session", State: "active", GameID: "fpga-pc386", Target: "kit-a", TargetID: "target-a",
		CorePackage: &SessionCorePackage{
			PackageID:  strings.Repeat("b", 64),
			Generation: 15,
			ABI:        SessionCoreABI{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []SessionCoreInterface{
				{ID: "fes.video.session-display", Major: 1, Minor: 0},
				{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			},
		},
	}
}

func TestHostClientCpuHdmiCapabilityAndDispatch(t *testing.T) {
	prior := cpuHdmiSessionFixture()
	if !CpuHdmiCapable(prior.CorePackage) {
		t.Fatal("DE25 capture-capable session rejected")
	}
	missing := cpuHdmiSessionFixture()
	missing.CorePackage.ActiveInterfaces = missing.CorePackage.ActiveInterfaces[:2]
	if CpuHdmiCapable(missing.CorePackage) {
		t.Fatal("missing de25-scanout 1.3 admitted")
	}

	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/session/cpu-hdmi" ||
			!valid || binding.PackageID != prior.CorePackage.PackageID ||
			binding.Generation != prior.CorePackage.Generation || binding.Target != prior.Target ||
			r.Header.Get(protocol.HostSessionIDHeader) != prior.ID {
			t.Errorf("unexpected binding/header: %+v valid=%v", binding, valid)
		}
		var req protocol.CpuHdmiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Action != "start" || req.CRT != "crt_full" {
			t.Errorf("bad body: %+v err=%v", req, err)
		}
		_ = json.NewEncoder(w).Encode(protocol.CpuHdmiStatus{State: "running", Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes})
	}))
	defer server.Close()
	client := NewClient(server.URL, server.Client())
	got, err := client.CpuHdmi(context.Background(), prior, protocol.CpuHdmiRequest{
		Action: "start", Mode: "beam", Scale: "bilinear", CRT: "crt_full", Stripes: 8,
	})
	if err != nil || got.State != "running" || got.CRT != "crt_full" || calls != 1 {
		t.Fatalf("got=%+v err=%v calls=%d", got, err, calls)
	}
}
