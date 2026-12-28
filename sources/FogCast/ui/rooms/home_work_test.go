package rooms

import (
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestHomeReusesSettledFrameUntilVisibleChange(t *testing.T) {
	opts, _ := scaleOptions(t, 1280, 720)
	name := "Kit A"
	opts.KitName = func() string { return name }
	opts.ReducedMotion = true
	r := newRoom(t, examplePack(t, "example.home"), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	r.work = &workMeter{}
	var previous Frame
	var call callWork
	idle := stepUntil(t, r, func(f Frame) bool {
		reused := len(f.Ops) > 0 && len(previous.Ops) > 0 && &f.Ops[0] == &previous.Ops[0]
		if reused && frameHas(f, "1-10 of 4000") {
			call = r.work.calls[len(r.work.calls)-1]
			if r.CheckGlobal(`require("families").settled()`) == nil {
				return true
			}
		}
		previous = f
		return false
	})
	t.Logf("settled Home with ten pending covers used %d instructions and %d ops", call.instructions, call.ops)
	if call.kind != "draw" || call.instructions > 200 || call.ops != 0 || !slices.Equal(idle.Hits, previous.Hits) {
		t.Fatal("idle Home rebuilt the shelf or lost pointer targets")
	}
	covers := r.TakeCoverRequests()
	if len(covers) != 10 {
		t.Fatalf("got %d cover requests", len(covers))
	}
	r.DeliverCover(covers[0], image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	stepUntil(t, r, func(f Frame) bool {
		return slices.ContainsFunc(f.Ops, func(op Op) bool { return op.Image == coverPrefix+covers[0] })
	})
	name = "Kit B"
	renamed := r.Step(r.last)
	if !frameHas(renamed, name) || !frameHas(renamed, "▶") {
		t.Fatal("kit name or steady focus missing after rename")
	}
	r.SetReducedMotion(false)
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "▶") && frameHas(f, name) })
	r.Input("filter_next")
	if !frameHas(r.Step(r.last), "A Open") {
		t.Fatal("switching tabs left the old frame visible")
	}
}

// homeWorkOptions is a kit Home showing all cores: eight kit cores, their
// admitted computers, library titles and three recent titles.
func homeWorkOptions(storePath string) Options {
	ids := []string{"fes.zx81", "fes.spectrum", "fes.atari-st", "fes.c64", "fes.apple2", "fes.coleco", "fes.sms", "fes.pong"}
	var cores []localcores.Core
	var computers []hostclient.ShelfComputer
	var games []hostclient.Game
	for i, id := range ids {
		cores = append(cores, localcores.Core{PackageID: coreZXID, CoreID: id, Name: id, Needs: "none", Launchable: true})
		reason := ""
		if i%3 == 2 {
			reason = "Its library is offline"
		}
		computers = append(computers, computerEntry(id, id, reason))
		games = append(games, machineEntry(id, id, ""), titleEntry(id+"-a", id), titleEntry(id+"-b", id))
	}
	svc := &homeServices{
		fakeServices: fakeServices{games: games},
		computers:    computers,
		recents:      []hostclient.Game{titleEntry("lunar", "fes.spectrum"), titleEntry("bits", "fes.zx81"), titleEntry("disk", "fes.c64")},
	}
	return Options{Services: svc, Local: &fakeLocalCores{cores: cores}, StorePath: storePath, Width: 1280, Height: 720}
}

// TestHomeCallbackWorkCeiling holds the GAMES / SYSTEMS Home's worst
// callbacks under fixed ceilings of Lua instructions and recorded draw ops
// (#1770). The counts do not depend on the machine, so this guards the
// kit's frame budget (the DE10 is the slow one) without timing anything.
// The family answers arrive on goroutines in real time, so update and
// async vary a little with arrival order; their ceilings cover that.
// Ceilings are about 1.25x the worst case measured.
func TestHomeCallbackWorkCeiling(t *testing.T) {
	ceilings := map[string]struct {
		instructions uint64
		ops          int
	}{
		"main":        {5040, 0},   // 4031
		"load":        {4540, 0},   // 3632
		"async":       {2420, 0},   // 1935
		"update":      {2900, 0},   // 2231-2288, by family answer order
		"draw":        {8650, 102}, // 6918, 81
		"on_input":    {1850, 0},   // 1477
		"on_hover":    {470, 0},    // 376
		"on_activate": {60, 0},     // 40
		"on_resume":   {2680, 0},   // 2144
		"check":       {40, 0},     // 26
	}
	w := &workMeter{}
	worst := map[string]callWork{}
	take := func() {
		for _, c := range w.calls {
			m := worst[c.kind]
			m.instructions = max(m.instructions, c.instructions)
			m.ops = max(m.ops, c.ops)
			m.replayed = max(m.replayed, c.replayed)
			worst[c.kind] = m
		}
		w.calls = w.calls[:0]
	}
	storePath := filepath.Join(t.TempDir(), "home.state.json")
	var r *Instance
	open := func() {
		r = newRoom(t, examplePack(t, "example.home"), homeWorkOptions(storePath))
		r.work = w
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		stepUntil(t, r, func(Frame) bool {
			take()
			return r.CheckGlobal(`require("families").settled()`) == nil
		})
		for i := 0; i < 30; i++ {
			r.Step(time.Now())
		}
		take()
	}
	step := func() {
		r.Step(time.Now())
		take()
	}
	input := func(cmds ...string) {
		for _, cmd := range cmds {
			r.Input(cmd)
			step()
		}
	}
	repeat := func(n int, cmd string) {
		for i := 0; i < n; i++ {
			input(cmd)
		}
	}

	open()
	// GAMES: the Continue row, the shelf, the menu routes.
	repeat(4, "right")
	input("down")
	repeat(8, "right")
	repeat(8, "left")
	input("up", "up", "right", "right", "left", "down", "down")
	// SYSTEMS: the class rail and the machine wall.
	input("filter_next")
	repeat(4, "down")
	repeat(4, "right")
	if d := r.Destination(); d.Kind != KindFamily {
		t.Fatalf("the tour did not reach the SYSTEMS wall: %+v", d)
	}
	repeat(5, "left")
	repeat(4, "down")
	repeat(4, "up")
	input("right", "up", "up")
	for _, id := range []string{"tile:2", "tile:3", "class:2", "menu:1", "tile:1"} {
		r.Hover(id)
		step()
	}
	r.Activate("tile:2")
	step()
	r.Resize(640, 360)
	step()
	r.Resize(1280, 720)
	step()
	input("filter_prev")
	r.Resume()
	take()
	for i := 0; i < 30; i++ {
		step()
	}
	r.Close()
	take()
	open()
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}

	kinds := make([]string, 0, len(worst))
	for kind := range worst {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	var report strings.Builder
	for _, kind := range kinds {
		m := worst[kind]
		fmt.Fprintf(&report, "%-12s %6d instructions %4d ops %4d replayed\n", kind, m.instructions, m.ops, m.replayed)
	}
	t.Logf("worst callbacks:\n%s", report.String())
	for _, kind := range kinds {
		m := worst[kind]
		c, ok := ceilings[kind]
		if !ok {
			t.Errorf("no ceiling for %s callbacks", kind)
			continue
		}
		if m.instructions > c.instructions || m.ops > c.ops {
			t.Errorf("%s: %d instructions, %d ops; ceiling %d, %d", kind, m.instructions, m.ops, c.instructions, c.ops)
		}
	}
}
