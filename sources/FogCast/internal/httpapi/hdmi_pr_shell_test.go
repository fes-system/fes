package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellHTTPController struct {
	fakeDevelopmentController
	calls    int
	last     protocol.HdmiPrShellRequest
	admitted bool
}

func (c *hdmiPrShellHTTPController) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	c.calls++
	c.admitted = kitlease.Admitted(ctx)
	c.last = req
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

func TestHdmiPrShellRouteRequiresLeaseForMutationsAndAllowsReadOnlyStatus(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &hdmiPrShellHTTPController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))

	statusReq := httptest.NewRequest(http.MethodGet, "/v1/session/hdmi-pr-shell", nil)
	statusReq.Header.Set("Authorization", "Bearer bearer")
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK || c.calls != 1 || c.last.Action != "status" {
		t.Fatalf("GET status=%d calls=%d body=%s", statusRec.Code, c.calls, statusRec.Body)
	}

	for _, tc := range []struct {
		body, lease string
		want        int
	}{
		{`{"action":"start","bundle_path":"/tmp/pr-shell"}`, "", http.StatusForbidden},
		{`{}`, grant.Token, http.StatusBadRequest},
		{`{"action":"status"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","bundle_path":"relative"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"switch","persona":"bad persona"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"shutdown","unknown":1}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","bundle_path":"/tmp/pr-shell"}`, grant.Token, http.StatusOK},
		{`{"action":"switch","persona":"486sx","requires_hps_window":true}`, grant.Token, http.StatusOK},
		{`{"action":"stop_to_idle"}`, grant.Token, http.StatusOK},
		{`{"action":"shutdown"}`, grant.Token, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/session/hdmi-pr-shell", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer bearer")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(httpapi.KitLeaseHeader, tc.lease)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("body=%s status=%d want=%d response=%s", tc.body, w.Code, tc.want, w.Body)
		}
	}
	if c.calls != 5 || c.last.Action != "shutdown" || !c.admitted {
		t.Fatalf("calls=%d last=%+v admitted=%v", c.calls, c.last, c.admitted)
	}
}
