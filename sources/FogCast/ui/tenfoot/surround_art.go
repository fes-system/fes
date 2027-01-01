package tenfoot

import (
	"image"
	"sync"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
	"golang.org/x/image/vector"
)

// The moulded cases share shallow grooves and falloff towards the bottom.
// Tile one immutable strip across the margins so FrameCache sees the same
// commands between changes of machine, picture bounds or mounted media.
var caseShade = sync.OnceValue(func() *gfx.Mask {
	const width = 160
	m := &gfx.Mask{W: width, H: menudisplay.Height, Pix: make([]byte, width*menudisplay.Height)}
	for y := range m.H {
		coverage := uint8(230 * y / (m.H - 1))
		if y%3 == 0 {
			coverage += 24
		}
		for x := range m.W {
			m.Pix[y*m.W+x] = coverage
		}
	}
	return m
})

// drawMachineSurround paints only outside the runtime's picture. Both play
// and the in-game controls start with a clear plane before drawing this art.
func drawMachineSurround(dev gfx.Device, snap Snapshot) bool {
	s := snap.Surround
	p := s.Picture
	const w, h = menudisplay.Width, menudisplay.Height
	frame := image.Rect(0, 0, w, h)
	if p.Empty() || !p.In(frame) || p == frame {
		return false
	}
	trim := 23
	cart := s.Machine == "megadrive" || s.Machine == "n64" || s.Machine == "neogeo"
	// The Neo Geo raster leaves 126 pixels on each side. Use the
	// recessed lip without its outer shadow to fit the complete panel.
	if cart && min(p.Min.X, w-p.Max.X) < 112+trim {
		trim = 12
	}
	if !drawMachineCase(dev, p, s.Machine, trim) {
		return false
	}

	// A 4:3 picture leaves 137 pixels per side after trim. Center the
	// details independently and leave a slim strip plain if they won't fit.
	for _, right := range []bool{false, true} {
		x0, x1 := 0, p.Min.X-trim
		if right {
			x0, x1 = p.Max.X+trim, w
		}
		cx := (x0 + x1) / 2
		if x1-x0 < 112 {
			if cart && x1-x0 >= 52 {
				drawSlimCartridgePanel(dev, s, cx, x1-x0, right, s.Active && snap.Session.HardwareRoom && !snap.Session.ControlsOpen)
			}
			continue
		}
		drawBadges := snap.GuestKeyboard.Machine == ""
		switch s.Machine {
		case "c64":
			drawC64Panel(dev, cx, right, drawBadges)
		case "c64c":
			drawC64CPanel(dev, cx, right, drawBadges)
		case "spectrum":
			drawSpectrumPanel(dev, cx, right, x0, drawBadges)
		case "spectrum-plus3":
			drawPlus3Panel(dev, cx, right, drawBadges, s.Medium)
		default:
			if _, ok := desktopProfiles[s.Machine]; ok {
				drawDesktopPanel(dev, s, cx, right)
			} else {
				drawSinclairPanel(dev, s.Machine, cx, right, drawBadges)
			}
		}
		// The space below the left badge is clear on every machine.
		// Without controls F12 may stop the session instead.
		if !right && s.Active && snap.Session.HardwareRoom && !snap.Session.ControlsOpen {
			if s.ProgrammingAvailable {
				drawRoundRect(dev, image.Rect(cx-52, 380, cx+52, 446), 5, gfx.RGB(28, 30, 35))
				caseLegend(dev, cx, 400, "CTRL+ALT", 14, gfx.RGB(229, 227, 213))
				caseLegend(dev, cx, 419, "+ F12", 16, gfx.RGB(255, 215, 107))
				caseLegend(dev, cx, 439, "PROGRAM", 15, gfx.RGB(229, 227, 213))
			}
			if s.Pad.Disks || s.Pad.Player == 1 {
				drawMenuHint(dev, cx)
				drawPadGuide(dev, cx, s.Pad)
			} else if s.Pad.Menu != "" {
				drawRoundRect(dev, image.Rect(cx-52, 667, cx+52, 713), 5, gfx.RGB(28, 30, 35))
				caseLegend(dev, cx, 685, "F12  MENU", 15, gfx.RGB(229, 227, 213))
				line := s.Pad.Menu + "  1s"
				caseLegend(dev, cx, 705, line, min(15, 102/len(line)+3), gfx.RGB(255, 215, 107))
			} else {
				drawMenuHint(dev, cx)
			}
		}
		if right && drawBadges && s.Machine != "spectrum-plus3" {
			switch {
			case s.Medium == "tape+disk":
				drawMountedMedium(dev, cx, 213, "tape")
				switch s.Machine {
				case "c64":
					drawMountedMedium(dev, cx, 357, "d64")
				case "c64c":
					draw1541II(dev, cx, 357)
				default:
					drawMountedMedium(dev, cx, 357, "disk")
				}
			case s.Medium == "d64" && s.Machine == "c64c":
				draw1541II(dev, cx, 239)
			case s.Medium == "zx81-tape":
				drawMachineMedium(dev, rectI{cx - 55, 292, 110, 91}, s.Medium)
				ink := gfx.RGB(226, 225, 219)
				if s.Machine == "zx80" || s.Machine == "ts1500" {
					ink = gfx.RGB(38, 42, 48)
				}
				caseLegend(dev, cx, 413, "TAPE", 21, ink)
			default:
				drawMountedMedium(dev, cx, 292, s.Medium)
			}
		}
	}
	return true
}

