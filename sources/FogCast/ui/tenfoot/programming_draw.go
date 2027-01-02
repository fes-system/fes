package tenfoot

import (
	"image"
	"sync"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"golang.org/x/image/vector"
)

// The dock occupies the space the DE25 scaler leaves below the 2x guest.
// Keep the full guest raster, including the border, clear down to the pixel.
type programmingPanel struct {
	dev         gfx.Device
	labels      map[string]gpuTexture
	used        map[string]struct{}
	machine     string // family used for input
	variant     string // active case used for keycaps and legends
	accent, lit gfx.Color
}

func drawProgrammingKeyboard(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	k, picture := snap.Programming, snap.Surround.Picture
	p := programmingPanel{dev: dev, labels: labels, used: used, machine: k.Machine, variant: snap.Surround.Machine}
	// The compositor grants a viewport per family. Case art can change
	// legends and key positions, never the USB matrix or the picture grant.
	var rows [][]guestKey
	legends := k.Machine
	switch p.machine {
	case "c64":
		if picture != image.Rect(256, 0, 1024, 544) {
			return
		}
		rows = c64Keyboard
		p.accent, p.lit = gfx.RGB(158, 218, 234), gfx.RGB(255, 215, 106)
		p.drawC64Case(picture)
	case "zx81":
		if picture != image.Rect(280, 0, 1000, 540) {
			return
		}
		switch p.variant {
		case "zx80", "ts1000", "ts1500":
			legends = p.variant
		default:
			p.variant = "zx81"
		}
		rows = sinclairProgrammingRows(legends)
		p.accent, p.lit = gfx.RGB(150, 203, 255), gfx.RGB(255, 204, 94)
		p.drawSinclairCase(picture)
	case "spectrum":
		if picture != image.Rect(320, 0, 960, 480) {
			return
		}
		p.accent, p.lit = gfx.RGB(124, 230, 214), gfx.RGB(255, 226, 101)
		if p.variant == "spectrum-plus3" {
			p.drawPlus3Keyboard(k, picture, snap.Surround.Medium)
			return
		}
		rows = spectrumKeyboard
		p.drawSpectrumCase(picture, k.Model)
	default:
		return
	}
	held := programmingKeys(k.Machine, k.Held)
	pressed := programmingKeys(k.Machine, k.Pressed)
	last := programmingKeys(k.Machine, k.Last)
	layer := held
	if k.Held == ([9]uint16{}) {
		layer = pressed
	}
	// Most keystrokes leave the legends unchanged. The CPU painter keeps
	// the unpressed keyboard, then updates just the active keys and readout.
	for row, keys := range rows {
		for col, key := range keys {
			r := p.keyRect(picture.Max.Y, row, col)
			p.keycap(r, key, layer.legend(legends, col, key), false, false)
		}
	}
	if cache, ok := dev.(interface{ CacheBackdrop() }); ok {
		cache.CacheBackdrop()
	}
	for row, keys := range rows {
		for col, key := range keys {
			down := held.has(key.usage) || pressed.has(key.usage)
			remember := last.has(key.usage)
			if down || remember {
				r := p.keyRect(picture.Max.Y, row, col)
				clear := r
				clear.Max.Y += 4 // include the old shadow
				p.drawBed(picture.Max.Y, clear)
				p.keycap(r, key, layer.legend(legends, col, key), down, remember)
			}
		}
	}
	label, legend := last.readout(legends, rows)
	p.drawReadout(picture, label, legend)
}

func (p programmingPanel) drawReadout(picture image.Rectangle, label, legend string) {
	cx := (picture.Max.X + menudisplay.Width) / 2
	// Leave room for the C64 power lamp and the +3 drive stripes.
	// The dark inset keeps the shortcut legible on light cases, too.
	top := picture.Max.Y - 96
	switch {
	case p.machine == "c64":
		top = 390
	case p.variant == "spectrum-plus3":
		top = 344
	}
	drawRoundRect(p.dev, image.Rect(cx-115, top, cx+115, top+54), 6, gfx.RGB(24, 26, 32))
	p.text(cx, top+15, 222, 18, "F12   Menu", p.lit, 0)
	p.text(cx, top+39, 222, 17, "Ctrl+Alt+F12   Full screen", p.accent, 0)
	if p.machine != "spectrum" && label == "" {
		label = "—"
	}
	if label != "" {
		x, y := (picture.Max.X+menudisplay.Width)/2, picture.Max.Y*52/100
		w := menudisplay.Width - picture.Max.X - 30
		if p.machine != "spectrum" {
			w = min(w, 204) // inset readout
		} else if p.variant == "spectrum-plus3" {
			w = min(w, 262)
		}
		size := 77
		if utf8.RuneCountInString(label) > 1 {
			size = 31
			if width := gfx.MeasureTextWeight(label, size, gfx.WeightBold); width > w {
				size = max(15, size*w/width)
			}
		}
		p.text(x, y-62, w, 17, "LAST KEY", gfx.RGB(177, 186, 193), 0)
		p.text(x, y-3, w, size, label, p.lit, 0)
		p.text(x, y+59, w, 25, legend, p.accent, 0)
	}
}

