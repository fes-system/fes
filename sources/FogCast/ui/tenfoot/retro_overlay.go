package tenfoot

import (
	"fmt"
	"math"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// retroLook is a Go overlay on the retro grid: the room grid's scale
// (512×300 logical at least, as stdlib retro.lua) and the theme's faces and
// inks, each checked against the surface it sits on.
type retroLook struct {
	s                         int
	pal                       settingsControlPalette
	kicker, ink, dim, wellInk gfx.Color
	primaryInk                gfx.Color
}

func retroLookFor(snap Snapshot) retroLook {
	g := snap.Screen
	s := max(1, min(g.contentWidth()/512, g.contentHeight()/300))
	pal := settingsPaletteFor(snap)
	return retroLook{
		s:          s,
		pal:        pal,
		kicker:     readableInk(pal.hiTop, []gfx.Color{pal.barBG}, 4.5, pal.textLight, pal.textDark),
		ink:        readableInk(pal.textDark, []gfx.Color{pal.panel}, 4.5, pal.textLight),
		dim:        readableInk(pal.bevelDark, []gfx.Color{pal.panel}, 3, readableInk(pal.textDark, []gfx.Color{pal.panel}, 4.5, pal.textLight)),
		wellInk:    readableInk(pal.textDark, []gfx.Color{pal.well}, 4.5, pal.textLight),
		primaryInk: readableInk(pal.textDark, []gfx.Color{pal.hiTop, pal.hiBot}, 4.5, pal.textLight),
	}
}

// readableInk is want when it reaches min against every surface colour,
// else the alternative that reads best there.
func readableInk(want gfx.Color, on []gfx.Color, min float64, alts ...gfx.Color) gfx.Color {
	worst := func(c gfx.Color) float64 {
		w := 21.0
		for _, s := range on {
			w = math.Min(w, rooms.ContrastRatio(c, s))
		}
		return w
	}
	if worst(want) >= min {
		return want
	}
	best, bestRatio := want, worst(want)
	for _, c := range alts {
		if r := worst(c); r > bestRatio {
			best, bestRatio = c, r
		}
	}
	return best
}

// px is a logical text size in pixels for face: the terminal face's bitmap
// is drawn at twice the size, as retro.lua draws it.
func (l retroLook) px(size int, face gfx.Weight) int {
	if face == gfx.WeightTerminal {
		return size * l.s * 2
	}
	return size * l.s
}

// step is one line of text: the terminal face's bitmap has room above and
// below its glyphs, so its lines sit 7/8 of its size apart, as the system
// view's (14 logical pixels for size 8).
func (l retroLook) step(size int, face gfx.Weight) int {
	if face == gfx.WeightTerminal {
		return l.px(size, face) * 7 / 8
	}
	return gfx.TextHeightWeight(l.px(size, face), face) + 3*l.s
}

// drawRetroWindow draws a retro window like the system view's Y menu: a
// drop shadow, a bevelled panel and a dark header strip carrying the title in
// the pixel face. It returns the y just under the strip. dim darkens the
// screen around it; a picker over a running machine leaves the picture be.
func drawRetroWindow(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, l retroLook, r rectI, key, title string, dim bool) int {
	s, pal := l.s, l.pal
	if dim {
		dimOutsidePanel(dev, snap.Screen, r)
	}
	dev.FillRect(gfx.Rect{X: float32(r.X + 4*s), Y: float32(r.Y + 4*s), W: float32(r.W), H: float32(r.H)}, pal.barBG)
	drawRetroBevel(dev, r, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
	header := rectI{r.X + 2*s, r.Y + 2*s, r.W - 4*s, firmwareCardHeaderH * s}
	dev.FillRect(gfx.Rect{X: float32(header.X), Y: float32(header.Y), W: float32(header.W), H: float32(header.H)}, pal.barBG)
	th := gfx.TextHeightWeight(l.px(firmwareCardText, pal.titleFace), pal.titleFace)
	drawRetroLine(dev, labels, used, key, r.X+8*s, header.Y+(header.H-th)/2, r.W-16*s, firmwareCardText*s, pal.titleFace, l.kicker, strings.ToUpper(title))
	return header.Y + header.H
}

// drawRetroListRows draws a list panel's visible rows: the chosen one on
// the selection bar with the focus frame, as the system view's buttons.
func drawRetroListRows(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, l retroLook, panel listPanel, keyPrefix string, n, selected int, label func(int) string) {
	s, pal := l.s, l.pal
	body := pal.bodyFace
	th := gfx.TextHeightWeight(l.px(firmwareCardText, body), body)
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= n {
			break
		}
		row := rectI{panel.X + 8*s, panel.rowY(i), panel.W - 16*s, panel.RowH - 4}
		ink := l.ink
		if idx == selected {
			drawRetroGradient(dev, row, pal.hiTop, pal.hiBot, 8)
			loungeOutline(dev, row.X-s, row.Y-s, row.W+2*s, row.H+2*s, s, pal.textLight)
			ink = l.primaryInk
		}
		drawRetroLine(dev, labels, used, fmt.Sprintf("%s-%d", keyPrefix, idx), row.X+8*s, row.Y+(row.H-th)/2, row.W-16*s, firmwareCardText*s, body, ink, label(idx))
	}
}

// drawRetroListFooter draws up to two status lines over the footer and the
// button hint along the window's bottom edge.
func drawRetroListFooter(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, l retroLook, panel listPanel, keyPrefix, status, hint string) {
	s, body := l.s, l.pal.bodyFace
	step := l.step(firmwareCardText, body)
	inner := panel.W - 16*s
	hintY := panel.Y + panel.H - 4*s - step
	if status = strings.TrimSpace(status); status != "" {
		y := panel.Y + panel.H - panel.FooterH + 4*s
		for i, line := range gfx.WrapTextWeight(status, l.px(firmwareCardText, body), inner, 2, body) {
			if y+step > hintY {
				break
			}
			drawRetroLine(dev, labels, used, fmt.Sprintf("%s-status-%d", keyPrefix, i), panel.X+8*s, y, inner, firmwareCardText*s, body, l.ink, line)
			y += step
		}
	}
	drawRetroLine(dev, labels, used, keyPrefix+"-hint", panel.X+8*s, hintY, inner, firmwareCardText*s, body, l.dim, hint)
}
