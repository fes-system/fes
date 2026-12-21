//go:build linux

package httpapi

import (
	"time"

	"golang.org/x/sys/unix"
)

var monotonicFallbackOrigin = time.Now()

func monotonicNowNS() uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err == nil {
		return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec)
	}
	return uint64(time.Since(monotonicFallbackOrigin).Nanoseconds()) + 1
}
