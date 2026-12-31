package catalog_test

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestQueryWindowLargeLibraryBucketsAndGroupedEditions(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	root := catalog.Root{ID: "md-main", System: protocol.SystemMegaDrive, Path: "/games/md"}
	scan, err := store.BeginRootScan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	// Seed 1,500 Mega Drive titles across #, A..Z plus grouped multi-region editions for Sonic.
	const totalRaw = 1500
	for i := 0; i < totalRaw; i++ {
		var prefix string
		if i < 20 {
			prefix = fmt.Sprintf("3D Title %03d", i)
		} else {
			letter := byte('A' + ((i - 20) % 26))
			prefix = fmt.Sprintf("%c Game %04d", letter, i)
		}
		c := candidate(fmt.Sprintf("md-%04d", i), prefix, fmt.Sprintf("%04d.md", i), catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
		c.System = protocol.SystemMegaDrive
		mustObserve(t, scan, c, catalog.ChangeAdded)
	}
	// Add 2 extra region editions that group with Sonic (canonical title "Mega Sonic").
	for _, ed := range []struct {
		id, title, rel string
	}{
		{"md-sonic-usa", "Mega Sonic (USA)", "sonic-usa.md"},
		{"md-sonic-eur", "Mega Sonic (Europe)", "sonic-eur.md"},
		{"md-sonic-jpn", "Mega Sonic (Japan)", "sonic-jpn.md"},
	} {
		c := candidate(ed.id, ed.title, ed.rel, catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
		c.System = protocol.SystemMegaDrive
		mustObserve(t, scan, c, catalog.ChangeAdded)
	}
	mustComplete(t, scan)

	page, err := store.QueryWindow(ctx, catalog.WindowQuery{
		Query: catalog.Query{Platforms: []protocol.System{protocol.SystemMegaDrive}, Limit: 24},
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != totalRaw+3 {
		t.Fatalf("total = %d, want %d", page.Total, totalRaw+3)
	}
	if len(page.Games) != 24 {
		t.Fatalf("len(games) = %d, want 24", len(page.Games))
	}
	if page.LetterOffsets["#"] != 0 {
		t.Fatalf("# bucket offset = %d, want 0", page.LetterOffsets["#"])
	}
	if page.LetterOffsets["A"] != 20 {
		t.Fatalf("A bucket offset = %d, want 20", page.LetterOffsets["A"])
	}
	if _, ok := page.LetterOffsets["M"]; !ok {
		t.Fatal("missing M bucket in LetterOffsets")
	}

	pageOf24 := catalog.Query{Platforms: []protocol.System{protocol.SystemMegaDrive}, Limit: 24}
	// Jump directly to "M".
	mPage, err := store.QueryWindow(ctx, catalog.WindowQuery{
		Query:  catalog.Query{Platforms: []protocol.System{protocol.SystemMegaDrive}, Limit: 24},
		Letter: "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	if mPage.Offset != page.LetterOffsets["M"] || len(mPage.Games) == 0 {
		t.Fatalf("jump to M = offset %d (want %d), len %d", mPage.Offset, page.LetterOffsets["M"], len(mPage.Games))
	}
	if catalog.LetterBucket(mPage.Games[0].Title) != "M" {
		t.Fatalf("first title at M = %q", mPage.Games[0].Title)
	}

	// Around finds a game's page wherever it is, and Offset stands without it.
	last := page.Total - 1
	lastPage, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: pageOf24, Offset: last})
	if err != nil || len(lastPage.Games) != 1 {
		t.Fatalf("last game = %+v, %v", lastPage.Games, err)
	}
	around, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: pageOf24, Around: lastPage.Games[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if around.Offset != last/24*24 || len(around.Games) != last%24+1 || around.Games[last%24].ID != lastPage.Games[0].ID {
		t.Fatalf("page around the last game = offset %d, %d games", around.Offset, len(around.Games))
	}
	absent, err := store.QueryWindow(ctx, catalog.WindowQuery{Query: pageOf24, Offset: 48, Around: "md-absent"})
	if err != nil || absent.Offset != 48 || len(absent.Games) != 24 {
		t.Fatalf("page around an absent game = offset %d, %d games, %v", absent.Offset, len(absent.Games), err)
	}

	past, err := store.QueryWindow(ctx, catalog.WindowQuery{Offset: math.MaxInt})
	if err != nil || len(past.Games) != 0 || past.Total != page.Total {
		t.Fatalf("window past the end = %d games of %d, %v", len(past.Games), past.Total, err)
	}

	// Verify grouped mode collapses the 3 Mega Sonic editions into 1 row with VariantCount == 3.
	grouped, err := store.QueryWindow(ctx, catalog.WindowQuery{
		Query: catalog.Query{
			Platforms: []protocol.System{protocol.SystemMegaDrive},
			Text:      "Mega Sonic",
			Grouped:   true,
			Limit:     24,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if grouped.Total != 1 || len(grouped.Games) != 1 || grouped.Games[0].VariantCount != 3 {
		t.Fatalf("grouped = total=%d games=%+v", grouped.Total, grouped.Games)
	}
}

func TestShelfCountsMatchTheListedGames(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	for _, id := range []string{"md-here", "md-gone"} {
		scan, err := store.BeginRootScan(ctx, catalog.Root{ID: id, System: protocol.SystemMegaDrive, Path: "/games/" + id})
		if err != nil {
			t.Fatal(err)
		}
		c := candidate(id+"-1", "Game "+id, "1.md", catalog.SourceKindRaw, catalog.SourceStateAvailable, fingerprintA)
		c.System = protocol.SystemMegaDrive
		mustObserve(t, scan, c, catalog.ChangeAdded)
		mustComplete(t, scan)
	}
	check := func(online int) {
		t.Helper()
		games, err := store.Games(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var want catalog.ShelfCounts
		for _, game := range games {
			want.Total++
			if game.LibraryID != catalog.BuiltinLibraryID && game.Kind != catalog.SourceKindBuiltin {
				want.User++
				if game.RootOnline {
					want.Online++
				}
			}
		}
		got, err := store.ShelfCounts(ctx)
		if err != nil || got != want || got.User != 2 || got.Online != online {
			t.Fatalf("counts = %+v, %v, want %+v with %d online", got, err, want, online)
		}
	}
	check(2)
	if _, err := store.MarkRootOffline(ctx, catalog.Root{ID: "md-gone", System: protocol.SystemMegaDrive, Path: "/games/md-gone"}, "not mounted"); err != nil {
		t.Fatal(err)
	}
	check(1)

	// A removed core entry keeps its row for its saves, but it isn't listed.
	entry, err := store.CreateCoreEntry(ctx, "Pong", "fes.pong", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.ShelfCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveCoreEntry(ctx, entry.GameID); err != nil {
		t.Fatal(err)
	}
	if after, err := store.ShelfCounts(ctx); err != nil || after.Total != before.Total-1 {
		t.Fatalf("counts after removing the entry = %+v, %v, before %+v", after, err, before)
	}
}
