package rooms

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// arcadeBoard is an arcade core's catalog entry as the ports publish it: all
// of them share the "arcade" family and name neither a mark nor a model.
func arcadeBoard(id, label string) corecatalog.CoreV2 {
	return corecatalog.CoreV2{
		CoreID: id, Label: label, System: "arcade", FamilyID: "arcade",
		CoreClass: corecatalog.ClassArcade, Origin: corecatalog.OriginMiSTerPort,
		MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".mra"}},
		Presentation: &corecatalog.PresentationV2{FamilyLabel: "Arcade"},
	}
}

func arcadeKitCore(id, pkg string) localcores.Core {
	return localcores.Core{CoreID: id, PackageID: strings.Repeat(pkg, 64), ABI: "fes.mister-shell",
		Needs: "unsupported", Block: "Needs host media delivery", Cartridge: true}
}

// Two arcade cores are two tiles named after their boards, not one "Arcade"
// tile that names only the first.
func TestHomeShowsATileForEachArcadeCore(t *testing.T) {
	local := &fakeLocalCores{cores: []localcores.Core{arcadeKitCore("mister.arkanoid", "a"), arcadeKitCore("mister.timepilot", "b")}}
	r := loadHome(t, Options{Services: &homeServices{}, Local: local, CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{arcadeBoard("mister.arkanoid", "Arkanoid (arcade)"), arcadeBoard("mister.timepilot", "Time Pilot (arcade)")}
	}})
	if err := r.CheckGlobal(`(function()
		local list = require("families").list
		return #list == 2 and list[1].label == "Arkanoid" and list[1].art.mark == "ARKA"
			and list[2].label == "Time Pilot" and list[2].art.mark == "TIME"
	end)()`); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.Destination().Availability == AvailReady })
	if d := r.Destination(); d.Label != "Arkanoid" || strings.Contains(d.Status, "media delivery") {
		t.Fatalf("arcade tile: %+v", d)
	}
}

// An install that ends after the player left Get More shows without Home
// being opened again.
func TestHomeShowsACoreInstalledWhileItIsOpen(t *testing.T) {
	var mu sync.Mutex
	presented := []corecatalog.CoreV2{arcadeBoard("mister.arkanoid", "Arkanoid (arcade)")}
	r := loadHome(t, Options{Services: &homeServices{}, Local: &fakeLocalCores{}, CorePresentations: func() []corecatalog.CoreV2 {
		mu.Lock()
		defer mu.Unlock()
		return presented
	}})
	stepUntil(t, r, func(Frame) bool { return r.CheckGlobal(`require("families").settled()`) == nil })
	mu.Lock()
	presented = append(presented[:1:1], arcadeBoard("mister.timepilot", "Time Pilot (arcade)"))
	mu.Unlock()
	stepUntil(t, r, func(Frame) bool {
		return r.CheckGlobal(`#require("families").list == 2`) == nil
	})
}

// arcadeWindows answers library windows as the host does for arcade cores:
// each core's games alone, with the zips FES knows for it.
type arcadeWindows struct {
	homeServices
	games map[string][]hostclient.Game // by core id
	sets  map[string][]hostclient.ArcadeSet
}

func (s *arcadeWindows) QueryWindow(_ context.Context, q GameWindowQuery) (GameWindowPage, error) {
	page := GameWindowPage{LetterOffsets: map[string]int{}}
	if !slices.Equal(q.Query.Platforms, []string{"arcade"}) {
		return page, nil
	}
	for _, id := range q.Query.CoreIDs {
		page.Games = append(page.Games, s.games[id]...)
		page.ArcadeSets = append(page.ArcadeSets, s.sets[id]...)
	}
	page.Total = len(page.Games)
	return page, nil
}

// An arcade core's view is its board's alone: no tabs, games or drive of
// other boards, and with no game it names the file to add.
func TestCoreScreenForAnArcadeBoard(t *testing.T) {
	arkanoid := hostclient.Game{ID: "arcade-arkanoid", Title: "Arkanoid (W)", System: "arcade", State: "available", RootOnline: true, Launchable: true}
	svc := &arcadeWindows{
		games: map[string][]hostclient.Game{"mister.arkanoid": {arkanoid}},
		sets: map[string][]hostclient.ArcadeSet{
			"mister.arkanoid":  {{Title: "Arkanoid (W)", File: "arkanoid.zip"}},
			"mister.timepilot": {{Title: "Time Pilot", File: "timeplt.zip"}},
			"mister.ladybug":   {{Title: "Dorodon (Set 1)", File: "dorodon.zip"}, {Title: "Lady Bug", File: "ladybug.zip"}},
		},
	}
	boards := []corecatalog.CoreV2{arcadeBoard("mister.arkanoid", "Arkanoid (arcade)"), arcadeBoard("mister.jtcps1", "Capcom CPS-1"),
		arcadeBoard("mister.ladybug", "Lady Bug (arcade)"), arcadeBoard("mister.timepilot", "Time Pilot (arcade)")}
	var installed []localcores.Core
	for _, b := range boards {
		installed = append(installed, arcadeKitCore(b.CoreID, "a"))
	}
	for _, tc := range []struct{ core, title, want string }{
		{"mister.timepilot", "TIME PILOT", "needs timeplt.zip"},
		{"mister.ladybug", "LADY BUG", "dorodon.zip, ladybug.zip"},
		{"mister.jtcps1", "CAPCOM CPS-1", ".mra file"},
		{"mister.arkanoid", "ARKANOID", "Arkanoid (W)"},
	} {
		t.Run(tc.core, func(t *testing.T) {
			r := loadCoreScreen(t, svc, "", tc.core, Options{Local: &fakeLocalCores{cores: installed},
				CorePresentations: func() []corecatalog.CoreV2 { return boards }})
			f := stepUntil(t, r, func(f Frame) bool {
				return strings.Contains(strings.ReplaceAll(frameText(f), "\n", " "), tc.want)
			})
			text := frameText(f)
			if !strings.Contains(text, "GAMES FOR "+tc.title+"\n") {
				t.Errorf("no heading for %s:\n%s", tc.title, text)
			}
			if frameHasHit(f, "drive") || strings.Contains(text, "Cartridge") || strings.Contains(text, "LB/RB Model") {
				t.Errorf("a drive or other boards' tabs:\n%s", text)
			}
			if tc.core != "mister.arkanoid" && strings.Contains(strings.ToLower(text), "arkanoid") {
				t.Errorf("another board's game:\n%s", text)
			}
			for _, cmd := range []string{"right", "up", "down", "left", "tab", "up", "right"} {
				r.Input(cmd)
				r.Step(time.Now())
			}
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
