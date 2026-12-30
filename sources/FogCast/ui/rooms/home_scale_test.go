package rooms

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// The scale fixture: 150 installed cores and 5,000 library titles, the
// size the plan sets for the GAMES / SYSTEMS Home and the system view.
const (
	scaleCoreCount  = 150
	scaleTitleCount = 5000
	// scaleBigCore holds the first scaleBigTitles titles, past the 2,000-row
	// family read, as a large tape archive would.
	scaleBigCore   = "scale.comp-00-a"
	scaleBigTitles = 2500
)

var scaleMakers = []string{
	"Acorn", "Amstrad", "Apple", "Atari", "Bandai", "Coleco", "Commodore", "Dragon Data",
	"Enterprise", "Fujitsu", "Mattel", "MSX", "NEC", "Nintendo", "Oric", "Philips",
	"Sega", "Sharp", "Sinclair", "SNK", "Sony", "Tandy", "Texas Instruments", "Thomson",
}

// scaleCores lists the fixture's cores in catalog order:
//   - 0-59: 20 computer families of three models each;
//   - 60-109: 50 consoles, a family each;
//   - 110-119: handhelds; 120-124: arcade boards;
//   - 125-149: MiSTer ports of consoles 60-84, each in a family of its own
//     with the native core's system.
func scaleCores() []corecatalog.CoreV2 {
	out := make([]corecatalog.CoreV2, 0, scaleCoreCount)
	add := func(i int, id, system, family, label, model string, class corecatalog.CoreClass, origin corecatalog.CoreOrigin) {
		out = append(out, corecatalog.CoreV2{
			CoreID: id, System: system, FamilyID: family, Label: label + " " + model,
			CoreClass: class, Origin: origin, Version: "1.0", License: "GPL-3.0-or-later",
			Presentation: &corecatalog.PresentationV2{
				FamilyLabel: label, Order: i, Mark: strings.ToUpper(model), Model: model,
				Media: "Cartridge", Maker: scaleMakers[i%len(scaleMakers)], Year: fmt.Sprint(1977 + i%20),
				Facts: []corecatalog.FactV2{{Label: "CPU", Value: "Z80"}, {Label: "Memory", Value: "64K"}},
			},
		})
	}
	for i := 0; i < 60; i++ {
		f := i / 3
		model := string(rune('a' + i%3))
		add(i, fmt.Sprintf("scale.comp-%02d-%s", f, model), fmt.Sprintf("comp%02d", f), fmt.Sprintf("comp-%02d", f),
			fmt.Sprintf("Computer %02d", f), strings.ToUpper(model), corecatalog.ClassComputer, corecatalog.OriginFESNative)
	}
	for i := 60; i < 110; i++ {
		add(i, fmt.Sprintf("scale.con-%02d", i), fmt.Sprintf("con%02d", i), fmt.Sprintf("con-%02d", i),
			fmt.Sprintf("Console %02d", i), "Base", corecatalog.ClassConsole, corecatalog.OriginFESNative)
	}
	for i := 110; i < 120; i++ {
		add(i, fmt.Sprintf("scale.hand-%02d", i), fmt.Sprintf("hand%02d", i), fmt.Sprintf("hand-%02d", i),
			fmt.Sprintf("Handheld %02d", i), "Base", corecatalog.ClassHandheld, corecatalog.OriginFESNative)
	}
	for i := 120; i < 125; i++ {
		add(i, fmt.Sprintf("scale.arcade-%02d", i), fmt.Sprintf("arcade%02d", i), fmt.Sprintf("arcade-%02d", i),
			fmt.Sprintf("Arcade board %02d", i), "Base", corecatalog.ClassArcade, corecatalog.OriginFESNative)
	}
	for i := 125; i < scaleCoreCount; i++ {
		native := i - 65
		add(i, fmt.Sprintf("mister.con-%02d", native), fmt.Sprintf("con%02d", native), fmt.Sprintf("mister-con-%02d", native),
			fmt.Sprintf("Console %02d port", native), "MiSTer", corecatalog.ClassConsole, corecatalog.OriginMiSTerPort)
	}
	return out
}

var scaleWords = []string{
	"Alpha", "Bravo", "Comet", "Delta", "Echo", "Falcon", "Gamma", "Harbour", "Ion",
	"Jet", "Kite", "Lunar", "Meteor", "Nova", "Orbit", "Pulsar", "Quasar", "Rocket",
	"Star", "Thunder", "Ultra", "Vector", "Wing", "Xenon", "Yonder", "Zephyr", "3D",
}

