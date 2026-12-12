package tenfoot

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestMenuPresentLogCoalescesSameGenerationPresents(t *testing.T) {
	var out bytes.Buffer
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	l := newMenuPresentLog("menu-display", &out)
	l.now = func() time.Time { return now }

	l.ack(gfx.MenuPresentAck{Seq: 1, Generation: 4, DisplayedSequence: 1})
	l.ack(gfx.MenuPresentAck{Seq: 2, Generation: 4, DisplayedSequence: 2})
	l.ack(gfx.MenuPresentAck{Seq: 3, Generation: 4, DisplayedSequence: 3})
	now = now.Add(menuPresentLogPeriod)
	l.ack(gfx.MenuPresentAck{Seq: 4, Generation: 4, DisplayedSequence: 4})
	l.ack(gfx.MenuPresentAck{Seq: 5, Generation: 5, DisplayedSequence: 1})
	l.ack(gfx.MenuPresentAck{Seq: 5, Generation: 5, DisplayedSequence: 2, Probe: true})
	l.hold(true)
	l.hold(false)
	l.ack(gfx.MenuPresentAck{Seq: 6, Generation: 5, DisplayedSequence: 3})

	want := []string{
		"menu-display: menu present acknowledged seq=1 generation=4 displayed_sequence=1 path=present suppressed=0",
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
}
