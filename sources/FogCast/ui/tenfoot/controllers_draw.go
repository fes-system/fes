package tenfoot

import (
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"golang.org/x/image/vector"
)

// The Controllers page is laid out on a 1280×720 sheet and scaled to the
// safe area.
const (
	controllersSheetW = 1280
	controllersSheetH = 720
)

// controllersSheet maps sheet coordinates to the screen and carries the
// Settings look the page is drawn in.
type controllersSheet struct {
	ox, oy int
	scale  float64
	look   retroLook
}

func newControllersSheet(snap Snapshot) controllersSheet {
	grid := snap.Screen
	w, h := grid.contentWidth(), grid.contentHeight()
	scale := math.Min(float64(w)/controllersSheetW, float64(h)/controllersSheetH)
	return controllersSheet{
		ox:    grid.contentLeft() + (w-int(controllersSheetW*scale))/2,
		oy:    grid.contentTop() + (h-int(controllersSheetH*scale))/2,
		scale: scale,
		look:  retroLookFor(snap),
	}
}

func (s controllersSheet) x(v float64) int { return s.ox + int(math.Round(v*s.scale)) }
func (s controllersSheet) y(v float64) int { return s.oy + int(math.Round(v*s.scale)) }

// n scales a length, keeping anything drawn at least a pixel.
func (s controllersSheet) n(v float64) int { return max(1, int(math.Round(v*s.scale))) }

func (s controllersSheet) rect(x, y, w, h float64) image.Rectangle {
	return image.Rect(s.x(x), s.y(y), s.x(x+w), s.y(y+h))
}

// controllerRowAt is each row's top-left corner on the sheet, in padSources
// order. Rows are 340 wide and 44 high.
var controllerRowAt = [8][2]float64{
	{40, 174}, {40, 414},
	{900, 174}, {900, 222}, {900, 270}, {900, 318}, {900, 366}, {900, 414},
}

// controllerAnchor is where each row's button sits on the pad picture.
var controllerAnchor = [8][2]float64{
	{520, 201}, {608, 276},
	{760, 201}, {774, 250}, {804, 280}, {774, 310}, {744, 280}, {672, 276},
}

var shapeMasks struct {
	sync.Mutex
	m map[string]*gfx.Mask
}

// shapeMask rasterizes a filled outline once per key. A mask must not
// change after it is drawn, so each size keeps its own.
func shapeMask(key string, w, h int, outline func(r *vector.Rasterizer)) *gfx.Mask {
	shapeMasks.Lock()
	defer shapeMasks.Unlock()
	if m, ok := shapeMasks.m[key]; ok {
		return m
	}
	r := vector.NewRasterizer(w, h)
	outline(r)
	dst := image.NewAlpha(image.Rect(0, 0, w, h))
	r.Draw(dst, dst.Bounds(), image.Opaque, image.Point{})
	m := &gfx.Mask{W: w, H: h, Pix: dst.Pix}
	if shapeMasks.m == nil {
		shapeMasks.m = map[string]*gfx.Mask{}
	}
	shapeMasks.m[key] = m
	return m
}

// addRoundRect outlines a rectangle with corner radius rad. reverse winds
// it the other way, which cuts it out of a shape already outlined.
func addRoundRect(r *vector.Rasterizer, x, y, w, h, rad float32, reverse bool) {
	rad = min(rad, w/2, h/2)
	// Corner points in order, each with the control point of its arc.
	type pt struct{ x, y float32 }
	pts := []pt{
		{x + rad, y}, {x + w - rad, y}, {x + w, y}, {x + w, y + rad},
		{x + w, y + h - rad}, {x + w, y + h}, {x + w - rad, y + h},
		{x + rad, y + h}, {x, y + h}, {x, y + h - rad},
		{x, y + rad}, {x, y}, {x + rad, y},
	}
	if reverse {
		for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
			pts[i], pts[j] = pts[j], pts[i]
		}
	}
	r.MoveTo(pts[0].x, pts[0].y)
	// After the start point the outline alternates a straight edge with a
	// corner arc; reversed, it starts with an arc.
	i := 1
	if reverse {
		r.QuadTo(pts[1].x, pts[1].y, pts[2].x, pts[2].y)
		i = 3
	}
	for i < len(pts) {
		r.LineTo(pts[i].x, pts[i].y)
		if i+2 < len(pts) {
			r.QuadTo(pts[i+1].x, pts[i+1].y, pts[i+2].x, pts[i+2].y)
		}
		i += 3
	}
	r.ClosePath()
}

