// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	uioKeyboard uint16 = 0x05
	// hps_io's ps2_device holds 32 bytes and reads as empty when all are used.
	ps2FifoBytes = 31
	// A PS/2 byte takes 11 clocks and a gap of up to 4 at >=10 kHz.
	ps2ByteMs = uint64(2)

	ps2Extended      uint16 = 0x100
	hidPrintScreen   uint8  = 0x46
	hidPause         uint8  = 0x48
	hidFirstUsage    uint8  = 0x04
	hidFirstModifier uint8  = 0xe0
)

// Main_MiSTer's ev2ps2 table by USB HID Keyboard/Keypad usage, 0x04 through 0x65.
var ps2Set2 = [0x65 - hidFirstUsage + 1]uint16{
	0x1c, 0x32, 0x21, 0x23, 0x24, 0x2b, 0x34, 0x33, 0x43, 0x3b, 0x42, 0x4b, 0x3a, // A-M
	0x31, 0x44, 0x4d, 0x15, 0x2d, 0x1b, 0x2c, 0x3c, 0x2a, 0x1d, 0x22, 0x35, 0x1a, // N-Z
	0x16, 0x1e, 0x26, 0x25, 0x2e, 0x36, 0x3d, 0x3e, 0x46, 0x45, // 1-9, 0
	0x5a, 0x76, 0x66, 0x0d, 0x29, // Enter, Esc, Backspace, Tab, Space
	0x4e, 0x55, 0x54, 0x5b, 0x5d, 0x5d, 0x4c, 0x52, 0x0e, 0x41, 0x49, 0x4a, // - = [ ] \ non-US # ; ' ` , . /
	0x58, // Caps Lock
	0x05, 0x06, 0x04, 0x0c, 0x03, 0x0b, 0x83, 0x0a, 0x01, 0x09, 0x78, 0x07, // F1-F12
	0, 0x7e, 0, // Print Screen, Scroll Lock, Pause
	ps2Extended | 0x70, ps2Extended | 0x6c, ps2Extended | 0x7d, // Insert, Home, Page Up
	ps2Extended | 0x71, ps2Extended | 0x69, ps2Extended | 0x7a, // Delete, End, Page Down
	ps2Extended | 0x74, ps2Extended | 0x6b, ps2Extended | 0x72, ps2Extended | 0x75, // Right, Left, Down, Up
	0x77, ps2Extended | 0x4a, 0x7c, 0x7b, 0x79, ps2Extended | 0x5a, // Num Lock, keypad / * - + Enter
	0x69, 0x72, 0x7a, 0x6b, 0x73, 0x74, 0x6c, 0x75, 0x7d, 0x70, 0x71, // keypad 1-9, 0, .
	0x61, ps2Extended | 0x2f, // non-US \, Application
}

var ps2Modifiers = [8]uint16{
	0x14, 0x12, 0x11, ps2Extended | 0x1f,
	ps2Extended | 0x14, 0x59, ps2Extended | 0x11, ps2Extended | 0x27,
}

// Ps2Bytes returns the PS/2 set 2 bytes Main_MiSTer sends for USB HID usage.
// Returns nil for unmapped usages and for Pause release (which has no break code).
func Ps2Bytes(usage uint8, press bool) []byte {
	if usage == hidPause {
		if press {
			return []byte{0xe1, 0x14, 0x77, 0xe1, 0xf0, 0x14, 0xf0, 0x77}
		}
		return nil
	}
	if usage == hidPrintScreen {
		if press {
			return []byte{0xe0, 0x12, 0xe0, 0x7c}
		}
		return []byte{0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12}
	}
	var code uint16
	switch {
	case usage >= hidFirstUsage && int(usage-hidFirstUsage) < len(ps2Set2):
		code = ps2Set2[usage-hidFirstUsage]
	case usage >= hidFirstModifier && usage < hidFirstModifier+8:
		code = ps2Modifiers[usage-hidFirstModifier]
	}
	if code == 0 {
		return nil
	}
	var out []byte
	if code&ps2Extended != 0 {
		out = append(out, 0xe0)
	}
	if !press {
		out = append(out, 0xf0)
	}
	return append(out, byte(code))
}

func keyBitTest(bits *[4]uint64, code uint8) bool {
	return (bits[code/64]>>(code%64))&1 != 0
}

func keyBitSet(bits *[4]uint64, code uint8, val bool) {
	if val {
		bits[code/64] |= 1 << (code % 64)
	} else {
		bits[code/64] &^= 1 << (code % 64)
	}
}