func drawMenuHint(dev gfx.Device, cx int) {
	ink, ivory := gfx.RGB(28, 30, 35), gfx.RGB(229, 227, 213)
	drawRoundRect(dev, image.Rect(cx-52, 670, cx+52, 703), 5, ink)
	drawRoundRect(dev, image.Rect(cx-49, 673, cx-6, 700), 3, ivory)
	caseLegend(dev, cx-28, 695, "F12", 17, ink)
	caseLegend(dev, cx+23, 694, "MENU", 15, ivory)
}

func drawMountedMedium(dev gfx.Device, cx, y int, medium string) {
	var label string
	ink := gfx.RGB(219, 219, 216)
	switch medium {
	case "d64":
		label, ink = "1541", gfx.RGB(62, 57, 49)
	case "tape":
		label = "TAPE"
	case "disk":
		label = "DISK"
	default:
		return
	}
	drawMachineMedium(dev, rectI{cx - 55, y, 110, 91}, medium)
	caseLegend(dev, cx, y+121, label, 21, ink)
}

func drawMachineCase(dev gfx.Device, p image.Rectangle, machine string, trim int) bool {
	const w, h = menudisplay.Width, menudisplay.Height
	var top, shade gfx.Color
	switch machine {
	case "c64":
		top, shade = gfx.RGB(204, 190, 165), gfx.RGB(133, 120, 103)
	case "spectrum":
		top, shade = gfx.RGB(52, 54, 61), gfx.RGB(20, 22, 28)
	case "spectrum-plus3":
		top, shade = gfx.RGB(85, 88, 95), gfx.RGB(44, 46, 52)
	case "c64c":
		top, shade = gfx.RGB(240, 235, 213), gfx.RGB(183, 177, 154)
	case "zx81":
		top, shade = gfx.RGB(48, 49, 51), gfx.RGB(21, 22, 24)
	case "zx80":
		top, shade = gfx.RGB(245, 241, 222), gfx.RGB(192, 190, 175)
	case "ts1000":
		top, shade = gfx.RGB(59, 56, 54), gfx.RGB(29, 28, 29)
	case "ts1500":
		top, shade = gfx.RGB(203, 207, 211), gfx.RGB(126, 132, 142)
	default:
		profile, ok := desktopProfiles[machine]
		if !ok {
			return false
		}
		top, shade = profile.top, profile.shade
	}
	dev.SetBlend(gfx.BlendNone)
	mask := caseShade()
	for _, r := range [...]image.Rectangle{
		image.Rect(0, 0, p.Min.X, h), image.Rect(p.Max.X, 0, w, h),
		image.Rect(p.Min.X, 0, p.Max.X, p.Min.Y), image.Rect(p.Min.X, p.Max.Y, p.Max.X, h),
	} {
		if r.Empty() {
			continue
		}
		fillRectI(dev, r, top)
		for x := r.Min.X; x < r.Max.X; x += mask.W {
			src := image.Rect(0, r.Min.Y, min(mask.W, r.Max.X-x), r.Max.Y)
			dev.DrawMask(mask, src, x, r.Min.Y, shade)
		}
	}

	// Recess the glass without dimming a single pixel of the guest border.
	dev.SetBlend(gfx.BlendAlpha)
	for i := 1; i <= trim; i++ {
		r := p.Inset(-i)
		c := mix(gfx.RGB(3, 3, 7), gfx.RGB(14, 14, 20), min(i, 14), 14)
		if i > 14 {
			c.A = uint8(255 * (trim + 1 - i) / 10)
		}
		loungeOutline(dev, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 1, c)
	}
	dev.SetBlend(gfx.BlendNone)
	return true
}

func caseLegend(dev gfx.Device, cx, bottom int, text string, size int, color gfx.Color) {
	m, _, _ := gfx.UIText(text, size, gfx.WeightBold, 0)
	caseInk(dev, cx, bottom, m, color)
}

