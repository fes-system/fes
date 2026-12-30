package fogcast

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
)

type countingVideoReadinessCatalog struct {
	*catalog.Store
	lists, reads int
	damaged      string
}

func (c *countingVideoReadinessCatalog) CoreVideoParts(ctx context.Context) ([]catalog.CoreVideoPart, error) {
	c.lists++
	return c.Store.CoreVideoParts(ctx)
}

func (c *countingVideoReadinessCatalog) ReadCoreVideoPart(ctx context.Context, id string) (expansion.Asset, error) {
	c.reads++
	if id == c.damaged {
		return expansion.Asset{}, catalog.ErrInvalidCoreVideoPart
	}
	return c.Store.ReadCoreVideoPart(ctx, id)
}

func TestVideoReadinessMatchesExactShellAndCurrentProfile(t *testing.T) {
	ctx := context.Background()
	raw, _, assets := libraryVideoFixture(t)
	s, _, entry, _ := newCoreEntryLaunchFixture(t, raw, "Video")
	second, err := s.CreateCoreEntry(ctx, "Second title", entry.PackageID)
	if err != nil {
		t.Fatal(err)
	}
	store := &countingVideoReadinessCatalog{Store: s.catalog.(*catalog.Store)}
	s.catalog = store
	check := func(want bool) {
		t.Helper()
		store.lists, store.reads = 0, 0
		got, err := s.CoreCompositions(ctx, []string{entry.GameID, second.GameID})
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{entry.GameID, second.GameID} {
			if comp := got[id]; !comp.VideoRequired || comp.VideoReady != want {
				t.Fatalf("%s video readiness = %+v, want %v", id, comp, want)
			}
		}
		if store.lists != 1 || store.reads > 1 {
			t.Fatalf("listing reread shared video part: lists=%d reads=%d", store.lists, store.reads)
		}
	}
	// The shell draws Direct itself, whatever is installed or preferred.
	check(true)
	scanlines := importVideoFixture(t, s, assets[1], "scanlines")
	check(true)
	foreign := assets[1].Manifest
	foreign.ShellPackageID, foreign.RecipeSHA256 = strings.Repeat("f", 64), strings.Repeat("9", 64)
	part, err := expansion.NewAsset(foreign, assets[1].Cart)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Store.ImportCoreVideoPart(ctx, part, "direct"); err != nil {
		t.Fatal(err)
	}
	// A damaged part for a different shell cannot affect this title.
	store.damaged = part.ID
	check(true)
	profile := "scanlines"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	check(true)
	importVideoFixture(t, s, assets[0], "direct")
	store.damaged = scanlines.PartID
	// An installed but damaged preferred part must not silently fall back.
	check(false)
	profile = "direct"
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{VideoProfile: &profile}); err != nil {
		t.Fatal(err)
	}
	check(true)
}
