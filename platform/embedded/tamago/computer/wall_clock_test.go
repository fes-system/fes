// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

func TestSetWallClockFloorAndEncoding(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityRtcWallClock
	f := fixture(want)
	var words [4]uint16
	f.writeHook = func(word uint32) error {
		f.gpo = word
		f.gpi = g.FesComputerSignature
		if word&g.FesComputerRequestMask != 0 {
			f.gpi |= g.FesComputerAckMask
		}
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		if op == g.FesComputerOpcodeIdentity {
			f.gpi |= uint32(f.words[idx])
		} else if op == g.FesComputerOpcodeWallClock {
			words[idx] = arg
		}
		return nil
	}
	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	// Unsynced 1970 clock falls back to 2026-01-01 12:00:00 Thu (wday 4 -> +1 = 5).
	if err := c.SetWallClock(context.Background(), time.Unix(100, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	if words != [4]uint16{2026, 1 | (1 << 8), 12, 0 | (5 << 8)} {
		t.Fatalf("unexpected floor wall clock words: %+v", words)
	}
	// Explicit 2026-12-08 22:15:30 Tue (wday 2 -> +1 = 3).
	if err := c.SetWallClock(context.Background(), time.Date(2026, 12, 8, 22, 15, 30, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if words != [4]uint16{2026, 12 | (8 << 8), 22 | (15 << 8), 30 | (3 << 8)} {
		t.Fatalf("unexpected wall clock words: %+v", words)
	}
}
