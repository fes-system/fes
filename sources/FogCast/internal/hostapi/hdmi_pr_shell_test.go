package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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

func (s *hdmiPrShellHostService) ListHdmiPrShells(_ context.Context, target string) (protocol.KitHdmiPrShellInventory, error) {
	s.calls++
	s.lastTarget = target
	if s.err != nil {
		return protocol.KitHdmiPrShellInventory{}, s.err
	}
	return protocol.KitHdmiPrShellInventory{Bundles: []protocol.HdmiPrShellBundleInfo{{PackageID: strings.Repeat("b", 64), Signed: true}}}, nil
}

func (s *hdmiPrShellHostService) InstallHdmiPrShell(_ context.Context, target string, _ int64, r io.Reader) (protocol.KitHdmiPrShellInstall, error) {
	s.calls++
	s.lastTarget = target
	if r != nil {
		_, _ = io.Copy(io.Discard, r)
	}
	if s.err != nil {
		return protocol.KitHdmiPrShellInstall{}, s.err
	}
	return protocol.KitHdmiPrShellInstall{Bundle: protocol.HdmiPrShellBundleInfo{PackageID: strings.Repeat("b", 64), Signed: true}, Created: true}, nil
}

func (s *hdmiPrShellHostService) SelectHdmiPrShell(_ context.Context, target, packageID string) (protocol.HdmiPrShellBundleInfo, error) {
	s.calls++
	s.lastTarget = target
	if s.err != nil {
		return protocol.HdmiPrShellBundleInfo{}, s.err
	}
	return protocol.HdmiPrShellBundleInfo{PackageID: packageID, Signed: true}, nil
}

func (s *hdmiPrShellHostService) DeleteHdmiPrShell(_ context.Context, target, _ string) error {
	s.calls++
	s.lastTarget = target
	return s.err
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
	sha := strings.Repeat("a", 64)
	diskReq := `{"target":"kit-a","action":"switch","persona":"pc286","game_id":"dos","ata_disk":{"sha256":"` + sha + `","size":1048576,"geometry":{"cylinders":2,"heads":16,"sectors_per_track":63}}}`
	if w := post(diskReq); w.Code != http.StatusOK || s.lastReq.GameID != "dos" || s.lastReq.ATADisk == nil || s.lastReq.ATADisk.SHA256 != sha {
		t.Fatalf("pc286 disk switch code=%d req=%+v body=%s", w.Code, s.lastReq, w.Body.String())
	}

	pkgID := strings.Repeat("b", 64)
	if w := post(`{"target":"kit-a","action":"start","package_id":"` + pkgID + `"}`); w.Code != http.StatusOK || s.lastReq.PackageID != pkgID {
		t.Fatalf("start by package_id code=%d req=%+v body=%s", w.Code, s.lastReq, w.Body.String())
	}
	if w := serve(t, api, http.MethodGet, "/api/v1/session/hdmi-pr-shells?target=kit-a"); w.Code != http.StatusOK {
		t.Fatalf("list code=%d body=%s", w.Code, w.Body.String())
	}
	installReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/hdmi-pr-shells?target=kit-a", bytes.NewReader([]byte("fhshell")))
	installReq.Host = "127.0.0.1"
	installReq.Header.Set("Content-Type", "application/octet-stream")
	installReq.ContentLength = 7
	wInst := httptest.NewRecorder()
	api.ServeHTTP(wInst, installReq)
	if wInst.Code != http.StatusCreated {
		t.Fatalf("install code=%d body=%s", wInst.Code, wInst.Body.String())
	}
	selReq := httptest.NewRequest(http.MethodPut, "/api/v1/session/hdmi-pr-shells/selection", strings.NewReader(`{"target":"kit-a","package_id":"`+pkgID+`"}`))
	selReq.Host = "127.0.0.1"
	selReq.Header.Set("Content-Type", "application/json")
	wSel := httptest.NewRecorder()
	api.ServeHTTP(wSel, selReq)
	if wSel.Code != http.StatusOK {
		t.Fatalf("select code=%d body=%s", wSel.Code, wSel.Body.String())
	}
	if w := serve(t, api, http.MethodDelete, "/api/v1/session/hdmi-pr-shells/"+pkgID+"?target=kit-a"); w.Code != http.StatusNoContent {
		t.Fatalf("delete code=%d body=%s", w.Code, w.Body.String())
	}
	s.err = &protocol.APIError{Code: protocol.CodeHdmiPrShellSelected, Message: "selected"}
	if w := serve(t, api, http.MethodDelete, "/api/v1/session/hdmi-pr-shells/"+pkgID+"?target=kit-a"); w.Code != http.StatusConflict {
		t.Fatalf("conflict code=%d body=%s", w.Code, w.Body.String())
	}
}
