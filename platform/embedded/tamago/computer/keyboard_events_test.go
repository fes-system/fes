// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"testing"

	g "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
)

func TestKeyboardEventsOrderingAndRollback(t *testing.T) {
	want := wanted()
	want.Minor = 1
	want.Capabilities |= g.FesComputerCapabilityKeyboardEvents
	f := fixture(want)

	type sentEv struct {
		opcode uint32
		code   uint8
		press  bool
	}
	var sent []sentEv
	var delivered, dropped uint16
	rejectAfter := 100
	dropCount := 0

	f.writeHook = func(word uint32) error {
		if (f.gpo^word)&g.FesComputerRequestMask == 0 {
			t.Fatal("toggle missing")
		}
		f.gpo = word
		f.gpi = g.FesComputerSignature
		if word&g.FesComputerRequestMask != 0 {
			f.gpi |= g.FesComputerAckMask
		}
		op := (word >> 24) & 0x7f
		idx := uint8((word >> 16) & 0xff)
		arg := uint16(word & 0xffff)
		switch op {
		case g.FesComputerOpcodeIdentity:
			f.gpi |= uint32(f.words[idx])
		case g.FesComputerOpcodeKeyboardEvent:
			sent = append(sent, sentEv{op, idx, arg == uint16(g.FesComputerKeyboardEventPress)})
			if len(sent) > rejectAfter {
				// Not accepted
				f.gpi |= uint32((delivered & 0x3f) | ((dropped & 0x3f) << g.FesComputerKeyboardStatusDroppedShift))
				return nil
			}
			// Accepted + queued
			f.gpi |= uint32(g.FesComputerKeyboardStatusAcceptedMask | g.FesComputerKeyboardStatusQueuedMask)
			f.gpi |= uint32((delivered & 0x3f) | ((dropped & 0x3f) << g.FesComputerKeyboardStatusDroppedShift))
		case g.FesComputerOpcodeKeyboardStatus:
			if dropCount > 0 {
				dropped = (dropped + uint16(dropCount)) % uint16(g.FesComputerKeyboardStatusCountModulus)
				dropCount = 0
			} else {
				delivered = (delivered + uint16(len(sent))) % uint16(g.FesComputerKeyboardStatusCountModulus)
			}
			f.gpi |= uint32((delivered & 0x3f) | ((dropped & 0x3f) << g.FesComputerKeyboardStatusDroppedShift))
		}
		return nil
	}

	c, err := Open(context.Background(), f, limits(), want)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Press LeftShift (0xe1 = mod bit 1) + 'a' (usage 4 -> row 0 bit 4)
	rows := [9]uint16{0: 1 << 4, 8: 1 << 1}
	if err := c.KeyboardEvents(context.Background(), rows); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].code != 0xe1 || !sent[0].press || sent[1].code != 4 || !sent[1].press {
		t.Fatalf("unexpected press order (want modifier before key): %+v", sent)
	}
	if c.keyEvents.Pending() {
		t.Fatal("expected settled events")
	}

	// Release both: key release must precede modifier release.
	sent = nil
	if err := c.KeyboardEvents(context.Background(), [9]uint16{}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0].code != 4 || sent[0].press || sent[1].code != 0xe1 || sent[1].press {
		t.Fatalf("unexpected release order (want key before modifier): %+v", sent)
	}

	// Test dropped rollback: press 'b' (usage 5), core drops 1 queued event on status read.
	sent = nil
	dropCount = 1
	if err := c.KeyboardEvents(context.Background(), [9]uint16{0: 1 << 5}); err != nil {
		t.Fatal(err)
	}
	if !c.keyEvents.Pending() {
		t.Fatal("dropped event should keep pending=true")
	}
	sent = nil
	pending, err := c.ServiceKeyboard(context.Background())
	if err != nil || pending {
		t.Fatalf("retry service failed: pending=%t err=%v", pending, err)
	}
	if len(sent) != 1 || sent[0].code != 5 || !sent[0].press {
		t.Fatalf("dropped event was not resent: %+v", sent)
	}
}