// Keyboard tracks desired vs sent keys and emits UIO_KEYBOARD PS/2 set 2 events
// paced to hps_io's 31-byte usable FIFO budget, matching native/mister_keyboard.cpp.
type Keyboard struct {
	desired   [4]uint64
	sent      [4]uint64
	fifoBytes int
	fifoMs    uint64
}

// Reset clears held/pending keys and FIFO occupancy for a new core image.
func (k *Keyboard) Reset() {
	k.desired = [4]uint64{}
	k.sent = [4]uint64{}
	k.fifoBytes = 0
}

// SetDesired replaces the desired key state from a 9-row fes.keyboard.hid matrix.
func (k *Keyboard) SetDesired(rows [9]uint16) {
	k.desired = [4]uint64{}
	for row := 0; row < int(cg.FesComputerKeyboardUsageRows); row++ {
		for bit := 0; bit < 16; bit++ {
			if (rows[row]>>bit)&1 != 0 {
				keyBitSet(&k.desired, uint8(row*16+bit), true)
			}
		}
	}
	for bit := 0; bit < 8; bit++ {
		if (rows[cg.FesComputerKeyboardModifierRow]>>bit)&1 != 0 {
			keyBitSet(&k.desired, hidFirstModifier+uint8(bit), true)
		}
	}
}

// Pending reports whether key edges remain unsent due to FIFO pacing.
func (k *Keyboard) Pending() bool {
	return k.desired != k.sent
}

func nextKeyEvent(desired, sent [4]uint64) (code uint8, press bool, ok bool) {
	// Match native NextKeyboardEvent ordering so chords never race modifiers:
	// 1) ordinary releases, 2) modifier releases, 3) modifier presses, 4) ordinary presses.
	for i := 0; i < int(hidFirstModifier); i++ {
		c := uint8(i)
		if keyBitTest(&sent, c) && !keyBitTest(&desired, c) {
			return c, false, true
		}
	}
	for i := int(hidFirstModifier); i < int(hidFirstModifier)+8; i++ {
		c := uint8(i)
		if keyBitTest(&sent, c) && !keyBitTest(&desired, c) {
			return c, false, true
		}
	}
	for i := int(hidFirstModifier); i < int(hidFirstModifier)+8; i++ {
		c := uint8(i)
		if keyBitTest(&desired, c) && !keyBitTest(&sent, c) {
			return c, true, true
		}
	}
	for i := 0; i < int(hidFirstModifier); i++ {
		c := uint8(i)
		if keyBitTest(&desired, c) && !keyBitTest(&sent, c) {
			return c, true, true
		}
	}
	for i := int(hidFirstModifier) + 8; i < 256; i++ {
		c := uint8(i)
		if keyBitTest(&sent, c) && !keyBitTest(&desired, c) {
			return c, false, true
		}
	}
	for i := int(hidFirstModifier) + 8; i < 256; i++ {
		c := uint8(i)
		if keyBitTest(&desired, c) && !keyBitTest(&sent, c) {
			return c, true, true
		}
	}
	return 0, false, false
}

// Service emits queued UIO_KEYBOARD commands to d up to the estimated FIFO budget.
func (k *Keyboard) Service(ctx context.Context, d *Driver, nowMs uint64, deadline time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if nowMs > k.fifoMs {
		drained := int((nowMs - k.fifoMs) / ps2ByteMs)
		if drained > k.fifoBytes {
			drained = k.fifoBytes
		}
		k.fifoBytes -= drained
		if k.fifoBytes > 0 {
			k.fifoMs += uint64(drained) * ps2ByteMs
		} else {
			k.fifoMs = nowMs
		}
	}
	for {
		code, press, ok := nextKeyEvent(k.desired, k.sent)
		if !ok {
			return nil
		}
		bytes := Ps2Bytes(code, press)
		if k.fifoBytes+len(bytes) > ps2FifoBytes {
			return nil
		}
		if len(bytes) > 0 {
			words := make([]uint16, 1+len(bytes))
			words[0] = uioKeyboard
			for i, b := range bytes {
				words[i+1] = uint16(b)
			}
			if err := d.exchangeNoReply(ctx, targetUserIO, words, deadline); err != nil {
				return err
			}
		}
		k.fifoBytes += len(bytes)
		keyBitSet(&k.sent, code, press)
	}
}
