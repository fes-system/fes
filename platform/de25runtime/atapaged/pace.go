// SPDX-License-Identifier: GPL-3.0-or-later

package atapaged

import "time"

// A core asks for the next sector soon after it has one. On FesOS every
// goroutine runs on one CPU, and giving it up costs 10 to 30 ms, as much as 50
// sectors. So the server keeps looking for a while, but lets others run often
// enough for the network, the input and the picture.
const (
	nextRequestWait = 400 * time.Microsecond
	holdLimit       = 2 * time.Millisecond
)

type pollPace struct {
	answered time.Time // the last request
	held     time.Time // when others last could run
}

// next reports whether to look again at once after a poll, and whether to let
// others run before that.
func (p *pollPace) next(now time.Time, handled bool) (again, yield bool) {
	if handled {
		p.answered = now
	}
	if now.Sub(p.answered) > nextRequestWait {
		p.held = now
		return false, false
	}
	return true, now.Sub(p.held) > holdLimit
}