func drawShape(dev gfx.Device, m *gfx.Mask, x, y int, c gfx.Color) {
	dev.DrawMask(m, m.Bounds(), x, y, c)
}

// drawRoundRect fills a rounded rectangle given in screen pixels.
func drawRoundRect(dev gfx.Device, r image.Rectangle, rad int, c gfx.Color) {
	w, h := r.Dx(), r.Dy()
	if w < 1 || h < 1 {
		return
	}
	m := shapeMask(fmt.Sprintf("rr:%d:%d:%d", w, h, rad), w, h, func(v *vector.Rasterizer) {
		addRoundRect(v, 0, 0, float32(w), float32(h), float32(rad), false)
	})
	drawShape(dev, m, r.Min.X, r.Min.Y, c)
}

// sheetFont is a text style on the sheet: the theme's pixel face for titles
// and its body face for the rest, at a cell height in sheet units. The retro
// faces are bitmaps with 8 and 16 pixel cells, so these are their multiples.
type sheetFont struct {
	title bool
	size  float64
}

var (
	sheetTitle = sheetFont{title: true, size: 16}
	sheetBig   = sheetFont{title: true, size: 40}
	sheetBody  = sheetFont{size: 32}
	sheetSmall = sheetFont{size: 24}
)

func (s controllersSheet) face(f sheetFont) (int, gfx.Weight) {
	face := s.look.pal.bodyFace
	if f.title {
		face = s.look.pal.titleFace
	}
	size := f.size
	if !s.look.pal.isRetro && !f.title {
		// The other themes' outline faces are wider for their size.
		size *= 0.62
	}
	return s.n(size), face
}

// sheetText draws one line with the middle of its capitals on y, so every
// line at the same y shares a baseline. A button glyph on its own is
// centred as a picture.
func sheetText(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y, maxW float64, f sheetFont, c gfx.Color, text string) {
	size, face := s.face(f)
	text = gfx.FitTextWeight(strings.TrimSpace(text), size, s.n(maxW), face)
	if text == "" {
		return
	}
	line, ok := roomText(labels, used, rooms.Op{Kind: rooms.OpText, Text: text, Size: size, Face: face})
	if !ok {
		return
	}
	top := s.y(y) - line.h/2
	if utf8.RuneCountInString(text) > 1 || gfx.PromptWords(text) == text {
		top = s.y(y) - gfx.UITextTop("H", size, face)/2 + gfx.UITextTop(text, size, face)
	}
	drawMask(dev, line, s.x(x), top, c)
}

func sheetTextWidth(s controllersSheet, f sheetFont, text string) float64 {
	size, face := s.face(f)
	// The part-pixel keeps text fitted to its own width from being cut.
	return float64(gfx.MeasureTextWeight(text, size, face)+1) / s.scale
}

// sheetTextRight ends a line at x.
func sheetTextRight(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y float64, f sheetFont, c gfx.Color, text string) {
	w := sheetTextWidth(s, f, text)
	sheetText(dev, labels, used, s, x-w, y, w+2, f, c, text)
}

// sheetTextCentre centres a line on x.
func sheetTextCentre(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y, maxW float64, f sheetFont, c gfx.Color, text string) {
	w := min(maxW, sheetTextWidth(s, f, text))
	sheetText(dev, labels, used, s, x-w/2, y, w+2, f, c, text)
}

// sheetPara wraps text to w and at most lines lines, the first centred on y.
func sheetPara(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y, w float64, lines int, f sheetFont, c gfx.Color, text string) {
	size, face := s.face(f)
	for i, line := range gfx.WrapTextWeight(text, size, s.n(w), lines, face) {
		sheetText(dev, labels, used, s, x, y+float64(i)*(f.size-4), w+4, f, c, line)
	}
}

func (s controllersSheet) box(x, y, w, h float64) rectI {
	r := s.rect(x, y, w, h)
	return rectI{r.Min.X, r.Min.Y, r.Dx(), r.Dy()}
}

