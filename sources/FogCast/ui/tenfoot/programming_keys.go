package tenfoot

import (
	"slices"
	"strings"
)

// ProgrammingKeyboard mirrors keyboard input already delivered to the guest.
// Held is the current HID matrix, Pressed keeps short taps visible and Last
// drives the persistent chord readout. The ninth row holds USB modifiers.
type ProgrammingKeyboard struct {
	PackageID           string
	Generation          uint64
	Machine, Model      string
	Held, Pressed, Last [9]uint16
}

// The ZX81 has a dedicated full stop where the Spectrum has SYMBOL SHIFT.
// The keywords and shifted legends follow key_word and key_shift in the
// ZX81 open ROM (openrom/hw.asm).
var zx81Keyboard = [][]guestKey{
	{
		{"1", "EDIT", 0x1e, 10}, {"2", "AND", 0x1f, 10}, {"3", "THEN", 0x20, 10}, {"4", "TO", 0x21, 10},
		{"5", "←", 0x22, 10}, {"6", "↓", 0x23, 10}, {"7", "↑", 0x24, 10}, {"8", "→", 0x25, 10},
		{"9", "GRAPH", 0x26, 10}, {"0", "RUBOUT", 0x27, 10},
	},
	{
		{"Q", "PLOT", 0x14, 10}, {"W", "UNPLOT", 0x1a, 10}, {"E", "REM", 0x08, 10}, {"R", "RUN", 0x15, 10},
		{"T", "RAND", 0x17, 10}, {"Y", "RETURN", 0x1c, 10}, {"U", "IF", 0x18, 10}, {"I", "INPUT", 0x0c, 10},
		{"O", "POKE", 0x12, 10}, {"P", "PRINT", 0x13, 10},
	},
	{
		{"A", "NEW", 0x04, 10}, {"S", "SAVE", 0x16, 10}, {"D", "DIM", 0x07, 10}, {"F", "FOR", 0x09, 10},
		{"G", "GOTO", 0x0a, 10}, {"H", "GOSUB", 0x0b, 10}, {"J", "LOAD", 0x0d, 10}, {"K", "LIST", 0x0e, 10},
		{"L", "LET", 0x0f, 10}, {"NEWLINE", "", 0x28, 10},
	},
	{
		{"SHIFT", "", guestShift, 10}, {"Z", "COPY", 0x1d, 10}, {"X", "CLEAR", 0x1b, 10},
		{"C", "CONT", 0x06, 10}, {"V", "CLS", 0x19, 10}, {"B", "SCROLL", 0x05, 10}, {"N", "NEXT", 0x11, 10},
		{"M", "PAUSE", 0x10, 10}, {".", ",", 0x37, 10}, {"SPACE", "BREAK", 0x2c, 10},
	},
}

// All four models share the same 40 switches. Build the alternative face
// legends once without changing the ZX81 rows used by the interactive keyboard.
var timexKeyboard = func() [][]guestKey {
	rows := slices.Clone(zx81Keyboard)
	rows[0], rows[2] = slices.Clone(rows[0]), slices.Clone(rows[2])
	rows[0][9].legend = "DELETE"
	rows[2][9].label = "ENTER"
	return rows
}()

// The ZX80 4K BASIC keywords run from A (LIST) to Z in ROM token order.
// Blank positions have no keyword. See openrom-zx80/tables.asm and edit.asm.
var zx80Keyboard = func() [][]guestKey {
	keywords := [...]string{
		"LIST", "RET", "CLS", "DIM", "SAVE", "FOR", "GOTO", "POKE", "INPUT", "RAND",
		"LET", "", "", "NEXT", "PRINT", "", "NEW", "RUN", "STOP", "CONT", "IF", "GOSUB",
		"LOAD", "CLEAR", "REM", "",
	}
	rows := make([][]guestKey, len(zx81Keyboard))
	for i, row := range zx81Keyboard {
		rows[i] = slices.Clone(row)
		for j, key := range row {
			if key.usage >= 4 && key.usage <= 29 {
				rows[i][j].legend = keywords[key.usage-4]
			}
		}
	}
	rows[0][0].legend = "NOT"
	rows[0][8].legend = "HOME"
	return rows
}()

func sinclairProgrammingRows(variant string) [][]guestKey {
	switch variant {
	case "zx80":
		return zx80Keyboard
	case "ts1000", "ts1500":
		return timexKeyboard
	default:
		return zx81Keyboard
	}
}

