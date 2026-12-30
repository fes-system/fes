package catalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestGameKeyFoldsTitleAcrossSystems(t *testing.T) {
	for _, tc := range []struct{ left, right string }{
		{"Elite", "ELITE (1985)(Firebird)"},
		{"Legend of Zelda, The", "The Legend of Zelda"},
		{"Pokémon Red", "Pokemon Red [!]"},
		{"Bomb Jack", "Bomb-Jack"},
		{"Sonic the Hedgehog (USA, Europe) (Rev 1)", "sonic  the hedgehog"},
	} {
		left, right := catalog.GameKey(tc.left), catalog.GameKey(tc.right)
		if left == "" || left != right {
			t.Fatalf("GameKey(%q) = %q, GameKey(%q) = %q", tc.left, left, tc.right, right)
		}
	}
	if catalog.GameKey("Elite") == catalog.GameKey("Elite Dangerous") {
		t.Fatal("different titles share a game key")
	}
	if got := catalog.GameKey("(Demo) [b]"); got != "" {
		t.Fatalf("tag-only title key = %q", got)
	}
}

func TestQueryGamesByGameGroupsAcrossSystems(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	snes, err := store.BeginRootScan(ctx, catalog.Root{ID: "snes-main", System: protocol.SystemSNES, Path: "/games/snes"})
	if err != nil {
		t.Fatal(err)
	}
	mustObserve(t, snes, candidate("snes-tetris-usa", "Tetris (USA)", "tetris-us.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustObserve(t, snes, candidate("snes-tetris-japan", "Tetris (Japan)", "tetris-jp.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustObserve(t, snes, candidate("snes-alpha", "Alpha", "alpha.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustObserve(t, snes, candidate("snes-untitled-a", "(Demo)", "a.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustObserve(t, snes, candidate("snes-untitled-b", "[b]", "b.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustComplete(t, snes)
	gb, err := store.BeginRootScan(ctx, catalog.Root{ID: "gb-main", System: protocol.SystemGameBoy, Path: "/games/gb"})
	if err != nil {
		t.Fatal(err)
	}
	gbTetris := candidate("gb-tetris-world", "Tetris (World)", "tetris.gb", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
	gbTetris.System = protocol.SystemGameBoy
	mustObserve(t, gb, gbTetris, catalog.ChangeAdded)
	mustComplete(t, gb)

	page, err := store.QueryGames(ctx, catalog.Query{ByGame: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Games) != 4 {
		t.Fatalf("games = %+v", page.Games)
	}
	var tetris catalog.Game
	for _, game := range page.Games {
		if game.GameKey == "tetris" {
			tetris = game
		}
	}
	if tetris.ID == "" || tetris.VariantCount != 3 {
		t.Fatalf("tetris row = %+v", tetris)
	}

	window, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: catalog.Query{ByGame: true, Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if window.Total != 4 || len(window.Games) != 4 {
		t.Fatalf("window = %d %+v", window.Total, window.Games)
	}

	releases, err := store.GameReleases(ctx, "tetris", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, releases, []string{"gb-tetris-world", "snes-tetris-usa"})
	if releases[1].VariantCount != 2 {
		t.Fatalf("snes release = %+v", releases[1])
	}
	japanFirst, err := store.GameReleases(ctx, "tetris", []string{"japan"})
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, japanFirst, []string{"gb-tetris-world", "snes-tetris-japan"})
}

func TestQueryGamesByGameCursorPages(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	session, err := store.BeginRootScan(ctx, catalog.Root{ID: "snes-main", System: protocol.SystemSNES, Path: "/games/snes"})
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Alpha", "Bravo", "Charlie"} {
		mustObserve(t, session, candidate("snes-"+title, title+" (USA)", title+".sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
		mustObserve(t, session, candidate("snes-"+title+"-eu", title+" (Europe)", title+"-eu.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	}
	mustComplete(t, session)
	seen := []string{}
	cursor := ""
	for range 4 {
		page, err := store.QueryGames(ctx, catalog.Query{ByGame: true, Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, game := range page.Games {
			seen = append(seen, game.GameKey)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != 3 || seen[0] != "alpha" || seen[1] != "bravo" || seen[2] != "charlie" {
		t.Fatalf("paged keys = %v", seen)
	}
}

func TestGameReleasesBareMachineFallback(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	pkgID := strings.Repeat("a", 64)

	zx81, err := store.CreateCoreEntry(ctx, "Sinclair ZX81", "fes.zx81", pkgID)
	if err != nil {
		t.Fatal(err)
	}
	window, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: catalog.Query{ByGame: true, Limit: 10}})
	if err != nil {
		t.Fatal(err)
	}
	if len(window.Games) != 1 || window.Games[0].ID != zx81.GameID || window.Games[0].GameKey != "sinclair zx81" {
		t.Fatalf("by-game window = %+v", window.Games)
	}
	releases, err := store.GameReleases(ctx, "sinclair zx81", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, releases, []string{zx81.GameID})

	// When a scanned title shares the game_key, only the title release is returned.
	if _, err := store.CreateCoreEntry(ctx, "Tetris", "fes.zx81", pkgID); err != nil {
		t.Fatal(err)
	}
	snes, err := store.BeginRootScan(ctx, catalog.Root{ID: "snes-main", System: protocol.SystemSNES, Path: "/games/snes"})
	if err != nil {
		t.Fatal(err)
	}
	mustObserve(t, snes, candidate("snes-tetris-usa", "Tetris (USA)", "tetris-us.sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA), catalog.ChangeAdded)
	mustComplete(t, snes)

	tetrisReleases, err := store.GameReleases(ctx, "tetris", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, tetrisReleases, []string{"snes-tetris-usa"})
}

// Files of one system that hold one game are one release, whatever their names
// look like; an arcade set keeps its own.
func TestGameReleasesListsAGameOncePerSystem(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	scan := func(system protocol.System, candidates ...catalog.Candidate) {
		t.Helper()
		session, err := store.BeginRootScan(ctx, catalog.Root{ID: string(system), System: system, Path: "/games/" + string(system)})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range candidates {
			c.System = system
			mustObserve(t, session, c, catalog.ChangeAdded)
		}
		mustComplete(t, session)
	}
	scan("amiga",
		candidate("amiga-adf", "3D_Pool", "3D_Pool.adf", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA),
		candidate("amiga-zip", "3D Pool (Europe)", "3D Pool (Europe).zip", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA),
		candidate("amiga-broken", "3D-Pool (USA)", "3D-Pool (USA).zip", catalog.SourceKindRaw, catalog.SourceStateInvalid, fingerprintA))
	scan("arcade",
		candidate("arcade-a", "3D Pool", "a.mra", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA),
		candidate("arcade-b", "3D_Pool", "b.mra", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA))
	releases, err := store.GameReleases(ctx, "3d pool", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, releases, []string{"amiga-zip", "arcade-a", "arcade-b"})
	copies, err := store.GameCopies(ctx, "amiga", "3d pool", nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, copies, []string{"amiga-zip", "amiga-adf"})
}