func caseInk(dev gfx.Device, cx, bottom int, m *gfx.Mask, color gfx.Color) {
	if m != nil {
		drawShape(dev, m, cx-m.W/2, bottom-m.H, color)
	}
}

var (
	c64Mark = sync.OnceValue(func() *gfx.Mask { return caseMark("64", 56) })
	zxMark  = sync.OnceValue(func() *gfx.Mask { return caseMark("ZX", 52) })
)

// Slant the two marks one pixel per five rows. Share coverage between
// neighboring columns at fractional offsets to keep the diagonals smooth.
func caseMark(text string, size int) *gfx.Mask {
	m, _, _ := gfx.UIText(text, size, gfx.WeightBold, 0)
	if m == nil {
		return nil
	}
	w := m.W + m.H/5 + 1
	out := &gfx.Mask{W: w, H: m.H, Pix: make([]byte, w*m.H)}
	for y := range m.H {
		shift, frac := (m.H-y)/5, (m.H-y)%5
		for x := range m.W {
			a := int(m.Pix[y*m.W+x])
			i := y*w + shift + x
			out.Pix[i] += uint8(a * (5 - frac) / 5)
			out.Pix[i+1] = uint8(a * frac / 5)
		}
	}
	return out
}

var c64Stripes = [...]gfx.Color{
	gfx.RGB(239, 81, 66), gfx.RGB(240, 151, 54), gfx.RGB(246, 211, 88),
	gfx.RGB(146, 190, 94), gfx.RGB(66, 179, 204), gfx.RGB(116, 100, 179),
}

func drawC64Panel(dev gfx.Device, cx int, right, drawBadges bool) {
	for y := 31; y <= 139; y += 9 {
		drawRoundRect(dev, image.Rect(cx-48, y+1, cx+48, y+7), 3, gfx.RGB(227, 214, 197))
		drawRoundRect(dev, image.Rect(cx-48, y, cx+48, y+5), 3, gfx.RGB(92, 84, 75))
		fillRectI(dev, image.Rect(cx-45, y+1, cx+45, y+3), gfx.RGB(56, 53, 47))
	}
	if !drawBadges {
		return
	}
	drawRoundRect(dev, image.Rect(cx-53, 548, cx+53, 656), 5, gfx.RGB(237, 226, 198))
	drawRoundRect(dev, image.Rect(cx-53, 547, cx+53, 654), 5, gfx.RGB(89, 82, 70))
	drawRoundRect(dev, image.Rect(cx-51, 550, cx+51, 653), 4, gfx.RGB(38, 38, 42))
	if right {
		caseLegend(dev, cx, 582, "POWER", 17, gfx.RGB(226, 221, 214))
		drawRoundRect(dev, image.Rect(cx-14, 597, cx+14, 625), 14, gfx.RGB(19, 19, 24))
		drawRoundRect(dev, image.Rect(cx-10, 601, cx+10, 621), 10, gfx.RGB(236, 66, 50))
		drawRoundRect(dev, image.Rect(cx-6, 604, cx+2, 611), 4, gfx.RGB(255, 155, 130))
		return
	}
	for i, c := range c64Stripes {
		y := 567 + 3*i
		fillRectI(dev, image.Rect(cx-41, y, cx+41, y+3), c)
	}
	caseInk(dev, cx, 634, c64Mark(), gfx.RGB(244, 233, 216))
}

func drawSpectrumPanel(dev gfx.Device, cx int, right bool, x0 int, drawBadges bool) {
	for y := 35; y <= 75; y += 8 {
		fillRectI(dev, image.Rect(cx-48, y, cx+48, y+3), gfx.RGB(18, 18, 19))
	}
	if !right {
		if !drawBadges {
			return
		}
		caseInk(dev, cx, 612, zxMark(), gfx.RGB(248, 246, 223))
		caseLegend(dev, cx, 635, "SPECTRUM", 17, gfx.RGB(220, 220, 213))
		return
	}

	// Anchor the diagonal at the bottom right and clip against the trim.
	const width, band = 250, 33
	m := shapeMask("spectrum-stripe", width, width+band, func(r *vector.Rasterizer) {
		r.MoveTo(0, width)
		r.LineTo(width, 0)
		r.LineTo(width, band)
		r.LineTo(0, width+band)
		r.ClosePath()
	})
	for i, c := range [...]gfx.Color{gfx.RGB(233, 65, 65), gfx.RGB(255, 202, 40), gfx.RGB(81, 195, 111), gfx.RGB(57, 185, 218)} {
		x := menudisplay.Width - width
		y := menudisplay.Height - width + i*band
		src := image.Rect(max(0, x0-x), 0, width, menudisplay.Height-y)
		dev.DrawMask(m, src, x+src.Min.X, y, c)
	}
}