// sheetPanel is a raised silver panel; sheetWell is sunk into one.
func sheetPanel(dev gfx.Device, s controllersSheet, x, y, w, h float64) {
	pal := s.look.pal
	drawRetroBevel(dev, s.box(x, y, w, h), pal.panel, pal.bevelLight, pal.bevelDark, s.n(2), false)
}

// sheetChoice is one row, cell or button: sunk, or the selection bar with
// the focus frame when it is chosen. It returns the ink that reads on it.
func sheetChoice(dev gfx.Device, s controllersSheet, x, y, w, h float64, focused bool) gfx.Color {
	pal, r := s.look.pal, s.box(x, y, w, h)
	if focused {
		drawRetroGradient(dev, r, pal.hiTop, pal.hiBot, 8)
		loungeOutline(dev, r.X, r.Y, r.W, r.H, s.n(2), pal.textLight)
		return s.look.primaryInk
	}
	drawRetroBevel(dev, r, pal.well, pal.bevelLight, pal.bevelDark, s.n(2), false)
	return s.look.wellInk
}

// sheetChip is a short value on a dark plate ending at x+w. gold marks one
// that was changed.
func sheetChip(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, right, y float64, text string, gold bool) float64 {
	w := sheetTextWidth(s, sheetBody, text) + 16
	ink := s.look.pal.textLight
	if gold {
		ink = s.look.kicker
	}
	fillRectI(dev, s.rect(right-w, y-14, w, 28), s.look.pal.barBG)
	sheetText(dev, labels, used, s, right-w+8, y, w, sheetBody, s.barInk(ink), text)
	return w
}

// barInk keeps ink readable on the header, footer and chip colour.
func (s controllersSheet) barInk(want gfx.Color) gfx.Color {
	pal := s.look.pal
	return readableInk(want, []gfx.Color{pal.barBG}, 4.5, pal.textLight, pal.textDark, pal.bevelLight)
}

// pageInk keeps ink readable on the page background.
func (s controllersSheet) pageInk(want gfx.Color) gfx.Color {
	pal := s.look.pal
	return readableInk(want, []gfx.Color{pal.bgTop, pal.bgBot}, 4.5, pal.textLight, pal.textDark)
}

func drawControllers(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	page := snap.Controllers
	if !page.Open {
		return
	}
	s := newControllersSheet(snap)
	pal := s.look.pal
	drawRetroGradient(dev, rectI{0, 0, snap.Screen.Width, snap.Screen.Height}, pal.bgTop, pal.bgBot, 16)
	drawControllersHeader(dev, snap, labels, used, s)
	sep := "  ·  "
	back := backWord(snap.Affinity)
	parts := []string{moveWord(snap.Affinity)}
	if page.Learn.Open {
		drawControllerLearn(dev, snap, labels, used, s)
		if page.Learn.Review {
			parts = append(parts, selectWord(snap.Affinity)+" choose", back+" cancel")
		} else {
			parts = []string{"Esc or another pad's B cancels"}
			if page.Learn.Optional {
				parts = append(parts, "Keyboard X or another pad's X skips")
			}
		}
	} else if page.Picker.Open {
		drawControllerPicker(dev, snap, labels, used, s)
		parts = append(parts, selectWord(snap.Affinity)+" choose", westWord(snap.Affinity)+" button default", back+" cancel")
	} else if page.PortPicker.Open {
		drawControllerPortPicker(dev, snap, labels, used, s)
		parts = append(parts, selectWord(snap.Affinity)+" choose", back+" cancel")
	} else {
		drawControllerLayout(dev, snap, labels, used, s)
		parts = append(parts, selectWord(snap.Affinity)+" change", westWord(snap.Affinity)+" button default")
		if len(page.Tabs) > 1 {
			other := "Tab"
			if snap.Affinity == InputGamepad {
				other = "LB/RB"
			}
			parts = append(parts, other+" other pad")
		}
		parts = append(parts, back+" back")
	}
	bar := s.box(0, 676, controllersSheetW, 44)
	bar.X, bar.W = 0, snap.Screen.Width
	fillRectI(dev, image.Rect(bar.X, bar.Y, bar.X+bar.W, snap.Screen.Height), pal.barBG)
	fillRectI(dev, image.Rect(bar.X, bar.Y-s.n(2), bar.X+bar.W, bar.Y), pal.rule)
	sheetText(dev, labels, used, s, 16, 700, 1248, sheetBody, s.barInk(pal.textLight), snap.padHint(strings.Join(parts, sep)))
	if page.Status != "" {
		sheetText(dev, labels, used, s, 40, 648, 1200, sheetBody, s.pageInk(pal.hiTop), page.Status)
	}
}

