package rooms

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/gfx"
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

// A disc is filed under PC Engine CD, which the PC Engine core plays though
// its catalog entry lists HuCard files only: the host streams the disc.
func TestHomeCountsTheDiscsAPCEngineStarts(t *testing.T) {
	svc := &scannedServices{}
	svc.setGames(scannedGame("disc", "pcecd"))
	local := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: corePongID, CoreID: "mister.fes-pce", Name: "PC Engine", Needs: "cartridge", Cartridge: true},
	}}
	r := loadHome(t, Options{Services: svc, Local: local, CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "mister.fes-pce", System: "pce", FamilyID: "pce", Label: "PC Engine", CoreClass: corecatalog.ClassConsole,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".pce", ".sgx"}}, Presentation: &corecatalog.PresentationV2{FamilyLabel: "PC Engine"}}}
	}})
	stepUntil(t, r, func(Frame) bool { return familyGames(t, r, "pce") == "1 game" })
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
	if len(reads) != 1 || !reflect.DeepEqual(reads[0].Query.Platforms, []string{"gb", "gbc"}) || !reads[0].Editions || reads[0].Limit != 1 {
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

// tileLine is the text in the bottom line of the SYSTEMS wall's first tile,
// left to right. It fails when the tile cuts one short.
func tileLine(t *testing.T, f Frame) []string {
	t.Helper()
	i := slices.IndexFunc(f.Hits, func(h Hit) bool { return h.ID == "tile:1" })
	if i < 0 {
		return nil
	}
	tile, line := f.Hits[i], []Op(nil)
	for _, op := range f.Ops {
		if op.Kind == OpText && op.Text != "" && op.X >= tile.X && op.X <= tile.X+tile.W && op.Y >= tile.Y+tile.H*3/4 && op.Y < tile.Y+tile.H {
			line = append(line, op)
		}
	}
	slices.SortFunc(line, func(a, b Op) int { return cmp.Compare(a.X, b.X) })
	var texts []string
	for _, op := range line {
		if w := gfx.MeasureTextWeight(op.Text, op.Size, op.Face); op.MaxW > 0 && w > op.MaxW {
			t.Errorf("%q is %d wide in a place of %d", op.Text, w, op.MaxW)
		}
		texts = append(texts, op.Text)
	}
	return texts
}

// A tile never cuts its game count short: "1..." for 120 games would be
// another number. Without room for the words it has the number alone. The
// origin has a band of its own, so it never takes the count's place.
func TestHomeTileShowsItsWholeCount(t *testing.T) {
	for _, tc := range []struct {
		class string
		games int
		want  []string
	}{
		{"handheld", 0, []string{"No games"}},
		{"handheld", 1, []string{"1 game"}},
		{"handheld", 9999, []string{"9999"}},
		{"handheld", 12345, []string{"12345"}},
		{"computer", 0, []string{"No games"}},
		{"computer", 12, []string{"12 games"}},
		{"computer", 1234, []string{"1234"}},
	} {
		t.Run(fmt.Sprintf("%s with %d", tc.class, tc.games), func(t *testing.T) {
			games := make([]hostclient.Game, tc.games)
			for i := range games {
				if tc.class == "handheld" {
					games[i] = scannedGame(fmt.Sprintf("gb-%d", i), "gb")
				} else {
					games[i] = titleEntry(fmt.Sprintf("apple-%d", i), "fes.apple2")
				}
			}
			svc := &scannedServices{}
			svc.setGames(games...)
			r := newRoom(t, examplePack(t, "example.home"), Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore, {CoreID: "fes.apple2", PackageID: coreZXID, Name: "Apple II", ABI: "fes.computer", Launchable: true}}}, CorePresentations: presentationsWithGameBoy, Width: 1280, Height: 720, ReducedMotion: true})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			r.Input("filter_next")
			if tc.class == "handheld" {
				for _, key := range []string{"left", "down", "down"} {
					r.Input(key)
				}
			}
			var got []string
			stepUntil(t, r, func(f Frame) bool {
				got = tileLine(t, f)
				return len(got) > 0
			})
			if !slices.Equal(got, tc.want) {
				t.Fatalf("the tile says %q, want %q", got, tc.want)
			}
		})
	}
}

// Once two models of a family are installed, each tile counts the games its
// own page lists: those set up for it and the folder games it plays.
func TestHomeCountsAModelsOwnGames(t *testing.T) {
	model := func(id, name string, extensions ...string) corecatalog.CoreV2 {
		return corecatalog.CoreV2{CoreID: id, System: "amiga", FamilyID: "fes.amiga", Label: "Amiga " + name, CoreClass: corecatalog.ClassComputer,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: extensions}, Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Mark: name, Model: name, Maker: "Commodore"}}
	}
	installed := func(id string) localcores.Core {
		return localcores.Core{PackageID: coreZXID, CoreID: id, Name: id, ABI: "fes.computer", Needs: "none", Launchable: true, Cartridge: true}
	}
	svc := &scannedServices{failures: []error{errors.New("busy")}}
	svc.setGames(titleEntry("a500-one", "fes.amiga"), titleEntry("a500-two", "fes.amiga"), titleEntry("a1200-one", "fes.amiga-1200"),
		scannedGame("folder", "amiga"), scannedGame("disc", "amiga-cd32"))
	r := newRoom(t, examplePack(t, "example.home"), Options{Width: 1280, Height: 720, StorePath: filepath.Join(t.TempDir(), "home.state.json"), Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{installed("fes.amiga"), installed("fes.amiga-1200"), installed("fes.amiga-cd32")}},
		CorePresentations: func() []corecatalog.CoreV2 {
			return []corecatalog.CoreV2{model("fes.amiga", "A500", ".adf"), model("fes.amiga-1200", "A1200", ".adf"), model("fes.amiga-cd32", "CD32", ".iso", ".cue")}
		}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	r.Input("filter_next")
	want := map[string]string{"fes.amiga": "3 games", "fes.amiga-1200": "2 games", "fes.amiga-cd32": "1 game"}
	for range want {
		stepUntil(t, r, func(Frame) bool {
			d := r.Destination()
			return want[d.CoreID] != "" && d.Status == want[d.CoreID]
		})
		delete(want, r.Destination().CoreID)
		r.Input("right")
	}
}
