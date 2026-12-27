package tenfoot

import "image"

// GuestKeyboard is a value snapshot. Modifiers only affect the next tap
// except SHIFT LOCK, which stays latched in the UI until unlocked or closed.
// No switch is held on the core between taps.
type GuestKeyboard struct {
	Machine                                  string
	Model                                    string
	Setup                                    bool // X opens the machine's setup room when there is no picker
	Busy                                     bool
	Reference                                bool // no session-bound keyboard service on this platform
	Status                                   string
	ProgrammingAvailable, ProgrammingEnabled bool

	row, col int
	// Retain the horizontal position across unequal rows and the space bar.
	anchor int
	sticky uint8
	lock   bool
}

type guestKey struct {
	label, legend string
	usage         uint8 // USB Keyboard/Keypad page, zero for an unavailable key
	width         int   // tenths of a key pitch
}

const (
	guestCtrl  = 0xe0
	guestShift = 0xe1
	guestAlt   = 0xe2
	guestLock  = 0x39 // local shift lock, never sent as USB Caps Lock

	guestCtrlBit     = 1 << (guestCtrl - 0xe0)
	guestShiftBit    = 1 << (guestShift - 0xe0)
	guestAltBit      = 1 << (guestAlt - 0xe0)
	guestEitherShift = guestShiftBit | 1<<(0xe5-0xe0)
)

// c64_keyboard.v maps Alt to Commodore, keypad + to +, and several US
// punctuation keys to different legends. RESTORE is a separate NMI switch
// with no USB binding. The four main rows are each 17.4 key pitches wide.
var c64Keyboard = [][]guestKey{
	{
		{"←", "", 0x35, 10}, {"1", "", 0x1e, 10}, {"2", "", 0x1f, 10}, {"3", "", 0x20, 10},
		{"4", "", 0x21, 10}, {"5", "", 0x22, 10}, {"6", "", 0x23, 10}, {"7", "", 0x24, 10},
		{"8", "", 0x25, 10}, {"9", "", 0x26, 10}, {"0", "", 0x27, 10}, {"+", "", 0x57, 10},
		{"−", "", 0x2d, 10}, {"£", "", 0x31, 10}, {"HOME", "CLR", 0x4a, 12}, {"DEL", "INST", 0x2a, 12}, {"F1", "F2", 0x3a, 10},
	},
	{
		{"CTRL", "", guestCtrl, 16}, {"Q", "", 0x14, 10}, {"W", "", 0x1a, 10}, {"E", "", 0x08, 10},
		{"R", "", 0x15, 10}, {"T", "", 0x17, 10}, {"Y", "", 0x1c, 10}, {"U", "", 0x18, 10},
		{"I", "", 0x0c, 10}, {"O", "", 0x12, 10}, {"P", "", 0x13, 10}, {"@", "", 0x2f, 10},
		{"*", "", 0x30, 10}, {"↑", "", 0x4b, 10}, {"RESTORE", "", 0, 18}, {"F3", "F4", 0x3c, 10},
	},
	{
		{"RUN", "STOP", 0x29, 13}, {"SHIFT", "LOCK", guestLock, 11}, {"A", "", 0x04, 10},
		{"S", "", 0x16, 10}, {"D", "", 0x07, 10}, {"F", "", 0x09, 10}, {"G", "", 0x0a, 10},
		{"H", "", 0x0b, 10}, {"J", "", 0x0d, 10}, {"K", "", 0x0e, 10}, {"L", "", 0x0f, 10},
		{":", "", 0x34, 10}, {";", "", 0x33, 10}, {"=", "", 0x2e, 10}, {"RETURN", "", 0x28, 20}, {"F5", "F6", 0x3e, 10},
	},
	{
		{"C=", "", guestAlt, 13}, {"SHIFT", "", guestShift, 16}, {"Z", "", 0x1d, 10}, {"X", "", 0x1b, 10},
		{"C", "", 0x06, 10}, {"V", "", 0x19, 10}, {"B", "", 0x05, 10}, {"N", "", 0x11, 10},
		{"M", "", 0x10, 10}, {",", "", 0x36, 10}, {".", "", 0x37, 10}, {"/", "", 0x38, 10},
		{"SHIFT", "", 0xe5, 15}, {"↓", "↑", 0x51, 10}, {"→", "←", 0x4f, 10}, {"F7", "F8", 0x40, 10},
	},
	{{"SPACE", "", 0x2c, 98}},
}

