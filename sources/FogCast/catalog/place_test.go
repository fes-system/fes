package catalog_test

import (
	"context"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A game on both the card and a share is listed once, as the copy on the
// card; one whose share is off gives way to any release that can start.
func TestGroupedGamesPreferTheCardAndWhatCanStart(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	nas := catalog.Root{ID: "a-nas", System: protocol.SystemSNES, Path: catalog.NetworkShareMountDir + "/x/SNES"}
	card := catalog.Root{ID: "b-card", System: protocol.SystemSNES, Path: "/media/fat/games/SNES"}
	add := func(root catalog.Root, games ...catalog.Candidate) {
		t.Helper()
		session, err := store.BeginRootScan(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		for _, game := range games {
			mustObserve(t, session, game, catalog.ChangeAdded)
		}
		mustComplete(t, session)
	}
	add(nas, candidate("snes-a-sonic", "Sonic (USA)", "Sonic (USA).sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA),
		candidate("snes-a-mario", "Mario (USA)", "Mario (USA).sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA))
	add(card, candidate("snes-b-sonic", "Sonic (USA)", "Sonic (USA).sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA),
		candidate("snes-b-mario", "Mario (Japan)", "Mario (Japan).sfc", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA))

	list := func() []catalog.Game {
		t.Helper()
		page, err := store.QueryGames(ctx, catalog.Query{Grouped: true, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page.Games
	}
	assertGameIDs(t, list(), []string{"snes-a-mario", "snes-b-sonic"})
	releases, err := store.GameReleases(ctx, list()[1].GameKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, releases, []string{"snes-b-sonic"})
	variants, err := store.GamesInGroup(ctx, list()[1].GroupKey, 10)
	if err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, variants, []string{"snes-b-sonic", "snes-a-sonic"})

	if _, err := store.MarkRootOffline(ctx, nas, "off"); err != nil {
		t.Fatal(err)
	}
	assertGameIDs(t, list(), []string{"snes-b-mario", "snes-b-sonic"})
}
