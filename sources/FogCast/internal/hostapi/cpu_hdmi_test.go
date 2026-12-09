package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cpuHdmiHostService struct {
	displayHostService
	cpuCalls int
	lastReq  protocol.CpuHdmiRequest
	cpuErr   error
}

func (s *cpuHdmiHostService) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, b protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, error) {
	s.cpuCalls++
	s.target = fogcast.SessionTargetFromContext(ctx)
	s.lastReq = req
	if s.cpuErr != nil {
		return protocol.CpuHdmiStatus{}, s.cpuErr
	}
	if !b.MatchesCpuHdmi(s.status) {
		return protocol.CpuHdmiStatus{}, protocol.CpuHdmiIdentityError()
	}
	state := "running"
	if req.Action == "stop" {
		state = "stopped"
	}
	return protocol.CpuHdmiStatus{State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes}, nil
}

func TestHostAPICpuHdmiRouteEnforcesBindingAndSessionID(t *testing.T) {
	id := strings.Repeat("a", 64)
	s := &cpuHdmiHostService{displayHostService: displayHostService{
		fakeService: fakeService{status: protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
			PackageID: id, Generation: 9, ProgrammingProfile: "de25-linux-computer-v1",
			ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1, Minor: 1},
			ActiveInterfaces: []protocol.RuntimeInterface{
				{ID: "fes.video.session-display", Major: 1, Minor: 0},
				{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			},
		}}},
		settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
			{Name: "kit-a", TargetID: launcherID, Enabled: true},
			{Name: "kit-b", TargetID: launcherIDB, Enabled: true},
		}},
	}}
	api := hostapi.New(s)
	sessions := map[string]string{}
	for _, target := range []string{"kit-a", "kit-b"} {
		var observed struct {
			ID string `json:"id"`
		}
		resp := serve(t, api, http.MethodGet, "/api/v1/session?target="+target)
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &observed) != nil || observed.ID == "" {
			t.Fatalf("observe %s: %s", target, resp.Body)
		}
		sessions[target] = observed.ID
	}

	bA := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 9, Target: "kit-a", TargetID: launcherID}
	post := func(sessionID string, b protocol.DevelopmentMediaBinding, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/session/cpu-hdmi", strings.NewReader(body))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		if sessionID != "" {
			req.Header.Set(protocol.HostSessionIDHeader, sessionID)
		}
		b.SetHeaders(req.Header)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w.Code
	}
	if code := post(sessions["kit-b"], bA, `{"action":"status"}`); code != http.StatusConflict || s.cpuCalls != 0 {
		t.Fatalf("cross-target session ID got status=%d calls=%d", code, s.cpuCalls)
	}
	if code := post(sessions["kit-a"], bA, `{"action":"stop","mode":"beam"}`); code != http.StatusBadRequest || s.cpuCalls != 0 {
		t.Fatalf("stop with start option got status=%d calls=%d", code, s.cpuCalls)
	}
	malformedReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/cpu-hdmi", strings.NewReader(`{"action":`))
	malformedReq.Host = "127.0.0.1"
	malformedReq.Header.Set("Content-Type", "application/json")
	malformedReq.Header.Set(protocol.HostSessionIDHeader, sessions["kit-a"])
	bA.SetHeaders(malformedReq.Header)
	malformedRec := httptest.NewRecorder()
	api.ServeHTTP(malformedRec, malformedReq)
	var envelope protocol.ErrorEnvelope
	if malformedRec.Code != http.StatusBadRequest || json.Unmarshal(malformedRec.Body.Bytes(), &envelope) != nil || envelope.Error.Code == "" || s.cpuCalls != 0 {
		t.Fatalf("malformed json got status=%d body=%s err=%s", malformedRec.Code, malformedRec.Body.String(), envelope.Error.Code)
	}
	if code := post(sessions["kit-a"], bA, `{"action":"start","mode":"beam","scale":"bilinear","crt":"crt_full","stripes":8}`); code != http.StatusOK || s.cpuCalls != 1 || s.target != "kit-a" {
		t.Fatalf("valid start got status=%d calls=%d target=%q", code, s.cpuCalls, s.target)
	}
}
