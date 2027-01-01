package hostapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type kitEntryService struct {
	fakeService
	packageID, gameID string
	anyCopy           bool
	machine           protocol.System
	model             protocol.KitHostModel
}

func (s *kitEntryService) KitHostMachine(_ context.Context, pkg string, system protocol.System, model protocol.KitHostModel) (catalog.CoreEntry, error) {
	s.machine, s.model = system, model
	return catalog.CoreEntry{GameID: "fpga-machine", CoreID: "fes.c64", PackageID: pkg}, nil
}

func (s *kitEntryService) KitHostEntryFrom(_ context.Context, pkgs []string, game string, anyCopy bool, model protocol.KitHostModel) (catalog.CoreEntry, error) {
	s.packageID, s.gameID = strings.Join(pkgs, " "), game
	s.anyCopy = anyCopy
	return catalog.CoreEntry{GameID: "fpga-game", CoreID: "fes.sms", PackageID: pkgs[0]}, nil
}
func TestKitHostEntryAPIRejectsPathsAndPassesIdentities(t *testing.T) {
	pkg, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	service := &kitEntryService{}
	handler := hostapi.New(service)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"package_ids":[],"game_id":"sms-game"}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `",""],"game_id":"sms-game"}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `","` + other + `"],"game_id":"sms-game","any_copy":true}`, http.StatusOK},
		{`{"package_ids":["` + pkg + `","` + other + `"],"game_id":"../game"}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `","` + other + `"],"game_id":"sms-game","path":"/tmp/game"}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `"],"system":"c64","model":{"value":1,"name":"Commodore 64 (NTSC)"}}`, http.StatusOK},
		{`{"package_ids":["` + pkg + `"],"system":"c64","model":{"value":1,"name":""}}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `"],"system":"c64","model":{"value":99,"name":"Commodore 64"}}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `"],"system":"../c64"}`, http.StatusBadRequest},
		{`{"package_ids":["` + pkg + `"],"game_id":"sms-game","system":"c64"}`, http.StatusBadRequest},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/library/local-core-entry", strings.NewReader(tc.body))
		r.Host = "127.0.0.1"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s: status %d body %s", tc.body, w.Code, w.Body.String())
		}
	}
	if service.packageID != pkg+" "+other || service.gameID != "sms-game" || !service.anyCopy || service.machine != "c64" || service.model.Value != 1 {
		t.Fatalf("resolved %q %q %v %q", service.packageID, service.gameID, service.anyCopy, service.machine)
	}
}

type generatedEntryHTTPService struct {
	fakeService
	store    *catalog.Store
	launched string
}

func (s *generatedEntryHTTPService) Games(ctx context.Context) ([]catalog.Game, error) {
	return s.store.Games(ctx)
}
func (s *generatedEntryHTTPService) Game(ctx context.Context, id string) (catalog.Game, error) {
	return s.store.Game(ctx, id)
}
func (s *generatedEntryHTTPService) CoreEntries(ctx context.Context) ([]catalog.CoreEntry, error) {
	return s.store.CoreEntries(ctx)
}
func (s *generatedEntryHTTPService) CoreEntry(ctx context.Context, id string) (catalog.CoreEntry, error) {
	return s.store.CoreEntry(ctx, id)
}
func (s *generatedEntryHTTPService) Launch(ctx context.Context, id string, progress fogcast.ProgressFunc) (protocol.CachedLaunchResponse, error) {
	s.launched = id
	return protocol.CachedLaunchResponse{Status: protocol.Status{State: protocol.StateActive}}, nil
}
func (s *generatedEntryHTTPService) LaunchOn(ctx context.Context, id, target string, progress fogcast.ProgressFunc) (protocol.CachedLaunchResponse, error) {
	return s.Launch(ctx, id, progress)
}

func TestGeneratedKitEntryHiddenFromListButDetailAndLaunchWork(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	pkg := strings.Repeat("a", 64)
	entry, err := store.CreateKitHostEntry(ctx, "Machine", "fes.pong", pkg, nil, catalog.KitHostEntryIdentity{Identity: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	s := &generatedEntryHTTPService{store: store}
	s.status = protocol.Status{State: protocol.StateIdle}
	server := httptest.NewServer(hostapi.New(s))
	defer server.Close()
	client := hostclient.NewClient(server.URL, server.Client())
	game, err := client.Game(ctx, entry.GameID)
	if err != nil || game.ID != entry.GameID || game.CoreID != entry.CoreID || game.PackageID != pkg {
		t.Fatalf("detail=%+v err=%v", game, err)
	}
	list := serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games")
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), entry.GameID) {
		t.Fatalf("list=%d %s", list.Code, list.Body.String())
	}
	_, err = client.Launch(ctx, entry.GameID)
	if err != nil || s.launched != entry.GameID {
		t.Fatalf("launch=%q err=%v", s.launched, err)
	}
}
