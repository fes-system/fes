package rooms

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// Every embedded example must load and draw its first frame against a fake
// host without a script error.
func TestEmbeddedExamplesLoadAndDraw(t *testing.T) {
	packs := Examples()
	want := map[string]bool{
		"example.home":              true,
		"example.game-info":         true,
		"example.system":            true,
		"example.core":              true,
		"example.hardware":          true,
		"example.catalog":           true,
		"example.setup-network":     true,
		"example.setup-update":      true,
		"example.setup-start":       true,
		"example.setup-ready":       true,
		"example.setup-controllers": true,
		"example.setup-systems":     true,
		"example.setup-folders":     true,
	}
	if len(packs) != len(want) {
		t.Fatalf("got %d built-in rooms, want %d", len(packs), len(want))
	}
	for _, pack := range packs {
		if !want[pack.ID] {
			t.Fatalf("unexpected built-in room %q", pack.ID)
		}
		delete(want, pack.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing built-in rooms: %v", want)
	}
	svc := &fakeServices{}
	index := NewIndex(packs)
	for _, p := range packs {
		if p.Err != nil {
			t.Fatalf("%s: %v", p.ID, p.Err)
		}
		r := newRoom(t, p, Options{Services: svc, Index: index, Width: 1280, Height: 720})
		if err := r.Load(); err != nil {
			t.Fatalf("%s load: %v", p.ID, err)
		}
		stepUntil(t, r, func(f Frame) bool { return len(f.Ops) > 0 })
		for _, cmd := range []string{"down", "right", "left", "up", "select"} {
			r.Input(cmd)
			if r.Err() != nil {
				t.Fatalf("%s input %s: %v", p.ID, cmd, r.Err())
			}
		}
		r.Step(time.Unix(9, 0))
		if r.Err() != nil {
			t.Fatalf("%s: %v", p.ID, r.Err())
		}
		r.Close()
	}
}

func frameText(f Frame) string {
	var b strings.Builder
	for _, op := range f.Ops {
		if op.Kind == OpText && op.Text != "" {
			b.WriteString(op.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// blockingLocalCores holds List until released, like a warming catalog.
type blockingLocalCores struct {
	*fakeLocalCores
	release chan struct{}
}

func (b blockingLocalCores) List(ctx context.Context) ([]localcores.Core, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.fakeLocalCores.List(ctx)
}

func TestDestinationPanelManifest(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  string
		ok    bool
	}{{"", PanelStrip, true}, {"strip", PanelStrip, true}, {"none", PanelNone, true}, {"hero", "", false}, {"sidebar", "", false}} {
		m, err := DecodeManifest([]byte("id = \"x\"\ndestination_panel = \"" + tc.value + "\"\n"))
		if (err == nil) != tc.ok || (tc.ok && m.DestinationPanel != tc.want) {
			t.Fatalf("%q: %+v %v", tc.value, m.DestinationPanel, err)
		}
	}
}

func examplePack(t testing.TB, id string) Pack {
	t.Helper()
	for _, p := range Examples() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("%s missing", id)
	return Pack{}
}

// This fixture can run unchanged on ARM under an operator's maintenance lease.
// It uses the real embedded Lua room and one or eight in-memory installed cores;
// there are no sockets, launch calls, rendering devices or physical transitions.
func TestInstalledCoreRoomDefaultBudgetDwell(t *testing.T) {
	if os.Getenv("FES_ROOMS_DIAGNOSTIC_DWELL") != "1" {
		t.Skip("manual wall-clock diagnostic: set FES_ROOMS_DIAGNOSTIC_DWELL=1 under the kit lease")
	}
	count := 1
	if raw := os.Getenv("FES_ROOMS_DIAGNOSTIC_CORE_COUNT"); raw != "" {
		var err error
		count, err = strconv.Atoi(raw)
		if err != nil || (count != 1 && count != 8) {
			t.Fatal("diagnostic core count must be 1 or 8")
		}
	}
	ids := []string{"fes.zx81", "fes.zx80", "fes.ts1000", "fes.ts1500", "fes.c64", "fes.spectrum", "fes.spectrum128", "fes.atari-st"}
	var cores []localcores.Core
	// Synthetic package identities: these rows exercise room rendering and do
	// not establish acceptance of a physical package.
	for i := 0; i < count; i++ {
		cores = append(cores, localcores.Core{PackageID: fmt.Sprintf("%064x", i+1), CoreID: ids[i], Name: ids[i], Launchable: true})
	}
	fake := &fakeLocalCores{cores: cores}
	r := newRoom(t, examplePack(t, "example.home"), Options{Local: fake, Width: 1280, Height: 720, Budget: DefaultBudget()})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.CheckGlobal(`require("families").settled()`) == nil })
	const frames = 10000
	var total, maximum time.Duration
	for i := 0; i < frames; i++ {
		start := time.Now()
		r.Step(start)
		elapsed := time.Since(start)
		total += elapsed
		if elapsed > maximum {
			maximum = elapsed
		}
		if err := r.Err(); err != nil {
			t.Fatalf("frame=%d elapsed=%s max=%s mean=%s: %v", i, elapsed, maximum, total/time.Duration(i+1), err)
		}
	}
	t.Logf("cores=%d viewport=1280x720 frames=%d max_step=%s mean_step=%s soft_budget=%s hard_budget=%s", count, frames, maximum, total/frames, r.budget.Frame, r.budget.Frame*callbackHardLimitFactor)
}

func BenchmarkInstalledCoreRoomOneInstalledCore(b *testing.B) {
	var pack Pack
	for _, candidate := range Examples() {
		if candidate.ID == "example.home" {
			pack = candidate
			break
		}
	}
	fake := &fakeLocalCores{cores: []localcores.Core{{PackageID: coreZXID, CoreID: "fes.zx81", Name: "Sinclair ZX81", Launchable: true}}}
	r, err := New(pack, withPresentations(Options{Local: fake, Width: 1280, Height: 720, Budget: DefaultBudget()}))
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	if err = r.Load(); err != nil {
		b.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for r.CheckGlobal(`require("families").settled()`) != nil {
		r.Step(time.Now())
		if r.Err() != nil {
			b.Fatal(r.Err())
		}
		if time.Now().After(deadline) {
			b.Fatal("fixture unavailable")
		}
		time.Sleep(time.Millisecond)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.Step(time.Now())
		if r.Err() != nil {
			b.Fatal(r.Err())
		}
	}
}
