package hostapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	svc, err := fogcast.Open(ctx, fogcast.Paths{Config: cfgPath, Index: indexPath, Staging: filepath.Join(dir, "staging"), UserLibrary: filepath.Join(dir, "user.sqlite3")}, nil)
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

	// A game hidden on one core leaves that core's list and no other.
	hidden := page.Games[0].ID
	if err := client.SetHidden(ctx, hidden, "fes.megadrive", true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		core          string
		show          bool
		total, hidden int
	}{{"fes.megadrive", false, 3, 1}, {"fes.megadrive", true, 4, 1}, {"fes.gg", false, 4, 0}} {
		got, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{
			Query: hostclient.GameListQuery{Availability: "all", Limit: 24}, HiddenOn: c.core, ShowHidden: c.show,
		})
		if err != nil || got.Total != c.total || got.Hidden == nil || *got.Hidden != c.hidden {
			t.Fatalf("%+v: window = %+v, %v", c, got, err)
		}
		for _, game := range got.Games {
			if (game.HiddenWhy != "") != (c.show && game.ID == hidden) {
				t.Fatalf("%+v: %s hidden because %q", c, game.ID, game.HiddenWhy)
			}
		}
	}
	if page.Hidden != nil {
		t.Fatalf("a window for no core says %d are hidden", *page.Hidden)
	}
	if err := client.SetHidden(ctx, "nes-gone-000000000000", "fes.megadrive", true); err == nil {
		t.Fatal("a game that isn't in the library was hidden")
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

func TestGamesByGameWindowAndReleasesBareMachine(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfgTOML := "selected_target='kit'\nrequest_timeout_seconds=7\nupload_timeout_seconds=60\n[[targets]]\nname='kit'\nenabled=false\naddress='http://127.0.0.1:1'\nagent='private-secret'\n"
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dir, "library.sqlite3")
	svc, err := fogcast.Open(ctx, fogcast.Paths{
		Config:       cfgPath,
		Index:        indexPath,
		Staging:      filepath.Join(dir, "staging"),
		CorePackages: filepath.Join(dir, "installed"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	payload := []byte("zx81-bitstrm")
	manifest, err := os.ReadFile("../../corepackage/testdata/core-bundle-v2/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	sha := fmt.Sprintf("%x", sha256.Sum256(payload))
	text := strings.ReplaceAll(string(manifest), "fes.pong", "fes.zx81")
	text = strings.ReplaceAll(text, "size = 12", fmt.Sprintf("size = %d", len(payload)))
	text = strings.ReplaceAll(text, "e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", sha)
	var archive bytes.Buffer
	for _, file := range []struct {
		name string
		data []byte
	}{{"manifest.toml", []byte(text)}, {"core.rbf", payload}} {
		header := make([]byte, 512)
		copy(header, file.name)
		copy(header[100:], "0000644\x00")
		copy(header[108:], "0000000\x00")
		copy(header[116:], "0000000\x00")
		copy(header[124:], fmt.Sprintf("%011o\x00", len(file.data)))
		copy(header[136:], "00000000000\x00")
		copy(header[148:], "        ")
		header[156] = '0'
		copy(header[257:], "ustar\x00")
		copy(header[263:], "00")
		sum := 0
		for _, value := range header {
			sum += int(value)
		}
		copy(header[148:], fmt.Sprintf("%06o\x00 ", sum))
		archive.Write(header)
		archive.Write(file.data)
		archive.Write(make([]byte, (512-len(file.data)%512)%512))
	}
	archive.Write(make([]byte, 1024))
	inspection, _, err := svc.ImportCorePackage(ctx, int64(archive.Len()), bytes.NewReader(archive.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.OpenContext(ctx, indexPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	if _, err := cat.CreateCoreEntry(ctx, "Sinclair ZX81", inspection.Descriptor.Core.ID, inspection.PackageID); err != nil {
		t.Fatal(err)
	}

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
	if page.Total != 1 || len(page.Games) != 1 {
		t.Fatalf("by-game window = %d %+v", page.Total, page.Games)
	}
	row := page.Games[0]
	if !row.LaunchEligible() {
		t.Fatalf("window row not launchable: %+v (block=%q)", row, row.LaunchBlock())
	}
	releases, err := client.GameReleases(ctx, row.GameKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 1 || releases[0].ID != row.ID || releases[0].CoreID != "fes.zx81" || releases[0].State != "available" {
		t.Fatalf("releases = %+v", releases)
	}
	if releases[0].LaunchEligible() != row.LaunchEligible() || !releases[0].LaunchEligible() {
		t.Fatalf("release launchable = %v, window launchable = %v", releases[0].LaunchEligible(), row.LaunchEligible())
	}
}

// A grouped release can be an archive even when its extracted sibling
// is available. Exercise the real SQL ranking and detail enrichment.
func TestNDSGroupedReleases(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	root := filepath.Join(dir, "Games", "Nintendo DS")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	target := httptest.NewServer(http.NotFoundHandler())
	defer target.Close()
	paths := fogcast.Paths{
		Config: filepath.Join(dir, "config.toml"), Index: filepath.Join(dir, "catalog.sqlite3"),
		Staging: filepath.Join(dir, "staging"), UserLibrary: filepath.Join(dir, "user.sqlite3"),
	}
	cfg := fmt.Sprintf("selected_target='kit'\nrequest_timeout_seconds=7\nupload_timeout_seconds=60\n[[targets]]\nname='kit'\nenabled=true\naddress=%q\ntarget_id=%q\nagent='test'\n[[libraries]]\nid='cards'\nsystem='nds'\nroot=%q\n", target.URL, launcherID, root)
	if err := os.WriteFile(paths.Config, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	bundle := zip.NewWriter(&archive)
	entry, err := bundle.Create("Beacon (USA).nds")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	if err = bundle.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "Beacon (USA).zip"), archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	svc, err := fogcast.Open(ctx, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if _, err := svc.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	// A user extracts cards alongside the already indexed archive. The
	// normal folder watcher must publish the new editions.
	for _, title := range []string{"Beacon (Europe)", "Beacon (Japan)", "Ribbons (USA)", "Ribbons (Europe)"} {
		if err := os.WriteFile(filepath.Join(root, title+".nds"), make([]byte, 1024), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.ReconcileFolderWatch(ctx); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "NDS")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "Kites.NDS"), make([]byte, 1024), 0600); err != nil {
		t.Fatal(err)
	}
	folders, err := svc.SuggestLibraryFolders(ctx, protocol.NDSPlatform, []string{dir})
	if err != nil || len(folders) != 2 || folders[0].Path != other || folders[0].GameCount != 1 ||
		folders[0].AlreadyAdded || folders[1].Path != root || !folders[1].AlreadyAdded {
		t.Errorf("DS suggestions = %+v, %v", folders, err)
	}
	srv := httptest.NewServer(hostapi.New(svc))
	defer srv.Close()
	client := hostclient.NewClient(srv.URL, srv.Client())
	cardID := func(title string) string { return catalog.GameID(protocol.NDSPlatform, "cards", title+".nds", title) }
	for _, tc := range []struct {
		key, preferred string
		cards          []string
	}{
		{"beacon", "zip", []string{cardID("Beacon (Europe)"), cardID("Beacon (Japan)")}},
		{"ribbons", "raw", []string{cardID("Ribbons (USA)"), cardID("Ribbons (Europe)")}},
	} {
		groups, err := client.GameReleases(ctx, tc.key)
		if err != nil || len(groups) != 1 || groups[0].Kind != tc.preferred || groups[0].Region != "usa" || groups[0].VariantCount < 2 {
			t.Fatalf("preferred %s: %+v %v", tc.key, groups, err)
		}
		list, err := client.GameReleasesWithNDSCards(ctx, tc.key)
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int{}
		for _, g := range list {
			if g.LaunchEligible() || g.GameKey != tc.key || g.Region == "" {
				t.Fatalf("unexpected edition %+v", g)
			}
			if g.CanSetUpNDS() {
				counts[g.ID]++
			}
		}
		for _, id := range tc.cards {
			if counts[id] != 1 {
				t.Errorf("%s missing or duplicated in %v", id, counts)
			}
		}
		if len(counts) != len(tc.cards) {
			t.Errorf("unexpected raw editions %v", counts)
		}
	}

	// Home's Continue row publishes the grouped recent ID directly. Neither
	// the preferred archive nor a different raw card owns this game's save.
	handler, err := hostapi.NewLauncherHandler(hostapi.New(svc), distinctKitConfig())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	paired := pairedExpansionClient(server, launcherToken, launcherID)
	check := func(c *hostclient.Client, collection, region, title string, count int) {
		t.Helper()
		list, _, err := c.ListGames(ctx, hostclient.GameListQuery{Collection: collection, Region: region, Availability: "all", Limit: 6})
		if err != nil || len(list) == 0 {
			t.Fatalf("%s region %q: no recent cards, %v", collection, region, err)
		}
		g := list[0]
		if g.ID != cardID(title) || g.VariantCount != count || !g.CanSetUpNDS() {
			t.Errorf("%s region %q: got %s (%s) with %d variants, want %s with %d", collection, region, g.Title, g.Kind, g.VariantCount, title, count)
		}
	}
	if err := svc.RecordPlay(ctx, cardID("Beacon (Japan)")); err != nil {
		t.Fatal(err)
	}
	check(paired, "recents", "", "Beacon (Japan)", 3)
	check(paired, "continue", "", "Beacon (Japan)", 3)
	check(paired, "recents", "europe", "Beacon (Europe)", 1)
	if err := svc.RecordPlay(ctx, cardID("Ribbons (Europe)")); err != nil {
		t.Fatal(err)
	}
	check(paired, "recents", "", "Ribbons (Europe)", 2)
	check(client, "recents", "", "Ribbons (USA)", 2)
}