// Masks are shared across redraws. x is the left, centre or right anchor
// for align -1, 0 or 1 respectively. y is the centre of the ink.
func (p programmingPanel) text(x, y, w, size int, value string, ink gfx.Color, align int) {
	if value == "" {
		return
	}
	if p.variant == "zx80" && p.drawZX80Graphic(x, y, size, value, ink, align) {
		return
	}
	if value == "↵" {
		// The embedded bold face lacks the return glyph.
		m := shapeMask("programming-return", 18, 12, func(r *vector.Rasterizer) {
			r.MoveTo(0, 7)
			r.LineTo(6, 2)
			r.LineTo(6, 6)
			r.LineTo(16, 6)
			r.LineTo(16, 0)
			r.LineTo(18, 0)
			r.LineTo(18, 8)
			r.LineTo(6, 8)
			r.LineTo(6, 12)
			r.ClosePath()
		})
		drawShape(p.dev, m, x-9, y-6, ink)
		return
	}
	t, ok := roomText(p.labels, p.used, rooms.Op{Kind: rooms.OpText, Text: value, Size: size, Face: gfx.WeightBold, MaxW: w})
	if ok {
		drawMask(p.dev, t, x-t.w*(align+1)/2, y-t.h/2, ink)
	}
}

var spectrumMark = sync.OnceValue(func() *gfx.Mask { return caseMark("Spectrum", 40) })

// The tops of the rubber keys catch a soft highlight under the lip.
var spectrumKeyLight = sync.OnceValue(func() *gfx.Mask {
	const w, h = 114, 46
	body := shapeMask("spectrum-key", w, h, func(r *vector.Rasterizer) {
		addRoundRect(r, 0, 0, w, h, 8, false)
	})
	m := &gfx.Mask{W: w, H: h, Pix: make([]byte, w*h)}
	for i, a := range body.Pix {
		m.Pix[i] = uint8(int(a) * (h - i/w) / h)
	}
	return m
})

func (p programmingPanel) drawSpectrumCase(picture image.Rectangle, model string) {
	const w, h = menudisplay.Width, menudisplay.Height
	bottom := picture.Max.Y
	dev := p.dev
	mask := caseShade()
	for _, x := range []int{0, picture.Max.X} {
		side := image.Rect(x, 0, x+picture.Min.X, bottom)
		fillRectI(dev, side, gfx.RGB(36, 39, 44))
		for left := side.Min.X; left < side.Max.X; left += mask.W {
			dev.DrawMask(mask, image.Rect(0, 0, min(mask.W, side.Max.X-left), bottom), left, 0, gfx.RGB(14, 15, 21))
		}
	}
	for _, x := range []int{picture.Min.X - 8, picture.Max.X} {
		fillRectI(dev, image.Rect(x, 0, x+8, bottom), gfx.RGB(70, 72, 75))
		if x < picture.Min.X {
			x += 2
		}
		fillRectI(dev, image.Rect(x, 0, x+6, bottom), gfx.RGB(9, 10, 13))
	}
	for _, x := range []int{38, w - 166} {
		for y := 38; y < 83; y += 13 {
			fillRectI(dev, image.Rect(x, y, x+128, y+6), gfx.RGB(9, 12, 17))
			fillRectI(dev, image.Rect(x, y+6, x+128, y+7), gfx.RGB(69, 73, 80))
		}
	}
	const left = 37
	y := bottom * 42 / 100
	white := gfx.RGB(248, 248, 246)
	p.drawBed(bottom, image.Rect(0, bottom, w, h))
	drawShape(dev, zxMark(), left, y+5, white)
	drawShape(dev, spectrumMark(), left, y+52, white)
	p.text(left, y+114, 180, 18, model, gfx.RGB(170, 175, 184), -1)

	// Clip the four diagonal bands to the bottom of the left panel.
	const width, rise, band = 274, 199, 21
	m := shapeMask("programming-stripe", width, rise+band, func(r *vector.Rasterizer) {
		r.MoveTo(0, rise)
		r.LineTo(width, 0)
		r.LineTo(width, band)
		r.LineTo(0, rise+band)
		r.ClosePath()
	})
	for i, c := range [...]gfx.Color{gfx.RGB(237, 69, 73), gfx.RGB(255, 218, 72), gfx.RGB(76, 199, 128), gfx.RGB(63, 189, 227)} {
		dev.DrawMask(m, image.Rect(0, 0, width, rise-i*band), picture.Min.X-8-width, bottom-rise+i*band, c)
	}

	fillRectI(dev, image.Rect(0, bottom, w, bottom+2), gfx.RGB(87, 91, 99))
}

