package hostapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type hidingKitService struct {
	*launcherKitService
	calls []string
}

func (s *hidingKitService) SetHidden(_ context.Context, gameID, coreID string, hidden bool) error {
	if hidden {
		s.calls = append(s.calls, gameID+" on "+coreID)
	}
	return nil
}

// A kit hides a game through its authenticated listener, whichever kit is
// selected.
func TestPairedLauncherHidesGame(t *testing.T) {
	service := &hidingKitService{launcherKitService: newKitService("kit-a",
		fogcast.TargetConfig{Name: "kit-a", Enabled: true, TargetID: launcherID},
		fogcast.TargetConfig{Name: "kit-b", Enabled: true, TargetID: launcherIDB})}
	handler, err := hostapi.NewLauncherHandler(hostapi.New(service), hostapi.LauncherConfig{Pairings: []hostapi.LauncherPairing{
		{Token: launcherToken, TargetID: launcherID},
		{Token: launcherTokenB, TargetID: launcherIDB},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token, target string
		code, calls   int
	}{
		{launcherToken, launcherID, http.StatusOK, 1},
		{launcherTokenB, launcherIDB, http.StatusOK, 2},
		{launcherTokenB, launcherID, http.StatusForbidden, 2},
	} {
		req := launcherRequest(http.MethodPut, "http://192.0.2.1:8789/api/v1/library/hidden-games/worms",
			strings.NewReader(`{"core_id":"fes.amiga","hidden":true}`))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("X-FogCast-Target-ID", tc.target)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.code || len(service.calls) != tc.calls {
			t.Fatalf("%+v: %d %s, calls %v", tc, rec.Code, rec.Body, service.calls)
		}
	}
	if service.calls[1] != "worms on fes.amiga" {
		t.Fatalf("calls %v", service.calls)
	}
}
