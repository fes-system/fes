package rooms

import (
	"context"
	"testing"
	"time"
)

type fakeStarterCatalogSvc struct {
	*fakeCatalogSvc
	starter []string
}

func (f *fakeStarterCatalogSvc) InstallStarterGame(_ context.Context, sourceID, gameID string) (CatalogJobItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starter = append(f.starter, sourceID+":"+gameID)
	return CatalogJobItem{ID: "job-9", Kind: "starter-game", TargetID: gameID, Phase: "queued"}, nil
}

func TestCatalogSnapshotCarriesFirmwareAndStarterGames(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.catalog"), Options{Catalog: &fakeCatalogSvc{}, Index: NewIndex(Examples())})
	r.L.SetGlobal("snap", r.catalogSnapshotTable(CatalogSnapshot{
		CanInstallStarterGames: true,
		Cores: []CatalogCoreItem{
			{CoreID: "fes.atari-st", Firmware: []CatalogFirmwareItem{{ID: "emutos-192us", Kind: "firmware", Name: "EmuTOS", Licence: "GPL-2.0-or-later"}}},
			{CoreID: "fes.c64", FirmwareFile: "the C64 KERNAL, BASIC and character ROMs"},
		},
		StarterGames: []CatalogStarterGameItem{{SourceID: "official", ID: "thwaite", Name: "Thwaite", System: "nes", Author: "Damian Yerrick", Licence: "GPL-3.0-or-later", Size: 60000}},
	}))
	if err := r.L.DoString(`
assert(snap.can_install_starter_games == true)
assert(#snap.cores[1].firmware == 1 and snap.cores[1].firmware[1].name == "EmuTOS")
assert(snap.cores[1].firmware[1].licence == "GPL-2.0-or-later")
assert(#snap.cores[2].firmware == 0 and snap.cores[2].firmware_file ~= "")
local g = snap.starter_games[1]
assert(g.id == "thwaite" and g.system == "nes" and g.author == "Damian Yerrick" and g.size == 60000)
`); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogInstallStarterGame(t *testing.T) {
	for _, tc := range []struct {
		name string
		svc  CatalogService
		want string
	}{
		{"kit installs starter games", &fakeStarterCatalogSvc{fakeCatalogSvc: &fakeCatalogSvc{}}, "ok"},
		{"service without starter games", &fakeCatalogSvc{}, "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pack := memPack(t, "test.catalog-starter", `
function load()
  catalog.install_starter_game("official", "thwaite", function(job, err)
    if err == nil and job.id == "job-9" and job.kind == "starter-game" then log("ok") else log("refused") end
  end)
end
function draw() gfx.clear("#000000") end
`, nil)
			inst, err := New(pack, withPresentations(Options{Width: 640, Height: 360, Catalog: tc.svc}))
			if err != nil {
				t.Fatal(err)
			}
			defer inst.Close()
			if err := inst.Load(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				inst.Step(time.Now())
				if inst.Err() != nil {
					t.Fatal(inst.Err())
				}
				for _, line := range inst.Logs() {
					if line == "ok" || line == "refused" {
						if line != tc.want {
							t.Fatalf("got %s, want %s", line, tc.want)
						}
						return
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("install_starter_game never answered")
		})
	}
}