// spectrum_keyboard.v maps both Shift keys to CAPS and both Ctrl keys
// to SYMBOL. Always tap the physical letter, even in BASIC keyword mode.
var spectrumKeyboard = [][]guestKey{
	{
		{"1", "!", 0x1e, 10}, {"2", "@", 0x1f, 10}, {"3", "#", 0x20, 10}, {"4", "$", 0x21, 10},
		{"5", "%", 0x22, 10}, {"6", "&", 0x23, 10}, {"7", "'", 0x24, 10}, {"8", "(", 0x25, 10},
		{"9", ")", 0x26, 10}, {"0", "DELETE", 0x27, 10},
	},
	{
		{"Q", "PLOT", 0x14, 10}, {"W", "DRAW", 0x1a, 10}, {"E", "REM", 0x08, 10}, {"R", "RUN", 0x15, 10},
		{"T", "RAND", 0x17, 10}, {"Y", "RETURN", 0x1c, 10}, {"U", "IF", 0x18, 10}, {"I", "INPUT", 0x0c, 10},
		{"O", "POKE", 0x12, 10}, {"P", "PRINT", 0x13, 10},
	},
	{
		{"A", "NEW", 0x04, 10}, {"S", "SAVE", 0x16, 10}, {"D", "DIM", 0x07, 10}, {"F", "FOR", 0x09, 10},
		{"G", "GO TO", 0x0a, 10}, {"H", "GO SUB", 0x0b, 10}, {"J", "LOAD", 0x0d, 10}, {"K", "LIST", 0x0e, 10},
		{"L", "LET", 0x0f, 10}, {"ENTER", "", 0x28, 10},
	},
	{
		{"CAPS", "SHIFT", guestShift, 10}, {"Z", "COPY", 0x1d, 10}, {"X", "CLEAR", 0x1b, 10},
		{"C", "CONT", 0x06, 10}, {"V", "CLS", 0x19, 10}, {"B", "BORDER", 0x05, 10}, {"N", "NEXT", 0x11, 10},
		{"M", "PAUSE", 0x10, 10}, {"SYMBOL", "SHIFT", guestCtrl, 10}, {"SPACE", "BREAK", 0x2c, 10},
	},
}

func (k GuestKeyboard) rows() [][]guestKey {
	switch k.Machine {
	case "c64":
		return c64Keyboard
	case "spectrum":
		return spectrumKeyboard
	case "zx81":
		return zx81Keyboard
	}
	return nil
}

func newGuestKeyboard(machine string) GuestKeyboard {
	k := GuestKeyboard{Machine: machine}
	switch machine {
	case "c64":
		k.focus(2, 14) // RETURN
	case "spectrum", "zx81":
		k.focus(2, 6) // J / LOAD
	default:
		return GuestKeyboard{}
	}
	return k
}

// Key coordinates use the same pitch for focus, hit testing and rendering.
func (k GuestKeyboard) pitch(row, col int) (start, width, total int) {
	total = 100
	if k.Machine == "c64" {
		total = 174
	}
	keys := k.rows()[row]
	if len(keys) == 1 {
		start = (total - keys[0].width) / 2
	}
	for _, key := range keys[:col] {
		start += key.width
	}
	return start, keys[col].width, total
}

func (k *GuestKeyboard) focus(row, col int) {
	k.row, k.col = row, col
	x, width, _ := k.pitch(row, col)
	k.anchor = x + width/2
}

func (k GuestKeyboard) modifiers() uint8 {
	if k.lock {
		return k.sticky | guestShiftBit
	}
	return k.sticky
}

// command returns the HID usage and modifier byte of one atomic tap. A
// modifiers-only tap of both Spectrum shifts enters extended mode.
func (k *GuestKeyboard) command(cmd Command) (usage, modifiers uint8) {
	rows := k.rows()
	if len(rows) == 0 || k.Busy {
		return 0, 0
	}
	keys := rows[k.row]
	switch cmd {
	case CmdLeft, CmdRight:
		step := 1
		if cmd == CmdLeft {
			step = -1
		}
		for {
			k.focus(k.row, (k.col+step+len(keys))%len(keys))
			if keys[k.col].usage != 0 {
				return 0, 0
			}
		}
	case CmdUp, CmdDown:
		step := 1
		if cmd == CmdUp {
			step = -1
		}
		k.row = (k.row + step + len(rows)) % len(rows)
		best := 1000
		for i, key := range rows[k.row] {
			x, width, _ := k.pitch(k.row, i)
			dist := k.anchor - (x + width/2)
			if dist < 0 {
				dist = -dist
			}
			if key.usage != 0 && dist < best {
				best, k.col = dist, i
			}
		}
		return 0, 0
	case CmdFilterPrev:
		usage = guestShift
	case CmdFilterNext:
		if k.Machine == "zx81" {
			return 0, 0
		}
		usage = guestAlt
		if k.Machine == "spectrum" {
			usage = guestCtrl
		}
	case CmdSelect:
		usage = keys[k.col].usage
	default:
		return 0, 0
	}
	if k.Reference {
		return 0, 0
	}
	k.Status = ""
	switch {
	case usage == guestLock:
		k.lock = !k.lock
		return 0, 0
	case usage >= guestCtrl:
		k.sticky ^= 1 << (usage - guestCtrl)
		if k.Machine != "spectrum" || k.sticky != guestCtrlBit|guestShiftBit {
			return 0, 0
		}
		usage = 0
	}
	modifiers, k.sticky = k.modifiers(), 0
	return usage, modifiers
}

func (k *GuestKeyboard) point(screen Screen, x, y int) bool {
	if k.Busy {
		return false
	}
	panel := guestKeyboardPanel(screen)
	for row, keys := range k.rows() {
		for col, key := range keys {
			if key.usage != 0 && image.Pt(x, y).In(k.keyRect(panel, row, col)) {
				k.focus(row, col)
				return true
			}
		}
	}
	return false
}