// moveWord is the footer's name for the directions.
func moveWord(kind InputKind) string {
	if kind == InputKeyboard {
		return "Arrows move"
	}
	return "D-pad move"
}

// drawControllersHeader draws the bar the other screens have, holding this
// page's own tabs: one for each pad.
func drawControllersHeader(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	page, pal := snap.Controllers, s.look.pal
	bottom := s.y(48)
	fillRectI(dev, image.Rect(0, 0, snap.Screen.Width, bottom), pal.barBG)
	fillRectI(dev, image.Rect(0, bottom, snap.Screen.Width, bottom+s.n(2)), pal.rule)
	sheetText(dev, labels, used, s, 16, 24, 80, sheetTitle, s.barInk(pal.hiTop), "FES")
	sheetText(dev, labels, used, s, 96, 24, 460, sheetBody, s.barInk(pal.textLight), "Settings › Controllers")
	// Pad tabs, laid from the right edge.
	right := 1264.0
	shoulders := len(page.Tabs) > 1 && snap.Affinity == InputGamepad
	if shoulders {
		g := snap.padHint("RB")
		sheetTextRight(dev, labels, used, s, right, 24, sheetBody, s.barInk(pal.textLight), g)
		right -= sheetTextWidth(s, sheetBody, g) + 10
	}
	// The tabs share what the page's name leaves.
	nameW := min(250, 830/float64(max(1, len(page.Tabs)))-60)
	for i := len(page.Tabs) - 1; i >= 0; i-- {
		tab := page.Tabs[i]
		size, face := s.face(sheetBody)
		name := gfx.FitTextWeight(tab.Name, size, s.n(nameW), face)
		labelW := sheetTextWidth(s, sheetBody, tab.Label)
		w := 12 + labelW + 10 + sheetTextWidth(s, sheetBody, name) + 12
		x := right - w
		ink := s.barInk(pal.bevelLight)
		if i == page.Tab {
			drawRetroGradient(dev, s.box(x, 7, w, 34), pal.hiTop, pal.hiBot, 6)
			ink = s.look.primaryInk
		}
		if tab.Pressed {
			r := s.box(x, 7, w, 34)
			loungeOutline(dev, r.X, r.Y, r.W, r.H, s.n(3), pal.textCyan)
		}
		sheetText(dev, labels, used, s, x+12, 24, labelW+4, sheetBody, ink, tab.Label)
		sheetText(dev, labels, used, s, x+12+labelW+10, 24, 260, sheetBody, ink, name)
		right = x - 10
	}
	if shoulders {
		sheetTextRight(dev, labels, used, s, right, 24, sheetBody, s.barInk(pal.textLight), snap.padHint("LB"))
	}
}