// scaleServices is a host with the fixture's library: a by-game window that
// pages on the host as the real one does, releases by game key, and every
// core's admitted computer.
type scaleServices struct {
	homeServices
	keys     []string                     // game keys by title
	byKey    map[string][]hostclient.Game // releases
	windowMu sync.Mutex
	windows  int
}

func newScaleServices(cores []corecatalog.CoreV2) *scaleServices {
	s := &scaleServices{byKey: map[string][]hostclient.Game{}}
	var games []hostclient.Game
	for i := 0; i < scaleTitleCount; i++ {
		core := cores[i%len(cores)].CoreID
		if i < scaleBigTitles {
			core = scaleBigCore
		}
		// One title in five is another release of an earlier game, so the
		// window has fewer games than titles and Play on lists several.
		n := i
		if i%5 == 4 {
			n = i - 3
		}
		// Titles start with every letter, and a few with a digit.
		title := fmt.Sprintf("%s %04d", scaleWords[n%len(scaleWords)], n)
		key := strings.ToLower(title)
		g := titleEntry(fmt.Sprintf("t%04d", i), core)
		g.Title, g.GameKey, g.Year = title, key, fmt.Sprint(1980+n%20)
		games = append(games, g)
		if _, ok := s.byKey[key]; !ok {
			s.keys = append(s.keys, key)
		}
		s.byKey[key] = append(s.byKey[key], g)
	}
	sort.Strings(s.keys)
	s.games = games
	for i, c := range cores {
		reason := ""
		if i%7 == 6 {
			reason = "Needs its system ROM"
		}
		s.computers = append(s.computers, computerEntry(c.CoreID, c.CoreID, reason))
	}
	s.recents = []hostclient.Game{games[0], games[2600], games[3001]}
	return s
}

func (s *scaleServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	s.windowMu.Lock()
	s.windows++
	s.windowMu.Unlock()
	if !q.ByGame {
		return fallbackQueryWindow(ctx, &s.fakeServices, q, 1<<20)
	}
	wanted := map[string]bool{}
	for _, id := range q.Query.CoreIDs {
		wanted[id] = true
	}
	var rows []hostclient.Game
	for _, key := range s.keys {
		releases := s.byKey[key]
		if q.FavoritesOnly || q.PlayedOnly {
			continue
		}
		if q.Query.Q != "" && !strings.Contains(key, strings.ToLower(q.Query.Q)) {
			continue
		}
		if len(wanted) > 0 {
			found := false
			for _, g := range releases {
				found = found || wanted[g.CoreID]
			}
			if !found {
				continue
			}
		}
		rows = append(rows, releases[0])
	}
	letters := map[string]int{}
	for i, g := range rows {
		bucket := "#"
		if c := strings.ToUpper(g.Title[:1]); c >= "A" && c <= "Z" {
			bucket = c
		}
		if _, ok := letters[bucket]; !ok {
			letters[bucket] = i
		}
	}
	total := len(rows)
	from := min(max(q.Offset, 0), total)
	if q.Letter != "" {
		from = letters[q.Letter]
	}
	to := min(from+q.Limit, total)
	return GameWindowPage{Games: rows[from:to], Total: total, Offset: from, LetterOffsets: letters}, nil
}

func (s *scaleServices) GameReleases(_ context.Context, key string) ([]hostclient.Game, error) {
	return s.byKey[key], nil
}

func scaleOptions(t testing.TB, width, height int) (Options, *scaleServices) {
	cores := scaleCores()
	svc := newScaleServices(cores)
	var local []localcores.Core
	for _, c := range cores {
		cartridge := c.CoreClass == corecatalog.ClassConsole || c.CoreClass == corecatalog.ClassHandheld
		local = append(local, localcores.Core{PackageID: coreZXID, CoreID: c.CoreID, Name: c.Label, Needs: "none", Launchable: true, Cartridge: cartridge})
	}
	return Options{
		Services: svc, Local: &fakeLocalCores{cores: local},
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
		Width:     width, Height: height,
		CorePresentations: func() []corecatalog.CoreV2 { return cores },
	}, svc
}

// scaleWork keeps the worst of each callback kind.
type scaleWork struct {
	meter workMeter
	phase string
	worst map[string]callWork
	// heavy counts the draws over heavyDraw and the longest run of them.
	heavy, run, longest map[string]int
	draws               map[string]int
}

