package hostapi_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type kitPowerService struct {
	*foreignReadService
	stopErr error
	calls   []string
}

func (s *kitPowerService) Stop(context.Context) (protocol.Status, error) {
	s.calls = append(s.calls, "stop")
	return protocol.Status{State: protocol.StateIdle}, s.stopErr
}
func (s *kitPowerService) RestartKit(context.Context) error {
	s.calls = append(s.calls, "restart")
	return nil
}
func (s *kitPowerService) ShutDownKit(context.Context) error {
	s.calls = append(s.calls, "shutdown")
	return nil
}

func TestKitPowerStopsTheGameFirst(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kit     bool
		foreign bool
		stopErr error
		action  func(*hostclient.Client, context.Context) error
		calls   []string
		refused string
	}{
		{name: "restart", kit: true, action: (*hostclient.Client).RestartKit, calls: []string{"stop", "restart"}},
		{name: "shut down", kit: true, action: (*hostclient.Client).ShutDownKit, calls: []string{"stop", "shutdown"}},
		// A save that could not be written keeps the kit running.
		{name: "save failed", kit: true, stopErr: &protocol.APIError{Code: protocol.CodeSaveFailed, Message: "save failed"}, action: (*hostclient.Client).ShutDownKit, calls: []string{"stop"}, refused: "SAVE_FAILED"},
		{name: "another host plays", kit: true, foreign: true, action: (*hostclient.Client).RestartKit, refused: "KIT_LEASE_BUSY"},
		{name: "not a kit host", action: (*hostclient.Client).RestartKit, refused: "UNSUPPORTED_OPERATION"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := "Pong"
			service := &kitPowerService{stopErr: tc.stopErr, foreignReadService: &foreignReadService{
				fakeService: &fakeService{status: protocol.Status{State: protocol.StateActive, ObservedCore: &core}},
				kit:         tc.kit, foreign: tc.foreign, target: fogcast.KitHostTargetName}}
			server := httptest.NewServer(hostapi.New(service))
			defer server.Close()
			err := tc.action(hostclient.NewClient(server.URL, server.Client()), t.Context())
			if tc.refused == "" && err != nil || tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)) {
				t.Fatalf("err = %v, want %q", err, tc.refused)
			}
			if !slices.Equal(service.calls, tc.calls) {
				t.Fatalf("calls = %v, want %v", service.calls, tc.calls)
			}
		})
	}
}

func TestKitPowerRefusesOtherRequests(t *testing.T) {
	service := &kitPowerService{foreignReadService: &foreignReadService{fakeService: &fakeService{}, kit: true, target: fogcast.KitHostTargetName}}
	handler := hostapi.New(service)
	for _, tc := range []struct{ contentType, body string }{
		{"text/plain", `{"action":"restart"}`}, {"application/json", `{"action":"halt"}`}, {"application/json", ``},
	} {
		request := httptest.NewRequest("POST", "/api/v1/kit/power", strings.NewReader(tc.body))
		request.Host = "127.0.0.1"
		request.Header.Set("Content-Type", tc.contentType)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != 400 {
			t.Errorf("%+v: status %d", tc, response.Code)
		}
	}
	if len(service.calls) != 0 {
		t.Fatalf("calls = %v", service.calls)
	}
}
