package tenfoot

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// drawMachineMedium fits one piece of media in r, using the same artwork in
// the picker and on the case. Its label never invents a disk side or title.
func drawMachineMedium(dev gfx.Device, r rectI, medium string) {
	const w, h = 248, 206
	width := min(r.W, r.H*w/h)
	if width <= 0 {
		return
	}
	scale := func(v int) int { return (v*width + w/2) / w }
	left, top := r.X+(r.W-width)/2, r.Y+(r.H-scale(h))/2
	box := func(x, y, dx, dy, rad int, c gfx.Color) {
		b := image.Rect(left+scale(x), top+scale(y), left+scale(x+dx), top+scale(y+dy))
		if scale(rad) > 0 {
			drawRoundRect(dev, b, scale(rad), c)
		} else {
			fillRectI(dev, b, c)
		}
	}
	label := func(x, bottom, size int, text string) {
		if scale(size) >= 7 {
			caseLegend(dev, left+scale(x), top+scale(bottom), text, scale(size), gfx.RGB(39, 40, 56))
		}
	}

	switch medium {
	case "d64":
		box(26, 6, 196, 194, 5, gfx.RGB(22, 22, 34))
		box(210, 47, 14, 12, 0, gfx.RGB(189, 183, 173))
		box(38, 16, 144, 61, 4, gfx.RGB(236, 232, 209))
		for i, c := range c64Stripes {
			box(38, 59+i*3, 144, 3, 0, c)
		}
		label(110, 45, 18, "COMMODORE")
		box(113, 143, 22, 44, 11, gfx.RGB(119, 118, 109))
		box(96, 79, 56, 56, 28, gfx.RGB(54, 56, 68))
		box(101, 84, 46, 46, 23, gfx.RGB(173, 168, 152))
		box(110, 93, 28, 28, 14, gfx.RGB(93, 89, 88))
		box(152, 103, 7, 7, 4, gfx.RGB(172, 167, 153))
	case "tape", "zx81-tape":
		box(6, 27, 236, 152, 10, gfx.RGB(22, 23, 36))
		box(14, 36, 220, 104, 8, gfx.RGB(237, 231, 212))
		box(14, 76, 220, 32, 0, gfx.RGB(223, 77, 53))
		box(49, 68, 150, 48, 20, gfx.RGB(37, 36, 52))
		for _, x := range [...]int{74, 174} {
			box(x-18, 74, 36, 36, 18, gfx.RGB(236, 230, 207))
			box(x-9, 83, 18, 18, 9, gfx.RGB(41, 38, 50))
		}
		box(101, 83, 48, 16, 0, gfx.RGB(128, 112, 91))
		if medium == "zx81-tape" {
			label(124, 58, 19, "DATA")
		} else {
			label(124, 58, 19, "ZX SPECTRUM")
		}
		box(43, 145, 162, 28, 6, gfx.RGB(49, 49, 58))
		for _, x := range [...]int{62, 186} {
			box(x-6, 153, 12, 12, 6, gfx.RGB(18, 19, 28))
		}
	case "disk":
		box(47, 6, 154, 194, 6, gfx.RGB(23, 23, 34))
		box(53, 12, 142, 72, 4, gfx.RGB(237, 231, 212))
		label(124, 46, 19, "SPECTRUM")
		box(53, 60, 142, 13, 0, gfx.RGB(223, 77, 53))
		box(101, 91, 46, 46, 23, gfx.RGB(174, 166, 152))
		box(113, 103, 22, 22, 11, gfx.RGB(48, 47, 52))
		box(115, 145, 18, 44, 6, gfx.RGB(110, 108, 104))
		box(180, 161, 13, 28, 3, gfx.RGB(220, 68, 48))
	}
}
