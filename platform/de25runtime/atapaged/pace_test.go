// SPDX-License-Identifier: GPL-3.0-or-later

package atapaged

import (
	"testing"
	"time"
)

func TestPollPace(t *testing.T) {
	var p pollPace
	now := time.Unix(1000, 0)
	step := func(after time.Duration, handled, wantAgain, wantYield bool) {
		t.Helper()
		now = now.Add(after)
		if again, yield := p.next(now, handled); again != wantAgain || yield != wantYield {
			t.Fatalf("again %v, yield %v, want %v, %v", again, yield, wantAgain, wantYield)
		}
	}
	step(0, false, false, false) // nothing asked yet
	step(time.Millisecond, true, true, false)
	step(300*time.Microsecond, false, true, false) // the next sector may come
	step(200*time.Microsecond, false, false, false)

	// A long read: others get their turn every 5 ms, also if a request is
	// always waiting.
	for range 4 {
		for range 20 {
			step(250*time.Microsecond, true, true, false)
		}
		step(250*time.Microsecond, true, true, true)
		p.held = now
	}
	step(400*time.Microsecond, false, true, false)
	step(time.Microsecond, false, false, false)
}
