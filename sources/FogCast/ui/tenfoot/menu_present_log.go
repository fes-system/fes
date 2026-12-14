package tenfoot

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// menuPresentLogPeriod bounds how often an animating menu writes a present
// line while nothing else about the display changes.
const menuPresentLogPeriod = 5 * time.Second

// menuPresentLog writes one line per acknowledged menu present, so a kit log
// shows whether the launcher put a frame up after a hold, a restart or a
// generation change. A present on a new generation, a probe present, and the
// first present after the hold releases are always written. Further
// same-generation presents are counted and written at most once a period,
// so attract animation cannot flood the log.
type menuPresentLog struct {
	label string
	out   io.Writer
	now   func() time.Time

	mu         sync.Mutex
	logged     bool
	generation uint64
	at         time.Time
	suppressed uint64
	released   bool
}

func newMenuPresentLog(label string, out io.Writer) *menuPresentLog {
	return &menuPresentLog{label: label, out: out, now: time.Now}
}

// ack is the display's present sink. It runs on the display worker.
func (l *menuPresentLog) ack(ack gfx.MenuPresentAck) {
	l.mu.Lock()
	now := l.now()
	force := !l.logged || ack.Generation != l.generation || ack.Probe || l.released
	if !force && now.Sub(l.at) < menuPresentLogPeriod {
		l.suppressed++
		l.mu.Unlock()
		return
	}
	suppressed := l.suppressed
	l.logged, l.generation, l.at, l.suppressed, l.released = true, ack.Generation, now, 0, false
	l.mu.Unlock()
	path := "present"
	if ack.Probe {
		path = "probe"
	}
	fmt.Fprintf(l.out, "%s: menu present acknowledged seq=%d generation=%d displayed_sequence=%d path=%s suppressed=%d\n",
		l.label, ack.Seq, ack.Generation, ack.DisplayedSequence, path, suppressed)
}

// hold records a presentHold transition. Release makes the next present line
// unconditional, since that present is the one that should replace whatever
// the runtime showed while the launcher held off.
func (l *menuPresentLog) hold(paused bool) {
	l.mu.Lock()
	if !paused {
		l.released = true
	}
	l.mu.Unlock()
	state := "released"
	if paused {
		state = "paused"
	}
	fmt.Fprintf(l.out, "%s: menu present hold %s\n", l.label, state)
}
