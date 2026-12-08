package rooms

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestArcadeRoomMergesInstalledAndCatalogAndInstallsOnDemand(t *testing.T) {
	catSvc := &fakeCatalogSvc{
		snap: CatalogSnapshot{
			Cores: []CatalogCoreItem{
				{
					SourceID:           "official",
					CoreID:             "mister.arcade.galaga",
					Label:              "Galaga",
					Description:        "Namco 1981 arcade board.",
					CoreClass:          "arcade",
					Status:             "ready",
					Installed:          true,
					InstalledPackageID: coreZXID,
				},
				{
					SourceID:    "official",
					CoreID:      "mister.arcade.pacman",
					Label:       "Pac-Man",
					Description: "Namco 1980 arcade board.",
					CoreClass:   "arcade",
					Status:      "ready",
					Installed:   false,
				},
			},
		},
	}
	local := &fakeLocalCores{
		cores: []localcores.Core{
			{PackageID: coreZXID, CoreID: "mister.arcade.galaga", Name: "Galaga", Launchable: true},
		},
	}

	r := newRoom(t, examplePack(t, "example.arcade"), Options{
		Local:   local,
		Catalog: catSvc,
		Width:   1280,
		Height:  720,
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool {
		txt := frameText(f)
		return strings.Contains(txt, "Galaga") && strings.Contains(txt, "Pac-Man")
	})

	// First entry (alphabetical) is Galaga -> KindCore Ready.
	dest := r.Destination()
	if dest.Kind != KindCore || dest.CoreID != "mister.arcade.galaga" || !dest.CoreLaunchable {
		t.Fatalf("installed arcade destination = %+v", dest)
	}

	// Move down to Pac-Man -> uninstalled, pressing select triggers InstallCore.
	if !r.Input("down") {
		t.Fatal("expected down to focus Pac-Man")
	}
	r.Step(time.Now())
	if !r.Input("select") {
		t.Fatal("expected select to trigger on-demand install")
	}
	stepUntil(t, r, func(Frame) bool {
		catSvc.mu.Lock()
		defer catSvc.mu.Unlock()
		return len(catSvc.installed) == 1 && catSvc.installed[0] == "core:official:mister.arcade.pacman"
	})
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
}

func TestArcadeRoomDoesNotInstallNonReadyCatalogCore(t *testing.T) {
	catSvc := &fakeCatalogSvc{snap: CatalogSnapshot{Cores: []CatalogCoreItem{{
		SourceID: "official", CoreID: "mister.arcade.incompatible", Label: "Incompatible Arcade", CoreClass: "arcade",
		Status: "incompatible", StatusReason: "required interface is unavailable",
	}}}}
	r := newRoom(t, examplePack(t, "example.arcade"), Options{Catalog: catSvc, Width: 1280, Height: 720})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Incompatible Arcade") })
	// The room can report that no action was started while still consuming the
	// selection; the key assertion is that the catalog service is not called.
	_ = r.Input("select")
	r.Step(time.Now())
	catSvc.mu.Lock()
	defer catSvc.mu.Unlock()
	if len(catSvc.installed) != 0 {
		t.Fatalf("InstallCore called for non-ready core: %v", catSvc.installed)
	}
}
