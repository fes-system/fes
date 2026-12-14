package rooms

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

type signalingLocalCores struct {
	cores   []localcores.Core
	started chan struct{}
}

func (f *signalingLocalCores) List(context.Context) ([]localcores.Core, error) {
	f.started <- struct{}{}
	return append([]localcores.Core(nil), f.cores...), nil
}

type gatedCatalogService struct {
	*fakeCatalogSvc
	release <-chan struct{}
}

func (f *gatedCatalogService) Snapshot(ctx context.Context, refresh bool) (CatalogSnapshot, error) {
	select {
	case <-f.release:
		return f.fakeCatalogSvc.Snapshot(ctx, refresh)
	case <-ctx.Done():
		return CatalogSnapshot{}, ctx.Err()
	}
}

func TestConsoleRoomWindowedGridListJumpAndFilters(t *testing.T) {
	var games []hostclient.Game
	for i := 0; i < 500; i++ {
		letter := string(rune('A' + (i % 26)))
		games = append(games, hostclient.Game{
			ID:         fmt.Sprintf("md-%03d", i),
			Title:      fmt.Sprintf("%s Fighter %03d", letter, i),
			System:     "megadrive",
			State:      "available",
			RootOnline: true,
			Launchable: true,
			Favorite:   i%10 == 0,
			PlayCount:  int64((i % 4) / 3),
		})
	}
	svc := &windowedFakeServices{fakeServices: fakeServices{games: games}}
	local := &fakeLocalCores{cores: []localcores.Core{{PackageID: coreZXID, CoreID: "mister.megadrive", Name: "Mega Drive", Launchable: true}}}
	r := newRoom(t, examplePack(t, "example.console"), Options{
		Services:      svc,
		Local:         local,
		InitialCoreID: "mister.megadrive",
		Width:         1280,
		Height:        720,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool {
		return r.Destination().Kind == KindGame && r.Destination().GameID != ""
	})
	if len(svc.winQueries) == 0 || svc.winQueries[0].Limit != 24 {
		t.Fatalf("expected initial 24-row window query, got %+v", svc.winQueries)
	}

	// Jump forward across letters via page_right -> "B..."
	r.Input("page_right")
	stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(r.Destination().Label, "B ") || strings.Contains(frameText(f), "B Fighter")
	})

	// Toggle view mode to dense list.
	if !r.Input("menu") {
		t.Fatal("expected menu command to toggle Grid/List")
	}
	f := r.Step(time.Now())
	if !strings.Contains(frameText(f), "500 games  ·  List") {
		t.Fatalf("expected List header indicator, got %q", frameText(f))
	}

	// Activate Favorites filter chip and confirm query uses FavoritesOnly.
	r.Activate("filter:2")
	stepUntil(t, r, func(Frame) bool {
		svc.muWin.Lock()
		defer svc.muWin.Unlock()
		return len(svc.winQueries) >= 3 && svc.winQueries[len(svc.winQueries)-1].FavoritesOnly
	})
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
}

