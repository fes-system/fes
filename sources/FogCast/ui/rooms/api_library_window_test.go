package rooms

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

type windowedFakeServices struct {
	fakeServices
	muWin      sync.Mutex
	winQueries []GameWindowQuery
}

func (w *windowedFakeServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	w.muWin.Lock()
	w.winQueries = append(w.winQueries, q)
	w.muWin.Unlock()
	return fallbackQueryWindow(ctx, &w.fakeServices, q, 2000)
}

func TestLibraryWindowFallbackAndDirectServices(t *testing.T) {
	var games []hostclient.Game
	for i := 0; i < 500; i++ {
		letter := string(rune('A' + (i % 26)))
		if i < 10 {
			letter = "1"
		}
		title := fmt.Sprintf("%s Hero %03d", letter, i)
		g := hostclient.Game{
			ID:         fmt.Sprintf("md-%03d", i),
			Title:      title,
			System:     "megadrive",
			State:      "available",
			RootOnline: true,
			Launchable: true,
			Favorite:   i%10 == 0,
			PlayCount:  int64((i % 5) / 4),
		}
		games = append(games, g)
	}

	script := `
		local pages = {}
		function load()
			library.window({ platform = "megadrive", limit = 24, offset = 0 }, function(p, err)
				assert(not err, err)
				pages.all = p
				library.window({ platform = "megadrive", limit = 12, letter = "M" }, function(m, err2)
					assert(not err2, err2)
					pages.letter_m = m
					library.window({ platform = "megadrive", limit = 24, favorites_only = true }, function(fav, err3)
						assert(not err3, err3)
						pages.fav = fav
						library.window({ platform = "megadrive", limit = 24, played_only = true }, function(pl, err4)
							assert(not err4, err4)
							pages.played = pl
							store.set("done", {
								all_len = #pages.all.games,
								all_total = pages.all.total,
								hash_off = pages.all.letter_offsets["#"],
								m_off = pages.letter_m.offset,
								m_first = pages.letter_m.games[1].title,
								fav_total = pages.fav.total,
								played_total = pages.played.total,
							})
						end)
					end)
				end)
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`

	for name, svc := range map[string]Services{
		"fallback": &fakeServices{games: games},
		"windowed": &windowedFakeServices{fakeServices: fakeServices{games: games}},
	} {
		t.Run(name, func(t *testing.T) {
			pack := memPack(t, "test.library-window", script, nil)
			r := newRoom(t, pack, Options{Services: svc, Width: 640, Height: 480})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			stepUntil(t, r, func(Frame) bool {
				return r.store.values["done"] != nil
			})
			if r.Err() != nil {
				t.Fatal(r.Err())
			}
			got, ok := r.store.values["done"].(map[string]any)
			if !ok {
				t.Fatalf("done = %T", r.store.values["done"])
			}
			if int(got["all_len"].(float64)) != 24 || int(got["all_total"].(float64)) != 500 {
				t.Fatalf("all slice = %v", got)
			}
			if int(got["hash_off"].(float64)) != 0 {
				t.Fatalf("# offset = %v", got["hash_off"])
			}
			if !strings.HasPrefix(got["m_first"].(string), "M") {
				t.Fatalf("letter M first title = %v", got["m_first"])
			}
			if int(got["fav_total"].(float64)) != 50 {
				t.Fatalf("favorites total = %v, want 50", got["fav_total"])
			}
			if int(got["played_total"].(float64)) != 100 {
				t.Fatalf("played total = %v, want 100", got["played_total"])
			}
			r.Step(time.Now())
		})
	}
}

// unreachableServices fails every library read.
type unreachableServices struct{ fakeServices }

func (s *unreachableServices) GameReleases(context.Context, string) ([]hostclient.Game, error) {
	return nil, s.err
}

// Every library read tells the room whether its error may pass, so that the
// room can ask again.
func TestLibraryReadsSayWhetherTheirErrorMayPass(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{{context.DeadlineExceeded, true}, {errors.New("invalid JSON"), false}} {
		r := newRoom(t, memPack(t, "library-errors", `
seen = {}
local function note(name)
  return function(result, err, transient)
    if not result and err then seen[name] = tostring(transient) end
  end
end
function load()
  library.query({}, note("query"))
  library.window({}, note("window"))
  library.releases("elite", note("releases"))
end
function draw() end
`, nil), Options{Services: &unreachableServices{fakeServices{err: tc.err}}})
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		stepUntil(t, r, func(Frame) bool { return r.CheckGlobal(`seen.query and seen.window and seen.releases`) == nil })
		if err := r.CheckGlobal(fmt.Sprintf(`seen.query == "%t" and seen.window == "%[1]t" and seen.releases == "%[1]t"`, tc.want)); err != nil {
			t.Errorf("%v: %v", tc.err, err)
		}
	}
}
