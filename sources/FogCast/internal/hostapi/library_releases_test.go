package hostapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestGamesByGameWindowAndReleases(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "library.sqlite3")
	cat, err := catalog.Open(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := map[protocol.System]string{}
	fp := catalog.Fingerprint{SourceSize: 1024, ModifiedNS: 1}
	for system, titles := range map[protocol.System][]string{
		protocol.SystemMegaDrive: {"Columns (USA)", "Columns (Japan)", "Alpha"},
		protocol.SystemGameGear:  {"Columns (World)"},
	} {
		gamesDir := filepath.Join(dir, "games-"+string(system))
		if err := os.MkdirAll(gamesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		roots[system] = gamesDir
		scan, err := cat.BeginRootScan(ctx, catalog.Root{ID: string(system) + "-main", System: system, Path: gamesDir})
		if err != nil {
			t.Fatal(err)
		}
		for i, title := range titles {
			if _, err := scan.Observe(ctx, catalog.Candidate{
				ID: fmt.Sprintf("%s-%d", system, i), Title: title, RelativePath: fmt.Sprintf("%d.bin", i),
				System: system, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, Fingerprint: fp,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := scan.Complete(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := cat.Close(); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.toml")
	cfgTOML := fmt.Sprintf("selected_target='kit'\nrequest_timeout_seconds=7\nupload_timeout_seconds=60\n[[targets]]\nname='kit'\nenabled=false\naddress='http://127.0.0.1:1'\nagent='private-secret'\n[[libraries]]\nid='megadrive-main'\nsystem='megadrive'\nroot=%q\n[[libraries]]\nid='gg-main'\nsystem='gg'\nroot=%q\n", roots[protocol.SystemMegaDrive], roots[protocol.SystemGameGear])
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := fogcast.Open(ctx, fogcast.Paths{Config: cfgPath, Index: indexPath, Staging: filepath.Join(dir, "staging")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	srv := httptest.NewServer(hostapi.New(svc))
	defer srv.Close()

	client := hostclient.NewClient(srv.URL, srv.Client())
	page, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		Query:  hostclient.GameListQuery{Availability: "all", Limit: 24},
		ByGame: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Games) != 2 || page.Games[1].GameKey != "columns" || page.Games[1].VariantCount != 3 {
		t.Fatalf("by-game window = %d %+v", page.Total, page.Games)
	}
	releases, err := client.GameReleases(ctx, page.Games[1].GameKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 2 || releases[0].System != "gg" || releases[1].System != "megadrive" || releases[1].Region != "usa" || releases[1].VariantCount != 2 {
		t.Fatalf("releases = %+v", releases)
	}

	for _, raw := range []string{"/api/v1/library/releases", "/api/v1/library/releases?game_key=a&game_key=b", "/api/v1/library/releases?game_key=a&x=1"} {
		resp, err := srv.Client().Get(srv.URL + raw)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", raw, resp.StatusCode)
		}
	}
}
