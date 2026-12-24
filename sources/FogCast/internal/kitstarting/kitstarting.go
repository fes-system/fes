// Package kitstarting tells the kit's agent whether the kit's software is still
// proving that it starts. The software supervisor accepts a start only after
// the launcher has drawn without a break for a while, and reloads the FPGA and
// starts over when that does not happen in time. A live monitor page is load
// that a starting kit does not need.
package kitstarting

import (
	"context"
	"os"
	"sync/atomic"
	"time"
)

const (
	poll = 250 * time.Millisecond
	// steady is a little shorter than the supervisor's own 10 seconds, so
	// nobody who waited for the supervisor to accept the start is refused.
	steady = 8 * time.Second
	// giveUp is past the supervisor's deadline (180 seconds, and 10 of steady
	// readiness). Software that still runs then is not being tried any more,
	// such as a recovery without a launcher.
	giveUp = 200 * time.Second
)

// Watch follows this start of the kit's software and returns whether it is
// still going on. Once over it stays over: every start has its own agent.
// Software without a supervisor is never starting.
func Watch(ctx context.Context) func() bool {
	path := os.Getenv("FES_SOFTWARE_READY_FILE")
	if path == "" {
		return func() bool { return false }
	}
	return watch(ctx, path, poll, steady, giveUp)
}

func watch(ctx context.Context, path string, poll, steady, giveUp time.Duration) func() bool {
	var over atomic.Bool
	go func() {
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		began := time.Now()
		var since time.Time
		for {
			// The launcher writes the file after a shown frame and removes it
			// after a refused one.
			if _, err := os.Stat(path); err != nil {
				since = time.Time{}
			} else if since.IsZero() {
				since = time.Now()
			}
			if (!since.IsZero() && time.Since(since) >= steady) || time.Since(began) >= giveUp {
				over.Store(true)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() bool { return !over.Load() }
}
