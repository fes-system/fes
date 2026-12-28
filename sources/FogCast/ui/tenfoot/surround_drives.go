package tenfoot

import (
	"image"
	"sync"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

var (
	plus3Mark = sync.OnceValue(func() *gfx.Mask { return caseMark("+3", 54) })
	c64cMark  = sync.OnceValue(func() *gfx.Mask { return caseMark("64C", 41) })
)

// The +3's drive stays in the case even when the disk has been ejected.
// The disk edge, like the cassette below it, follows the mounted media.
func drawPlus3Panel(dev gfx.Device, cx int, right, badges bool, medium string) {
	ivory, blue := gfx.RGB(241, 238, 220), gfx.RGB(110, 211, 235)
	shadow, lip := gfx.RGB(27, 29, 34), gfx.RGB(115, 118, 124)
	for y := 34; y < 112; y += 11 {
		slot := image.Rect(cx-48, y, cx+48, y+5)
		fillRectI(dev, slot.Add(image.Pt(0, 2)), lip)
		fillRectI(dev, slot, shadow)
	}
	if !badges {
		return
	}
	if !right {
		caseInk(dev, cx, 551, zxMark(), ivory)
		caseLegend(dev, cx, 576, "SPECTRUM", 17, ivory)
		caseInk(dev, cx, 633, plus3Mark(), blue)
		return
	}
	drawPlus3Drive(dev, cx, 206, medium)
	switch medium {
	case "tape", "tape+disk":
		drawMountedMedium(dev, cx, 374, "tape")
	case "disk":
		drawMountedMedium(dev, cx, 374, "disk")
	}
	for i, c := range [...]gfx.Color{gfx.RGB(224, 66, 65), gfx.RGB(249, 200, 66), gfx.RGB(66, 190, 117), blue} {
		fillRectI(dev, image.Rect(cx-48, 591+i*12, cx+48, 601+i*12), c)
	}
}

func drawPlus3Drive(dev gfx.Device, cx, y int, medium string) {
	ivory := gfx.RGB(241, 238, 220)
	shadow, lip := gfx.RGB(27, 29, 34), gfx.RGB(115, 118, 124)
	// Recessed 3-inch slot, eject button and moulded finger notch.
	drive := image.Rect(cx-54, y, cx+54, y+138)
	drawRoundRect(dev, drive.Add(image.Pt(0, 2)), 5, lip)
	drawRoundRect(dev, drive, 5, gfx.RGB(13, 14, 18))
	drawRoundRect(dev, drive.Inset(3), 3, gfx.RGB(42, 44, 50))
	caseLegend(dev, cx, y+34, "DRIVE A", 17, ivory)
	fillRectI(dev, image.Rect(cx-47, y+55, cx+47, y+72), lip)
	fillRectI(dev, image.Rect(cx-47, y+54, cx+47, y+70), gfx.RGB(7, 8, 11))
	drawRoundRect(dev, image.Rect(cx-19, y+46, cx+19, y+78), 6, gfx.RGB(7, 8, 11))
	if medium == "disk" || medium == "tape+disk" {
		fillRectI(dev, image.Rect(cx-43, y+58, cx+43, y+66), gfx.RGB(163, 159, 147))
		fillRectI(dev, image.Rect(cx-34, y+58, cx+34, y+66), ivory)
		fillRectI(dev, image.Rect(cx+15, y+58, cx+30, y+66), gfx.RGB(218, 66, 46))
	}
	button := image.Rect(cx+4, y+93, cx+43, y+119)
	drawRoundRect(dev, button.Add(image.Pt(0, 3)), 3, shadow)
	drawRoundRect(dev, button, 3, lip)
	drawRoundRect(dev, button.Inset(1), 2, gfx.RGB(82, 83, 87))
	eject := shapeMask("plus3-eject", 14, 12, func(v *vector.Rasterizer) {
		v.MoveTo(0, 8)
		v.LineTo(7, 0)
		v.LineTo(14, 8)
		v.ClosePath()
	})
	drawShape(dev, eject, cx+16, y+100, ivory)
	fillRectI(dev, image.Rect(cx+16, y+110, cx+30, y+112), ivory)
}

func drawC64CPanel(dev gfx.Device, cx int, right, badges bool) {
	ink, light := gfx.RGB(60, 59, 56), gfx.RGB(251, 248, 229)
	// Long paired vents on the shallow cream case.
	for i := 0; i < 10; i++ {
		x := cx - 48 + i*10
		for _, y := range []int{32, 99} {
			r := image.Rect(x, y, x+5, y+57)
			drawRoundRect(dev, r.Add(image.Pt(1, 2)), 2, light)
			drawRoundRect(dev, r, 2, gfx.RGB(111, 107, 92))
			fillRectI(dev, image.Rect(x, y+2, x+3, y+54), ink)
		}
	}
	if !badges {
		return
	}
	if right {
		caseLegend(dev, cx, 587, "POWER", 17, ink)
		drawRoundRect(dev, image.Rect(cx-23, 602, cx+23, 619), 4, light)
		drawRoundRect(dev, image.Rect(cx-23, 600, cx+23, 617), 4, ink)
		drawRoundRect(dev, image.Rect(cx-20, 603, cx+20, 614), 2, gfx.RGB(43, 173, 91))
		fillRectI(dev, image.Rect(cx-18, 604, cx+18, 607), gfx.RGB(124, 234, 151))
		return
	}
	badge := image.Rect(cx-54, 544, cx+54, 646)
	drawRoundRect(dev, badge.Add(image.Pt(0, 2)), 5, light)
	drawRoundRect(dev, badge, 5, gfx.RGB(115, 110, 95))
	drawRoundRect(dev, badge.Inset(2), 4, gfx.RGB(223, 219, 201))
	caseLegend(dev, cx, 570, "commodore", 16, ink)
	for i, c := range c64Stripes {
		y := 579 + 3*i
		fillRectI(dev, image.Rect(cx-52, y, cx+52, y+3), c)
	}
	caseInk(dev, cx, 635, c64cMark(), ink)
}

// The matching 1541-II appears only while a D64 is mounted.
func draw1541II(dev gfx.Device, cx, y int) {
	ink := gfx.RGB(54, 51, 47)
	face := image.Rect(cx-54, y+105, cx+54, y+180)
	drawMachineMedium(dev, rectI{cx - 49, y, 98, 91}, "d64")
	drawRoundRect(dev, face.Add(image.Pt(0, 4)), 4, gfx.RGB(135, 127, 105))
	drawRoundRect(dev, face, 4, gfx.RGB(248, 244, 222))
	drawRoundRect(dev, face.Inset(2), 3, gfx.RGB(224, 218, 195))
	caseLegend(dev, cx, y+130, "1541-II", 18, ink)
	fillRectI(dev, image.Rect(cx-46, y+140, cx+46, y+149), ink)
	drawRoundRect(dev, image.Rect(cx+18, y+135, cx+30, y+169), 3, gfx.RGB(40, 38, 36))
	fillRectI(dev, image.Rect(cx+20, y+137, cx+23, y+166), gfx.RGB(107, 104, 96))
}
