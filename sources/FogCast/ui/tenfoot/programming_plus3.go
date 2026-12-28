package tenfoot

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// The +3 has 58 caps over the same 40 switches. The extra keys close two
// switches together. Light the dedicated key alongside its matrix chord,
// whether the user typed that chord or used a PC shortcut such as Backspace.
type plus3Key struct {
	label, hint  string
	usage, shift uint8
	width        int // quarter pitches
}

var plus3Keyboard = [][]plus3Key{
	{
		{"TRUE", "VIDEO", 0x20, guestShift, 4}, {"INV", "VIDEO", 0x21, guestShift, 4},
		{"1", "!", 0x1e, 0, 4}, {"2", "@", 0x1f, 0, 4}, {"3", "#", 0x20, 0, 4}, {"4", "$", 0x21, 0, 4},
		{"5", "%", 0x22, 0, 4}, {"6", "&", 0x23, 0, 4}, {"7", "'", 0x24, 0, 4}, {"8", "(", 0x25, 0, 4},
		{"9", ")", 0x26, 0, 4}, {"0", "_", 0x27, 0, 4}, {"BREAK", "", 0x2c, guestShift, 6},
	},
	{
		{"DELETE", "", 0x27, guestShift, 6}, {"GRAPH", "", 0x26, guestShift, 4},
		{"Q", "", 0x14, 0, 4}, {"W", "", 0x1a, 0, 4}, {"E", "", 0x08, 0, 4}, {"R", "< RUN", 0x15, 0, 4},
		{"T", ">", 0x17, 0, 4}, {"Y", "", 0x1c, 0, 4}, {"U", "", 0x18, 0, 4}, {"I", "CODE", 0x0c, 0, 4},
		{"O", "", 0x12, 0, 4}, {"P", "", 0x13, 0, 4},
	},
	{
		{"EXTEND MODE", "", guestCtrl, guestShift, 7}, {"EDIT", "", 0x1e, guestShift, 4},
		{"A", "", 0x04, 0, 4}, {"S", "", 0x16, 0, 4}, {"D", "", 0x07, 0, 4}, {"F", "", 0x09, 0, 4},
		{"G", "", 0x0a, 0, 4}, {"H", "↑", 0x0b, 0, 4}, {"J", "- LOAD", 0x0d, 0, 4}, {"K", "+", 0x0e, 0, 4},
		{"L", "=", 0x0f, 0, 4}, {"ENTER", "↵", 0x28, 0, 7},
	},
	{
		{"CAPS SHIFT", "", guestShift, 0, 9}, {"CAPS", "LOCK", 0x1f, guestShift, 4},
		{"Z", ":", 0x1d, 0, 4}, {"X", "£", 0x1b, 0, 4}, {"C", "?", 0x06, 0, 4}, {"V", "/", 0x19, 0, 4},
		{"B", "*", 0x05, 0, 4}, {"N", "", 0x11, 0, 4}, {"M", "", 0x10, 0, 4}, {".", "", 0x10, guestCtrl, 4},
		{"CAPS SHIFT", "", 0xe5, 0, 9},
	},
	{
		{"SYMB", "SHIFT", guestCtrl, 0, 4}, {";", "", 0x12, guestCtrl, 4}, {"\"", "", 0x13, guestCtrl, 4},
		{"←", "", 0x22, guestShift, 4}, {"→", "", 0x25, guestShift, 4}, {"SPACE", "", 0x2c, 0, 18},
		{"↑", "", 0x24, guestShift, 4}, {"↓", "", 0x23, guestShift, 4}, {",", "", 0x11, guestCtrl, 4},
		{"SYMB", "SHIFT", 0xe4, 0, 4},
	},
}

func (key plus3Key) active(c programmingChord, raw programmingChord) bool {
	if key.shift != 0 {
		return c.has(key.shift) && c.has(key.usage)
	}
	if key.usage >= guestCtrl {
		// The core folds right Shift and Ctrl onto the left switches.
		// Show the side used on USB, and left for generated chords.
		left := key.usage &^ 4
		if raw.has(left + 4) {
			return c.has(left) && raw.has(key.usage)
		}
	}
	return c.has(key.usage)
}

func (key plus3Key) legend(layer programmingChord) string {
	if key.shift != 0 {
		return key.hint
	}
	k := GuestKeyboard{sticky: uint8(layer[8])}
	return k.spectrumLegend(int(key.usage)-0x1e, guestKey{usage: key.usage, legend: key.hint})
}

var plus3Bed = gfx.RGB(17, 18, 22)

