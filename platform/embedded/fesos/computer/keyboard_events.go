// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const maxQueuedKeyEvents = 32

// KeyboardEvents tracks the host side of fes.keyboard.events (mister-packages
// computer-io.md): desired keys, core-accepted keys, and unsettled queued
// events settled or rolled back via mod-64 delivered/dropped counts.
type KeyboardEvents struct {
	desired   [4]uint64
	reported  [4]uint64
	unsettled []keyEvent
	delivered uint16
	dropped   uint16
}

type keyEvent struct {
	code  uint8
	press bool
}

func bitTest(bits *[4]uint64, code uint8) bool {
	return (bits[code/64]>>(code%64))&1 != 0
}

func bitSet(bits *[4]uint64, code uint8, val bool) {
	if val {
		bits[code/64] |= 1 << (code % 64)
	} else {
		bits[code/64] &^= 1 << (code % 64)
	}
}

// Reset clears desired, reported, unsettled queue, and delivery counters.
func (k *KeyboardEvents) Reset() {
	k.desired = [4]uint64{}
	k.reported = [4]uint64{}
	k.unsettled = k.unsettled[:0]
	k.delivered = 0
	k.dropped = 0
}

// SetDesired sets the desired key bitmap from the 9-row HID matrix.
func (k *KeyboardEvents) SetDesired(rows [9]uint16) {
	k.desired = [4]uint64{}
	for row := 0; row < int(g.FesComputerKeyboardUsageRows); row++ {
		for bit := 0; bit < 16; bit++ {
			if (rows[row]>>bit)&1 != 0 {
				bitSet(&k.desired, uint8(row*16+bit), true)
			}
		}
	}
	for bit := 0; bit < 8; bit++ {
		if (rows[g.FesComputerKeyboardModifierRow]>>bit)&1 != 0 {
			bitSet(&k.desired, uint8(g.FesComputerKeyboardModifierFirstUsage)+uint8(bit), true)
		}
	}
}

// Pending reports whether desired differs from reported or events remain unsettled.
func (k *KeyboardEvents) Pending() bool {
	return k.desired != k.reported || len(k.unsettled) > 0
}

func isKeyModifier(code uint16) bool {
	return code >= uint16(g.FesComputerKeyboardModifierFirstUsage) &&
		code < uint16(g.FesComputerKeyboardModifierFirstUsage)+8
}

func (k *KeyboardEvents) next() (keyEvent, bool) {
	if k.desired == k.reported {
		return keyEvent{}, false
	}
	// Pass 0: key releases, Pass 1: modifier releases, Pass 2: modifier presses, Pass 3: key presses.
	for pass := 0; pass < 4; pass++ {
		press := pass >= 2
		wantMod := pass == 1 || pass == 2
		for code := 0; code < 256; code++ {
			if isKeyModifier(uint16(code)) != wantMod {
				continue
			}
			c := uint8(code)
			if bitTest(&k.desired, c) == press && bitTest(&k.reported, c) != press {
				return keyEvent{code: c, press: press}, true
			}
		}
	}
	return keyEvent{}, false
}

func (k *KeyboardEvents) counts(status uint16) error {
	allowed := uint16(g.FesComputerKeyboardStatusDeliveredMask | g.FesComputerKeyboardStatusDroppedMask)
	if status&^allowed != 0 {
		return ErrProtocol
	}
	delivered := status & uint16(g.FesComputerKeyboardStatusDeliveredMask)
	dropped := (status & uint16(g.FesComputerKeyboardStatusDroppedMask)) >> g.FesComputerKeyboardStatusDroppedShift
	modulus := uint16(g.FesComputerKeyboardStatusCountModulus)
	done := int((delivered + modulus - k.delivered) % modulus)
	lost := int((dropped + modulus - k.dropped) % modulus)
	if done+lost > len(k.unsettled) {
		return ErrProtocol
	}
	k.delivered = delivered
	k.dropped = dropped
	if done > 0 {
		copy(k.unsettled, k.unsettled[done:])
		k.unsettled = k.unsettled[:len(k.unsettled)-done]
	}
	for ; lost > 0; lost-- {
		last := k.unsettled[len(k.unsettled)-1]
		bitSet(&k.reported, last.code, !last.press)
		k.unsettled = k.unsettled[:len(k.unsettled)-1]
	}
	return nil
}

