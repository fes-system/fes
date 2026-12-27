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
	} {
		rows := [9]uint16{8: uint16(tc.mods)}
		rows[tc.usage/16] = 1 << (tc.usage % 16)
		keys := spectrumKeyboard
		if tc.machine == "zx81" {
			keys = zx81Keyboard
		}
		c := programmingKeys(tc.machine, rows)
		label, legend := c.readout(tc.machine, keys)
		if label != tc.label || legend != tc.legend {
			t.Errorf("%s modifiers %#x usage %#x read %q (%q), want %q (%q)", tc.machine, tc.mods, tc.usage, label, legend, tc.label, tc.legend)
		}
	}
}
