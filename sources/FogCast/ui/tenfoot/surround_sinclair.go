package tenfoot

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

// Keep the centre of the right rail clear for the mounted cassette.
func drawSinclairPanel(dev gfx.Device, model string, cx int, right, drawBadges bool) {
	ink, accent := gfx.RGB(240, 238, 230), gfx.RGB(239, 64, 54)
	lip, slot := gfx.RGB(83, 85, 88), gfx.RGB(12, 12, 15)
	timex := model == "ts1000" || model == "ts1500"
	switch model {
	case "zx80":
		ink, accent = gfx.RGB(34, 41, 52), gfx.RGB(30, 78, 165)
		lip, slot = gfx.RGB(255, 253, 242), gfx.RGB(84, 83, 80)
	case "ts1000":
		ink, accent = gfx.RGB(31, 31, 33), gfx.RGB(201, 49, 39)
	case "ts1500":
		ink, accent = gfx.RGB(235, 238, 242), gfx.RGB(75, 165, 215)
		lip, slot = gfx.RGB(232, 236, 242), gfx.RGB(53, 56, 64)
	}

	// A highlight beneath each slot picks out the lower edge of the moulding.
	vent := func(r image.Rectangle) {
		drawRoundRect(dev, r.Add(image.Pt(0, 2)), 2, lip)
		drawRoundRect(dev, r, 2, slot)
	}
	switch model {
	case "zx80":
		for x := cx - 47; x < cx+47; x += 10 {
			vent(image.Rect(x, 41, x+4, 105))
		}
	case "ts1500":
		for y := 38; y <= 115; y += 11 {
			vent(image.Rect(cx-46, y, cx-4, y+5))
			vent(image.Rect(cx+4, y, cx+46, y+5))
		}
	default:
		for y := 38; y <= 119; y += 9 {
			vent(image.Rect(cx-46, y, cx+46, y+4))
		}
	}
	if !drawBadges {
		return
	}
	if right {
		if timex {
			grille := shapeMask("timex-grille", 95, 55, func(r *vector.Rasterizer) {
				for y := 0; y < 55; y += 10 {
					for x := 0; x < 95; x += 10 {
						addRoundRect(r, float32(x), float32(y), 5, 5, 2.5, false)
					}
				}
			})
			drawShape(dev, grille, cx-47, 589, lip)
			drawShape(dev, grille, cx-47, 588, slot)
		} else {
			stripe := shapeMask("sinclair-stripe", 94, 58, func(r *vector.Rasterizer) {
				r.MoveTo(0, 46)
				r.LineTo(94, 0)
				r.LineTo(94, 12)
				r.LineTo(0, 58)
				r.ClosePath()
			})
			for i := range 3 {
				drawShape(dev, stripe, cx-47, 560+i*18, mix(accent, ink, i, 5))
			}
		}
		return
	}
	if !timex {
		number := "81"
		if model == "zx80" {
			number = "80"
		}
		caseLegend(dev, cx-24, 605, "ZX", 38, ink)
		caseLegend(dev, cx+24, 605, number, 38, accent)
		fillRectI(dev, image.Rect(cx-46, 611, cx+46, 614), accent)
		caseLegend(dev, cx, 643, "sinclair", 24, ink)
		return
	}

	// Brushed silver nameplate on the 1000, dark blue on the silver 1500.
	number, plate := "1000", gfx.RGB(201, 202, 200)
	if model == "ts1500" {
		number, plate = "1500", gfx.RGB(31, 43, 61)
	}
	badge := image.Rect(cx-51, 550, cx+51, 655)
	drawRoundRect(dev, badge.Add(image.Pt(0, 2)), 4, lip)
	drawRoundRect(dev, badge, 4, slot)
	drawRoundRect(dev, badge.Inset(2), 3, plate)
	caseLegend(dev, cx, 580, "TIMEX", 21, ink)
	caseLegend(dev, cx, 600, "sinclair", 19, ink)
	fillRectI(dev, image.Rect(cx-49, 605, cx+49, 610), accent)
	caseLegend(dev, cx, 646, number, 34, ink)
}
