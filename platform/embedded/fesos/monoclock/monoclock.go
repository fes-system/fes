// SPDX-License-Identifier: GPL-3.0-or-later

package monoclock

import (
	"sync/atomic"
	"time"
)

// origin anchors the process-wide monotonic epoch. On bare-metal FesOS,
// time.Now()/time.Since() use runtime/goos.Nanotime (CNTPCT_EL0), which is
// strictly monotonic and unaffected by SNTP wall-clock adjustments. On host
// OSes, Go's monotonic reading uses CLOCK_MONOTONIC.
var origin = time.Now()

var last atomic.Uint64

// NowNS returns a strictly positive, non-decreasing monotonic timestamp in
// nanoseconds shared across FesOS video (FESF) and audio (FESA) capture paths.
func NowNS() uint64 {
	d := time.Since(origin)
	var ns uint64
	if d > 0 {
		ns = uint64(d)
	}
	if ns == 0 {
		ns = 1
	}
	for {
		prev := last.Load()
		if ns < prev {
			ns = prev
		}
		if last.CompareAndSwap(prev, ns) {
			return ns
		}
	}
}
