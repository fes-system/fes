package catalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Home's Computers filter asks for its cores' games by core id. A scanned
// folder game has no core entry, so CoreSystems keeps it by the systems
// those cores play; another system's folder games stay out.
func TestCoreFilterKeepsFolderGamesOfTheCoresSystems(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	for _, folder := range []struct{ id, system, title string }{
		{"c64-folder", "c64", "Boulder Folder"},
		{"nes-folder", "nes", "Console Folder"},
	} {
		root := catalog.Root{ID: folder.id, System: protocol.System(folder.system), Path: "/games/" + folder.system}
		scan, err := store.BeginRootScan(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		c := candidate(folder.id+"-game", folder.title, folder.id+".bin", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
		c.System = protocol.System(folder.system)
		mustObserve(t, scan, c, catalog.ChangeAdded)
		mustComplete(t, scan)
	}
	entry, err := store.CreateCoreEntry(ctx, "C64 machine", "fes.c64", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	query := catalog.Query{CoreIDs: []string{"fes.c64"}, Limit: 24}
	page, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, page.Games, []string{entry.GameID})
	query.CoreSystems = []protocol.System{" c64 "}
	page, err = store.QueryWindow(ctx, catalog.WindowQuery{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Fatalf("total = %d, want the machine and the folder game", page.Total)
	}
	got := map[string]bool{}
	for _, g := range page.Games {
		got[g.Title] = true
	}
	if !got["Boulder Folder"] || !got["C64 machine"] || got["Console Folder"] {
		t.Fatalf("games = %+v", page.Games)
	}
}