func drawControllerLayout(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	page, pal := snap.Controllers, s.look.pal
	sheetText(dev, labels, used, s, 40, 84, 500, sheetTitle, s.pageInk(pal.hiTop), "BUTTON LAYOUT")
	if page.Tested {
		sheetChip(dev, labels, used, s, 40+sheetTextWidth(s, sheetTitle, "BUTTON LAYOUT")+16+sheetTextWidth(s, sheetBody, "Tested")+16, 83, "Tested", true)
	}
	sheetText(dev, labels, used, s, 40, 118, 1200, sheetBody, s.pageInk(pal.textCyan), "What each button sends to FES and to the computer you are playing.")

	plate := drawControllerDiagram(dev, snap, labels, used, s)
	for i, row := range page.Rows {
		at := controllerRowAt[i]
		drawControllerRow(dev, labels, used, s, at[0], at[1], row, i == page.Focus)
	}
	// What a profile does not rebind.
	for _, fixed := range []struct {
		y          float64
		name, note string
	}{
		{254, "Left stick", "same as D-pad"},
		{334, string(gfx.PromptRune(page.Family, gfx.PromptDPad)) + " D-pad", "sends directions"},
	} {
		ink := s.pageInk(pal.textLight)
		sheetText(dev, labels, used, s, 50, fixed.y+22, 150, sheetBody, ink, fixed.name)
		sheetTextRight(dev, labels, used, s, 380, fixed.y+22, sheetSmall, s.pageInk(pal.textCyan), fixed.note)
	}

	size, face := s.face(sheetSmall)
	on := readableInk(pal.textCyan, []gfx.Color{plate}, 4.5, pal.textLight, pal.textDark)
	for i, line := range gfx.WrapTextWeight(page.Identity, size, s.n(464), 2, face) {
		sheetTextCentre(dev, labels, used, s, 640, 482+float64(i)*20, 472, sheetSmall, on, line)
	}
	sheetTextCentre(dev, labels, used, s, 640, 524, 476, sheetSmall, on, "Press a button and it lights up here.")

	fillRectI(dev, s.rect(904, 484, 4, 22), pal.hiBot)
	sheetText(dev, labels, used, s, 918, 495, 330, sheetSmall, s.pageInk(pal.textCyan), "Changed on this pad")

	swap := "Off"
	if page.SwapAB {
		swap = "On"
	}
	settingsVal := "Guide"
	if page.SettingsCombo {
		settingsVal = "Select+Start"
	}
	if page.CanAssignPort {
		drawControllerButton(dev, labels, used, s, 40, 556, 252, "Swap A / B", swap, page.Focus == controllersFocusSwap)
		resetX := 304.0
		if page.CanLearn {
			drawControllerButton(dev, labels, used, s, 304, 556, 232, "Map step by step", "", page.Focus == controllersFocusLearn)
			resetX = 548
		}
		drawControllerButton(dev, labels, used, s, resetX, 556, 208, "Reset this pad", "", page.Focus == controllersFocusReset)
		drawControllerButton(dev, labels, used, s, resetX+220, 556, 272, "Settings", settingsVal, page.Focus == controllersFocusSettingsChord)
		portVal := "Menu"
		if page.Player > 0 {
			portVal = fmt.Sprintf("P%d", page.Player)
		}
		drawControllerButton(dev, labels, used, s, resetX+504, 556, 188, "Player", portVal, page.Focus == controllersFocusPlayerPort)
	} else {
		drawControllerButton(dev, labels, used, s, 40, 556, 232, "Swap A / B", swap, page.Focus == controllersFocusSwap)
		resetX := 286.0
		if page.CanLearn {
			drawControllerButton(dev, labels, used, s, 286, 556, 250, "Map step by step", "", page.Focus == controllersFocusLearn)
			resetX = 550
		}
		drawControllerButton(dev, labels, used, s, resetX, 556, 210, "Reset this pad", "", page.Focus == controllersFocusReset)
		drawControllerButton(dev, labels, used, s, resetX+224, 556, 300, "Settings", settingsVal, page.Focus == controllersFocusSettingsChord)
	}
}

func drawControllerRow(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y float64, row ControllerRow, focused bool) {
	pal := s.look.pal
	ink := sheetChoice(dev, s, x, y, 340, 44, focused)
	if row.Changed {
		fillRectI(dev, s.rect(x+2, y+2, 6, 40), pal.hiBot)
	}
	if row.Pressed {
		r := s.box(x, y, 340, 44)
		loungeOutline(dev, r.X, r.Y, r.W, r.H, s.n(4), pal.textCyan)
	}
	chipW := sheetChip(dev, labels, used, s, x+330, y+22, row.Target, row.Changed)
	glyphW := sheetTextWidth(s, sheetBody, row.Glyph)
	sheetText(dev, labels, used, s, x+14, y+22, glyphW+4, sheetBody, ink, row.Glyph)
	labelX := x + 14 + glyphW + 10
	sheetText(dev, labels, used, s, labelX, y+22, x+330-chipW-8-labelX, sheetBody, ink, row.Label)
}

func drawControllerButton(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, x, y, w float64, label, value string, focused bool) {
	pal := s.look.pal
	r := s.box(x, y, w, 48)
	ink := s.look.ink
	if focused {
		ink = sheetChoice(dev, s, x, y, w, 48, true)
	} else {
		drawRetroBevel(dev, r, pal.panel, pal.bevelLight, pal.bevelDark, s.n(2), false)
	}
	valW := 0.0
	if value != "" {
		valW = sheetChip(dev, labels, used, s, x+w-8, y+24, value, false) + 8
	}
	sheetText(dev, labels, used, s, x+12, y+24, w-20-valW, sheetBody, ink, label)
}

