package hostapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestGamesWindowEndpointScalesBeyondTwoThousandRows(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "library.sqlite3")
	cat, err := catalog.Open(indexPath)
	if err != nil {
		t.Fatal(err)
	}

	gamesDir := filepath.Join(dir, "games-md")
	if err := os.MkdirAll(gamesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	root := catalog.Root{ID: "md-main", System: protocol.SystemMegaDrive, Path: gamesDir}
	scan, err := cat.BeginRootScan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	const count = 2500
	fp := catalog.Fingerprint{SourceSize: 1024, ModifiedNS: 1}
	for i := 0; i < count; i++ {
		letter := byte('A' + (i % 26))
		if i == count-1 {
			letter = 'Z'
		}
		title := fmt.Sprintf("%c Title %04d", letter, i)
		id := fmt.Sprintf("megadrive-%04d", i)
		if _, err := scan.Observe(ctx, catalog.Candidate{
			ID:           id,
			Title:        title,
			RelativePath: fmt.Sprintf("%04d.md", i),
			System:       protocol.SystemMegaDrive,
			Kind:         catalog.SourceKindRaw,
			State:        catalog.SourceStateAvailable,
			Fingerprint:  fp,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := scan.Complete(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cat.Close(); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.toml")
	cfgTOML := fmt.Sprintf("selected_target='kit'\nrequest_timeout_seconds=7\nupload_timeout_seconds=60\n[[targets]]\nname='kit'\nenabled=false\naddress='http://127.0.0.1:1'\nagent='private-secret'\n[[libraries]]\nid='md-main'\nsystem='megadrive'\nroot=%q\n", gamesDir)
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := fogcast.Open(ctx, fogcast.Paths{
		Config:  cfgPath,
		Index:   indexPath,
		Staging: filepath.Join(dir, "staging"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	srv := httptest.NewServer(hostapi.New(svc))
	defer srv.Close()

	client := hostclient.NewClient(srv.URL, srv.Client())
	page, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		Query:   hostclient.GameListQuery{Platforms: []string{string(protocol.SystemMegaDrive)}, Availability: "all", Limit: 24},
		Offset:  0,
		Grouped: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != count || len(page.Games) != 24 {
		t.Fatalf("page total=%d len=%d, want %d and 24", page.Total, len(page.Games), count)
	}
	zOff, ok := page.LetterOffsets["Z"]
	if !ok || zOff <= 2000 {
		t.Fatalf("expected Z bucket beyond index 2000, got %d (ok=%v)", zOff, ok)
	}

	zPage, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		Query:   hostclient.GameListQuery{Platforms: []string{string(protocol.SystemMegaDrive)}, Availability: "all", Limit: 24},
		Letter:  "Z",
		Grouped: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if zPage.Offset != zOff || len(zPage.Games) == 0 || !strings.HasPrefix(zPage.Games[0].Title, "Z ") {
		t.Fatalf("jump to Z = offset %d len %d first %+v", zPage.Offset, len(zPage.Games), zPage.Games)
	}

	want := zPage.Games[len(zPage.Games)-1].ID
	around, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
		Query:   hostclient.GameListQuery{Platforms: []string{string(protocol.SystemMegaDrive)}, Availability: "all", Limit: 24},
		Around:  want,
		Grouped: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if around.Offset == 0 || around.Offset%24 != 0 || !slices.ContainsFunc(around.Games, func(g hostclient.Game) bool { return g.ID == want }) {
		t.Fatalf("page around %s = offset %d, %d games", want, around.Offset, len(around.Games))
	}
}
