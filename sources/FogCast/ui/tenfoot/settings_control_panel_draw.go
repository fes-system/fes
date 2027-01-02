package tenfoot

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// settingsControlPalette holds the resolved colours and faces for rendering the
// vintage Control Panel. Default / Retro themes render in the exact live
// late-90s Retro() palette; explicit Paper / Arcade / Night themes honour their
// own tokens.
type settingsControlPalette struct {
	bgTop      gfx.Color
	bgBot      gfx.Color
	barBG      gfx.Color
	rule       gfx.Color
	panel      gfx.Color
	panelDim   gfx.Color
	well       gfx.Color
	bevelLight gfx.Color
	bevelDark  gfx.Color
	hiTop      gfx.Color
	hiBot      gfx.Color
	textLight  gfx.Color
	textDark   gfx.Color
	textCyan   gfx.Color
	alertBG    gfx.Color
	titleFace  gfx.Weight
	bodyFace   gfx.Weight
	isRetro    bool
}

func settingsPaletteFor(snap Snapshot) settingsControlPalette {
	th := drawTheme(snap)
	// When no explicit alternate theme is active (default/empty/retro), match
	// the live late-90s Retro() front-end look.
	if th.Name == "" || th.Name == theme.NameDefault || th.Name == theme.NameRetro {
		r := theme.Retro()
		return settingsControlPalette{
			bgTop:      r.Background,
			bgBot:      r.BackgroundEnd,
			barBG:      r.HeaderBar,
			rule:       r.Secondary,
			panel:      r.Raised,
			panelDim:   gfx.RGB(108, 108, 125),
			well:       gfx.RGB(124, 124, 142),
			bevelLight: r.BevelLight,
			bevelDark:  r.BevelDark,
			hiTop:      r.Highlight,
			hiBot:      r.HighlightEnd,
			textLight:  r.Text,
			textDark:   r.OnAccent,
			textCyan:   r.Secondary,
			alertBG:    gfx.RGB(184, 32, 32),
			titleFace:  gfx.WeightPixel,
			bodyFace:   gfx.WeightTerminal,
			isRetro:    true,
		}
	}
	bgBot := th.BackgroundEnd
	if bgBot.A == 0 {
		bgBot = th.Background
	}
	hiBot := th.HighlightEnd
	if hiBot.A == 0 {
		hiBot = th.Highlight
	}
	bLight := th.BevelLight
	if bLight.A == 0 {
		bLight = th.Surface
	}
	bDark := th.BevelDark
	if bDark.A == 0 {
		bDark = th.Divider
	}
	well := th.Surface
	if th.Name == theme.NamePaper {
		well = th.Surface
	}
	return settingsControlPalette{
		bgTop:      th.Background,
		bgBot:      bgBot,
		barBG:      th.HeaderBar,
		rule:       th.Divider,
		panel:      th.Raised,
		panelDim:   th.Divider,
		well:       well,
		bevelLight: bLight,
		bevelDark:  bDark,
		hiTop:      th.Highlight,
		hiBot:      hiBot,
		textLight:  th.Text,
		textDark:   th.OnAccent,
		textCyan:   th.Secondary,
		alertBG:    gfx.RGB(184, 32, 32),
		titleFace:  gfx.WeightBold,
		bodyFace:   gfx.WeightRegular,
		isRetro:    false,
	}
}

type settingsTileRect struct {
	Index int
	Rect  rectI
}

// settingsControlLayout describes the full-screen Control Panel geometry inside
// the safe area for both rendering and pointer hit-testing.
type settingsControlLayout struct {
	Frame       rectI
	Scale       int
	Header      rectI
	TopBar      []topBarItem // only on the Control Panel itself
	ScopeBar    rectI
	ScopePill   rectI
	OverridesBt rectI
	Body        rectI
	Inspector   rectI
	Footer      rectI
	// Grid root tiles (when Section == "")
	Group0LabelY int
	Group1LabelY int
	Tiles        []settingsTileRect
	// Section sheet two-column layout (when Section != "")
	TitleStrip rectI
	LeftPane   rectI
	RightPane  rectI
	RowsPanel  listPanel
}