// drawControllerPicture draws the pad with each button as its family's
// glyph. A PlayStation pad has its sticks side by side below the D-pad.
func drawControllerPicture(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	page, pal := snap.Controllers, s.look.pal
	tint := func(i int, base gfx.Color) gfx.Color {
		switch {
		case page.Rows[i].Pressed:
			return pal.textCyan
		case i == page.Focus:
			return pal.hiTop
		}
		return base
	}
	body, dark := pal.panel, pal.bevelDark
	drawRoundRect(dev, s.rect(470, 186, 100, 30), s.n(9), tint(0, dark))
	drawRoundRect(dev, s.rect(710, 186, 100, 30), s.n(9), tint(2, dark))
	// A lighter copy just above the body is its lit upper edge.
	if snap.PadGuide.Pad.Open {
		drawGuideBody(dev, s)
	} else {
		for _, part := range [][5]float64{{414, 336, 128, 128, 64}, {738, 336, 128, 128, 64}, {430, 204, 420, 200, 44}} {
			drawRoundRect(dev, s.rect(part[0], part[1]-3, part[2], part[3]), s.n(part[4]), pal.bevelLight)
		}
		for _, part := range [][5]float64{{414, 336, 128, 128, 64}, {738, 336, 128, 128, 64}, {430, 204, 420, 200, 44}} {
			drawRoundRect(dev, s.rect(part[0], part[1], part[2], part[3]), s.n(part[4]), body)
		}

	}
	stick, dpad := [2]float64{482, 248}, [2]float64{538, 324}
	if page.Family == gfx.PromptPlayStation {
		stick, dpad = [2]float64{562, 328}, [2]float64{466, 246}
	}
	for _, at := range [][2]float64{stick, {690, 328}} {
		drawRoundRect(dev, s.rect(at[0], at[1], 48, 48), s.n(24), dark)
		drawRoundRect(dev, s.rect(at[0]+8, at[1]+8, 32, 32), s.n(16), pal.well)
	}
	fillRectI(dev, s.rect(dpad[0], dpad[1]+18, 56, 20), pal.barBG)
	fillRectI(dev, s.rect(dpad[0]+18, dpad[1], 20, 56), pal.barBG)

	if snap.PadGuide.Pad.Open {
		for i, pressed := range snap.PadGuide.DPad {
			if pressed {
				at := [4][2]float64{{18, 0}, {36, 18}, {18, 36}, {0, 18}}[i]
				fillRectI(dev, s.rect(dpad[0]+at[0], dpad[1]+at[1], 20, 20), gfx.RGB(112, 234, 217))
			}
		}
	}

	drawRoundRect(dev, s.rect(594, 270, 28, 12), s.n(6), tint(1, dark))
	drawRoundRect(dev, s.rect(658, 270, 28, 12), s.n(6), tint(7, dark))
	drawRoundRect(dev, s.rect(627, 223, 26, 26), s.n(13), dark)

	// Face buttons are the pad's own glyphs on dark caps.
	for _, i := range []int{3, 4, 5, 6} {
		anchor := controllerAnchor[i]
		drawRoundRect(dev, s.rect(anchor[0]-21, anchor[1]-21, 42, 42), s.n(21), pal.barBG)
		sheetTextCentre(dev, labels, used, s, anchor[0], anchor[1], 40, sheetBody, s.barInk(tint(i, pal.textLight)), page.Rows[i].Glyph)
	}
}

// sheetSide draws a sub-page's left column: its title, what is set now and
// what the choice does.
func sheetSide(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet, title, now, about string) {
	pal := s.look.pal
	sheetText(dev, labels, used, s, 40, 84, 460, sheetTitle, s.pageInk(pal.hiTop), title)
	sheetPara(dev, labels, used, s, 40, 130, 440, 3, sheetBody, s.pageInk(pal.textLight), now)
	sheetPara(dev, labels, used, s, 40, 236, 440, 12, sheetBody, s.pageInk(pal.textCyan), about)
}

func drawControllerPicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	page := snap.Controllers
	row := page.Rows[page.Focus]
	sheetSide(dev, labels, used, s, strings.ToUpper(row.Label)+" SENDS",
		row.Glyph+" sends "+row.Target+" now. Pick what it should send instead.",
		"In FES menus A confirms and B goes back, so moving them changes which button you confirm with. "+
			"FES keeps a button on each: taking one from its only button hands it to the button you took from.")

	sheetPanel(dev, s, 510, 72, 730, 568)
	titles := [3]string{"Pad buttons", "Directions", "Keypad, for ColecoVision and other keypad machines"}
	tops := [3]float64{96, 260, 364}
	for g, title := range titles {
		sheetText(dev, labels, used, s, 536, tops[g], 680, sheetBody, s.look.ink, title)
	}
	for i, target := range page.Picker.Targets {
		group, r, c := controllerPickerCell(i)
		cols := float64(controllerPickerColumns[group])
		w := (678 - 8*(cols-1)) / cols
		x, y := 536+float64(c)*(w+8), tops[group]+22+float64(r)*60
		ink := sheetChoice(dev, s, x, y, w, 52, i == page.Picker.Index)
		note := target.Note
		if target.Now {
			fillRectI(dev, s.rect(x+2, y+2, 6, 48), s.look.pal.hiBot)
			if note == "" {
				note = "Now"
			}
		}
		labelY := y + 26
		if note != "" {
			labelY = y + 16
			sheetTextCentre(dev, labels, used, s, x+w/2, y+38, w-4, sheetSmall, ink, note)
		}
		sheetTextCentre(dev, labels, used, s, x+w/2, labelY, w-8, sheetBody, ink, target.Label)
	}
}

func drawControllerPortPicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	page := snap.Controllers
	now := "Now: Menus only."
	if page.Player > 0 {
		now = fmt.Sprintf("Now: Player %d.", page.Player)
	}
	sheetSide(dev, labels, used, s, "PLAYER PORT", now,
		fmt.Sprintf("Choose Player 1 to Player %d for this controller. ", len(page.PortPicker.Options))+
			"Choosing a port another pad already holds swaps the two pads and updates their player LEDs.")

	sheetPanel(dev, s, 510, 72, 730, 568)
	sheetText(dev, labels, used, s, 536, 104, 680, sheetBody, s.look.ink, "Controller ports")
	for i, opt := range page.PortPicker.Options {
		y := 132 + float64(i)*122
		ink := sheetChoice(dev, s, 536, y, 678, 106, i == page.PortPicker.Index)
		if opt.Now {
			fillRectI(dev, s.rect(538, y+2, 6, 102), s.look.pal.hiBot)
		}
		sheetText(dev, labels, used, s, 560, y+34, 220, sheetBody, ink, fmt.Sprintf("Player %d", opt.Player))
		holder := "Empty"
		switch {
		case opt.Now:
			holder = "This controller"
		case opt.Occupied:
			holder = opt.Holder
		}
		sheetText(dev, labels, used, s, 560, y+70, 480, sheetBody, ink, holder)
		badge := "Move here"
		if opt.Now {
			badge = "Now"
		} else if opt.Occupied {
			badge = "Swap"
		}
		sheetChip(dev, labels, used, s, 1190, y+53, badge, opt.Now)
	}
}