// heavyDraw is the draw work the Home is held to in steady use, about the
// worst draw of the eight-core Home (TestHomeCallbackWorkCeiling).
const heavyDraw = 6800

func (w *scaleWork) take() {
	if w.worst == nil {
		w.worst = map[string]callWork{}
		w.heavy, w.run, w.longest, w.draws = map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
	}
	for _, c := range w.meter.calls {
		if c.kind == "draw" {
			w.draws[w.phase]++
			if c.instructions > heavyDraw {
				w.heavy[w.phase]++
				w.run[w.phase]++
				w.longest[w.phase] = max(w.longest[w.phase], w.run[w.phase])
			} else {
				w.run[w.phase] = 0
			}
		}
		key := w.phase + "/" + c.kind
		m := w.worst[key]
		m.instructions = max(m.instructions, c.instructions)
		m.ops = max(m.ops, c.ops)
		w.worst[key] = m
	}
	w.meter.calls = w.meter.calls[:0]
}

func (w *scaleWork) report() string {
	kinds := make([]string, 0, len(w.worst))
	for k := range w.worst {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	var b strings.Builder
	for _, k := range kinds {
		fmt.Fprintf(&b, "%-18s %7d instructions %4d ops\n", k, w.worst[k].instructions, w.worst[k].ops)
	}
	for _, p := range []string{"open", "games", "systems", "resume"} {
		fmt.Fprintf(&b, "%-8s %d of %d draws over %d, at most %d in a row\n", p, w.heavy[p], w.draws[p], heavyDraw, w.longest[p])
	}
	return b.String()
}

// check holds every callback kind under its ceiling of Lua instructions
// and the heavy draws to short runs: eight slow paints in a row retire a
// room, and one heavy draw is a whole page or wall being drawn afresh.
func (w *scaleWork) check(t *testing.T, ceilings map[string]uint64) {
	t.Helper()
	for key, m := range w.worst {
		kind := key[strings.Index(key, "/")+1:]
		c, ok := ceilings[kind]
		if !ok {
			t.Errorf("no ceiling for %s callbacks", kind)
			continue
		}
		if m.instructions > c {
			t.Errorf("%s: %d instructions, ceiling %d", key, m.instructions, c)
		}
	}
	for phase, n := range w.longest {
		if n > 3 {
			t.Errorf("%s: %d draws in a row over %d instructions", phase, n, heavyDraw)
		}
	}
}

func heapMB() float64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc) / (1 << 20)
}

// TestHomeAtScale tours the GAMES shelf and the SYSTEMS wall with 150 cores
// and 5,000 titles at both kit screen sizes and holds the worst callbacks
// under ceilings about 1.25x those measured (in the comments). Load and
// main run under the 250ms load budget; the rest under the frame budget.
func TestHomeAtScale(t *testing.T) {
	ceilings := map[string]uint64{
		"main":      22700, // 18130: systems and families over 150 cores
		"load":      23800, // 19033: the wall's first build
		"async":     20100, // 16077: 150 cores on the kit's shelf give 20 families a tile per model
		"update":    6050,  // 4847
		"draw":      23000, // 18417: a full wall page drawn afresh
		"on_input":  1375,  // 1097: a page turn onto rows already read
		"on_resume": 3400,  // 2704
		"check":     40,    // 26
	}
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			before := heapMB()
			opts, svc := scaleOptions(t, size[0], size[1])
			w := &scaleWork{phase: "open"}
			r := newRoom(t, examplePack(t, "example.home"), opts)
			r.work = &w.meter
			start := time.Now()
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			step := func() {
				r.Step(time.Now())
				if err := r.Err(); err != nil {
					t.Fatal(err)
				}
				w.take()
			}
			stepUntil(t, r, func(Frame) bool {
				w.take()
				return r.CheckGlobal(`require("families").settled()`) == nil
			})
			settle := time.Since(start)
			for i := 0; i < 10; i++ {
				step()
			}
			input := func(n int, cmd string) {
				for i := 0; i < n; i++ {
					r.Input(cmd)
					step()
				}
			}
			w.phase = "games"
			// GAMES: page right through 30 shelf pages, then back.
			// Presses are not held back for each page to arrive, as with a
			// held direction; page turns made while one loads still count.
			input(1, "down")
			input(150, "right")
			input(50, "left")
			want := map[int]string{1280: "201-210 of 4000", 1024: "201-208 of 4000"}[size[0]]
			stepUntil(t, r, func(f Frame) bool { return frameHas(f, want) })
			// X jumps a letter at a time from the focused game's.
			input(1, "sort")
			stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Bravo 0001") })
			input(25, "sort")
			stepUntil(t, r, func(f Frame) bool { return frameHas(f, "3D 0026") })
			input(1, "sort")
			stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Alpha 0000") && frameHas(f, "  149-") })
			// The class filters.
			input(1, "left")
			input(1, "left")
			input(6, "down")
			input(6, "up")
			w.phase = "systems"
			// SYSTEMS: each class, to the bottom of its wall and back.
			input(1, "filter_next")
			for c := 0; c < 5; c++ {
				input(1, "right")
				input(30, "down")
				input(30, "up")
				input(1, "left")
				input(1, "down")
			}
			w.phase = "resume"
			r.Resize(640, 360)
			step()
			r.Resize(size[0], size[1])
			step()
			r.Resume()
			stepUntil(t, r, func(Frame) bool {
				w.take()
				return r.CheckGlobal(`require("families").settled()`) == nil
			})
			after := heapMB()
			svc.windowMu.Lock()
			windows := svc.windows
			svc.windowMu.Unlock()
			queries := len(svc.recorded())
			t.Logf("settled in %v; %d window reads, %d library queries; heap %.1f MB -> %.1f MB\nworst callbacks:\n%s",
				settle, windows, queries, before, after, w.report())
			r.Close()
			w.check(t, ceilings)
		})
	}
}

