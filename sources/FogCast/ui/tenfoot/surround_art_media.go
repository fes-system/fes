package tenfoot

import (
	"image"
	"strconv"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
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
	case "megadrive-cart", "neogeo-cart", "n64-cart":
		shell, rim, black := gfx.RGB(39, 40, 47), gfx.RGB(131, 133, 141), gfx.RGB(11, 12, 16)
		switch medium {
		case "megadrive-cart":
			box(8, 33, 232, 92, 27, rim)
			box(11, 36, 226, 86, 24, shell)
			box(19, 90, 210, 90, 9, rim)
			box(22, 90, 204, 86, 7, shell)
			box(40, 47, 168, 91, 8, black)
			box(45, 52, 158, 81, 5, gfx.RGB(49, 83, 151))
			box(45, 52, 23, 81, 3, gfx.RGB(198, 45, 43))
			caseLegend(dev, left+scale(135), top+scale(106), "16-BIT", scale(31), cartGold)
			for i := 0; i < 3; i++ {
				box(53, 145+8*i, 142, 4, 2, black)
			}
		case "n64-cart":
			shell = gfx.RGB(175, 177, 177)
			box(17, 44, 214, 131, 10, shell)
			box(51, 25, 146, 142, 18, shell)
			box(57, 26, 134, 6, 3, gfx.RGB(220, 221, 215))
			box(56, 42, 136, 104, 8, rim)
			box(61, 47, 126, 94, 5, gfx.RGB(38, 51, 75))
			for i, c := range cartColors {
				box(71+i*27, 60, 26, 10, 2, c)
			}
			caseLegend(dev, left+scale(124), top+scale(125), "64", scale(54), gfx.RGB(248, 246, 233))
			for _, x := range []int{28, 204} {
				box(x, 58, 16, 101, 6, rim)
			}
		case "neogeo-cart":
			box(5, 9, 238, 183, 12, cartGold)
			box(8, 12, 232, 177, 10, shell)
			for i := 0; i < 4; i++ {
				box(18, 21+i*9, 212, 5, 2, black)
			}
			box(20, 66, 208, 72, 5, black)
			caseLegend(dev, left+scale(124), top+scale(113), "NEO GEO", scale(32), cartGold)
			for i := 0; i < 15; i++ {
				box(22+i*14, 148, 7, 30, 3, black)
			}
		}

	case "st-floppy", "amiga-floppy", "pc-35":
		shell, band, name := gfx.RGB(44, 55, 80), gfx.RGB(41, 141, 188), "PC"
		switch medium {
		case "st-floppy":
			shell, band, name = gfx.RGB(56, 64, 69), gfx.RGB(32, 145, 153), "ATARI ST"
		case "amiga-floppy":
			shell, band, name = gfx.RGB(43, 83, 159), gfx.RGB(231, 78, 56), "AMIGA"
		}
		box(31, 5, 186, 196, 7, shell)
		box(34, 9, 180, 4, 0, lighten(shell, 30))
		box(64, 5, 121, 74, 4, gfx.RGB(172, 177, 177))
		box(68, 10, 113, 3, 0, gfx.RGB(238, 239, 231))
		box(137, 15, 28, 54, 2, shell)
		box(52, 91, 144, 110, 5, gfx.RGB(244, 239, 216))
		box(52, 91, 144, 14, 0, band)
		label(124, 137, 21, name)
		for y := 150; y < 190; y += 16 {
			box(64, y, 120, 2, 0, gfx.RGB(165, 165, 157))
		}
		box(37, 175, 10, 14, 1, gfx.RGB(14, 18, 26))
	case "cd-rom", "gd-rom", "cd32-disc", "psx-disc", "segacd-disc", "cdi-disc":
		// Keep the spindle concentric even at the smaller surround scale.
		disc := func(d int, c gfx.Color) {
			size := scale(d)
			if size < 1 {
				return
			}
			m := circleMask(size)
			drawShape(dev, m, left+scale(124)-size/2, top+scale(103)-size/2, c)
		}
		disc(198, gfx.RGB(45, 52, 66))
		disc(190, gfx.RGB(202, 219, 229))
		for i, c := range [...]gfx.Color{gfx.RGB(135, 196, 228), gfx.RGB(185, 168, 230), gfx.RGB(239, 209, 204), gfx.RGB(233, 233, 193), gfx.RGB(163, 219, 213)} {
			disc(176-i*12, c)
		}
		disc(116, gfx.RGB(224, 233, 235))
		switch medium {
		case "psx-disc":
			disc(186, gfx.RGB(17, 17, 26))
			disc(154, gfx.RGB(44, 42, 55))
			disc(146, gfx.RGB(21, 21, 30))
			for i, c := range psxColors {
				box(80+i*22, 49, 21, 12, 1, c)
			}
			box(89, 151, 70, 5, 2, gfx.RGB(197, 196, 210))
		case "segacd-disc":
			disc(161, gfx.RGB(19, 61, 144))
			disc(144, gfx.RGB(247, 248, 241))
			label(124, 61, 20, "SEGA")
			box(83, 145, 82, 8, 3, gfx.RGB(32, 74, 170))
			box(94, 157, 60, 5, 2, gfx.RGB(220, 59, 61))
		case "cdi-disc":
			disc(161, gfx.RGB(16, 87, 84))
			disc(143, gfx.RGB(228, 243, 235))
			label(124, 62, 22, "CD-i")
			box(86, 145, 76, 11, 5, gfx.RGB(18, 151, 119))
		case "gd-rom":
			disc(170, dcOrange)
			disc(152, gfx.RGB(255, 249, 230))
			label(124, 62, 20, "GD")
			box(100, 148, 48, 7, 3, dcOrange)
		case "cd32-disc":
			disc(156, gfx.RGB(40, 43, 51))
			for i, c := range amigaStripe {
				box(74+i*20, 141, 20, 10, 0, c)
			}
			if scale(19) >= 7 {
				caseLegend(dev, left+scale(124), top+scale(62), "CD32", scale(19), gfx.RGB(248, 244, 227))
			}
		default:
			label(124, 62, 15, "CD")
		}
		disc(64, gfx.RGB(137, 151, 162))
		disc(48, gfx.RGB(209, 219, 220))
		disc(30, gfx.RGB(44, 47, 58))

	case "d64", "pc-525":
		box(26, 6, 196, 194, 5, gfx.RGB(22, 22, 34))
		box(210, 47, 14, 12, 0, gfx.RGB(189, 183, 173))
		box(38, 16, 144, 61, 4, gfx.RGB(236, 232, 209))
		if medium == "pc-525" {
			box(38, 59, 144, 12, 0, gfx.RGB(54, 116, 158))
			label(110, 45, 20, "PC")
		} else {
			for i, c := range c64Stripes {
				box(38, 59+i*3, 144, 3, 0, c)
			}
			label(110, 45, 18, "COMMODORE")
		}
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

func circleMask(size int) *gfx.Mask {
	return shapeMask("optical-disc-"+strconv.Itoa(size), size, size, func(r *vector.Rasterizer) {
		radius := float32(size) / 2
		edge := float32(size)
		k := radius * 0.55228475
		r.MoveTo(radius, 0)
		r.CubeTo(radius+k, 0, edge, radius-k, edge, radius)
		r.CubeTo(edge, radius+k, radius+k, edge, radius, edge)
		r.CubeTo(radius-k, edge, 0, radius+k, 0, radius)
		r.CubeTo(0, radius-k, radius-k, 0, radius, 0)
		r.ClosePath()
	})
}
