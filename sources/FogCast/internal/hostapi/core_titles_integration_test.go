package hostapi_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

// The core screen reads a core's set-up entries and its systems' folder games
// in one window. This runs that read through the client, the HTTP handler and
// a real library: only the entry has a core identity, and the folder games,
// grouped editions included, must not fail the page.
func TestCoreTitlesServeFolderGamesBesideEntries(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	paths := fogcast.Paths{Config: filepath.Join(dir, "config.toml"), Index: filepath.Join(dir, "index.sqlite3"), Staging: filepath.Join(dir, "staging")}
	store, err := catalog.Open(paths.Index)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	media, _, err := store.ImportCoreMedia(ctx, []byte("a disk image"))
	if err != nil {
		t.Fatal(err)
	}
	pkg := strings.Repeat("a", 64)
	if _, err := store.CreateCoreMediaEntry(ctx, "Set up by hand", "fes.amiga", pkg, []catalog.SlotMedia{{Unit: 1, Role: "floppy", MediaID: media.MediaID}}); err != nil {
		t.Fatal(err)
	}
	config := "selected_target='kit'\nrequest_timeout_seconds=7\nupload_timeout_seconds=60\n[[targets]]\nname='kit'\nenabled=false\naddress='http://127.0.0.1:1'\nagent='test-agent-token'\n"
	for system, names := range map[string][]string{
		"amiga": {"Folder Game.adf"},
		"snes":  {"Two Editions (USA).sfc", "Two Editions (Europe).sfc"},
	} {
		root := filepath.Join(dir, system)
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		config += fmt.Sprintf("[[libraries]]\nid=%q\nsystem=%q\nroot=%q\n", system, system, root)
	}
	if err := os.WriteFile(paths.Config, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	service, err := fogcast.Open(ctx, paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if _, err := service.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(hostapi.New(service))
	defer server.Close()
	client := hostclient.NewClient(server.URL, server.Client())
	for _, test := range []struct {
		core, system, want string
		editions           int
	}{
		{"fes.amiga", "amiga", "Folder Game=, Set up by hand=fes.amiga", 1},
		{"mister.snes", "snes", "Two Editions (USA)=", 2},
	} {
		query := hostclient.GameListQuery{Platforms: []string{"fpga", test.system}, CoreIDs: []string{test.core},
			CoreSystems: []string{test.system}, CoreEntryKind: "title", Sort: "title", Limit: 10}
		window, err := client.ListGamesWindow(ctx, hostclient.GameWindowQuery{Query: query, Grouped: true})
		if err != nil {
			t.Fatalf("%s window: %v", test.system, err)
		}
		listed, _, err := client.ListGames(ctx, query)
		if err != nil {
			t.Fatalf("%s page: %v", test.system, err)
		}
		for _, games := range [][]hostclient.Game{window.Games, listed} {
			var got []string
			for _, game := range games {
				got = append(got, game.Title+"="+game.CoreID)
			}
			if strings.Join(got, ", ") != test.want {
				t.Fatalf("%s games = %q, want %q", test.system, got, test.want)
			}
			if games[0].VariantCount != test.editions {
				t.Fatalf("%s editions = %d", test.system, games[0].VariantCount)
			}
		}
	}
}