// drawControllerLearn draws step-by-step mapping: the control asked for on
// the left, and every step with what was pressed for it on the right.
func drawControllerLearn(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) {
	learn, pal := snap.Controllers.Learn, s.look.pal
	light, soft := s.pageInk(pal.textLight), s.pageInk(pal.textCyan)
	sheetText(dev, labels, used, s, 40, 84, 560, sheetTitle, s.pageInk(pal.hiTop), "MAP STEP BY STEP")
	if learn.Review {
		sheetText(dev, labels, used, s, 40, 124, 560, sheetBody, soft, "Check what you pressed")
		sheetPara(dev, labels, used, s, 40, 192, 560, 7, sheetBody, light,
			"Save to read this pad through the buttons you pressed. Swap A / B and changing a button still work on top of it, and Reset this pad takes it off again.")
		choices := [learnChoices]struct {
			label string
			x, w  float64
		}{{"Save", 40, 160}, {"Start again", 214, 200}, {"Cancel", 428, 160}}
		for i, c := range choices {
			drawControllerButton(dev, labels, used, s, c.x, 556, c.w, c.label, "", learn.Choice == i)
		}
	} else {
		sheetText(dev, labels, used, s, 40, 124, 560, sheetBody, soft, fmt.Sprintf("Step %d of %d", learn.Step+1, len(learn.Rows)))
		ask, label := "Press the control for", learn.Label
		if learn.Stick {
			ask, label = "Push the left stick all the way", strings.ToUpper(learn.Label[6:7])+learn.Label[7:]
		}
		sheetText(dev, labels, used, s, 40, 192, 580, sheetBody, light, ask)
		sheetText(dev, labels, used, s, 40, 250, 580, sheetBig, s.pageInk(pal.hiTop), label)
		if learn.Note != "" {
			sheetText(dev, labels, used, s, 40, 306, 560, sheetBody, soft, learn.Note+" in FES menus")
		}
		help := fmt.Sprintf("Press it on the pad you are mapping. A stick works for the directions. To stop without changing anything, press nothing for %d seconds.", int(learnIdle/time.Second))
		if learn.Optional {
			help = "No such button? Press " + learn.Skip + ", the control you gave B, to skip it."
		}
		if learn.Stick {
			help = "Then let it go. This lets games read the stick as a stick. No stick, or it already moves the directions? Press " + learn.Skip + " to skip."
		}
		sheetPara(dev, labels, used, s, 40, 364, 590, 4, sheetBody, light, help)
	}
	// A refusal can run to two lines.
	sheetPara(dev, labels, used, s, 40, 490, 590, 3, sheetBody, s.pageInk(pal.hiTop), learn.Message)
	if learn.Seconds > 0 && learn.Seconds <= 10 {
		sheetPara(dev, labels, used, s, 40, 580, 590, 2, sheetBody, soft,
			fmt.Sprintf("Stops in %d s unless something is pressed. Nothing changes then.", learn.Seconds))
	}

	sheetPanel(dev, s, 660, 72, 580, 568)
	// The rows share the panel's height: 42 apart while they fit.
	pitch := min(42, 544/float64(max(1, len(learn.Rows))))
	for i, row := range learn.Rows {
		y := 84 + float64(i)*pitch
		ink := s.look.ink
		if !learn.Review && i == learn.Step {
			ink = sheetChoice(dev, s, 672, y, 556, pitch-4, true)
		}
		mid := y + (pitch-4)/2
		sheetText(dev, labels, used, s, 688, mid, 220, sheetBody, ink, row.Label)
		if row.Note != "" {
			sheetText(dev, labels, used, s, 688+sheetTextWidth(s, sheetBody, row.Label)+10, mid, 200, sheetSmall, ink, row.Note)
		}
		if row.Source != "" {
			if row.Source == "Skipped" && ink == s.look.ink {
				ink = s.look.dim
			}
			sheetTextRight(dev, labels, used, s, 1212, mid, sheetBody, ink, row.Source)
		}
	}
}

func drawControllerDiagram(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, s controllersSheet) gfx.Color {
	page, pal := snap.Controllers, s.look.pal
	// The picture and its callout lines sit in one sunken panel. A line runs
	// from each row into the picture and ends under it.
	// Paper's bars are its panel colour, which would hide the pad.
	plate, wire := pal.barBG, pal.well
	if plate == pal.panel {
		plate, wire = pal.well, pal.bevelDark
	}
	if snap.PadGuide.Pad.Open {
		wire = gfx.RGB(86, 125, 155)
		pal.hiTop = gfx.RGB(112, 234, 217)
	} else {
		r := s.box(396, 156, 488, 384)
		drawRetroBevel(dev, r, plate, pal.bevelLight, pal.bevelDark, s.n(2), true)
	}
	callout := func(i int, c gfx.Color, line float64) {
		at, anchor := controllerRowAt[i], controllerAnchor[i]
		cy := at[1] + 22
		from, to := at[0]+340, anchor[0]
		if at[0] > 640 {
			from, to = anchor[0], at[0]
		}
		fillRectI(dev, s.rect(from, cy-line/2, to-from, line), c)
		top, bottom := math.Min(cy, anchor[1]), math.Max(cy, anchor[1])
		fillRectI(dev, s.rect(anchor[0]-line/2, top, line, bottom-top+line/2), c)
	}
	for i := range page.Rows {
		if i != page.Focus && !page.Rows[i].Pressed {
			callout(i, wire, 2)
		}
	}
	for i, row := range page.Rows {
		if i == page.Focus || row.Pressed {
			callout(i, pal.hiTop, 4)
		}
	}
	drawControllerPicture(dev, snap, labels, used, s)

	return plate
}
