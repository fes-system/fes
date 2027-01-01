// SPDX-License-Identifier: GPL-3.0-or-later

package atapaged

import (
	"fmt"
	"runtime"
	"runtime/metrics"
	"time"
)

// Diagnostic only, never for main. It times each step between two sectors, and
// every 5 s it switches between the normal polling (A) and watching for the next
// request without giving up the processor, for up to 2 ms (B) or 5 ms (C).
const (
	phaseLength = 5 * time.Second
	spinLimit   = 400 * time.Microsecond // after a sector, in B
)

// holdLimit is how long B and C go without letting others run.
var holdLimit = [3]time.Duration{0, 2 * time.Millisecond, 5 * time.Millisecond}

var (
	loads             int
	loadTime, maxLoad time.Duration
)

func noteLoad(t time.Duration) {
	loads++
	loadTime += t
	maxLoad = max(maxLoad, t)
}

type timing struct {
	phase                    int // A, B, C
	phaseStart               time.Time
	answered, held, lastPoll time.Time
	count, yields            int
	serve, maxPoll           time.Duration
	gaps                     [10]int // next request seen after <50, 100, 200 ... us
}

func newTiming() *timing {
	startMemTiming()
	now := time.Now()
	return &timing{phase: 2, phaseStart: now, held: now, lastPoll: now}
}

// polled is called right after each look at the mailbox.
func (d *timing) polled(handled bool) {
	now := time.Now()
	began := d.lastPoll
	if !handled {
		d.maxPoll = max(d.maxPoll, now.Sub(d.lastPoll))
		d.lastPoll = now
		return
	}
	// began is when the previous look ended, the nearest time known to be before
	// the request was seen.
	d.count++
	if !d.answered.IsZero() {
		gap, i := began.Sub(d.answered), 0
		for limit := 50 * time.Microsecond; i < len(d.gaps)-1 && gap >= limit; limit *= 2 {
			i++
		}
		d.gaps[i]++
	}
	d.serve += now.Sub(began)
	d.answered, d.lastPoll = now, now
}

// spin reports whether to look again at once.
func (d *timing) spin() bool {
	if d.phase == 0 || d.answered.IsZero() {
		return false
	}
	now := time.Now()
	if now.Sub(d.answered) > spinLimit {
		d.held = now
		return false
	}
	if now.Sub(d.held) > holdLimit[d.phase] {
		d.yields++
		runtime.Gosched()
		d.held = time.Now()
	}
	return true
}

func (d *timing) report() {
	now := time.Now()
	t := now.Sub(d.phaseStart)
	if t < phaseLength {
		return
	}
	name := "ABC"[d.phase : d.phase+1]
	m := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(m)
	if d.count > 0 {
		fmt.Printf("FES_ATA %s ms=%d sectors=%d serve_us=%d loads=%d load_us=%d load_max_us=%d poll_max_us=%d yields=%d gaps=%v mem_kib=%d\n",
			name, t.Milliseconds(), d.count, d.serve.Microseconds(), loads, loadTime.Microseconds(), maxLoad.Microseconds(),
			d.maxPoll.Microseconds(), d.yields, d.gaps, (m[0].Value.Uint64()-m[1].Value.Uint64())>>10)
	}
	loads, loadTime, maxLoad = 0, 0, 0
	now = time.Now()
	*d = timing{phase: 2, phaseStart: now, held: now, lastPoll: now}
}