func settingsControlPanelLayout(snap Snapshot) (settingsControlLayout, bool) {
	if !snap.Settings.Open || len(snap.Settings.Rows) == 0 {
		return settingsControlLayout{}, false
	}
	g := snap.Screen
	fx, fy := g.contentLeft(), g.contentTop()
	fw, fh := g.contentWidth(), g.contentHeight()
	if fw < 240 || fh < 160 {
		return settingsControlLayout{}, false
	}
	scale := 2
	if fw < 880 || fh < 480 {
		scale = 1
	}
	compact := fw < 1040 || fh < 600
	pad := 8 * scale
	headerH := 20 * scale
	if compact && scale == 2 {
		headerH = 18 * scale
	}
	scopeH := 18 * scale
	if compact && scale == 2 {
		scopeH = 16 * scale
	}
	footerH := 18 * scale
	if compact && scale == 2 {
		footerH = 17 * scale
	}
	inspectorH := 30 * scale
	if compact && scale == 2 {
		inspectorH = 26 * scale
	}
	// Core options have their own scope selector, including disk profiles.
	if snap.Settings.Section == settingsSectionOverrides || snap.Settings.Section == settingsSectionCoreOptions {
		scopeH = 0
	}

	ovW := 98 * scale
	lay := settingsControlLayout{
		Frame:       rectI{fx, fy, fw, fh},
		Scale:       scale,
		Header:      rectI{fx, fy, fw, headerH},
		ScopeBar:    rectI{fx, fy + headerH + scale, fw, scopeH},
		Footer:      rectI{fx, fy + fh - footerH, fw, footerH},
		Inspector:   rectI{fx + pad, fy + fh - footerH - scale - inspectorH - 4*scale, fw - 2*pad, inspectorH},
		OverridesBt: rectI{fx + fw - pad - ovW, fy + headerH + scale + 2*scale, ovW, max(1, scopeH-4*scale)},
		ScopePill:   rectI{fx + pad, fy + headerH + scale + 2*scale, max(80*scale, fw-2*pad-ovW-8*scale), max(1, scopeH-4*scale)},
	}

	bodyTop := fy + headerH + scale
	if scopeH > 0 {
		bodyTop += scopeH + scale
	}
	bodyBot := lay.Inspector.Y - 4*scale
	if bodyBot < bodyTop+40 {
		bodyBot = bodyTop + 40
	}
	lay.Body = rectI{fx + pad, bodyTop + 3*scale, fw - 2*pad, max(40, bodyBot-bodyTop-3*scale)}

	if snap.Settings.Section == settingsSectionList {
		lay.TopBar = settingsTopBar(snap.Settings.Places, lay.Header, scale, settingsPaletteFor(snap))
		// Split rows into Group 0 (Hardware & Picture) and Group 1 (Library & System).
		var g0, g1 []int
		for i, r := range snap.Settings.Rows {
			if r.Group == 0 {
				g0 = append(g0, i)
			} else {
				g1 = append(g1, i)
			}
		}
		if len(g0) == 0 || len(g1) == 0 {
			// Fallback single group if custom/test rows have no group split.
			cols := min(len(snap.Settings.Rows), 5)
			if cols < 1 {
				cols = 1
			}
			gap := 6 * scale
			tileW := (lay.Body.W - gap*(cols-1)) / cols
			tileH := min(lay.Body.H, 76*scale)
			for i := range snap.Settings.Rows {
				r := i / cols
				c := i % cols
				lay.Tiles = append(lay.Tiles, settingsTileRect{
					Index: i,
					Rect:  rectI{lay.Body.X + c*(tileW+gap), lay.Body.Y + r*(tileH+gap), tileW, tileH},
				})
			}
			return lay, true
		}

		labelH := 12 * scale
		rowGap := 6 * scale
		tileGap := 6 * scale
		availTilesH := lay.Body.H - 2*labelH - rowGap
		tileH := availTilesH / 2
		if tileH < 36 {
			tileH = 36
		}
		lay.Group0LabelY = lay.Body.Y
		row0Y := lay.Group0LabelY + labelH
		lay.Group1LabelY = row0Y + tileH + rowGap
		row1Y := lay.Group1LabelY + labelH

		placeRow := func(indices []int, y int) {
			cols := len(indices)
			if cols < 4 {
				cols = 4
			}
			gap := tileGap
			if cols >= 7 {
				gap = max(2, 4*scale)
			}
			tileW := (lay.Body.W - gap*(cols-1)) / cols
			for c, idx := range indices {
				lay.Tiles = append(lay.Tiles, settingsTileRect{
					Index: idx,
					Rect:  rectI{lay.Body.X + c*(tileW+gap), y, tileW, tileH},
				})
			}
		}
		placeRow(g0, row0Y)
		placeRow(g1, row1Y)
		return lay, true
	}

	// Section sheet or Active Overrides view.
	titleH := 18 * scale
	lay.TitleStrip = rectI{lay.Body.X, lay.Body.Y, lay.Body.W, titleH}
	contentY := lay.TitleStrip.Y + lay.TitleStrip.H + 4*scale
	contentH := max(48, lay.Body.Y+lay.Body.H-contentY)

	if snap.Settings.Section == settingsSectionOverrides {
		lay.RightPane = rectI{lay.Body.X, contentY, lay.Body.W, contentH}
	} else {
		gap := 6 * scale
		leftW := lay.Body.W * 38 / 100
		if leftW < 180 {
			leftW = 180
		}
		lay.LeftPane = rectI{lay.Body.X, contentY, leftW, contentH}
		lay.RightPane = rectI{lay.Body.X + leftW + gap, contentY, lay.Body.W - leftW - gap, contentH}
	}

	innerPad := 4 * scale
	rowH := 20 * scale
	if compact && scale == 2 {
		rowH = 18 * scale
	}
	innerH := max(rowH, lay.RightPane.H-2*innerPad)
	rows := snap.Settings.Rows
	visible := innerH / rowH
	if visible < 1 {
		visible = 1
	}
	if visible > len(rows) {
		visible = len(rows)
	}
	start := snap.Settings.Index - visible/2
	if start < 0 {
		start = 0
	}
	if start+visible > len(rows) {
		start = len(rows) - visible
	}
	if start < 0 {
		start = 0
	}
	lay.RowsPanel = listPanel{
		X:       lay.RightPane.X + innerPad,
		Y:       lay.RightPane.Y + innerPad,
		W:       max(40, lay.RightPane.W-2*innerPad),
		H:       innerH,
		HeaderH: 0,
		FooterH: 0,
		RowH:    rowH,
		Start:   start,
		Visible: visible,
	}
	return lay, true
}

func drawRetroGradient(dev gfx.Device, r rectI, top, bot gfx.Color, bands int) {
	if r.W < 1 || r.H < 1 {
		return
	}
	if top == bot || bands <= 1 {
		dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(r.H)}, top)
		return
	}
	if bands > r.H {
		bands = r.H
	}
	for i := 0; i < bands; i++ {
		y0 := r.Y + i*r.H/bands
		y1 := r.Y + (i+1)*r.H/bands
		if y1 <= y0 {
			continue
		}
		c := gfx.RGB(
			uint8(int(top.R)+(int(bot.R)-int(top.R))*i/(bands-1)),
			uint8(int(top.G)+(int(bot.G)-int(top.G))*i/(bands-1)),
			uint8(int(top.B)+(int(bot.B)-int(top.B))*i/(bands-1)),
		)
		dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(y0), W: float32(r.W), H: float32(y1 - y0)}, c)
	}
}

func drawRetroBevel(dev gfx.Device, r rectI, fill, light, dark gfx.Color, t int, inset bool) {
	if r.W < 1 || r.H < 1 {
		return
	}
	if t < 1 {
		t = 1
	}
	if inset {
		light, dark = dark, light
	}
	dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(r.H)}, fill)
	// Top & left light edge
	dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(t)}, light)
	dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(t), H: float32(r.H)}, light)
	// Bottom & right dark edge
	dev.FillRect(gfx.Rect{X: float32(r.X), Y: float32(r.Y + r.H - t), W: float32(r.W), H: float32(t)}, dark)
	dev.FillRect(gfx.Rect{X: float32(r.X + r.W - t), Y: float32(r.Y), W: float32(t), H: float32(r.H)}, dark)
}

