//go:build !linux

package httpapi

import "time"

var monotonicFallbackOrigin = time.Now()

func monotonicNowNS() uint64 {
	return uint64(time.Since(monotonicFallbackOrigin).Nanoseconds()) + 1
}
