package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/fogcastcli"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

type cliLibraryE2EService struct {
	libraryScanFakeService
	games     []catalog.Game
	favorites map[string]bool
	health    protocol.Health
}

func (s *cliLibraryE2EService) Games(context.Context) ([]catalog.Game, error) {
	return s.games, nil
}

func (s *cliLibraryE2EService) Search(_ context.Context, query string) ([]catalog.Game, error) {
	var out []catalog.Game
	q := strings.ToLower(query)
	for _, g := range s.games {
		if strings.Contains(strings.ToLower(g.Title), q) {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *cliLibraryE2EService) Health(context.Context) (protocol.Health, error) {
	return s.health, nil
}

func (s *cliLibraryE2EService) SetFavorite(_ context.Context, id string, favorite bool) error {
	if s.favorites == nil {
		s.favorites = map[string]bool{}
	}
	s.favorites[id] = favorite
	return nil
}

func (s *cliLibraryE2EService) LibraryState(_ context.Context, id string) (libraryuser.State, error) {
	return libraryuser.State{Favorite: s.favorites[id]}, nil
}

func (s *cliLibraryE2EService) LibraryStates(_ context.Context, ids []string) (map[string]libraryuser.State, error) {
	out := make(map[string]libraryuser.State, len(ids))
	for _, id := range ids {
		out[id] = libraryuser.State{Favorite: s.favorites[id]}
	}
	return out, nil
}

func TestFogCastCLILibraryCommandsAgainstHostAPI(t *testing.T) {
	svc := &cliLibraryE2EService{
		libraryScanFakeService: libraryScanFakeService{
			startStatus: fogcast.LibraryScanStatus{
				Generation: 1,
				Running:    false,
				Roots:      []fogcast.LibraryScanRoot{{RootID: "psx-root", System: protocol.System("psx"), Added: 2}},
			},
		},
		games: []catalog.Game{
			{ID: "psx-ridge-racer", Title: "Ridge Racer", System: protocol.System("psx"), State: catalog.SourceStateAvailable, RootOnline: true},
			{ID: "snes-mario", Title: "Super Mario World", System: protocol.SystemSNES, State: catalog.SourceStateAvailable, RootOnline: true},
		},
		health: protocol.Health{Ready: true, APIVersion: "1.0"},
	}
	server := httptest.NewServer(hostapi.New(svc))
	defer server.Close()

	neverOpen := func(context.Context, fogcast.Paths) (fogcastcli.Service, error) {
		t.Fatal("CLI must not open a local Service when --api is passed")
		return nil, nil
	}

	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		full := append([]string{"--api", server.URL, "--json"}, args...)
		code := fogcastcli.Run(context.Background(), full, &stdout, &stderr, neverOpen)
		return code, stdout.String(), stderr.String()
	}

	if code, out, errOut := run("scan"); code != 0 || !strings.Contains(out, `"root_id":"psx-root"`) || errOut != "" {
		t.Fatalf("scan code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("games"); code != 0 || !strings.Contains(out, `"id":"psx-ridge-racer"`) || !strings.Contains(out, `"id":"snes-mario"`) || errOut != "" {
		t.Fatalf("games code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("search", "ridge"); code != 0 || !strings.Contains(out, `"id":"psx-ridge-racer"`) || strings.Contains(out, `"id":"snes-mario"`) || errOut != "" {
		t.Fatalf("search code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("favorite", "psx-ridge-racer"); code != 0 || !strings.Contains(out, `"favorite":true`) || errOut != "" {
		t.Fatalf("favorite code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("unfavorite", "psx-ridge-racer"); code != 0 || !strings.Contains(out, `"favorite":false`) || errOut != "" {
		t.Fatalf("unfavorite code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("recents"); code != 0 || errOut != "" {
		t.Fatalf("recents code=%d out=%s err=%s", code, out, errOut)
	}
	if code, out, errOut := run("health"); code != 0 || errOut != "" {
		t.Fatalf("health code=%d out=%s err=%s", code, out, errOut)
	} else {
		var h protocol.Health
		if err := json.Unmarshal([]byte(out), &h); err != nil || !h.Ready {
			t.Fatalf("health payload=%s err=%v", out, err)
		}
	}
}