func drawRetroLine(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, key string, x, y, maxW, size int, face gfx.Weight, color gfx.Color, text string) int {
	text = strings.TrimSpace(text)
	if text == "" || maxW < 1 {
		return 0
	}
	if face == gfx.WeightTerminal {
		// Terminal face's native bitmap size is 2x the logical size (matches retro.lua).
		size = size * 2
	}
	fit := gfx.FitTextWeight(text, size, maxW, face)
	entry, ok := roomText(labels, used, rooms.Op{Kind: rooms.OpText, Text: fit, Size: size, Face: face})
	if !ok {
		return gfx.TextHeightWeight(size, face)
	}
	if key != "" {
		entry.labelDisplay = fit
		labels[key] = entry
		used[key] = struct{}{}
	}
	drawMask(dev, entry, x, y, color)
	return entry.h
}

func retroMeasure(text string, size int, face gfx.Weight) int {
	if face == gfx.WeightTerminal {
		size = size * 2
	}
	return gfx.MeasureTextWeight(text, size, face)
}

func drawSettingsControlPanel(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	lay, ok := settingsControlPanelLayout(snap)
	if !ok {
		return
	}
	pal := settingsPaletteFor(snap)
	s := lay.Scale

	// Full navy-to-indigo gradient inside the content area (overscan border stays dark).
	dev.FillRect(gfx.Rect{X: 0, Y: 0, W: float32(snap.Screen.Width), H: float32(snap.Screen.Height)}, pal.bgTop)
	drawRetroGradient(dev, lay.Frame, pal.bgTop, pal.bgBot, 16)
	if cache, ok := dev.(interface{ CacheBackdrop() }); ok {
		cache.CacheBackdrop()
	}

	// 1. Top bar, or the page's title on a section
	drawSettingsHeader(dev, lay, pal, labels, used)
	titleSize, bodySize := settingsHeaderSizes(s, pal)

	// 2. Scope bar (All Systems -> System -> Game + Overrides badge)
	if lay.ScopeBar.H > 0 {
		dev.FillRect(gfx.Rect{X: float32(lay.ScopeBar.X), Y: float32(lay.ScopeBar.Y), W: float32(lay.ScopeBar.W), H: float32(lay.ScopeBar.H)}, gfx.RGBA(8, 8, 22, 255))
		dev.FillRect(gfx.Rect{X: float32(lay.ScopeBar.X), Y: float32(lay.ScopeBar.Y + lay.ScopeBar.H), W: float32(lay.ScopeBar.W), H: float32(s)}, pal.bevelDark)

		sx := lay.ScopeBar.X + 8*s
		sy := lay.ScopeBar.Y + 2*s
		drawRetroLine(dev, labels, used, "", sx, sy, 60*s, bodySize, pal.bodyFace, pal.textCyan, "Scope:")
		sx += retroMeasure("Scope:", bodySize, pal.bodyFace) + 8*s

		scopeLabel := snap.Settings.ScopeLabel
		if scopeLabel == "" {
			scopeLabel = "All Systems"
		}
		pillW := retroMeasure(scopeLabel, bodySize, pal.bodyFace) + 12*s
		pillRect := rectI{sx, lay.ScopeBar.Y + 2*s, pillW, max(8, lay.ScopeBar.H-4*s)}
		if snap.Settings.ScopeKind == SettingsScopeDefault {
			drawRetroGradient(dev, pillRect, pal.hiTop, pal.hiBot, 6)
			drawRetroLine(dev, labels, used, "", pillRect.X+6*s, sy, pillW-8*s, bodySize, pal.bodyFace, pal.textDark, scopeLabel)
		} else {
			drawRetroBevel(dev, pillRect, pal.barBG, pal.hiTop, pal.hiBot, s, false)
			drawRetroLine(dev, labels, used, "", pillRect.X+6*s, sy, pillW-8*s, bodySize, pal.bodyFace, pal.hiTop, scopeLabel)
		}
		if snap.Settings.ScopeFocus {
			loungeOutline(dev, pillRect.X-s, pillRect.Y-s, pillRect.W+2*s, pillRect.H+2*s, 2*s, pal.textLight)
		}
		sx += pillW + 10*s
		var scopeHint string
		switch {
		case snap.Settings.ScopeFocus:
			scopeHint = "Left/Right switch scope"
		case snap.Settings.Section == settingsSectionList:
			scopeHint = "Up, then Left/Right to switch scope"
		case snap.Settings.ScopeKind != SettingsScopeDefault:
			scopeHint = "Gold = custom override · X reset"
		case settingsSectionOverridable(snap.Settings.Section):
			scopeHint = "LB/RB switch scope"
		}
		availW := lay.OverridesBt.X - sx - 8*s
		if availW > 40 {
			drawRetroLine(dev, labels, used, "", sx, sy, availW, bodySize, pal.bodyFace, pal.textCyan, snap.padHint(scopeHint))
		}

		// Right-aligned Overrides button
		drawRetroBevel(dev, lay.OverridesBt, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
		ovText := fmt.Sprintf("Overrides: %d", snap.Settings.OverrideCount)
		ovCol := pal.textCyan
		if snap.Settings.OverrideCount > 0 {
			ovCol = pal.hiTop
		}
		drawRetroLine(dev, labels, used, "", lay.OverridesBt.X+6*s, sy, lay.OverridesBt.W-10*s, bodySize, pal.bodyFace, ovCol, ovText)
	}

	// 3. Body: Control Panel Icon Grid OR Section Sheet / Overrides View
	if snap.Settings.Section == settingsSectionList {
		drawSettingsControlGrid(dev, snap, lay, pal, labels, used)
	} else {
		drawSettingsSectionSheet(dev, snap, lay, pal, labels, used)
	}

	// 4. Recessed black bottom inspector box (matches Home's bottom info bar)
	drawSettingsInspector(dev, snap, lay, pal, labels, used)

	// 5. Footer bar (#96DCFF top rule + #080810 black bar + Kit name)
	dev.FillRect(gfx.Rect{X: float32(lay.Footer.X), Y: float32(lay.Footer.Y - s), W: float32(lay.Footer.W), H: float32(s)}, pal.rule)
	dev.FillRect(gfx.Rect{X: float32(lay.Footer.X), Y: float32(lay.Footer.Y), W: float32(lay.Footer.W), H: float32(lay.Footer.H)}, pal.barBG)

	status := strings.TrimSpace(snap.Settings.Status)
	if status == "" {
		status = strings.TrimSpace(snap.Settings.Hint)
	}
	if status == "" {
		status = settingsDefaultHint(snap.Affinity, "close")
	}
	if snap.Settings.Loading {
		status = "loading host settings"
	}
	status = snap.padHint(status)
	kitName := strings.TrimSpace(snap.Settings.KitName)
	kitW := 0
	if work := snap.Background.Line; work != "" {
		blocksW := backgroundBlocksWidth(s)
		kitW = retroMeasure(work, bodySize, pal.bodyFace) + blocksW + 16*s
		x := lay.Footer.X + lay.Footer.W - kitW + 8*s
		off := pal.textLight
		off.A = 80
		drawBackgroundBlocks(dev, x, lay.Footer.Y+(lay.Footer.H-4*s)/2, s, snap.Background.Lit, pal.textLight, off)
		drawRetroLine(dev, labels, used, "", x+blocksW, lay.Footer.Y+2*s, kitW-blocksW-8*s, bodySize, pal.bodyFace, pal.textLight, work)
	} else if kitName != "" {
		kitW = retroMeasure(kitName, titleSize, pal.titleFace) + 16*s
		drawRetroLine(dev, labels, used, "", lay.Footer.X+lay.Footer.W-kitW+8*s, lay.Footer.Y+(lay.Footer.H-8*s)/2, kitW-8*s, titleSize, pal.titleFace, pal.headerInk(), kitName)
	}
	statusCol := pal.textLight
	if strings.TrimSpace(snap.Settings.Status) != "" {
		statusCol = pal.hiTop
	}
	drawRetroLine(dev, labels, used, "set-status-0", lay.Footer.X+8*s, lay.Footer.Y+2*s, lay.Footer.W-16*s-kitW, bodySize, pal.bodyFace, statusCol, status)
}

func drawSettingsControlGrid(dev gfx.Device, snap Snapshot, lay settingsControlLayout, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	s := lay.Scale
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 15
		bodySize = 14
	}
	scoped := snap.Settings.ScopeKind != SettingsScopeDefault

	if lay.Group0LabelY > 0 {
		drawRetroLine(dev, labels, used, "", lay.Body.X, lay.Group0LabelY, lay.Body.W/2, titleSize, pal.titleFace, pal.textCyan, "HARDWARE & PICTURE")
		sub0 := "Supports per-system & game overrides"
		if scoped {
			sub0 = "Editing overrides for " + snap.Settings.ScopeLabel
		}
		sub0W := retroMeasure(sub0, bodySize, pal.bodyFace)
		drawRetroLine(dev, labels, used, "", lay.Body.X+lay.Body.W-sub0W, lay.Group0LabelY-2*s, sub0W+4, bodySize, pal.bodyFace, pal.textCyan, sub0)
	}
	if lay.Group1LabelY > 0 {
		drawRetroLine(dev, labels, used, "", lay.Body.X, lay.Group1LabelY, lay.Body.W/2, titleSize, pal.titleFace, pal.textCyan, "LIBRARY & SYSTEM")
		sub1 := "Shared by all systems"
		sub1W := retroMeasure(sub1, bodySize, pal.bodyFace)
		drawRetroLine(dev, labels, used, "", lay.Body.X+lay.Body.W-sub1W, lay.Group1LabelY-2*s, sub1W+4, bodySize, pal.bodyFace, pal.textCyan, sub1)
	}

	for _, t := range lay.Tiles {
		if t.Index < 0 || t.Index >= len(snap.Settings.Rows) {
			continue
		}
		row := snap.Settings.Rows[t.Index]
		focused := t.Index == snap.Settings.Index && !snap.Settings.ScopeFocus
		dimmed := scoped && !row.Overridable
		fill := pal.panel
		light, dark := pal.bevelLight, pal.bevelDark
		if dimmed {
			fill = pal.panelDim
			light = gfx.RGB(142, 142, 158)
			dark = gfx.RGB(56, 56, 72)
		}
		drawRetroBevel(dev, t.Rect, fill, light, dark, s, false)

		// Override gold-orange left pip when custom overrides exist here
		if row.IsCustom {
			dev.FillRect(gfx.Rect{X: float32(t.Rect.X + s), Y: float32(t.Rect.Y + s), W: float32(3 * s), H: float32(t.Rect.H - 2*s)}, pal.hiBot)
		}

		// Recessed icon well with 16×16 pixel sprite
		iconPx := 2 * s
		if t.Rect.H < 66*s {
			iconPx = max(1, s*3/2)
		}
		if t.Rect.H < 52*s {
			iconPx = max(1, s)
		}
		wellSize := 16*iconPx + 4*s
		well := rectI{t.Rect.X + 6*s, t.Rect.Y + 6*s, wellSize, wellSize}
		drawRetroBevel(dev, well, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
		drawSettingsPixelIcon(dev, row.Icon, well.X+2*s, well.Y+2*s, iconPx, dimmed)

		// Top-right badge: Kit-wide / Needs ROM / Override count
		badgeX := well.X + well.W + 4*s
		badgeMaxW := t.Rect.X + t.Rect.W - 5*s - badgeX
		if badgeMaxW > 24*s {
			var badgeText string
			var badgeBG, badgeFG gfx.Color
			switch {
			case dimmed:
				badgeText = "ALL"
				badgeBG = pal.bevelDark
				badgeFG = pal.bevelLight
			case row.Alert:
				badgeText = "ROM!"
				badgeBG = pal.alertBG
				badgeFG = pal.textLight
			case row.OverrideCount > 0:
				if scoped {
					badgeText = fmt.Sprintf("%dC", row.OverrideCount)
				} else {
					badgeText = fmt.Sprintf("%d*", row.OverrideCount)
				}
				badgeBG = pal.barBG
				badgeFG = pal.hiTop
			}
			if badgeText != "" {
				bw := min(badgeMaxW, retroMeasure(badgeText, titleSize, pal.titleFace)+6*s)
				br := rectI{t.Rect.X + t.Rect.W - 5*s - bw, t.Rect.Y + 6*s, bw, 12 * s}
				dev.FillRect(gfx.Rect{X: float32(br.X), Y: float32(br.Y), W: float32(br.W), H: float32(br.H)}, badgeBG)
				drawRetroLine(dev, labels, used, "", br.X+3*s, br.Y+2*s, br.W-4*s, titleSize, pal.titleFace, badgeFG, badgeText)
			}
		}

		// Title bar & live badge at bottom of tile
		lblBarH := 15 * s
		subH := 13 * s
		lblY := t.Rect.Y + t.Rect.H - lblBarH - subH - 3*s
		if lblY < well.Y+well.H+2*s {
			lblY = well.Y + well.H + 2*s
		}
		lblRect := rectI{t.Rect.X + 4*s, lblY, t.Rect.W - 8*s, lblBarH}
		if focused {
			drawRetroGradient(dev, lblRect, pal.hiTop, pal.hiBot, 6)
			// WeightTerminal lacks ▶, so draw ▶ in titleFace (WeightPixel) just like example.home.
			drawRetroLine(dev, labels, used, "", lblRect.X+3*s, lblRect.Y+3*s, 10*s, titleSize, pal.titleFace, pal.textDark, "▶")
			drawRetroLine(dev, labels, used, "", lblRect.X+13*s, lblRect.Y+1*s, lblRect.W-16*s, bodySize, pal.bodyFace, pal.textDark, row.Label)
		} else {
			drawRetroLine(dev, labels, used, "", lblRect.X+3*s, lblRect.Y+1*s, lblRect.W-6*s, bodySize, pal.bodyFace, pal.textDark, row.Label)
		}

		subText := row.Badge
		if subText == "" {
			subText = row.Value
		}
		if lblRect.Y+lblRect.H+2*s < t.Rect.Y+t.Rect.H-3*s {
			drawRetroLine(dev, labels, used, "", t.Rect.X+7*s, lblRect.Y+lblRect.H, t.Rect.W-14*s, bodySize, pal.bodyFace, pal.bevelDark, subText)
		}

		if focused {
			loungeOutline(dev, t.Rect.X-s, t.Rect.Y-s, t.Rect.W+2*s, t.Rect.H+2*s, 2*s, pal.hiTop)
		}
	}
}

func drawSettingsSectionSheet(dev gfx.Device, snap Snapshot, lay settingsControlLayout, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	s := lay.Scale
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 18
		bodySize = 15
	}

	// Title strip with small 16×16 icon
	iconWell := rectI{lay.TitleStrip.X, lay.TitleStrip.Y, 18 * s, 18 * s}
	drawRetroBevel(dev, iconWell, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
	drawSettingsPixelIcon(dev, settingsSectionIconID(snap.Settings.Section), iconWell.X+s, iconWell.Y+s, s, false)

	tx := iconWell.X + iconWell.W + 6*s
	drawRetroLine(dev, labels, used, "", tx, lay.TitleStrip.Y+4*s, lay.TitleStrip.W/2, titleSize, pal.titleFace, pal.hiTop, strings.ToUpper(snap.Settings.Title))

	scopeTag := "All Systems (Default)"
	if snap.Settings.LiveCore {
		scopeTag = "Running core"
	} else if snap.Settings.Section == settingsSectionCoreOptions {
		scopeTag = "Next launch"
	} else if snap.Settings.Section == settingsSectionOverrides {
		scopeTag = fmt.Sprintf("%d active scope(s)", snap.Settings.OverrideCount)
	} else if !settingsSectionOverridable(snap.Settings.Section) {
		scopeTag = "Setting for all systems"
	} else if snap.Settings.ScopeKind != SettingsScopeDefault {
		scopeTag = "Custom scope: " + snap.Settings.ScopeLabel
	}
	tagW := retroMeasure(scopeTag, bodySize, pal.bodyFace)
	drawRetroLine(dev, labels, used, "", lay.TitleStrip.X+lay.TitleStrip.W-tagW, lay.TitleStrip.Y+2*s, tagW+4, bodySize, pal.bodyFace, pal.textCyan, scopeTag)

	// Left preview / summary column (when not in full-width Overrides view)
	if lay.LeftPane.W > 0 {
		drawRetroBevel(dev, lay.LeftPane, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
		switch snap.Settings.Section {
		case settingsSectionDisplay:
			drawDisplayPreviewPane(dev, snap, lay.LeftPane, s, pal, labels, used)
		case settingsSectionEffects:
			drawEffectsPreviewPane(dev, snap, lay.LeftPane, s, pal, labels, used)
		case settingsSectionCoreOptions:
			drawCoreOptionPreview(dev, snap.Settings, lay.LeftPane, s, pal, labels, used)
		default:
			drawGenericPreviewPane(dev, snap, lay.LeftPane, s, pal, labels, used)
		}
	}

	// Right column: bevelled silver panel with crisp settings rows
	drawRetroBevel(dev, lay.RightPane, pal.panel, pal.bevelLight, pal.bevelDark, s, false)
	rp := lay.RowsPanel
	rows := snap.Settings.Rows
	if pal.isRetro && snap.Settings.Section == settingsSectionCoreOptions && s == 2 && rp.W < 300*s {
		bodySize = 6 * s
	}
	labelW := rp.W * 48 / 100
	if labelW > 280*s/2 {
		labelW = rp.W * 46 / 100
	}
	for i := 0; i < rp.Visible; i++ {
		idx := rp.Start + i
		if idx >= len(rows) {
			break
		}
		row := rows[idx]
		rowRect := rectI{rp.X, rp.rowY(i), rp.W, rp.RowH - 2*s}
		focused := idx == snap.Settings.Index
		if focused {
			drawRetroGradient(dev, rowRect, pal.hiTop, pal.hiBot, 6)
		} else {
			drawRetroBevel(dev, rowRect, pal.well, pal.bevelLight, pal.bevelDark, s, true)
		}
		if row.IsCustom && !focused {
			dev.FillRect(gfx.Rect{X: float32(rowRect.X + s), Y: float32(rowRect.Y + s), W: float32(3 * s), H: float32(rowRect.H - 2*s)}, pal.hiBot)
		}

		textY := rowRect.Y + (rowRect.H-bodySize*7/4)/2
		if !pal.isRetro {
			textY = rowRect.Y + (rowRect.H-bodySize)/2
		}
		if focused {
			drawRetroLine(dev, labels, used, "", rowRect.X+5*s, rowRect.Y+(rowRect.H-8*s)/2, 10*s, 8*s, gfx.WeightPixel, pal.textDark, "▶")
		}
		ink := pal.textDark
		if !focused && !pal.isRetro && snap.Settings.Section == settingsSectionCoreOptions {
			ink = pal.textLight
		}
		if row.Disabled && !focused {
			ink = pal.bevelDark
		}
		drawRetroLine(dev, labels, used, fmt.Sprintf("set-l-%s", row.ID), rowRect.X+15*s, textY, labelW-10*s, bodySize, pal.bodyFace, ink, row.Label)

		valText := row.Value
		if row.IsCustom {
			valText = valText + "  [CUSTOM]"
		} else if row.InheritedFrom != "" {
			valText = valText + "  <- " + row.InheritedFrom
		}
		valX := rowRect.X + 8*s + labelW
		valW := rowRect.X + rowRect.W - 6*s - valX
		if valW > 20 {
			drawRetroLine(dev, labels, used, fmt.Sprintf("set-v-%s-%d", row.ID, idx), valX, textY, valW, bodySize, pal.bodyFace, ink, valText)
		}
	}
}

// A stream can switch cartridges without replacing the launch session.
// Show the kit's current target even when it isn't in the filtered library.
func liveCoreOptionTitle(snap Snapshot) string {
	id := snap.Settings.LiveCoreGameID
	if id == snap.Session.GameID && snap.Session.Title != "" {
		return snap.Session.Title
	}
	if id != "" && id == snap.DetailPlay.GameID && snap.FocusDetail.Title != "" {
		return snap.FocusDetail.Title
	}
	for _, dest := range []rooms.Destination{snap.DetailPlay, snap.Room.Destination} {
		for _, list := range [][]hostclient.Game{dest.Matches, dest.Candidates} {
			for _, game := range list {
				if game.ID == id && game.Title != "" {
					return game.Title
				}
			}
		}
	}
	return id
}

// Keep core-authored help separate from the editing target, which stays in
// the inspector even when a long option list scrolls past its selectors.
func drawCoreOptionPreview(dev gfx.Device, settings SettingsSnapshot, pane rectI, s int, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	if settings.Index < 0 || settings.Index >= len(settings.Rows) {
		return
	}
	row := settings.Rows[settings.Index]
	group := row.Badge
	if group == "" {
		group = row.Label
	}
	body, title := 8*s, 8*s
	ink := pal.textDark
	if !pal.isRetro {
		body, title = 16, 16
		ink = pal.textLight
	}
	pad := 6 * s
	drawRetroLine(dev, labels, used, "", pane.X+pad, pane.Y+pad, pane.W-2*pad, title, pal.titleFace, ink, strings.ToUpper(group))
	box := rectI{pane.X + pad, pane.Y + 20*s, pane.W - 2*pad, pane.H - 26*s}
	drawRetroBevel(dev, box, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
	px := body
	if pal.bodyFace == gfx.WeightTerminal {
		px *= 2
	}
	lineH := 14 * s
	if !pal.isRetro {
		lineH = max(lineH, gfx.TextHeightWeight(px, pal.bodyFace))
	}
	y, w := box.Y+4*s, box.W-10*s
	wrap := func(text string, color gfx.Color, limit int) {
		n := min(limit, (box.Y+box.H-3*s-y)/lineH)
		if n <= 0 || w < 1 {
			return
		}
		for _, line := range gfx.WrapTextWeight(text, px, w, n, pal.bodyFace) {
			drawRetroLine(dev, labels, used, "", box.X+5*s, y, w, body, pal.bodyFace, color, line)
			y += lineH
		}
	}
	if row.Badge != "" {
		wrap(row.Label, pal.textCyan, 2)
	}
	wrap(row.Value, pal.hiTop, 2)
	if row.IsCustom {
		wrap("Custom setting", pal.textCyan, 1)
	} else if row.InheritedFrom != "" {
		wrap("Inherited from "+row.InheritedFrom, pal.textCyan, 1)
	}
	y += 5 * s
	wrap(row.Description, pal.textLight, box.H/lineH)
}

func drawDisplayPreviewPane(dev gfx.Device, snap Snapshot, pane rectI, s int, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	pad := 6 * s
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 14
		bodySize = 13
	}
	drawRetroLine(dev, labels, used, "", pane.X+pad, pane.Y+pad, pane.W-2*pad, titleSize, pal.titleFace, pal.textDark, "SCREEN MODE")

	resLabel := fmt.Sprintf("%dx%d", snap.Screen.Width, snap.Screen.Height)
	hzLine := "Hz: Fixed"
	if snap.Settings.DisplayModesEnabled {
		hzLine = "Hz: " + displayRefreshLabel(snap.Settings.DisplayRefresh)
	}
	screen := rectI{pane.X + pad, pane.Y + pad + 14*s, pane.W - 2*pad, max(48*s, pane.H*46/100)}
	drawRetroBevel(dev, screen, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)

	// Safe-area dashed/framed inset box
	inset := int(snap.Settings.SafeAreaPct * float64(screen.W) * 0.8)
	if inset < 2*s {
		inset = 2 * s
	}
	if inset > screen.H/4 {
		inset = screen.H / 4
	}
	safeBox := rectI{screen.X + inset, screen.Y + inset, max(12, screen.W-2*inset), max(12, screen.H-2*inset)}
	loungeOutline(dev, safeBox.X, safeBox.Y, safeBox.W, safeBox.H, s, pal.hiTop)

	// Optional TV surround bezel around active machine picture
	picBox := safeBox
	if snap.Settings.Surround {
		bezel := rectI{safeBox.X + 4*s, safeBox.Y + 4*s, max(8, safeBox.W-8*s), max(8, safeBox.H-8*s)}
		dev.FillRect(gfx.Rect{X: float32(bezel.X), Y: float32(bezel.Y), W: float32(bezel.W), H: float32(bezel.H)}, gfx.RGB(44, 46, 62))
		picBox = rectI{bezel.X + bezel.W/7, bezel.Y + bezel.H/10, max(8, bezel.W*5/7), max(8, bezel.H*8/10)}
	} else {
		picBox = rectI{safeBox.X + 4*s, safeBox.Y + 4*s, max(8, safeBox.W-8*s), max(8, safeBox.H-8*s)}
	}
	dev.FillRect(gfx.Rect{X: float32(picBox.X), Y: float32(picBox.Y), W: float32(picBox.W), H: float32(picBox.H)}, gfx.RGB(20, 28, 88))
	loungeOutline(dev, picBox.X, picBox.Y, picBox.W, picBox.H, s, pal.textCyan)
	drawRetroLine(dev, labels, used, "", picBox.X+4*s, picBox.Y+picBox.H/2-6*s, picBox.W-8*s, bodySize, pal.bodyFace, pal.textLight, resLabel)

	// Info readout box below monitor
	infoY := screen.Y + screen.H + 6*s
	infoH := pane.Y + pane.H - pad - infoY
	if infoH >= 24*s {
		info := rectI{pane.X + pad, infoY, pane.W - 2*pad, infoH}
		drawRetroBevel(dev, info, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
		drawRetroLine(dev, labels, used, "", info.X+4*s, info.Y+3*s, info.W-8*s, bodySize, pal.bodyFace, pal.textCyan, hzLine)
		if info.H >= 30*s {
			drawRetroLine(dev, labels, used, "", info.X+4*s, info.Y+16*s, info.W-8*s, bodySize, pal.bodyFace, pal.textLight, "Safe: "+settingsSafeAreaValue(snap.Settings.SafeAreaPct))
		}
	}
}

func drawEffectsPreviewPane(dev gfx.Device, snap Snapshot, pane rectI, s int, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	pad := 6 * s
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 14
		bodySize = 13
	}
	drawRetroLine(dev, labels, used, "", pane.X+pad, pane.Y+pad, pane.W-2*pad, titleSize, pal.titleFace, pal.textDark, "LIVE CRT SAMPLE")

	screen := rectI{pane.X + pad, pane.Y + pad + 14*s, pane.W - 2*pad, max(48*s, pane.H*48/100)}
	drawRetroBevel(dev, screen, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)

	// Draw crisp retro pixel scene inside the recessed CRT box
	in := rectI{screen.X + 2*s, screen.Y + 2*s, max(8, screen.W-4*s), max(8, screen.H-4*s)}
	drawRetroGradient(dev, in, gfx.RGB(14, 16, 54), gfx.RGB(72, 34, 104), 8)
	// Retro sunset orb & horizon floor
	sunW, sunH := in.W/4, in.H/3
	dev.FillRect(gfx.Rect{X: float32(in.X + (in.W-sunW)/2), Y: float32(in.Y + in.H/5), W: float32(sunW), H: float32(sunH)}, pal.hiTop)
	dev.FillRect(gfx.Rect{X: float32(in.X + (in.W-sunW)/2), Y: float32(in.Y + in.H/5 + sunH/2), W: float32(sunW), H: float32(sunH / 2)}, pal.hiBot)
	floorY := in.Y + in.H*62/100
	dev.FillRect(gfx.Rect{X: float32(in.X), Y: float32(floorY), W: float32(in.W), H: float32(in.Y + in.H - floorY)}, gfx.RGB(20, 24, 56))
	for gy := floorY; gy < in.Y+in.H; gy += 6 * s {
		dev.FillRect(gfx.Rect{X: float32(in.X), Y: float32(gy), W: float32(in.W), H: float32(s)}, gfx.RGB(80, 184, 255))
	}

	// Apply live CRT preview overlay matching the selected DE25 CPU HDMI preset
	crt := normalizeCpuHdmiCRT(snap.Settings.CpuHdmiCRT)
	if crt != "none" {
		dev.SetBlend(gfx.BlendAlpha)
		if crt == "crt_full" {
			// Subtle warm phosphor bloom halo over the sun
			dev.FillRect(gfx.Rect{X: float32(in.X + (in.W-sunW)/2 - 4*s), Y: float32(in.Y + in.H/5 - 4*s), W: float32(sunW + 8*s), H: float32(sunH + 8*s)}, gfx.RGBA(255, 210, 80, 48))
		}
		if crt == "grille" || crt == "crt_full" {
			for gx := in.X; gx < in.X+in.W; gx += 3 * s {
				dev.FillRect(gfx.Rect{X: float32(gx), Y: float32(in.Y), W: float32(s), H: float32(in.H)}, gfx.RGBA(255, 50, 50, 28))
				if gx+s < in.X+in.W {
					dev.FillRect(gfx.Rect{X: float32(gx + s), Y: float32(in.Y), W: float32(s), H: float32(in.H)}, gfx.RGBA(50, 255, 90, 28))
				}
			}
		} else if crt == "shadow_mask" {
			for gx := in.X; gx < in.X+in.W; gx += 3 * s {
				dev.FillRect(gfx.Rect{X: float32(gx + 2*s), Y: float32(in.Y), W: float32(s), H: float32(in.H)}, gfx.RGBA(0, 0, 0, 56))
			}
		}
		// Scanlines
		for sy := in.Y + s; sy < in.Y+in.H; sy += 2 * s {
			dev.FillRect(gfx.Rect{X: float32(in.X), Y: float32(sy), W: float32(in.W), H: float32(s)}, gfx.RGBA(0, 0, 0, 118))
		}
		dev.SetBlend(gfx.BlendNone)
	}

	// Readout box below sample
	infoY := screen.Y + screen.H + 6*s
	infoH := pane.Y + pane.H - pad - infoY
	if infoH >= 24*s {
		info := rectI{pane.X + pad, infoY, pane.W - 2*pad, infoH}
		drawRetroBevel(dev, info, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
		drawRetroLine(dev, labels, used, "", info.X+4*s, info.Y+3*s, info.W-8*s, bodySize, pal.bodyFace, pal.hiTop, "CRT: "+cpuHdmiCRTLabel(crt))
		if info.H >= 30*s {
			drawRetroLine(dev, labels, used, "", info.X+4*s, info.Y+16*s, info.W-8*s, bodySize, pal.bodyFace, pal.textCyan, cpuHdmiScaleLabel(snap.Settings.CpuHdmiScale)+" · "+cpuHdmiModeLabel(snap.Settings.CpuHdmiMode))
		}
	}
}

func drawGenericPreviewPane(dev gfx.Device, snap Snapshot, pane rectI, s int, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	pad := 6 * s
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 15
		bodySize = 14
	}
	iconPx := 2 * s
	wellSize := 16*iconPx + 4*s
	well := rectI{pane.X + pad, pane.Y + pad, wellSize, wellSize}
	drawRetroBevel(dev, well, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
	drawSettingsPixelIcon(dev, settingsSectionIconID(snap.Settings.Section), well.X+2*s, well.Y+2*s, iconPx, false)

	drawRetroLine(dev, labels, used, "", well.X+well.W+6*s, well.Y+6*s, pane.W-wellSize-3*pad, titleSize, pal.titleFace, pal.textDark, strings.ToUpper(snap.Settings.Title))

	descY := well.Y + well.H + 8*s
	descH := pane.Y + pane.H - pad - descY
	if descH >= 24*s {
		box := rectI{pane.X + pad, descY, pane.W - 2*pad, descH}
		drawRetroBevel(dev, box, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
		// The focused row's own words, where it has them, say what it is
		// and what to do; otherwise the section's.
		desc := settingsSectionDescription(snap.Settings.Section)
		if i := snap.Settings.Index; snap.Settings.Section != settingsSectionList && i >= 0 && i < len(snap.Settings.Rows) && snap.Settings.Rows[i].Description != "" {
			desc = snap.Settings.Rows[i].Description
		}
		wrapSize := bodySize
		if pal.bodyFace == gfx.WeightTerminal {
			wrapSize = bodySize * 2
		}
		for i, line := range gfx.WrapTextWeight(desc, wrapSize, box.W-10*s, max(4, (box.H-8*s)/(14*s)), pal.bodyFace) {
			drawRetroLine(dev, labels, used, "", box.X+5*s, box.Y+4*s+i*14*s, box.W-10*s, bodySize, pal.bodyFace, pal.textLight, line)
		}
	}
}

func drawSettingsInspector(dev gfx.Device, snap Snapshot, lay settingsControlLayout, pal settingsControlPalette, labels map[string]gpuTexture, used map[string]struct{}) {
	s := lay.Scale
	titleSize := 8 * s
	bodySize := 8 * s
	if !pal.isRetro {
		titleSize = 15
		bodySize = 14
	}
	drawRetroBevel(dev, lay.Inspector, pal.barBG, pal.bevelLight, pal.bevelDark, s, true)
	if snap.Settings.Index < 0 || snap.Settings.Index >= len(snap.Settings.Rows) {
		return
	}
	row := snap.Settings.Rows[snap.Settings.Index]
	if snap.Settings.ScopeFocus {
		row = SettingsRow{Label: "Scope", Value: snap.Settings.ScopeLabel, Description: "All systems, one system or one game. Display and Screen FX changes apply to the scope shown."}
	}
	if snap.Settings.Section == settingsSectionCoreOptions {
		var core, title, scope string
		for _, selector := range snap.Settings.Rows {
			switch selector.ID {
			case coreOptionCoreRow:
				core = selector.Value
			case coreOptionTitleRow:
				title = selector.Value
			case coreOptionScopeRow:
				scope = selector.Value
			}
		}
		if snap.Settings.LiveCore {
			core = liveCoreOptionTitle(snap)
		} else if title != "" && title != core {
			core += " · " + title
		}
		if scope != "" {
			row = SettingsRow{Label: "Editing", Value: scope, Description: core}
		}
	}
	head := strings.ToUpper(row.Label)
	drawRetroLine(dev, labels, used, "", lay.Inspector.X+6*s, lay.Inspector.Y+4*s, lay.Inspector.W/3, titleSize, pal.titleFace, pal.hiTop, head)
	headW := retroMeasure(head, titleSize, pal.titleFace) + 14*s
	if row.Value != "" {
		drawRetroLine(dev, labels, used, "", lay.Inspector.X+6*s+headW, lay.Inspector.Y+2*s, lay.Inspector.W-12*s-headW, bodySize, pal.bodyFace, pal.textCyan, row.Value)
	}
	desc := row.Description
	if desc == "" && snap.Settings.Section != settingsSectionList {
		desc = settingsRowDescription(row.ID)
	}
	if desc == "" {
		desc = settingsSectionDescription(snap.Settings.Section)
	}
	if desc != "" && lay.Inspector.H >= 24*s {
		drawRetroLine(dev, labels, used, "", lay.Inspector.X+6*s, lay.Inspector.Y+14*s, lay.Inspector.W-12*s, bodySize, pal.bodyFace, pal.textLight, desc)
	}
}
