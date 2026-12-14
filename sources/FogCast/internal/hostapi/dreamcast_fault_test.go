package hostapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type faultControl struct {
	misterruntime.Control
	response misterruntime.Protocol2Response
}

func (c faultControl) Protocol2Status(context.Context) (misterruntime.Protocol2Response, error) {
	return c.response, nil
}

func TestDreamcastFaultThroughAgentAndHost(t *testing.T) {
	instance := strings.Repeat("a", 32)
	expected, observed := "dreamcast_memory_ok", "dreamcast_memory_fault"
	for _, tc := range []struct {
		state, code, phase string
		want               protocol.State
		notice             bool
	}{
		{"starting", "io_failed", "transport", protocol.StateStopping, true},
		{"idle", "io_failed", "transport", protocol.StateIdle, true},
		{"reboot_required", "idle_failed", "recovery", protocol.StateFailed, true},
		{"idle", "io_failed", "input", protocol.StateIdle, false},
		{"idle", "", "", protocol.StateIdle, false},
	} {
		t.Run(tc.state+"-"+tc.phase, func(t *testing.T) {
			response := misterruntime.Protocol2Response{Protocol: 2, Version: "test", RuntimeInstance: &instance, OK: true, State: tc.state, Execution: "none"}
			if tc.code != "" {
				response.Error = &misterruntime.Protocol2Error{Code: tc.code, Phase: tc.phase, Message: "private path /media/private", Expected: &expected, Observed: &observed}
			}
			rt := misterruntime.NewRuntime(faultControl{response: response}, "", time.Millisecond, time.Second)
			coordinator := agent.New(rt, time.Second, time.Second) // local launch, cached idle
			server := httptest.NewServer(httpapi.New(coordinator, "test-token", "test", nil))
			defer server.Close()
			base, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			client := targetclient.NewClient(base, "test-token", server.Client())
			handler := hostapi.New(&fakeService{statusHook: client.Status})
			status := serve(t, handler, http.MethodGet, "/api/v1/status")
			session := serve(t, handler, http.MethodGet, "/api/v1/session")
			for _, got := range []*httptest.ResponseRecorder{status, session} {
				if got.Code != 200 || strings.Contains(got.Body.String(), "private") || strings.Contains(got.Body.String(), string(protocol.CodeDreamcastMemoryFault)) != tc.notice {
					t.Fatalf("unsafe or missing fault: %d %s", got.Code, got.Body.String())
				}
			}
			got, err := hostclient.DecodeSession(session.Code, session.Body.Bytes())
			if err != nil || got.ErrorCode != "" || got.RuntimeInput != nil || got.State != string(tc.want) || (got.NoticeCode == protocol.CodeDreamcastMemoryFault) != tc.notice {
				t.Fatalf("session %+v, %v", got, err)
			}
			if tc.notice && !strings.Contains(status.Body.String(), protocol.DreamcastMemoryNotice(tc.want)) {
				t.Fatalf("missing guidance: %s", status.Body.String())
			}
			if coordinator.Status().LastError != nil {
				t.Fatal("live observation changed cached ownership")
			}
		})
	}
}