func (p programmingPanel) drawBed(top int, area image.Rectangle) {
	if p.machine == "c64" {
		fillRectI(p.dev, area, c64KeyBed)
		return
	}
	if p.machine == "zx81" {
		fillRectI(p.dev, area, p.sinclairBed())
		return
	}
	for i := (area.Min.Y - top) / 10; top+i*10 < area.Max.Y; i++ {
		y := top + i*10
		band := image.Rect(area.Min.X, y, area.Max.X, y+10).Intersect(area)
		fillRectI(p.dev, band, mix(gfx.RGB(41, 43, 51), gfx.RGB(23, 24, 32), i, 23))
	}
}

func (p programmingPanel) keyRect(top, row, col int) image.Rectangle {
	if p.machine == "c64" {
		return c64KeyRect(top, row, col)
	}
	x, y, w, h := 29+123*col, top+12+55*row, 114, 48
	if p.machine == "zx81" {
		x, y, w, h = 30+123*col, top+9+42*row, 113, 37
	}
	return image.Rect(x, y, x+w, y+h)
}

func (p programmingPanel) keycap(r image.Rectangle, key guestKey, legend string, down, last bool) {
	if p.machine == "c64" {
		p.c64Keycap(r, key, legend, down, last)
		return
	}
	shift := key.usage >= guestCtrl
	face, rim := gfx.RGB(60, 62, 71), gfx.RGB(98, 99, 108)
	ink, sub := gfx.RGB(255, 255, 255), p.accent
	radius := 9
	if shift {
		face, rim, sub = gfx.RGB(176, 42, 54), gfx.RGB(232, 85, 94), gfx.RGB(255, 237, 234)
	}
	if p.machine == "zx81" {
		face, rim, ink, sub, radius = p.sinclairCap(shift)
	}
	if down {
		r = r.Add(image.Pt(0, 3))
		face, rim = p.lit, gfx.RGB(255, 246, 193)
		ink, sub = gfx.RGB(22, 23, 28), gfx.RGB(56, 44, 8)
		drawRoundRect(p.dev, r.Inset(-2), radius+2, gfx.RGBA(255, 217, 96, 42))
	} else if p.machine != "zx81" || p.variant == "ts1500" {
		drawRoundRect(p.dev, r.Add(image.Pt(0, 4)), radius, gfx.RGB(8, 9, 13))
	}
	if last && !down {
		rim = p.lit
	}
	drawRoundRect(p.dev, r, radius, rim)
	body := r
	body.Min.Y += 2
	if (p.machine == "zx81" || last) && !down {
		body = r.Inset(2)
	}
	if p.machine != "zx81" && !last && !down {
		base := gfx.RGB(51, 52, 61)
		if shift {
			base = gfx.RGB(150, 32, 43)
		}
		drawRoundRect(p.dev, body, radius-1, base)
		drawShape(p.dev, spectrumKeyLight(), body.Min.X, body.Min.Y, lighten(face, 12))
	} else {
		drawRoundRect(p.dev, body, radius-1, face)
		if p.variant == "ts1500" && !down {
			drawRoundRect(p.dev, image.Rect(body.Min.X+3, body.Min.Y+1, body.Max.X-3, body.Min.Y+4), 1, lighten(face, 27))
		}
	}

	x, y := r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2
	if len(key.label) > 1 {
		if legend == "" {
			p.text(x, y, 104, 18, key.label, ink, 0)
		} else {
			p.text(x, y-8, 104, 18, key.label, ink, 0)
			p.text(x, y+9, 104, 15, legend, sub, 0)
		}
		return
	}
	p.text(r.Min.X+8, y, 28, 27, key.label, ink, -1)
	size := 16
	if len(legend) > 6 {
		size = 12
	}
	p.text(r.Max.X-8, y, 72, size, legend, sub, 1)
}
