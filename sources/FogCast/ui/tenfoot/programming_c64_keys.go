package tenfoot

// Mirror c64_keyboard.v. The two Shift switches are independent. Either
// Ctrl closes CTRL, and either Alt closes the Commodore switch.
func c64ProgrammingKeys(hid programmingChord) programmingChord {
	var keys programmingChord
	keys[8] = hid[8]&guestEitherShift | (hid[8]|hid[8]>>4)&(guestCtrlBit|guestAltBit)
	for _, row := range c64Keyboard {
		for _, k := range row {
			// RESTORE is off the matrix. SHIFT LOCK is a mechanical
			// latch on the left Shift, not the USB Caps Lock key.
			if u := k.usage; u != 0 && u != guestLock && u < guestCtrl && hid.has(u) {
				keys.press(u)
			}
		}
	}
	// F2/F4/F6/F8, Left and Up each assert left Shift and the preceding
	// USB usage (odd function key, Right or Down).
	for _, alias := range [...]uint8{0x3b, 0x3d, 0x3f, 0x41, 0x50, 0x52} {
		if hid.has(alias) {
			keys[8] |= guestShiftBit
			keys.press(alias - 1)
		}
	}
	return keys
}

// Follow the native C64 legends and cores/fes-c64/openrom/keymap.asm. Control
// takes priority. Commodore + Shift changes the character set.
func (c programmingChord) c64Legend(key guestKey, readout bool) string {
	u := key.usage
	shift, logo := c[8]&guestEitherShift != 0, c.has(guestAlt)
	if c.has(guestCtrl) {
		if u >= 0x1e && u <= 0x27 {
			return [...]string{
				"BLACK", "WHITE", "RED", "CYAN", "PURPLE", "GREEN", "BLUE", "YELLOW", "RVS ON", "RVS OFF",
			}[u-0x1e]
		}
		if readout {
			return ""
		}
	} else if logo && shift {
		if readout && u >= guestCtrl {
			return "CASE"
		}
		if readout {
			return ""
		}
	} else if logo && u >= 0x1e && u <= 0x25 {
		return [...]string{
			"ORANGE", "BROWN", "LT RED", "DK GRAY", "GRAY", "LT GREEN", "LT BLUE", "LT GRAY",
		}[u-0x1e]
	}
	if u == 0x28 {
		return "↵"
	}
	if readout && u == 0x29 && (shift || logo) {
		return "RUN"
	}
	if readout && !shift && !logo && u != 0x29 {
		return ""
	}
	switch {
	case u >= 0x1e && u <= 0x26:
		return string("!\"#$%&'()"[u-0x1e])
	case u == 0x34:
		return "["
	case u == 0x33:
		return "]"
	case u >= 0x36 && u <= 0x38:
		return string("<>?"[u-0x36])
	}
	return key.legend
}
