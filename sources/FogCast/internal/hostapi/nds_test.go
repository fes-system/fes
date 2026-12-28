// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type ndsLaunchService struct {
	*fakeService
	requests []fogcast.NDSLaunchRequest
}

func (s *ndsLaunchService) LaunchNDS(ctx context.Context, req fogcast.NDSLaunchRequest) (protocol.CachedLaunchResponse, error) {
	s.requests = append(s.requests, req)
	return s.launch, nil
}

func TestNDSSelectionUsesPackageLifecycle(t *testing.T) {
	id := "ds-beacon"
	platform := protocol.NDSPlatform
	pkg, card := strings.Repeat("a", 64), strings.Repeat("b", 64)
	active := protocol.Status{State: protocol.StateActive, GameID: &id, System: &platform, Development: true,
		CorePackage: &protocol.CorePackageStatus{PackageID: pkg, CoreID: protocol.NDSCore, Generation: 1}}
	service := &ndsLaunchService{fakeService: &fakeService{
		launch: protocol.CachedLaunchResponse{Status: active}, status: active,
	}}
	handler := hostapi.New(service)
	body := `{"game_id":"ds-beacon","target":"spare","nds":{"package_id":"` + pkg + `","card_sha256":"` + card + `","save_bytes":65536}}`
	send := func(h http.Handler, payload string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/session/launch", strings.NewReader(payload))
		r.Host = "127.0.0.1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, invalid := range []string{
		strings.Replace(body, pkg, "bad", 1), strings.Replace(body, card, "bad", 1),
		strings.Replace(body, "65536", "1024", 1), strings.Replace(body, "65536", "4295032832", 1),
		strings.Replace(body, "65536", `65536,"image_path":"/tmp/guest"`, 1),
	} {
		if w := send(handler, invalid); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid request %s got %d %s", invalid, w.Code, w.Body.String())
		}
	}
	if w := send(hostapi.New(service.fakeService), body); w.Code == http.StatusOK {
		t.Fatal("unavailable DS operation invoked generic launch")
	}
	if len(service.requests) != 0 || service.launchCalls != 0 {
		t.Fatal("invalid selection changed the session")
	}
	w := send(handler, body)
	if w.Code != http.StatusOK || len(service.requests) != 1 || service.launchCalls != 0 {
		t.Fatalf("launch %d %s", w.Code, w.Body.String())
	}
	got := service.requests[0]
	if got.GameID != id || got.Target != "spare" || got.PackageID != pkg || got.Card.SHA256 != card || got.Card.SaveBytes != 65536 {
		t.Fatalf("lost DS selection %+v", got)
	}
}
