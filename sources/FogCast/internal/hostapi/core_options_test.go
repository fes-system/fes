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

type coreOptionsHostService struct {
	displayHostService
	optionCalls int
	lastReq     protocol.CoreOptionsRequest
	optionErr   error
}

func (s *coreOptionsHostService) CoreOptions(ctx context.Context, req protocol.CoreOptionsRequest, b protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error) {
	s.optionCalls++
	s.target = fogcast.SessionTargetFromContext(ctx)
	s.lastReq = req
	if s.optionErr != nil {
		return protocol.CoreOptions{}, s.optionErr
	}
	if !b.MatchesCoreOptions(s.status) {
		return protocol.CoreOptions{}, protocol.CoreOptionsIdentityError()
	}
	return protocol.CoreOptions{Options: []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: 1}}}, nil
}

func TestHostAPICoreOptionsRouteEnforcesBindingAndSessionID(t *testing.T) {
	id := strings.Repeat("a", 64)
	s := &coreOptionsHostService{displayHostService: displayHostService{
		fakeService: fakeService{status: protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
			PackageID: id, Generation: 9, ProgrammingProfile: protocol.MisterShellProfile,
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
		req := httptest.NewRequest(http.MethodPost, "/api/v1/session/core-options", strings.NewReader(body))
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
	if code := post(sessions["kit-b"], bA, `{}`); code != http.StatusConflict || s.optionCalls != 0 {
		t.Fatalf("cross-target session ID got status=%d calls=%d", code, s.optionCalls)
	}
	if code := post(sessions["kit-a"], bA, `{"set":{"id":0,"value":1}}`); code != http.StatusBadRequest || s.optionCalls != 0 {
		t.Fatalf("setting bit 0 got status=%d calls=%d", code, s.optionCalls)
	}
	malformedReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/core-options", strings.NewReader(`{"set":`))
	malformedReq.Host = "127.0.0.1"
	malformedReq.Header.Set("Content-Type", "application/json")
	malformedReq.Header.Set(protocol.HostSessionIDHeader, sessions["kit-a"])
	bA.SetHeaders(malformedReq.Header)
	malformedRec := httptest.NewRecorder()
	api.ServeHTTP(malformedRec, malformedReq)
	var envelope protocol.ErrorEnvelope
	if malformedRec.Code != http.StatusBadRequest || json.Unmarshal(malformedRec.Body.Bytes(), &envelope) != nil || envelope.Error.Code == "" || s.optionCalls != 0 {
		t.Fatalf("malformed json got status=%d body=%s err=%s", malformedRec.Code, malformedRec.Body.String(), envelope.Error.Code)
	}
	if code := post(sessions["kit-a"], bA, `{"set":{"id":70,"value":1}}`); code != http.StatusOK || s.optionCalls != 1 || s.target != "kit-a" {
		t.Fatalf("valid change got status=%d calls=%d target=%q", code, s.optionCalls, s.target)
	}
	if code := post(sessions["kit-a"], bA, `{"set":{"id":70,"value":0},"game_id":"library-game","reset":true}`); code != http.StatusOK ||
		s.optionCalls != 2 || s.lastReq.GameID != "library-game" || !s.lastReq.Reset || s.lastReq.Set == nil || s.lastReq.Set.ID != 70 {
		t.Fatalf("scope lost on host route: status=%d request=%+v", code, s.lastReq)
	}
	if code := post(sessions["kit-a"], bA, `{"set":{"id":70,"value":1},"game_id":"library-game","reset":true}`); code != http.StatusBadRequest || s.optionCalls != 2 {
		t.Fatalf("ambiguous reset dispatched: %d calls=%d", code, s.optionCalls)
	}
}