// TestSystemViewAtScale opens the system view on the fixture's largest
// family (2,517 titles on one model, more than one library read holds) and on a
// console with a MiSTer port, scrolls its games to the end, changes model
// and opens About, holding the worst callbacks under ceilings.
func TestSystemViewAtScale(t *testing.T) {
	ceilings := map[string]uint64{
		"main":     17800, // 14211
		"load":     2050,  // 1622
		"async":    850,   // 661: a window of 50 titles
		"update":   40,    // 13
		"draw":     11500, // 9192
		"on_input": 960,   // 766
	}
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		for _, core := range []string{scaleBigCore, "scale.con-60"} {
			t.Run(fmt.Sprintf("%s/%dx%d", core, size[0], size[1]), func(t *testing.T) {
				opts, svc := scaleOptions(t, size[0], size[1])
				w := &scaleWork{phase: "open"}
				opts.Services, opts.InitialCoreID = svc, core
				r := newRoom(t, examplePack(t, "example.core"), opts)
				r.work = &w.meter
				r.SetSessionState("idle")
				if err := r.Load(); err != nil {
					t.Fatal(err)
				}
				want := map[string]string{scaleBigCore: "2517 in your library"}[core]
				if want == "" {
					want = " in your library"
				}
				stepUntil(t, r, func(f Frame) bool { w.take(); return coreScreenSettled(f) && frameHas(f, want) })
				w.phase = "games"
				r.Input("down")
				r.Input("down")
				for i := 0; i < 2600; i++ {
					r.Input("down")
					r.Step(time.Now())
					w.take()
				}
				w.phase = "systems"
				for _, cmd := range []string{"filter_next", "filter_next", "filter_prev", "details", "down", "select"} {
					r.Input(cmd)
					for i := 0; i < 3; i++ {
						r.Step(time.Now())
					}
					w.take()
				}
				if err := r.Err(); err != nil {
					t.Fatal(err)
				}
				t.Logf("worst callbacks:\n%s", w.report())
				w.check(t, ceilings)
			})
		}
	}
}

// A letter jump pressed while a new filter's first page loads must not use
// the previous filter's letter index: those offsets point elsewhere, or past
// the end, of the new filter's list.
func TestHomeLetterJumpWaitsForTheFiltersIndex(t *testing.T) {
	opts, _ := scaleOptions(t, 1280, 720)
	r := newRoom(t, examplePack(t, "example.home"), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "1-10 of 4000") })
	r.Hover("filter:6") // Consoles; its first page is still loading
	r.Input("sort")
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, " of ") && !frameHas(f, "of 4000") })
	if !frameHas(f, "  1-10 of ") {
		t.Fatalf("the shelf left the Consoles filter's first page: %q", frameText(f))
	}
}
