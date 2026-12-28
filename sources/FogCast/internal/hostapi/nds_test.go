// SPDX-License-Identifier: GPL-3.0-or-later
package hostapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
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

type ndsChooser struct {
	launcherService
	calls            int
	target, selected string
}

func (s *ndsChooser) NDSGame(ctx context.Context, id string) (catalog.Game, string, error) {
	s.calls++
	s.target, s.selected = fogcast.PairedTargetFromContext(ctx), id
	return s.game, strings.Repeat("b", 64), s.gameErr
}

func (s *ndsChooser) GamesInGroup(context.Context, string) ([]catalog.Game, error) {
	return s.games, nil
}

func TestNDSPairedCardSelection(t *testing.T) {
	const url = "/api/v1/games/nds-second"
	const chosen = url + "?nds_card=1"
	s := &ndsChooser{}
	s.game = catalog.Game{ID: "nds-second", GroupKey: "set", Title: "Test", RelativePath: "private/card.nds", System: protocol.NDSPlatform, RootOnline: true, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable}
	first := s.game
	first.ID = "nds-first"
	s.games = []catalog.Game{first, s.game}
	api := hostapi.New(s)
	paired, err := hostapi.NewLauncherHandler(api, hostapi.LauncherConfig{Token: launcherToken, TargetID: launcherID})
	if err != nil {
		t.Fatal(err)
	}
	get := func(h http.Handler, path, target string, code int) string {
		t.Helper()
		r := launcherRequest("GET", path, nil)
		r.Host = "127.0.0.1"
		r.Header.Set("X-FogCast-Target-ID", target)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != code || strings.Contains(body, "private") || strings.Contains(body, "firmware.bin") ||
			((code != 200 || path != chosen) && strings.Contains(body, "nds_card_sha256")) {
			t.Fatalf("%s got %d %s", path, w.Code, body)
		}
		return body
	}
	get(paired, "/api/v1/games", launcherID, 200)
	get(paired, "/api/v1/games?nds_card=1", launcherID, 200)
	ordinary := get(paired, url, launcherID, 200)
	get(paired, chosen, launcherIDB, 403)
	get(api, chosen, launcherID, 403)
	for _, suffix := range []string{"?nds_card=0", "?nds_card=1&nds_card=1", "?nds_card=1&path=other"} {
		get(paired, url+suffix, launcherID, 400)
	}
	if s.calls != 0 {
		t.Fatal("unexpected hash")
	}
	body := get(paired, chosen, launcherID, 200)
	var before, after map[string]any
	if err := json.Unmarshal([]byte(ordinary), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &after); err != nil {
		t.Fatal(err)
	}
	if s.calls != 1 || s.target != launcherID || s.selected != s.game.ID || after["id"] != s.game.ID ||
		after["nds_card_sha256"] != strings.Repeat("b", 64) {
		t.Fatal("wrong paired card", body)
	}
	delete(after, "nds_card_sha256")
	if !strings.Contains(body, "nds-first") || !reflect.DeepEqual(before, after) {
		t.Fatal("projection changed the game or its variants", body)
	}
	s.game.ID = "nds-first"
	get(paired, chosen, launcherID, 404)
	s.game.ID, s.game.System = "nds-second", "snes"
	get(paired, chosen, launcherID, 404)
	s.game.System, s.gameErr = protocol.NDSPlatform, errors.New("private/firmware.bin")
	get(paired, chosen, launcherID, 404)
}
