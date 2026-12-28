package tenfoot

import (
	"image"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func (p programmingPanel) drawSinclairCase(picture image.Rectangle) {
	const w, h = menudisplay.Width, menudisplay.Height
	drawMachineCase(p.dev, picture, p.variant, 6)
	x, y := picture.Min.X/2, picture.Max.Y*52/100
	drawSinclairPanel(p.dev, p.variant, x, false, false)
	drawSinclairPanel(p.dev, p.variant, w-x, true, false)
	light, dark := gfx.RGB(243, 241, 229), gfx.RGB(27, 30, 36)
	ink, accent := light, gfx.RGB(244, 67, 55)
	switch p.variant {
	case "zx80", "zx81":
		number := "81"
		if p.variant == "zx80" {
			number, ink, accent = "80", dark, gfx.RGB(23, 73, 158)
		}
		p.text(x-42, y-18, 92, 67, "ZX", ink, 0)
		p.text(x+42, y-18, 92, 67, number, accent, 0)
		fillRectI(p.dev, image.Rect(x-82, y+16, x+82, y+21), accent)
		p.text(x, y+48, 164, 34, "sinclair", ink, 0)
	case "ts1000", "ts1500":
		plate := gfx.RGB(205, 206, 204)
		number := "1000"
		ink, accent = dark, gfx.RGB(201, 49, 39)
		if p.variant == "ts1500" {
			plate, number = gfx.RGB(31, 43, 61), "1500"
			ink, accent = light, gfx.RGB(75, 165, 215)
		}
		badge := image.Rect(x-90, y-82, x+90, y+82)
		drawRoundRect(p.dev, badge.Add(image.Pt(0, 2)), 6, light)
		drawRoundRect(p.dev, badge, 6, dark)
		drawRoundRect(p.dev, badge.Inset(3), 4, plate)
		p.text(x, y-55, 164, 34, "TIMEX", ink, 0)
		p.text(x, y-22, 164, 30, "sinclair", ink, 0)
		fillRectI(p.dev, image.Rect(x-87, y+1, x+87, y+8), accent)
		p.text(x, y+43, 164, 54, number, ink, 0)
	}

	// A dark inset keeps the readout legible on both light and dark cases.
	panel := image.Rect(w-x-117, y-95, w-x+117, y+95)
	drawRoundRect(p.dev, panel.Add(image.Pt(0, 2)), 9, lighten(p.sinclairBed(), 57))
	drawRoundRect(p.dev, panel, 9, gfx.RGB(9, 11, 15))
	drawRoundRect(p.dev, panel.Inset(3), 7, dark)
	bed := image.Rect(20, picture.Max.Y+4, w-20, h-3)
	drawRoundRect(p.dev, bed, 7, p.sinclairBed())
}

func (p programmingPanel) sinclairBed() gfx.Color {
	switch p.variant {
	case "zx80":
		return gfx.RGB(232, 228, 211)
	case "ts1000":
		return gfx.RGB(37, 34, 32)
	case "ts1500":
		return gfx.RGB(50, 53, 60)
	}
	return gfx.RGB(16, 17, 22)
}

func (p programmingPanel) sinclairCap(shift bool) (face, rim, ink, sub gfx.Color, radius int) {
	radius = 3
	face, rim = gfx.RGB(31, 36, 43), gfx.RGB(181, 195, 204)
	ink, sub = gfx.RGB(255, 255, 255), p.accent
	switch p.variant {
	case "zx80":
		face, rim, sub = gfx.RGB(25, 70, 153), gfx.RGB(13, 49, 116), gfx.RGB(218, 237, 255)
	case "ts1000":
		face, rim = gfx.RGB(239, 236, 220), gfx.RGB(154, 153, 146)
		ink, sub = gfx.RGB(29, 31, 34), gfx.RGB(37, 71, 122)
	case "ts1500":
		radius = 8
		face, rim, sub = gfx.RGB(90, 97, 107), gfx.RGB(143, 149, 157), gfx.RGB(238, 244, 251)
		if shift {
			return gfx.RGB(32, 64, 99), gfx.RGB(100, 166, 213), ink, sub, radius
		}
	}
	if shift {
		face, rim, ink = gfx.RGB(173, 36, 39), gfx.RGB(255, 87, 75), gfx.RGB(255, 255, 255)
	}
	return
}