func (p programmingPanel) drawPlus3Keyboard(k ProgrammingKeyboard, picture image.Rectangle, medium string) {
	dev := p.dev
	drawMachineCase(dev, picture, "spectrum-plus3", 6)
	drawPlus3Panel(dev, 160, false, false, "")
	ivory := gfx.RGB(241, 238, 220)
	p.accent = gfx.RGB(110, 211, 235)
	caseInk(dev, 160, 204, zxMark(), ivory)
	caseInk(dev, 160, 251, spectrumMark(), ivory)
	caseInk(dev, 160, 316, plus3Mark(), p.accent)
	p.text(160, 399, 170, 35, "128K", gfx.RGB(255, 121, 97), 0)

	drawPlus3Drive(dev, 1120, 20, medium)
	drawRoundRect(dev, image.Rect(978, 167, 1262, 340), 6, plus3Bed)
	drawRoundRect(dev, image.Rect(981, 170, 1259, 337), 4, gfx.RGB(39, 41, 47))
	for i, c := range [...]gfx.Color{gfx.RGB(224, 66, 65), gfx.RGB(249, 200, 66), gfx.RGB(66, 190, 117), p.accent} {
		y := 377 + i*10
		fillRectI(dev, image.Rect(1014, y, 1226, y+10), c)
	}
	p.text(1120, 436, 220, 17, "FLOPPY DISC DRIVE", ivory, 0)

	top := picture.Max.Y
	drawRoundRect(dev, image.Rect(41, top+7, 1239, top+235), 7, plus3Bed)
	held, pressed := programmingKeys("spectrum", k.Held), programmingKeys("spectrum", k.Pressed)
	last := programmingKeys("spectrum", k.Last)
	layer := held
	if k.Held == ([9]uint16{}) {
		layer = pressed
	}
	// The static key faces and the glass surround form the cached backdrop.
	// Only the active keys and the chord readout change on most frames.
	for _, overlay := range []bool{false, true} {
		for row, keys := range plus3Keyboard {
			x, y := 46, top+11+row*44
			for _, key := range keys {
				r := image.Rect(x+3, y, x+key.width*22-3, y+37)
				x += key.width * 22
				var down, remember bool
				if overlay {
					down = key.active(held, k.Held) || key.active(pressed, k.Pressed)
					remember = key.active(last, k.Last)
					if !down && !remember {
						continue
					}
				}
				p.plus3Keycap(r, key, key.legend(layer), down, remember)
			}
		}
		if cache, ok := dev.(interface{ CacheBackdrop() }); !overlay && ok {
			cache.CacheBackdrop()
		}
	}
	label, legend := last.readout("spectrum", spectrumKeyboard)
	if label == "" {
		label = "—"
	}
	p.drawReadout(picture, label, legend)
}

func (p programmingPanel) plus3Keycap(r image.Rectangle, key plus3Key, hint string, down, last bool) {
	face, rim := gfx.RGB(71, 74, 81), gfx.RGB(122, 125, 131)
	ink, sub := gfx.RGB(255, 253, 242), p.accent
	enter := key.usage == 0x28
	if down || last {
		clear := r
		clear.Max.Y += 4
		fillRectI(p.dev, clear, plus3Bed)
		if enter {
			fillRectI(p.dev, image.Rect(r.Max.X-82, r.Min.Y-44, r.Max.X, r.Min.Y), plus3Bed)
		}
	}
	if down {
		r = r.Add(image.Pt(0, 3))
		face, rim = p.lit, gfx.RGB(255, 250, 198)
		ink, sub = plus3Bed, gfx.RGB(66, 53, 14)
	} else if last {
		rim = p.lit
	}
	// ENTER returns above the right edge of the home row, beside P.
	capLayer := func(inset, drop int, col gfx.Color) {
		rect := r.Inset(inset).Add(image.Pt(0, drop))
		drawRoundRect(p.dev, rect, 5-inset, col)
		if enter {
			drawRoundRect(p.dev, image.Rect(r.Max.X-82+inset, rect.Min.Y-44, rect.Max.X, rect.Min.Y+6), 5-inset, col)
		}
	}
	if !down {
		capLayer(0, 4, gfx.RGB(37, 39, 45))
	}
	capLayer(0, 0, rim)
	capLayer(2, 0, face)

	x, y := r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2
	w := r.Dx() - 10
	switch {
	case enter:
		p.text(x, y, w, 19, key.label, ink, 0)
		p.text(r.Max.X-41, y-44, 40, 22, hint, ink, 0)
	case len(key.label) > 1 && hint != "":
		p.text(x, y-8, w, 14, key.label, ink, 0)
		p.text(x, y+7, w, 14, hint, ink, 0)
	case key.usage >= 0x1e && key.usage <= 0x27 && len(hint) >= 4:
		// Give the shifted commands (CAPS LOCK, TRUE VID, etc.) the
		// whole width below their digit.
		p.text(x, y-7, w, 17, key.label, ink, 0)
		p.text(x, y+8, w, 12, hint, sub, 0)
	case hint != "":
		size := 17
		if len(hint) >= 4 {
			size = 12
		}
		p.text(r.Min.X+10, y, 28, 23, key.label, ink, -1)
		if hint == "_" {
			y += 7
		}
		p.text(r.Max.X-7, y, 46, size, hint, sub, 1)
	default:
		size := 23
		if len(key.label) > 3 {
			size = 16
		}
		p.text(x, y, w, size, key.label, ink, 0)
	}
}
