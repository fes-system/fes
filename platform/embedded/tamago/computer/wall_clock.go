// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"time"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

// WallClockSynced reports whether t is at or after the 2026-01-01 floor (#1433).
func WallClockSynced(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	y, m, d := t.Date()
	return y > 2026 || (y == 2026 && (m > time.January || (m == time.January && d >= 1)))
}

// WallClockSyncedFloor returns 2026-01-01 12:00:00 UTC (Thursday).
func WallClockSyncedFloor() time.Time {
	return time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
}

// SetWallClock programs fes.rtc.wall-clock while execution is held. If local is
// before 2026-01-01, WallClockSyncedFloor() is sent instead (matching fes_gp.cpp).
func (c *Computer) SetWallClock(ctx context.Context, local time.Time) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityRtcWallClock == 0 || !c.resetHeld {
		return ErrArgument
	}
	t := local
	if !WallClockSynced(t) {
		t = WallClockSyncedFloor()
	}
	year := t.Year()
	if year < int(g.FesComputerWallClockMinYear) || year > int(g.FesComputerWallClockMaxYear) {
		return ErrArgument
	}
	sec := t.Second()
	if sec > 59 {
		sec = 59
	}
	words := [4]uint16{
		uint16(year),
		uint16(int(t.Month()) | (t.Day() << 8)),
		uint16(t.Hour() | (t.Minute() << 8)),
		uint16(sec | ((int(t.Weekday()) + 1) << 8)),
	}
	o, err := c.begin(ctx, "wall-clock")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	for i, word := range words {
		if err := o.mutate(g.FesComputerOpcodeWallClock, uint32(i), word); err != nil {
			return err
		}
	}
	return nil
}
