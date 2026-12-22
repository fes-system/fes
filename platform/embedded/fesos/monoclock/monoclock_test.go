// SPDX-License-Identifier: GPL-3.0-or-later

package monoclock

import (
	"testing"
	"time"
)

func TestNowNSPositiveAndMonotonic(t *testing.T) {
	t1 := NowNS()
	if t1 == 0 {
		t.Fatal("NowNS returned 0, want > 0")
	}
	time.Sleep(2 * time.Millisecond)
	t2 := NowNS()
	if t2 < t1 {
		t.Fatalf("NowNS moved backwards: %d < %d", t2, t1)
	}
	if t2 == t1 {
		t.Fatalf("NowNS did not advance after sleep: %d", t2)
	}
}
