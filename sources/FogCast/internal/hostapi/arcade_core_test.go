package hostapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type arcadeReleasesService struct {
	fakeService
	releases []catalog.Game
	cores    map[string]string
}

func (s *arcadeReleasesService) GameReleases(context.Context, string) ([]catalog.Game, error) {
	return s.releases, nil
}

func (s *arcadeReleasesService) ArcadeCoreOf(id string) string { return s.cores[id] }

// A release lists the core an arcade game's MRA names, which Play on offers
// alone. Other systems' games name none.
func TestReleasesNameAnArcadeGamesCore(t *testing.T) {
	service := &arcadeReleasesService{
		releases: []catalog.Game{
			{ID: "pacman", Title: "Pac-Man", System: protocol.ArcadePlatform, GameKey: "pacman", Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable},
			{ID: "nes-pacman", Title: "Pac-Man", System: protocol.SystemNES, GameKey: "pacman", Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable},
		},
		cores: map[string]string{"pacman": "mister.pacman", "nes-pacman": "mister.wrong"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/library/releases?game_key=pacman", nil)
	req.Host = "127.0.0.1"
	response := httptest.NewRecorder()
	hostapi.New(service).ServeHTTP(response, req)
	var body struct {
		Releases []struct {
			ID         string `json:"id"`
			ArcadeCore string `json:"arcade_core"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", response.Code, response.Body.String(), err)
	}
	got := map[string]string{}
	for _, r := range body.Releases {
		got[r.ID] = r.ArcadeCore
	}
	if len(got) != 2 || got["pacman"] != "mister.pacman" || got["nes-pacman"] != "" {
		t.Fatalf("releases %+v", body.Releases)
	}
}
