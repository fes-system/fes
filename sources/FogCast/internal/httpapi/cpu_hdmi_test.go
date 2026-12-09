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

type cpuHdmiHTTPController struct {
	fakeDevelopmentController
	calls    int
	last     protocol.CpuHdmiRequest
	admitted bool
}

func (c *cpuHdmiHTTPController) CpuHdmi(ctx context.Context, req protocol.CpuHdmiRequest, _ protocol.DevelopmentMediaBinding) (protocol.CpuHdmiStatus, *protocol.APIError) {
	c.calls++
	c.admitted = kitlease.Admitted(ctx)
	c.last = req
	state := "running"
	if req.Action == "stop" {
		state = "stopped"
	}
	return protocol.CpuHdmiStatus{State: state, Mode: req.Mode, Scale: req.Scale, CRT: req.CRT, Stripes: req.Stripes}, nil
}

func TestCpuHdmiRouteRequiresLeaseAndValidRequest(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &cpuHdmiHTTPController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))

	for _, tc := range []struct {
		body, lease string
		want        int
	}{
		{`{"action":"start","mode":"beam"}`, "", http.StatusForbidden},
		{`{}`, grant.Token, http.StatusBadRequest},
		{`{"action":"stop","mode":"beam"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","mode":"invalid"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","crt":"bad"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","unknown":1}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start"} {}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","mode":"beam","scale":"bilinear","crt":"crt_full","stripes":8}`, grant.Token, http.StatusOK},
		{`{"action":"status"}`, grant.Token, http.StatusOK},
		{`{"action":"stop"}`, grant.Token, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/session/cpu-hdmi", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer bearer")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(httpapi.KitLeaseHeader, tc.lease)
		(protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}).SetHeaders(r.Header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("body=%s status=%d want=%d response=%s", tc.body, w.Code, tc.want, w.Body)
		}
	}
	if c.calls != 3 || c.last.Action != "stop" || !c.admitted {
		t.Fatalf("calls=%d last=%+v admitted=%v", c.calls, c.last, c.admitted)
	}
}
