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

type hdmiPrShellHostService struct {
	displayHostService
	calls      int
	lastTarget string
	lastReq    protocol.HdmiPrShellRequest
	err        error
}

func (s *hdmiPrShellHostService) TargetConfigForName(name string) fogcast.TargetConfig {
	for _, target := range s.settings.Targets {
		if target.Name == name {
			return target
		}
	}
	return fogcast.TargetConfig{}
}

func (s *hdmiPrShellHostService) HdmiPrShell(_ context.Context, target string, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, error) {
	s.calls++
	s.lastTarget = target
	s.lastReq = req
	if s.err != nil {
		return protocol.HdmiPrShellStatus{}, s.err
	}
	out := protocol.HdmiPrShellStatus{Supported: true}
	switch req.Action {
	case "start":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	case "switch":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = req.Persona
		out.WindowOpen = req.RequiresHpsWindow
		out.CoreRunning = true
	case "stop_to_idle":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	}
	return out, nil
}

func TestHostAPIHdmiPrShellRoutesAndValidation(t *testing.T) {
	s := &hdmiPrShellHostService{
		displayHostService: displayHostService{
			fakeService: fakeService{status: protocol.Status{State: protocol.StateIdle}},
			settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
				{Name: "kit-a", TargetID: launcherID, Enabled: true},
			}},
		},
	}
	api := hostapi.New(s)

	getResp := serve(t, api, http.MethodGet, "/api/v1/session/hdmi-pr-shell?target=kit-a")
	var status protocol.HdmiPrShellStatus
	if getResp.Code != http.StatusOK || json.Unmarshal(getResp.Body.Bytes(), &status) != nil || !status.Supported || s.calls != 1 || s.lastTarget != "kit-a" {
		t.Fatalf("GET code=%d status=%+v err=%s", getResp.Code, status, getResp.Body.String())
	}

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/session/hdmi-pr-shell", strings.NewReader(body))
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w
	}

	if w := post(`{"action":"status"}`); w.Code != http.StatusBadRequest || s.calls != 1 {
		t.Fatalf("POST status should fail bad request: code=%d calls=%d", w.Code, s.calls)
	}
	if w := post(`{"action":"start","bundle_path":"relative"}`); w.Code != http.StatusBadRequest || s.calls != 1 {
		t.Fatalf("invalid bundle_path code=%d calls=%d", w.Code, s.calls)
	}
	if w := post(`{"target":"unknown","action":"start","bundle_path":"/tmp/pr-shell"}`); w.Code != http.StatusNotFound || s.calls != 1 {
		t.Fatalf("unknown target code=%d calls=%d", w.Code, s.calls)
	}
	if w := post(`{"target":"kit-a","action":"switch","persona":"486sx","requires_hps_window":true}`); w.Code != http.StatusOK || s.calls != 2 || s.lastReq.Persona != "486sx" || !s.lastReq.RequiresHpsWindow {
		t.Fatalf("valid switch code=%d body=%s", w.Code, w.Body.String())
	}
}
