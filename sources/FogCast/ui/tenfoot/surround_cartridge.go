package tenfoot

import (
	"image"
	"sync"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

var (
	driveMark  = sync.OnceValue(func() *gfx.Mask { return caseMark("DRIVE", 24) })
	bitMark    = sync.OnceValue(func() *gfx.Mask { return caseMark("16-BIT", 25) })
	cartGold   = gfx.RGB(234, 197, 116)
	cartColors = [...]gfx.Color{gfx.RGB(46, 169, 100), gfx.RGB(46, 115, 209), gfx.RGB(246, 192, 42), gfx.RGB(222, 55, 49)}
)

// drawCartConsole keeps the central area of the right rail free for the
// cartridge. Power and controller markings belong to the case itself.
func drawCartConsole(dev gfx.Device, p desktopProfile, cx int, right bool) gfx.Color {
	dark, edge, white := gfx.RGB(10, 11, 15), gfx.RGB(96, 98, 105), gfx.RGB(235, 235, 227)
	red := gfx.RGB(235, 40, 44)
	box := func(x, y, w, h, r int, c gfx.Color) { drawRoundRect(dev, image.Rect(cx+x, y, cx+x+w, y+h), r, c) }
	disc := func(x, y, d int, c gfx.Color) { drawShape(dev, circleMask(d), cx+x-d/2, y-d/2, c) }
	vents := func(y, n, w int) {
		for i := 0; i < n; i++ {
			box(-w/2, y+i*9+1, w, 6, 3, lighten(p.top, 16))
			box(-w/2, y+i*9, w, 5, 2, dark)
		}
	}
	led := func(y int) {
		box(-18, y, 36, 13, 6, dark)
		box(-14, y+3, 28, 7, 3, red)
		box(-10, y+4, 20, 2, 1, gfx.RGB(255, 154, 122))
	}
	switch p.family {
	case "megadrive":
		vents(40, 13, 98)
		if right {
			box(-47, 526, 94, 58, 8, dark)
			box(-42, 531, 84, 45, 6, edge)
			box(-42, 534, 84, 44, 6, p.top)
			caseLegend(dev, cx, 561, "RESET", 14, white)
			for i := 0; i < 4; i++ {
				box(-34, 595+i*6, 68, 2, 1, edge)
			}
		} else {
			disc(0, 331, 118, dark)
			disc(0, 331, 114, edge)
			disc(0, 331, 112, p.shade)
			disc(0, 331, 101, p.top)
			caseInk(dev, cx, 341, bitMark(), cartGold)
			led(406)
			caseLegend(dev, cx, 445, "POWER", 13, white)
			caseLegend(dev, cx, 571, "MEGA", 17, white)
			caseInk(dev, cx, 601, driveMark(), white)
			box(-42, 611, 84, 3, 1, red)
		}
	case "n64":
		for i := 0; i < 2; i++ {
			port := i
			if right {
				port += 2
			}
			y := 74 + 95*i
			disc(0, y+1, 70, edge)
			disc(0, y, 70, dark)
			disc(0, y, 62, p.top)
			disc(0, y, 48, cartColors[port])
			disc(0, y, 42, dark)
			box(-12, y-11, 24, 17, 3, p.top)
			for j := -1; j <= 1; j++ {
				disc(7*j, y-3, 4, white)
			}
			caseLegend(dev, cx, y+32, []string{"1", "2", "3", "4"}[port], 10, white)
		}
		if right {
			vents(528, 10, 86)
		} else {
			box(-36, 310, 72, 48, 7, dark)
			box(-32, 315, 64, 28, 5, edge)
			for i := 0; i < 5; i++ {
				box(-23, 318+5*i, 46, 2, 1, p.top)
			}
			caseLegend(dev, cx, 386, "POWER", 13, white)
			led(403)
			caseLegend(dev, cx, 540, p.model, 15, white)
			caseLegend(dev, cx, 598, "64", 56, white)
			for i, c := range cartColors {
				box(-44+22*i, 612, 21, 7, 2, c)
			}
		}
	case "neogeo":
		vents(38, 16, 92)
		box(-48, 195, 96, 2, 1, cartGold)
		if right {
			box(-48, 546, 96, 38, 5, dark)
			box(-42, 553, 84, 4, 2, edge)
			caseLegend(dev, cx, 576, "MEMORY", 12, cartGold)
			caseLegend(dev, cx, 610, "CARD", 13, cartGold)
		} else {
			for i := 0; i < 2; i++ {
				y := 292 + 76*i
				box(-46, y, 92, 42, 10, edge)
				box(-44, y+2, 88, 38, 9, dark)
				for row := 0; row < 2; row++ {
					for j := 0; j < 8-row; j++ {
						disc(-35+row*5+j*10, y+16+10*row, 4, cartGold)
					}
				}
				caseLegend(dev, cx, y+60, []string{"1P", "2P"}[i], 12, cartGold)
			}
			caseLegend(dev, cx, 549, "NEO", 29, cartGold)
			caseLegend(dev, cx, 581, "GEO", 29, cartGold)
			box(-42, 593, 84, 2, 1, cartGold)
			caseLegend(dev, cx, 620, "A E S", 17, cartGold)
		}
		return cartGold
	}
	return white
}

// A wide video mode (including an empty Mega Drive) leaves room for
// a smaller badge and cartridge. Center each on its own side of the glass.
func drawSlimCartridgePanel(dev gfx.Device, s SurroundSnapshot, cx, width int, right, menu bool) {
	ink := gfx.RGB(235, 235, 227)
	stripe := gfx.RGB(235, 40, 44)
	name, model := "MEGA", "DRIVE"
	switch s.Machine {
	case "n64":
		name, model = "N", "64"
		stripe = cartColors[0]
	case "neogeo":
		name, model = "NEO", "GEO"
		ink, stripe = cartGold, cartGold
	}
	half := width/2 - 4
	for i := 0; i < 12; i++ {
		y := 44 + 9*i
		drawRoundRect(dev, image.Rect(cx-half, y, cx+half, y+5), 2, gfx.RGB(10, 11, 15))
	}
	if right {
		if d := s.Drives[0]; d.medium != "" {
			drawMachineMedium(dev, rectI{cx - half, 306, 2 * half, 88}, d.medium)
			caseLegend(dev, cx, 415, d.label, 12, ink)
		}
		return
	}
	size := min(22, width/5)
	caseLegend(dev, cx, 562, name, size, ink)
	caseLegend(dev, cx, 562+size+4, model, size, ink)
	fillRectI(dev, image.Rect(cx-half, 600, cx+half, 603), stripe)
	if menu {
		caseLegend(dev, cx, 692, "F12", 15, ink)
	}
}
