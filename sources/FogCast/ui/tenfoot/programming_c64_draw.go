package tenfoot

import (
	"image"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

var c64KeyBed = gfx.RGB(32, 25, 22)

func (p programmingPanel) drawC64Case(picture image.Rectangle) {
	const w, h = menudisplay.Width, menudisplay.Height
	drawMachineCase(p.dev, picture, "c64", 6)
	cream := gfx.RGB(248, 236, 214)
	for _, x := range []int{picture.Min.X / 2, (w + picture.Max.X) / 2} {
		drawC64Panel(p.dev, x, false, false)
		badge := image.Rect(x-109, 188, x+109, 378)
		drawRoundRect(p.dev, badge.Add(image.Pt(0, 2)), 10, cream)
		drawRoundRect(p.dev, badge, 10, gfx.RGB(98, 86, 74))
		drawRoundRect(p.dev, badge.Inset(3), 8, gfx.RGB(42, 38, 37))
	}
	x := picture.Min.X / 2
	p.text(x, 227, 197, 24, "COMMODORE", cream, 0)
	for i, c := range c64Stripes {
		y := 254 + 5*i
		fillRectI(p.dev, image.Rect(x-106, y, x+106, y+5), c)
	}
	caseInk(p.dev, x, 350, c64Mark(), cream)
	x = (w + picture.Max.X) / 2
	p.text(x-16, 465, 92, 17, "POWER", c64KeyBed, 0)
	drawRoundRect(p.dev, image.Rect(x+29, 453, x+53, 477), 12, c64KeyBed)
	drawRoundRect(p.dev, image.Rect(x+32, 456, x+50, 474), 9, gfx.RGB(239, 51, 34))
	drawRoundRect(p.dev, image.Rect(x+35, 458, x+42, 464), 3, gfx.RGB(255, 175, 150))
	drawRoundRect(p.dev, image.Rect(31, picture.Max.Y+4, w-31, h-2), 8, c64KeyBed)
}

// Keep the stagger and wide keys of the interactive layout. Leave a gap
// before the function column and centre SPACE below the typing keys.
func c64KeyRect(top, row, col int) image.Rectangle {
	const pitch, gap = 68, 16
	const left = (menudisplay.Width - 174*pitch/10 - gap) / 2
	keys := c64Keyboard[row]
	start := 0
	for _, key := range keys[:col] {
		start += key.width
	}
	x, y := left, top+8+33*row
	if len(keys) == 1 {
		start = (164 - keys[col].width) / 2
	} else if col == len(keys)-1 {
		x += gap
	}
	return image.Rect(x+start*pitch/10+2, y, x+(start+keys[col].width)*pitch/10-2, y+26)
}

func (p programmingPanel) c64Keycap(r image.Rectangle, key guestKey, legend string, down, last bool) {
	face, rim := gfx.RGB(76, 62, 54), gfx.RGB(121, 102, 87)
	ink, sub := gfx.RGB(255, 247, 230), gfx.RGB(235, 193, 139)
	if key.usage >= 0x3a && key.usage <= 0x40 {
		face, rim = gfx.RGB(190, 113, 63), gfx.RGB(236, 172, 115)
		sub = gfx.RGB(55, 30, 17)
	}
	if key.usage == 0 || key.usage == guestLock {
		ink, sub = gfx.RGB(173, 156, 139), gfx.RGB(173, 156, 139)
	}
	if down {
		r = r.Add(image.Pt(0, 3))
		face, rim = p.lit, gfx.RGB(255, 245, 196)
		ink, sub = c64KeyBed, gfx.RGB(90, 47, 21)
	} else {
		drawRoundRect(p.dev, r.Add(image.Pt(0, 4)), 5, gfx.RGB(13, 10, 9))
		if last {
			rim = p.lit
		}
	}
	drawRoundRect(p.dev, r, 5, rim)
	body := r.Inset(2)
	if !last || down {
		body.Max.Y = r.Max.Y
	}
	drawRoundRect(p.dev, body, 4, face)
	x, y, w := r.Min.X+r.Dx()/2, r.Min.Y+r.Dy()/2+1, r.Dx()-8
	switch {
	case legend == "":
		size := 21
		if len(key.label) > 3 {
			size = 16
		}
		p.text(x, y, w, size, key.label, ink, 0)
	case utf8.RuneCountInString(key.label) >= 3 && key.usage != 0x28:
		p.text(x, y-6, w, 12, key.label, ink, 0)
		p.text(x, y+5, w, 12, legend, sub, 0)
	case utf8.RuneCountInString(legend) >= 3:
		if !down {
			sub = p.accent
		}
		p.text(x, y-6, w, 13, key.label, ink, 0)
		p.text(x, y+5, w, 11, legend, sub, 0)
	default:
		size := 19
		if key.label == "RETURN" {
			size = 16
		}
		p.text(x-14, y, w-27, size, key.label, ink, 0)
		p.text(r.Max.X-16, y, 25, 16, legend, sub, 0)
	}
}