func TestConsoleRoomSaturnBIOSAndEditionPickerAndEmptyFolders(t *testing.T) {
	saturnGames := []hostclient.Game{
		{
			ID:           "sat-nights",
			Title:        "NiGHTS into Dreams (USA)",
			System:       "saturn",
			State:        "available",
			RootOnline:   true,
			Launchable:   true,
			VariantCount: 2,
			Variants: []hostclient.Game{
				{ID: "sat-nights", Title: "NiGHTS into Dreams (USA)", System: "saturn", Region: "USA", State: "available", RootOnline: true, Launchable: true},
				{ID: "sat-nights-jpn", Title: "NiGHTS into Dreams (Japan)", System: "saturn", Region: "Japan", State: "available", RootOnline: true, Launchable: true},
			},
		},
	}
	catSvc := &fakeCatalogSvc{
		snap: CatalogSnapshot{
			Cores: []CatalogCoreItem{
				{
					SourceID:           "official",
					CoreID:             "mister.saturn",
					System:             "saturn",
					Label:              "Sega Saturn",
					CoreClass:          "console",
					SupportsSaves:      true,
					RequiresMedia:      false,
					SystemMenuLabel:    "Start Sega Saturn System Menu",
					Status:             "ready",
					Installed:          true,
					InstalledPackageID: coreZXID,
				},
			},
		},
	}
	svc := &windowedFakeServices{fakeServices: fakeServices{games: saturnGames}}
	r := newRoom(t, examplePack(t, "example.console"), Options{
		Services:      svc,
		Catalog:       catSvc,
		InitialCoreID: "mister.saturn",
		Width:         1280,
		Height:        720,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	// First item should be the synthetic BIOS menu as KindCore.
	stepUntil(t, r, func(Frame) bool {
		return r.Destination().Kind == KindCore && r.Destination().Label == "Start Sega Saturn System Menu"
	})

	// Wait for windowed game list to render alongside the synthetic BIOS entry, then move right to NiGHTS.
	f := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "NiGHTS into Dreams")
	})
	r.Input("right")
	stepUntil(t, r, func(Frame) bool {
		return r.Destination().Kind == KindGame && r.Destination().GameID == "sat-nights"
	})
	f = r.Step(time.Now())
	if !strings.Contains(frameText(f), "Core supports battery SRAM") {
		t.Fatalf("expected core capability wording, got %q", frameText(f))
	}
	if !strings.Contains(frameText(f), "2 editions") {
		t.Fatalf("expected '2 editions' badge, got %q", frameText(f))
	}
	if !r.Input("select") {
		t.Fatal("expected select to open edition picker")
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Choose Edition") })
	r.Input("down")
	r.Input("select")
	stepUntil(t, r, func(Frame) bool {
		return r.Destination().GameID == "sat-nights-jpn"
	})

	// Empty library shows suggested folders.
	empty := newRoom(t, examplePack(t, "example.console"), Options{
		Services:      &windowedFakeServices{},
		InitialCoreID: "mister.megadrive",
		Width:         1280,
		Height:        720,
	})
	if err := empty.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, empty, func(f Frame) bool {
		return strings.Contains(frameText(f), "Genesis, MegaDrive, MD")
	})
}

func TestConsoleCatalogCompatibilityDoesNotBlockInstalledKitCore(t *testing.T) {
	local := &signalingLocalCores{
		cores: []localcores.Core{{
			CoreID: "mister.saturn", PackageID: coreZXID,
			Name: "Installed Saturn", Launchable: true,
		}},
		started: make(chan struct{}, 1),
	}
	releaseCatalog := make(chan struct{})
	catalog := &gatedCatalogService{
		fakeCatalogSvc: &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{{
			SourceID: "official", CoreID: "mister.saturn", System: "saturn",
			Label: "Published Saturn", SupportsSaves: true, RequiresMedia: false,
			SystemMenuLabel: "Start Sega Saturn System Menu", Status: "incompatible-runtime",
			Installed: true, InstalledPackageID: coreZXID,
		}}}},
		release: releaseCatalog,
	}
	r := newRoom(t, examplePack(t, "example.console"), Options{
		Local: local, Catalog: catalog, InitialCoreID: "mister.saturn",
		Width: 1280, Height: 720,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-local.started:
	case <-time.After(5 * time.Second):
		t.Fatal("kit core inventory did not start")
	}
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Kind == KindCore && d.CoreLaunchable && d.PackageID == coreZXID
	})
	close(releaseCatalog)
	stepUntil(t, r, func(Frame) bool {
		d := r.Destination()
		return d.Kind == KindCore && d.Kicker == "Published Saturn"
	})
	if d := r.Destination(); !d.CoreLaunchable || d.PackageID != coreZXID {
		t.Fatalf("catalog status blocked installed kit package: %+v", d)
	}
}