func zx80Legend(key guestKey, shifted bool) string {
	if shifted {
		// key_shift in openrom-zx80/tables.asm. The ZX80 types its ten
		// block graphics directly with Shift, without a graphics mode.
		switch {
		case key.usage >= 4 && key.usage <= 29:
			return [...]string{
				"▒", "OR", "?", "▖", "▘", "▗", "🮎", "**", "(", "-", "+", "=", ">", "<",
				")", "*", "▌", "▝", "▞", "🮏", "$", "/", "▄", ";", "\"", ":",
			}[key.usage-4]
		case key.usage == 0x28:
			return "EDIT"
		case key.usage == 0x2c:
			return "£"
		}
	}
	return key.legend
}

func zx81Legend(key guestKey, shifted bool) string {
	if shifted {
		switch {
		case key.usage >= 4 && key.usage <= 29:
			return [...]string{
				"STOP", "*", "?", "SLOW", "STEP", "FAST", "LLIST", "**", "(", "-", "+", "=", ">", "<",
				")", "\"", "\"\"", "<=", "LPRINT", "<>", "$", "/", "OR", ";", ">=", ":",
			}[key.usage-4]
		case key.usage == 0x28:
			return "FUNCTION"
		case key.usage == 0x2c:
			return "£"
		}
	}
	return key.legend
}

// Keep key positions in USB usage order so both the modal and docked
// keyboards can use the same guestKey tables.
type programmingChord [9]uint16

func (c programmingChord) has(usage uint8) bool {
	if usage >= 0xe0 {
		return c[8]&(1<<(usage-0xe0)) != 0
	}
	return c[usage/16]&(1<<(usage%16)) != 0
}

func (c *programmingChord) press(usage uint8) {
	c[usage/16] |= 1 << (usage % 16)
}

// Mirror spectrum_keyboard.v and zx81_keyboard.v. A PC punctuation key can
// stand for two Spectrum keys. In that case the PC Shift selects a symbol
// partner and does not also assert CAPS.
func programmingKeys(machine string, rows [9]uint16) programmingChord {
	c := programmingChord(rows)
	if machine == "c64" {
		return c64ProgrammingKeys(c)
	}
	c[8] = 0
	shift := rows[8]&guestEitherShift != 0
	if c.has(0x2a) { // Backspace
		c[8] |= guestShiftBit
		c.press(0x27) // 0
	}
	if machine == "spectrum" {
		if rows[8]&(guestCtrlBit|guestCtrlBit<<4) != 0 {
			c[8] |= guestCtrlBit
		}
		for _, k := range [...]struct{ usage, partner uint8 }{
			{0x29, 0x2c},                                           // Escape = CAPS + SPACE
			{0x50, 0x22}, {0x51, 0x23}, {0x52, 0x24}, {0x4f, 0x25}, // arrows = CAPS + 5/6/7/8
		} {
			if c.has(k.usage) {
				c[8] |= guestShiftBit
				c.press(k.partner)
			}
		}
		symbol := false
		for _, k := range [...]struct{ usage, plain, shifted uint8 }{
			{0x2d, 0x0d, 0x27}, // - _ => J 0
			{0x2e, 0x0f, 0x0e}, // = + => L K
			{0x33, 0x12, 0x1d}, // ; : => O Z
			{0x34, 0x24, 0x13}, // ' " => 7 P
			{0x36, 0x11, 0x15}, // , < => N R
			{0x37, 0x10, 0x17}, // . > => M T
			{0x38, 0x19, 0x06}, // / ? => V C
		} {
			if c.has(k.usage) {
				partner := k.plain
				if shift {
					partner = k.shifted
				}
				c[8] |= guestCtrlBit
				c.press(partner)
				symbol = true
			}
		}
		shift = shift && !symbol
	}
	if shift {
		c[8] |= guestShiftBit
	}
	return c
}

func (c programmingChord) legend(layout string, col int, key guestKey) string {
	if layout == "c64" {
		return c.c64Legend(key, false)
	}
	if key.usage == 0x28 && (layout == "spectrum" || !c.has(guestShift)) {
		return "↵"
	}
	switch layout {
	case "zx80":
		return zx80Legend(key, c.has(guestShift))
	case "zx81", "ts1000", "ts1500":
		return zx81Legend(key, c.has(guestShift))
	}
	k := GuestKeyboard{sticky: uint8(c[8])}
	return k.spectrumLegend(col, key)
}

// Name modifiers before their partner even when the partner comes first
// in the physical layout. Use the original chord after Shift is released.
func (c programmingChord) readout(layout string, rows [][]guestKey) (string, string) {
	var labels []string
	var legend string
	for _, modifiers := range []bool{true, false} {
		for _, row := range rows {
			for col, key := range row {
				if (key.usage >= guestCtrl) == modifiers && c.has(key.usage) {
					labels = append(labels, key.label)
					if layout == "c64" {
						// Only the keycap shows dormant alternatives like F2 on F1.
						legend = c.c64Legend(key, true)
					} else {
						legend = c.legend(layout, col, key)
					}
				}
			}
		}
	}
	return strings.Join(labels, " + "), legend
}
