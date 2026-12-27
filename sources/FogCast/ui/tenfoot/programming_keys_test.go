package tenfoot

import "testing"

func TestProgrammingChordReadout(t *testing.T) {
	for _, tc := range []struct {
		machine       string
		mods, usage   uint8
		label, legend string
	}{
		{"spectrum", 0, 0x13, "P", "PRINT"},
		{"spectrum", 0x10, 0x13, "SYMBOL + P", "\""},
		{"spectrum", 0x20, 0x1e, "CAPS + 1", "EDIT"},
		{"spectrum", 0, 0x2a, "CAPS + 0", "DELETE"},
		{"spectrum", 0, 0x29, "CAPS + SPACE", "BREAK"},
		{"spectrum", 0, 0x50, "CAPS + 5", "←"},
		{"spectrum", 0, 0x51, "CAPS + 6", "↓"},
		{"spectrum", 0, 0x52, "CAPS + 7", "↑"},
		{"spectrum", 0, 0x4f, "CAPS + 8", "→"},
		{"spectrum", 0, 0x2d, "SYMBOL + J", "-"},
		{"spectrum", 2, 0x2d, "SYMBOL + 0", "_"},
		{"spectrum", 0, 0x2e, "SYMBOL + L", "="},
		{"spectrum", 2, 0x2e, "SYMBOL + K", "+"},
		{"spectrum", 0, 0x33, "SYMBOL + O", ";"},
		{"spectrum", 2, 0x33, "SYMBOL + Z", ":"},
		{"spectrum", 0, 0x34, "SYMBOL + 7", "'"},
		{"spectrum", 2, 0x34, "SYMBOL + P", "\""},
		{"spectrum", 0, 0x36, "SYMBOL + N", ","},
		{"spectrum", 2, 0x36, "SYMBOL + R", "<"},
		{"spectrum", 0, 0x37, "SYMBOL + M", "."},
		{"spectrum", 2, 0x37, "SYMBOL + T", ">"},
		{"spectrum", 0, 0x38, "SYMBOL + V", "/"},
		{"spectrum", 2, 0x38, "SYMBOL + C", "?"},
		{"zx81", 0, 0x13, "P", "PRINT"},
		{"zx81", 2, 0x13, "SHIFT + P", "\""},
		{"zx81", 0x20, 0x14, "SHIFT + Q", "\"\""},
		{"zx81", 0, 0x1a, "W", "UNPLOT"},
		{"zx81", 2, 0x1a, "SHIFT + W", "OR"},
		{"zx81", 2, 0x16, "SHIFT + S", "LPRINT"},
		{"zx81", 2, 0x28, "SHIFT + NEWLINE", "FUNCTION"},
		{"zx81", 2, 0x2c, "SHIFT + SPACE", "£"},
		{"zx81", 0, 0x2a, "SHIFT + 0", "RUBOUT"},
		{"zx81", 1, 0x37, ".", ","},
		{"zx81", 0, 0x4f, "", ""},
		{"zx81", 0, 0x34, "", ""},
		{"c64", 0, 0x2a, "DEL", ""},
		{"c64", 2, 0x2a, "SHIFT + DEL", "INST"},
		{"c64", 0x20, 0x4a, "SHIFT + HOME", "CLR"},
		{"c64", 0, 0x29, "RUN", "STOP"},
		{"c64", 0, 0x57, "+", ""},
		{"c64", 0, 0x2f, "@", ""},
		{"c64", 0, 0x30, "*", ""},
		{"c64", 0, 0x4b, "↑", ""},
		{"c64", 0, 0x51, "↓", ""},
		{"c64", 0, 0x52, "SHIFT + ↓", "↑"},
		{"c64", 0, 0x50, "SHIFT + →", "←"},
		{"c64", 0, 0x3a, "F1", ""},
		{"c64", 0, 0x3b, "SHIFT + F1", "F2"},
		{"c64", 0, 0x3d, "SHIFT + F3", "F4"},
		{"c64", 0, 0x3f, "SHIFT + F5", "F6"},
		{"c64", 0, 0x41, "SHIFT + F7", "F8"},
		{"c64", 0, 0x1f, "2", ""},
		{"c64", 2, 0x1f, "SHIFT + 2", "\""},
		{"c64", 0x20, 0x38, "SHIFT + /", "?"},
		{"c64", 1, 0x1e, "CTRL + 1", "BLACK"},
		{"c64", 0x10, 0x27, "CTRL + 0", "RVS OFF"},
		{"c64", 4, 0x1e, "C= + 1", "ORANGE"},
		{"c64", 0x40, 0x25, "C= + 8", "LT GRAY"},
		{"c64", 7, 0x20, "CTRL + C= + SHIFT + 3", "RED"},
		{"c64", 6, 0, "C= + SHIFT", "CASE"},
		{"c64", 0, guestLock, "", ""},
	} {
		rows := [9]uint16{8: uint16(tc.mods)}
		rows[tc.usage/16] = 1 << (tc.usage % 16)
		c := programmingKeys(tc.machine, rows)
		label, legend := c.readout(tc.machine, GuestKeyboard{Machine: tc.machine}.rows())
		if label != tc.label || legend != tc.legend {
			t.Errorf("%s modifiers %#x usage %#x read %q (%q), want %q (%q)", tc.machine, tc.mods, tc.usage, label, legend, tc.label, tc.legend)
		}
	}
}

func TestProgrammingC64PhysicalKeys(t *testing.T) {
	// All switches already present on the modal keyboard must be reachable
	// independently. In particular, right Shift must not light left Shift.
	for _, row := range c64Keyboard {
		for _, k := range row {
			var hid programmingChord
			if k.usage >= guestCtrl {
				hid[8] = 1 << (k.usage - guestCtrl)
			} else {
				hid.press(k.usage)
			}
			want := hid
			if k.usage == 0 || k.usage == guestLock {
				want = programmingChord{}
			}
			if got := programmingKeys("c64", hid); got != want {
				t.Errorf("%s (%#x) got %x, want %x", k.label, k.usage, got, want)
			}
		}
	}
	for i, symbol := range "!\"#$%&'()" {
		k := c64Keyboard[0][i+1]
		if got := (programmingChord{}).legend("c64", i+1, k); got != string(symbol) {
			t.Errorf("idle %s legend = %q, want %q", k.label, got, symbol)
		}
	}
}
