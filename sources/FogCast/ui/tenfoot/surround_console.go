package tenfoot

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

var dcOrange = gfx.RGB(239, 86, 32)

// The lid and controls are moulded details. Only the separate drive badge
// changes with the medium, so an empty drive never looks like a disc.
func drawDiscConsole(dev gfx.Device, profile desktopProfile, cx int, right bool) gfx.Color {
	dark, light := gfx.RGB(42, 45, 54), gfx.RGB(250, 248, 241)
	rim := gfx.RGB(137, 140, 144)
	box := func(x, y, w, h, r int, c gfx.Color) {
		drawRoundRect(dev, image.Rect(cx+x, y, cx+x+w, y+h), r, c)
	}
	circle := func(x, y, d int, c gfx.Color) {
		drawShape(dev, circleMask(d), cx+x-d/2, y-d/2, c)
	}
	if profile.family == "cd32" {
		for y := 40; y < 180; y += 10 {
			box(-47, y, 94, 6, 3, gfx.RGB(100, 103, 109))
			box(-47, y, 94, 4, 2, gfx.RGB(20, 21, 26))
		}
		if !right {
			box(-24, 340, 48, 13, 6, dark)
			box(-20, 343, 40, 6, 3, gfx.RGB(101, 245, 129))
			caseLegend(dev, cx, 379, "POWER", 14, light)
			caseLegend(dev, cx, 570, "AMIGA", 23, light)
			for i, c := range amigaStripe {
				box(-50+i*20, 582, 20, 6, 0, c)
			}
			caseLegend(dev, cx, 630, profile.model, 34, light)
		} else {
			box(-44, 575, 88, 31, 9, gfx.RGB(15, 16, 20))
			box(-42, 574, 84, 28, 8, profile.top)
			caseLegend(dev, cx, 594, "OPEN", 14, light)
		}
		return light
	}
	circle(0, 94, 100, light)
	circle(0, 92, 100, rim)
	circle(0, 93, 96, profile.top)
	circle(0, 94, 86, light)
	legend := "POWER"
	if right {
		legend = "OPEN"
		for i := 0; i < 7; i++ {
			box(-39+i*12, 554, 6, 66, 3, light)
			box(-40+i*12, 552, 6, 66, 3, rim)
		}
	} else {
		box(-12, 63, 24, 7, 3, dcOrange)
		// A miniature VMU with a recessed LCD and contrasting A/B buttons.
		box(-42, 282, 84, 132, 14, rim)
		box(-42, 279, 84, 132, 14, light)
		box(-40, 300, 80, 3, 1, profile.shade)
		box(-34, 311, 68, 49, 6, dark)
		box(-29, 316, 58, 39, 3, gfx.RGB(156, 174, 157))
		caseLegend(dev, cx, 341, "VMU", 14, dark)
		box(-33, 382, 26, 9, 2, dark)
		box(-25, 374, 10, 26, 2, dark)
		circle(13, 392, 13, rim)
		circle(28, 379, 13, rim)
		spiral := shapeMask("dreamcast-spiral", 64, 64, func(r *vector.Rasterizer) {
			r.MoveTo(61, 29)
			r.CubeTo(58, 8, 37, -1, 19, 8)
			r.CubeTo(-8, 22, 6, 66, 34, 58)
			r.CubeTo(61, 51, 54, 14, 30, 19)
			r.CubeTo(13, 23, 17, 48, 32, 44)
			r.CubeTo(42, 41, 40, 29, 32, 30)
			r.LineTo(32, 35)
			r.CubeTo(35, 34, 35, 39, 31, 39)
			r.CubeTo(22, 40, 21, 26, 32, 25)
			r.CubeTo(48, 22, 54, 48, 33, 52)
			r.CubeTo(10, 58, 1, 23, 23, 13)
			r.CubeTo(39, 6, 54, 16, 56, 30)
			r.ClosePath()
		})
		drawShape(dev, spiral, cx-32, 528, dcOrange)
		caseLegend(dev, cx, 622, profile.model, 18, dark)
	}
	caseLegend(dev, cx, 99, legend, 15, dark)
	return dark
}
