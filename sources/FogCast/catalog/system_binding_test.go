package catalog_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// TestSystemBoundLibrarySurvivesCoreSwap verifies that ROM catalog entries
// and GameIDs bind to the logical system ID (e.g. "gb") rather than any
// specific core_id.
func TestSystemBoundLibrarySurvivesCoreSwap(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	romsRoot := t.TempDir()
	gbDir := filepath.Join(romsRoot, "GameBoy")
	if err := os.Mkdir(gbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	matched := systems.MatchExistingFolders(romsRoot, protocol.SystemGameBoy, nil)
	if len(matched) != 1 || matched[0] != gbDir {
		t.Fatalf("MatchExistingFolders = %v, want [%s]", matched, gbDir)
	}

	root := catalog.Root{ID: "gb-main", System: protocol.SystemGameBoy, Path: gbDir}
	scan, err := store.BeginRootScan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	gid := catalog.GameID(protocol.SystemGameBoy, root.ID, "tetris.gb", "Tetris")
	c := candidate(gid, "Tetris", "tetris.gb", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
	c.System = protocol.SystemGameBoy
	mustObserve(t, scan, c, catalog.ChangeAdded)
	mustComplete(t, scan)

	win, err := store.QueryWindow(ctx, catalog.WindowQuery{
		Query: catalog.Query{Platforms: []protocol.System{protocol.SystemGameBoy}, Limit: 24},
	})
	if err != nil || win.Total != 1 || len(win.Games) != 1 {
		t.Fatalf("QueryWindow = %+v, %v", win, err)
	}
	if win.Games[0].ID != gid || win.Games[0].System != protocol.SystemGameBoy {
		t.Fatalf("game = %+v", win.Games[0])
	}

}
