package rooms

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/testwait"
	lua "github.com/yuin/gopher-lua"
)

// TestCatalogRoomCopiesWhatDidNotChange holds Get More's draws with a long
// core list to fixed Lua instruction ceilings. On a DE10 a full draw takes
// longer than the draw budget, and eight of those in a row close the room, so
// a settled list must copy its rows. The counts do not depend on the machine.
func TestCatalogRoomCopiesWhatDidNotChange(t *testing.T) {
	t.Run("list after the first draw", func(t *testing.T) { testCatalogRoomDraws(t, false) })
	t.Run("list before the first draw", func(t *testing.T) { testCatalogRoomDraws(t, true) })
}

func testCatalogRoomDraws(t *testing.T, early bool) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Sources: []CatalogSourceItem{{ID: "official", Label: "FES Official", Channel: "nightly", Official: true}}}}
	for i := range 40 {
		svc.snap.Cores = append(svc.snap.Cores, CatalogCoreItem{SourceID: "official", CoreID: fmt.Sprintf("fes.core%d", i), Label: fmt.Sprintf("Computer number %d", i),
			Description: strings.Repeat("A home computer from the early eighties with a tape recorder. ", 4),
			CoreClass:   "computer", Origin: "fes-native", Standing: "tier1", Version: "1.0.0", Size: 3 << 20, Status: "ready", Installed: i%3 == 0})
	}
	r := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	r.work = &workMeter{}
	svc.mu.Lock() // holds the list back
	if err := r.Load(); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	if !early {
		r.Step(time.Unix(999, 0))
	}
	svc.mu.Unlock()
	arrived := func() bool {
		r.pendingMu.Lock()
		defer r.pendingMu.Unlock()
		return len(r.pending) > 0
	}
	for deadline := time.Now().Add(testwait.Timeout); !arrived(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the list did not arrive")
		}
	}
	// The largest draw takes about 5,700. A DE10 took about 15 ms for 12,600
	// instructions, so this is some 7 ms of its 12.
	const ceiling = 6000
	// draws runs twelve draws, of which at most busy may prepare or paint.
	draws := func(what string, busy int) {
		t.Helper()
		var got []uint64
		for range 12 {
			r.Step(r.last.Add(100 * time.Millisecond))
		}
		for _, c := range r.work.calls {
			if c.kind == "draw" {
				got = append(got, c.instructions)
			}
		}
		r.work.calls = nil
		t.Logf("%s: %d", what, got)
		if m := slices.Max(got); m > ceiling {
			t.Errorf("%s: a draw used %d instructions, ceiling %d", what, m, ceiling)
		}
		// 1.25 times what a draw that copies every part takes.
		const settled = 1600
		n := 0
		for _, c := range got {
			if c > settled {
				n++
			}
		}
		if n > busy || got[len(got)-1] > settled {
			t.Errorf("%s: %d draws used more than %d instructions, want at most %d and not the last", what, n, settled, busy)
		}
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Computer number 5") })
	draws("open", 3)
	r.Input("down")
	draws("next row", 2)
	for range 20 {
		r.Input("down")
	}
	draws("jump", 2)
	// Rows and detail never go blank on the way, not even for one frame.
	for i := range 15 {
		r.Input("down")
		for range 4 {
			text := frameText(r.Step(r.last.Add(33 * time.Millisecond)))
			if n := strings.Count(text, "Computer number"); n < 9 || !strings.Contains(text, "tape recorder") {
				t.Fatalf("step %d: a frame shows %d titles of 9 or more, or no detail:\n%s", i, n, text)
			}
		}
	}
	for _, c := range r.work.calls {
		if c.kind == "draw" && c.instructions > ceiling {
			t.Errorf("scroll: a draw used %d instructions, ceiling %d", c.instructions, ceiling)
		}
	}
	r.work.calls = nil
	r.Activate("tab:2")
	draws("empty tab", 1)
	r.Activate("tab:1")
	draws("back", 1)
	svc.mu.Lock()
	svc.snap.Jobs = []CatalogJobItem{{ID: "job", Kind: "core", TargetID: "fes.core2", Label: "Computer number 2", Phase: "downloading", Downloaded: 40, Total: 100}}
	svc.mu.Unlock()
	r.Input("sort") // X refreshes
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "downloading 40%") })
	if !strings.Contains(frameText(f), "Computer number 2") {
		t.Error("a job's progress left its row out")
	}
	// An install that fails puts its error on the status line. It is far
	// wider than the screen, and cutting it to fit on every draw closed the
	// room on a DE25.
	svc.mu.Lock()
	svc.snap.Jobs = nil
	svc.mu.Unlock()
	for range 40 {
		r.Input("up")
	}
	for range 3 {
		r.Input("down") // off the tabs, past the filters, to row 2
	}
	r.Input("select")
	stepUntil(t, r, func(Frame) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.installed) == 1
	})
	svc.mu.Lock()
	svc.snap.Jobs = []CatalogJobItem{{ID: "job-1", Kind: "core", TargetID: strings.Split(svc.installed[0], ":")[2], Label: "Computer", Phase: "failed", Error: strings.Repeat("the kit did not answer ", 30)}}
	svc.mu.Unlock()
	r.Input("sort")
	r.work.calls = nil
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "didn't install") })
	if !strings.Contains(frameText(f), "the kit did not answer the kit") {
		t.Errorf("the error is not on screen:\n%s", frameText(f))
	}
	draws("long error", 3)
}

// A busy FES can need more than the draw budget for a full page. That page
// must stay, so that the next draw copies it: painted in full each time, it
// would be too slow each time, and eight of those in a row close the room.
func TestCatalogRoomKeepsASlowPage(t *testing.T) {
	svc := &fakeCatalogSvc{}
	for i := range 40 {
		svc.snap.Cores = append(svc.snap.Cores, CatalogCoreItem{CoreID: fmt.Sprintf("fes.core%d", i), Label: fmt.Sprintf("Computer number %d", i), CoreClass: "computer", Status: "ready"})
	}
	pack := examplePack(t, "example.catalog")
	pack.embeddedExample = false // its budget would not count the sleep below
	r := newRoom(t, pack, Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples()), Budget: Budget{Frame: 100 * time.Millisecond}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	// Painting the page's frame takes too long; copying it does not.
	painted := 0
	r.L.SetGlobal("slow", r.L.NewFunction(func(*lua.LState) int {
		painted++
		time.Sleep(120 * time.Millisecond)
		return 0
	}))
	if err := r.L.DoString(`
local segment = gfx.segment
gfx.segment = function(key, fn, ...)
  if not key:find("^chrome") then return segment(key, fn, ...) end
  return segment(key, function(...) slow(); return fn(...) end, ...)
end`); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Computer number 5") })
	for range 12 {
		r.Step(r.last.Add(100 * time.Millisecond))
	}
	if r.Err() != nil || painted != 1 {
		t.Fatalf("the page's frame was painted %d times, want once; err %v", painted, r.Err())
	}
}