// Service advances fes.keyboard.events using exchange, returning when the diff
// is drained, the core stops accepting, or maxQueuedKeyEvents are sent.
func (k *KeyboardEvents) Service(exchange func(opcode, index uint32, argument uint16) (uint16, error)) error {
	return k.ServiceOpcodes(g.FesComputerOpcodeKeyboardEvent, g.FesComputerOpcodeKeyboardStatus, exchange)
}

// ServiceOpcodes advances an event-queue keyboard using caller-supplied
// event and status opcodes (fes.computer or fes.core 2.0).
func (k *KeyboardEvents) ServiceOpcodes(eventOpcode, statusOpcode uint32, exchange func(opcode, index uint32, argument uint16) (uint16, error)) error {
	for sent := 0; sent < maxQueuedKeyEvents; sent++ {
		ev, ok := k.next()
		if !ok {
			break
		}
		arg := uint16(g.FesComputerKeyboardEventRelease)
		if ev.press {
			arg = uint16(g.FesComputerKeyboardEventPress)
		}
		status, err := exchange(eventOpcode, uint32(ev.code), arg)
		if err != nil {
			return err
		}
		accepted := status&uint16(g.FesComputerKeyboardStatusAcceptedMask) != 0
		queued := status&uint16(g.FesComputerKeyboardStatusQueuedMask) != 0
		if queued && !accepted {
			return ErrProtocol
		}
		countBits := status &^ uint16(g.FesComputerKeyboardStatusAcceptedMask|g.FesComputerKeyboardStatusQueuedMask)
		if err := k.counts(countBits); err != nil {
			return err
		}
		if !accepted {
			return nil
		}
		bitSet(&k.reported, ev.code, ev.press)
		if !queued {
			continue
		}
		if len(k.unsettled) == maxQueuedKeyEvents {
			return ErrProtocol
		}
		k.unsettled = append(k.unsettled, ev)
	}
	if len(k.unsettled) == 0 {
		return nil
	}
	status, err := exchange(statusOpcode, 0, 0)
	if err != nil {
		return err
	}
	return k.counts(status)
}

// KeyboardEvents updates the desired key snapshot for fes.keyboard.events and
// immediately performs one service pass if execution is released.
func (c *Computer) KeyboardEvents(ctx context.Context, rows [9]uint16) (err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityKeyboardEvents == 0 ||
		uint32(rows[0])&g.FesComputerKeyboardReservedRow0Mask != 0 ||
		uint32(rows[g.FesComputerKeyboardModifierRow])&^g.FesComputerKeyboardModifierMask != 0 {
		return ErrArgument
	}
	o, err := c.begin(ctx, "keyboard-events")
	if err != nil {
		return err
	}
	defer func() { o.finish(err) }()
	c.keyEvents.SetDesired(rows)
	if c.resetHeld {
		return nil
	}
	return o.withInputBatch(func() error {
		return c.keyEvents.Service(o.exchange)
	})
}

// ServiceKeyboard flushes pending key events and settles queued delivery counts.
func (c *Computer) ServiceKeyboard(ctx context.Context) (pending bool, err error) {
	if c.identity.Capabilities&g.FesComputerCapabilityKeyboardEvents == 0 || c.resetHeld {
		return false, nil
	}
	o, err := c.begin(ctx, "service-keyboard")
	if err != nil {
		return false, err
	}
	defer func() { o.finish(err) }()
	err = o.withInputBatch(func() error {
		return c.keyEvents.Service(o.exchange)
	})
	if err != nil {
		return false, err
	}
	return c.keyEvents.Pending(), nil
}
