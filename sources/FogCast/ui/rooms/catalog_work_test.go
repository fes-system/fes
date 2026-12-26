package rooms

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestCatalogRoomCopiesWhatDidNotChange holds Get More's draws with a long
// core list to fixed Lua instruction ceilings. On a DE10 a full draw takes
// longer than the draw budget, and eight of those in a row close the room, so
// a settled list must copy its rows. The counts do not depend on the machine.
func TestCatalogRoomCopiesWhatDidNotChange(t *testing.T) {
	svc := &fakeCatalogSvc{snap: CatalogSnapshot{Sources: []CatalogSourceItem{{ID: "official", Label: "FES Official", Channel: "nightly", Official: true}}}}
	for i := range 40 {
		svc.snap.Cores = append(svc.snap.Cores, CatalogCoreItem{SourceID: "official", CoreID: fmt.Sprintf("fes.core%d", i), Label: fmt.Sprintf("Computer number %d", i),
			Description: strings.Repeat("A home computer from the early eighties with a tape recorder. ", 4),
			CoreClass:   "computer", Origin: "fes-native", Standing: "tier1", Version: "1.0.0", Size: 3 << 20, Status: "ready", Installed: i%3 == 0})
	}
	r := newRoom(t, examplePack(t, "example.catalog"), Options{Width: 1280, Height: 720, Catalog: svc, Index: NewIndex(Examples())})
	r.work = &workMeter{}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	// The largest draw takes about 5,700. A DE10 took about 15 ms for 12,600
	// instructions, so this is some 7 ms of its 12.
	const ceiling = 6000
	draws := func(what string, most int) {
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
		for i, n := range got[most:] {
			if n > 1950 {
				t.Errorf("%s: draw %d still used %d instructions", what, most+i+1, n)
			}
		}
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Computer number 5") })
	draws("open", 6)
	r.Input("down")
	draws("next row", 2)
	for range 20 {
		r.Input("down")
	}
	draws("jump", 5)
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
	r.Input("filter_next")
	draws("empty tab", 1)
	r.Input("filter_prev")
	draws("back", 2)
	svc.mu.Lock()
	svc.snap.Jobs = []CatalogJobItem{{ID: "job", Kind: "core", TargetID: "fes.core2", Label: "Computer number 2", Phase: "downloading", Downloaded: 40, Total: 100}}
	svc.mu.Unlock()
	r.Input("sort") // X refreshes
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "downloading 40%") })
	if !strings.Contains(frameText(f), "Computer number 2") {
		t.Error("a job's progress left its row out")
	}
}
