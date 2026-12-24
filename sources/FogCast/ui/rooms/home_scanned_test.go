package rooms

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// scannedServices records the library windows Home reads and fails the first
// ones. The families probe reads none but the scanned cartridges' totals.
type scannedServices struct {
	homeServices
	failures []error
	reads    []GameWindowQuery
}

func (s *scannedServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	s.mu.Lock()
	s.reads = append(s.reads, q)
	var err error
	if n := len(s.reads); n <= len(s.failures) {
		err = s.failures[n-1]
	}
	s.mu.Unlock()
	if err != nil {
		return GameWindowPage{}, err
	}
	return fallbackQueryWindow(ctx, &s.fakeServices, q, 1<<20)
}

func (s *scannedServices) windows() []GameWindowQuery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reads)
}

func (s *scannedServices) setGames(games ...hostclient.Game) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.games = games
}

func scannedGame(id, system string) hostclient.Game {
	return hostclient.Game{ID: id, Title: id, System: system, RootOnline: true, State: "available"}
}

func presentationsWithGameBoy() []corecatalog.CoreV2 {
	out := append(coreinfotest.Cores(), gameBoyPresentations()...)
	coreinfo.SortPresented(out)
	return out
}

var gameBoyCore = localcores.Core{PackageID: coreZXID, CoreID: "mister.gameboy", Name: "Game Boy", Needs: "none", Launchable: true, Cartridge: true}

// familyGames is a family's game count line, "" while it is unknown.
func familyGames(t *testing.T, r *Instance, id string) string {
	t.Helper()
	fn, err := r.L.LoadString(fmt.Sprintf(`local F = require("families")
		for _, f in ipairs(F.list) do
			if f.id == %q then return F.games(f) or "" end
		end
		error("no family " .. %q)`, id, id))
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.callRet(fn, r.budget.Input)
	if err != nil {
		t.Fatal(err)
	}
	return lua.LVAsString(v)
}

// A kit core that boots a cartridge image has the scanned games of every
// system it plays, as its own screen lists them; an installed core that takes
// no cartridge has not. Home does not say a machine has no games before it
// knows the kit's cores.
func TestHomeCountsTheScannedCartridgesAKitCoreStarts(t *testing.T) {
	svc := &scannedServices{}
	svc.setGames(titleEntry("zx81-game", "fes.zx81"), scannedGame("gb-a", "gb"), scannedGame("gb-b", "gb"),
		scannedGame("gbc-a", "gbc"), scannedGame("gba-a", "gba"), scannedGame("sms-a", "sms"))
	held := blockingLocalCores{fakeLocalCores: &fakeLocalCores{cores: []localcores.Core{
		gameBoyCore, {PackageID: corePongID, CoreID: "fes.sms", Name: "SMS", Needs: "none", Launchable: true},
	}}, release: make(chan struct{})}
	r := loadHome(t, Options{Services: svc, Local: held, CorePresentations: presentationsWithGameBoy})
	stepUntil(t, r, func(Frame) bool { return familyGames(t, r, "zx81") == "1 game" })
	for _, id := range []string{"mister-gameboy", "fes.sms"} {
		if got := familyGames(t, r, id); got != "" {
			t.Fatalf("%s before the kit's cores are known: %q", id, got)
		}
	}
	close(held.release)
	stepUntil(t, r, func(Frame) bool {
		got := familyGames(t, r, "mister-gameboy")
		if got != "" && got != "3 games" {
			t.Fatalf("Game Boy = %q", got)
		}
		return got != ""
	})
	if got := familyGames(t, r, "fes.sms"); got != "No games yet" {
		t.Fatalf("a core that takes no cartridge = %q", got)
	}
	reads := svc.windows()
	if len(reads) != 1 || !reflect.DeepEqual(reads[0].Query.Platforms, []string{"gb", "gbc"}) || reads[0].Editions || reads[0].Limit != 1 {
		t.Fatalf("scanned game reads %+v", reads)
	}
	for i := 0; i < 40 && r.Destination().Label != "Game Boy"; i++ {
		r.Input("right")
	}
	if d := r.Destination(); d.Label != "Game Boy" || d.Status != "3 games" || !slices.Contains(d.Details, "In your library: 3 games") {
		t.Fatalf("Game Boy tile %+v", d)
	}

	// Games copied to the kit while another room was open.
	svc.setGames(scannedGame("gb-a", "gb"), scannedGame("gbc-a", "gbc"))
	r.Resume()
	stepUntil(t, r, func(Frame) bool { return familyGames(t, r, "mister-gameboy") == "2 games" })
	svc.setGames()
	r.Resume()
	stepUntil(t, r, func(Frame) bool { return familyGames(t, r, "mister-gameboy") == "No games yet" })
}

// Core entries and scanned games are both a machine's games.
func TestHomeAddsScannedCartridgesToCoreEntries(t *testing.T) {
	svc := &scannedServices{}
	svc.setGames(titleEntry("made-here", "mister.gameboy"), scannedGame("gb-a", "gb"))
	r := loadHome(t, Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: presentationsWithGameBoy})
	stepUntil(t, r, func(Frame) bool { return familyGames(t, r, "mister-gameboy") == "2 games" })
}

// A failed read of the scanned games leaves that machine's count unknown and
// every other as it is. Home tries again when the failure may pass.
func TestHomeKeepsAFailedScannedCountUnknown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		reads int
		want  string
	}{
		{"timeout", context.DeadlineExceeded, 2, "1 game"},
		{"permanent", errors.New("invalid JSON"), 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &scannedServices{failures: []error{tc.err}}
			svc.setGames(titleEntry("zx81-game", "fes.zx81"), scannedGame("gb-a", "gb"))
			r := loadHome(t, Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: presentationsWithGameBoy})
			stepHomeRetryUntil(t, r, func() bool { return len(svc.windows()) == 1 && familyGames(t, r, "zx81") == "1 game" })
			if got := familyGames(t, r, "mister-gameboy"); got != "" {
				t.Fatalf("after a failed read %q", got)
			}
			stepHomeRetryFor(t, r, 150) // 15 simulated seconds, past all retry delays.
			if n, got := len(svc.windows()), familyGames(t, r, "mister-gameboy"); n != tc.reads || got != tc.want {
				t.Fatalf("%d reads, count %q; want %d and %q", n, got, tc.reads, tc.want)
			}
			if got := familyGames(t, r, "zx81"); got != "1 game" {
				t.Fatalf("another machine's count = %q", got)
			}
		})
	}
}
