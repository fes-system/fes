package tenfoot

import (
	"image"
	"sync"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

var psxColors = [...]gfx.Color{gfx.RGB(216, 42, 52), gfx.RGB(249, 183, 35), gfx.RGB(0, 158, 131), gfx.RGB(23, 103, 182)}

var megaCDMark = sync.OnceValue(func() *gfx.Mask { return caseMark("MEGA-CD", 19) })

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
	switch profile.family {
	case "psx":
		// Nested mouldings around the lid controls. Leave the right centre
		// clear for the black disc, even on the narrowest labelled rail.
		circle(0, 102, 102, light)
		circle(0, 100, 102, rim)
		circle(0, 102, 96, profile.top)
		circle(0, 102, 78, dark)
		circle(0, 101, 74, light)
		circle(0, 103, 72, profile.top)
		if right {
			caseLegend(dev, cx, 108, "OPEN", 14, dark)
			for i := 0; i < 11; i++ {
				box(-44, 520+i*10, 88, 6, 3, light)
				box(-44, 519+i*10, 88, 5, 2, rim)
			}
		} else {
			box(-12, 77, 24, 6, 3, gfx.RGB(28, 148, 91))
			caseLegend(dev, cx, 109, "POWER", 13, dark)
			circle(0, 201, 52, rim)
			circle(0, 200, 48, light)
			circle(0, 202, 46, profile.top)
			caseLegend(dev, cx, 206, "RESET", 11, dark)
			// A recessed controller socket with two rows of contacts.
			box(-45, 316, 90, 56, 10, light)
			box(-45, 314, 90, 56, 10, rim)
			box(-39, 320, 78, 43, 9, dark)
			for x := -27; x <= 27; x += 18 {
				for _, y := range []int{335, 349} {
					circle(x, y, 6, rim)
				}
			}
			caseLegend(dev, cx, 392, "1", 17, dark)
			for i, c := range psxColors {
				box(-48+i*24, 564, 23, 12, 2, c)
			}
			caseLegend(dev, cx, 611, profile.model, 17, dark)
		}
		return dark
	case "segacd":
		// Ribbed tower fascia, chrome trim and red power switch.
		for y := 38; y < 163; y += 11 {
			box(-48, y, 96, 7, 3, gfx.RGB(85, 86, 92))
			box(-48, y, 96, 5, 2, gfx.RGB(14, 15, 20))
		}
		if right {
			box(-48, 547, 96, 44, 7, rim)
			box(-47, 548, 94, 42, 6, dark)
			box(-38, 554, 76, 5, 2, gfx.RGB(15, 16, 22))
			caseLegend(dev, cx, 582, "EJECT", 14, light)
		} else {
			box(-37, 295, 74, 32, 8, gfx.RGB(15, 16, 22))
			box(-30, 301, 60, 18, 5, gfx.RGB(152, 29, 40))
			box(-26, 302, 52, 7, 3, gfx.RGB(255, 77, 64))
			caseLegend(dev, cx, 352, "POWER", 14, light)
			for i := 0; i < 3; i++ {
				box(-47, 538+i*5, 94, 2, 1, rim)
			}
			caseLegend(dev, cx, 578, "SEGA", 20, light)
			caseInk(dev, cx, 611, megaCDMark(), gfx.RGB(172, 199, 244))
		}
		return light
	case "cdi":
		// Brushed player fascia and smoked green display. Static marks
		// identify the player without suggesting playback or activity.
		green := gfx.RGB(128, 244, 184)
		for y := 38; y < 180; y += 6 {
			box(-45, y, 90, 2, 1, gfx.RGB(40, 45, 49))
		}
		if right {
			box(-45, 552, 90, 36, 6, rim)
			box(-44, 552, 88, 34, 6, dark)
			caseLegend(dev, cx, 575, "OPEN", 14, light)
		} else {
			box(-49, 296, 98, 63, 7, rim)
			box(-48, 295, 96, 62, 7, gfx.RGB(12, 28, 30))
			caseLegend(dev, cx, 335, profile.model, 30, green)
			for i := 0; i < 3; i++ {
				circle(-32+i*32, 391, 23, rim)
				circle(-32+i*32, 390, 21, dark)
			}
			box(-36, 386, 8, 8, 1, light)
			box(-5, 386, 3, 8, 0, light)
			box(2, 386, 3, 8, 0, light)
			for i := 0; i < 8; i++ {
				box(28+i, 385+i/2, 1, 10-i, 0, light)
			}
			caseLegend(dev, cx, 571, "PHILIPS", 21, light)
			box(-45, 583, 90, 2, 1, rim)
			caseLegend(dev, cx, 608, "INTERACTIVE", 13, green)
		}
		return light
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
