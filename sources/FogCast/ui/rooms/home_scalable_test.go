package rooms

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestHomeScalableShowsConsoleShelfAndCatalogRoute(t *testing.T) {
	fake := &fakeLocalCores{
		cores: []localcores.Core{
			{PackageID: coreZXID, CoreID: "fes.zx81", Name: "Sinclair ZX81", Needs: "none", Launchable: true},
			{PackageID: coreZXID, CoreID: "mister.gameboy", Name: "Game Boy", Needs: "none", Launchable: true},
			{PackageID: coreZXID, CoreID: "mister.megadrive", Name: "Sega Mega Drive", Needs: "none", Launchable: true},
		},
	}
	r := newRoom(t, examplePack(t, "example.fes-cores"), Options{
		Local:       fake,
		Catalog:     &fakeCatalogSvc{},
		Services:    &fakeServices{},
		ReleaseOnly: true,
		Released:    testReleased,
		Width:       1280,
		Height:      720,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Consoles & Handhelds") && strings.Contains(frameText(f), "Get More")
	})

	// Moving down from the Computers row selects the first console tile (mister.gameboy).
	if !r.Input("down") {
		t.Fatal("expected down from Computers row to focus Consoles & Handhelds")
	}
	r.Step(time.Now())
	dest := r.Destination()
	if dest.Kind != KindFamily || dest.RoomID != "example.console" || dest.CoreID != "mister.gameboy" {
		t.Fatalf("console tile destination = %+v", dest)
	}

	// Moving right reaches mister.megadrive.
	if !r.Input("right") {
		t.Fatal("expected right inside console row")
	}
	r.Step(time.Now())
	dest = r.Destination()
	if dest.Kind != KindFamily || dest.RoomID != "example.console" || dest.CoreID != "mister.megadrive" {
		t.Fatalf("second console tile destination = %+v", dest)
	}

	// Header route includes "Get More" -> example.catalog.
	if !r.Input("header") {
		t.Fatal("expected header focus")
	}
	r.Step(time.Now())
	dest = r.Destination()
	// First item in ReleaseOnly + Catalog header is Settings; right reaches Get More.
	if !r.Input("right") {
		t.Fatal("expected right in header to reach Get More")
	}
	r.Step(time.Now())
	dest = r.Destination()
	if dest.Kind != KindRoom || dest.RoomID != "example.catalog" || dest.Label != "Get More" {
		t.Fatalf("catalog header route destination = %+v", dest)
	}
}
