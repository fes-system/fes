package tenfoot

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestMenuPresentLogCoalescesSameGenerationPresents(t *testing.T) {
	var out, console bytes.Buffer
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	l := newMenuPresentLog("menu-display", &out)
	l.console = &console
	l.now = func() time.Time { return now }
	pkg := strings.Repeat("ab", 32)

	l.ack(gfx.MenuPresentAck{Seq: 1, Generation: 4, DisplayedSequence: 1, PackageID: pkg})
	l.ack(gfx.MenuPresentAck{Seq: 2, Generation: 4, DisplayedSequence: 2, PackageID: pkg})
	l.ack(gfx.MenuPresentAck{Seq: 3, Generation: 4, DisplayedSequence: 3, PackageID: pkg})
	now = now.Add(menuPresentLogPeriod)
	l.ack(gfx.MenuPresentAck{Seq: 4, Generation: 4, DisplayedSequence: 4, PackageID: pkg})
	l.ack(gfx.MenuPresentAck{Seq: 5, Generation: 5, DisplayedSequence: 1, PackageID: pkg})
	l.ack(gfx.MenuPresentAck{Seq: 5, Generation: 5, DisplayedSequence: 2, Probe: true, PackageID: pkg})
	l.hold(true)
	l.hold(false)
	l.ack(gfx.MenuPresentAck{Seq: 6, Generation: 5, DisplayedSequence: 3, PackageID: pkg})

	want := []string{
		"menu-display: menu present acknowledged seq=1 generation=4 displayed_sequence=1 path=present suppressed=0",
		"FES_MENU_READY seq=1 package=" + pkg,
		"menu-display: menu present acknowledged seq=4 generation=4 displayed_sequence=4 path=present suppressed=2",
		"menu-display: menu present acknowledged seq=5 generation=5 displayed_sequence=1 path=present suppressed=0",
		"menu-display: menu present acknowledged seq=5 generation=5 displayed_sequence=2 path=probe suppressed=0",
		"menu-display: menu present hold paused",
		"menu-display: menu present hold released",
		"menu-display: menu present acknowledged seq=6 generation=5 displayed_sequence=3 path=present suppressed=0",
	}
	if got := strings.Split(strings.TrimSpace(out.String()), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if console.String() != "FES_MENU_READY seq=1 package="+pkg+"\n" {
		t.Fatalf("console = %q", console.String())
	}
}

func TestMenuPresentLogWaitsForADisplayedSequence(t *testing.T) {
	var out bytes.Buffer
	l := newMenuPresentLog("menu-display", &out)
	l.now = func() time.Time { return time.Unix(0, 0) }
	l.ack(gfx.MenuPresentAck{Seq: 1, Generation: 1, DisplayedSequence: 0, PackageID: "menu"})
	if strings.Contains(out.String(), "FES_MENU_READY") {
		t.Fatalf("seq 0 announced the menu: %s", out.String())
	}
	l.ack(gfx.MenuPresentAck{Seq: 2, Generation: 1, DisplayedSequence: 2, PackageID: "has space"})
	l.ack(gfx.MenuPresentAck{Seq: 3, Generation: 2, DisplayedSequence: 3, PackageID: "other"})
	if got, want := strings.Count(out.String(), "FES_MENU_READY"), 1; got != want {
		t.Fatalf("ready lines = %d\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "FES_MENU_READY seq=2 package=-\n") {
		t.Fatalf("unsafe package id was not replaced: %s", out.String())
	}
}
