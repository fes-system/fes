package tenfoot

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func drawViewPicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := viewPickerPanel(snap)
	if !ok {
		return
	}
	rows := viewPickerRows(snap)
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	loungeLine(dev, labels, used, x+16, y+10, panelW-32, 26, true, loungeText, "Library view")
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.ViewPickerIndex {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY - 2), W: float32(panelW - 16), H: float32(panel.RowH - 2)}, loungeRaised)
			loungeOutline(dev, x+8, rowY-2, panelW-16, panel.RowH-2, 2, loungeAccent)
		}
		label := rows[idx].Label
		if label == "" {
			label = rows[idx].ID
		}
		if rows[idx].ID == snap.Collection && !rows[idx].Create {
			label = label + "  *"
		}
		if rows[idx].Member {
			label = label + "  +"
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("view-%d", idx), x+20, rowY+7, panelW-40, 20, label)
	}
	drawFESLabel(dev, labels, used, "view-hint", x+16, y+panelH-22, panelW-32, 18, snap.padHint(viewPickerFooterHint(snap.Affinity)))
}

func drawCollectionMenu(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	menu := snap.CollectionMenu
	panel, ok := collectionMenuPanel(snap)
	if !ok {
		return
	}
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	title := strings.TrimSpace(menu.Title)
	if title == "" {
		title = "Collection"
	}
	loungeLine(dev, labels, used, x+16, y+12, panelW-32, 26, true, loungeText, title)
	for i, row := range menu.Rows {
		rowY := panel.rowY(i)
		if !menu.Confirm && i == menu.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY - 2), W: float32(panelW - 16), H: float32(panel.RowH - 2)}, loungeRaised)
			loungeOutline(dev, x+8, rowY-2, panelW-16, panel.RowH-2, 2, loungeAccent)
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("cmenu-%d", i), x+20, rowY+7, panelW-40, 20, row)
	}
	hint := strings.TrimSpace(menu.Hint)
	if hint == "" {
		hint = collectionHintFor(snap.Affinity, menu.Confirm)
	}
	hint = snap.padHint(hint)
	drawFESLabel(dev, labels, used, "cmenu-hint", x+16, y+panelH-24, panelW-32, 18, hint)
}

func drawSettings(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := settingsPanel(snap)
	if !ok {
		return
	}
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	dimOutsidePanel(dev, snap.Grid, rectI{x - 4, y - 4, panelW + 8, panelH + 8})
	rows := snap.Settings.Rows
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	loungeLine(dev, labels, used, x+16, y+12, panelW-32, 26, true, loungeText, snap.Settings.Title)
	if cache, ok := dev.(interface{ CacheBackdrop() }); ok {
		cache.CacheBackdrop()
	}
	labelW := 240
	if labelW > panelW/3 {
		labelW = panelW / 3
	}
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.Settings.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY - 2), W: float32(panelW - 16), H: float32(panel.RowH - 2)}, loungeRaised)
			loungeOutline(dev, x+8, rowY-2, panelW-16, panel.RowH-2, 2, loungeAccent)
		}
		row := rows[idx]
		drawFESLabel(dev, labels, used, fmt.Sprintf("set-l-%s", row.ID), x+20, rowY+8, labelW, 20, row.Label)
		drawFESLabel(dev, labels, used, fmt.Sprintf("set-v-%s-%d", row.ID, idx), x+20+labelW, rowY+8, panelW-labelW-40, 20, row.Value)
	}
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
	for i, line := range gfx.WrapText(status, 18, panelW-32, 2) {
		drawFESLabel(dev, labels, used, fmt.Sprintf("set-status-%d", i), x+16, y+panelH-panel.FooterH+6+i*22, panelW-32, 18, line)
	}
}

// The opaque settings panel overwrites its entire border and interior. Only
// blend the visible backdrop; shading hidden pixels costs a full alpha pass
// and cannot contribute to the resulting frame.
func dimOutsidePanel(dev gfx.Device, grid Grid, panel rectI) {
	x, y := grid.contentLeft(), grid.contentTop()
	right, bottom := x+grid.contentWidth(), y+grid.contentHeight()
	x0, y0 := max(x, panel.X), max(y, panel.Y)
	x1, y1 := min(right, panel.X+panel.W), min(bottom, panel.Y+panel.H)
	dev.SetBlend(gfx.BlendAlpha)
	if x0 >= x1 || y0 >= y1 {
		fillRect(dev, float32(x), float32(y), float32(right-x), float32(bottom-y), 8, 8, 12, 180)
	} else {
		fillRect(dev, float32(x), float32(y), float32(right-x), float32(y0-y), 8, 8, 12, 180)
		fillRect(dev, float32(x), float32(y1), float32(right-x), float32(bottom-y1), 8, 8, 12, 180)
		fillRect(dev, float32(x), float32(y0), float32(x0-x), float32(y1-y0), 8, 8, 12, 180)
		fillRect(dev, float32(x1), float32(y0), float32(right-x1), float32(y1-y0), 8, 8, 12, 180)
	}
	dev.SetBlend(gfx.BlendNone)
}

func drawFilters(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := filtersPanel(snap)
	if !ok {
		return
	}
	contentW := snap.Grid.contentWidth()
	contentH := snap.Grid.contentHeight()
	dev.SetBlend(gfx.BlendAlpha)
	fillRect(dev, float32(snap.Grid.contentLeft()), float32(snap.Grid.contentTop()), float32(contentW), float32(contentH), 8, 8, 12, 180)
	dev.SetBlend(gfx.BlendNone)
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	rows := snap.Filters.Rows
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	title := strings.TrimSpace(snap.Filters.Title)
	if title == "" {
		title = "Filters"
	}
	loungeLine(dev, labels, used, x+16, y+12, panelW-32, 26, true, loungeText, title)
	labelW := 180
	if labelW > panelW/2 {
		labelW = panelW / 2
	}
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.Filters.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY - 2), W: float32(panelW - 16), H: float32(panel.RowH - 2)}, loungeRaised)
			loungeOutline(dev, x+8, rowY-2, panelW-16, panel.RowH-2, 2, loungeAccent)
		}
		row := rows[idx]
		label := row.Label
		if row.Active {
			label += "  *"
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("flt-l-%s-%d", row.ID, idx), x+20, rowY+8, labelW, 20, label)
		if strings.TrimSpace(row.Value) != "" {
			drawFESLabel(dev, labels, used, fmt.Sprintf("flt-v-%s-%d", row.ID, idx), x+20+labelW, rowY+8, panelW-labelW-40, 20, row.Value)
		}
	}
	status := strings.TrimSpace(snap.Filters.Status)
	if status == "" {
		status = strings.TrimSpace(snap.Filters.Hint)
	}
	if status == "" {
		status = filterHintFor(snap.Affinity, false)
	}
	status = snap.padHint(status)
	for i, line := range gfx.WrapText(status, 18, panelW-32, 2) {
		drawFESLabel(dev, labels, used, fmt.Sprintf("flt-status-%d", i), x+16, y+panelH-panel.FooterH+6+i*22, panelW-32, 18, line)
	}
}

func drawOSK(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	geom, keys, ok := oskLayout(snap)
	if !ok {
		return
	}
	contentW := snap.Grid.contentWidth()
	contentH := snap.Grid.contentHeight()
	dev.SetBlend(gfx.BlendAlpha)
	fillRect(dev, float32(snap.Grid.contentLeft()), float32(snap.Grid.contentTop()), float32(contentW), float32(contentH), 8, 8, 12, 180)
	dev.SetBlend(gfx.BlendNone)
	x, y, panelW, panelH := geom.X, geom.Y, geom.W, geom.H
	keyH := geom.KeyH
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	prompt := strings.TrimSpace(snap.OSK.Prompt)
	if prompt == "" {
		prompt = "Search"
	}
	query := snap.OSK.Buffer
	drawFESLabel(dev, labels, used, "osk-query", x+16, y+12, panelW-32, 22, prompt+": "+query+"_")
	for _, key := range keys {
		if key.Focus {
			dev.FillRect(gfx.Rect{X: float32(key.X - 2), Y: float32(key.Y - 2), W: float32(key.W + 4), H: float32(key.H + 4)}, loungeAccent)
			dev.FillRect(gfx.Rect{X: float32(key.X), Y: float32(key.Y), W: float32(key.W), H: float32(key.H)}, loungeRaised)
		} else {
			dev.FillRect(gfx.Rect{X: float32(key.X), Y: float32(key.Y), W: float32(key.W), H: float32(key.H)}, loungeRaised)
		}
		labelSize := 20
		if keyH < 28 {
			labelSize = 12
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("osk-%d-%d-%s", key.Row, key.Col, key.ID), key.X+4, key.Y+(keyH-labelSize)/2, key.W-8, labelSize, key.Label)
	}
	hint := strings.TrimSpace(snap.OSK.Hint)
	if hint == "" {
		hint = oskHintFor(snap.Affinity, snap.OSK.Page)
	}
	hint = snap.padHint(hint)
	drawFESLabel(dev, labels, used, "osk-hint", x+16, y+panelH-24, panelW-32, 18, hint)
}

func drawAttract(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture) {
	dev.BeginFrame()
	dev.Clear(drawTheme(snap).AttractBackground)
	used := map[string]struct{}{}
	x := snap.Grid.contentLeft()
	y := snap.Grid.contentTop()
	w := snap.Grid.contentWidth()
	h := snap.Grid.contentHeight()
	titleH := 56
	stageH := h - titleH
	if stageH < 1 {
		stageH = h
		titleH = 0
	}
	if img := snap.Attract.Image; img != nil {
		b := img.Bounds()
		tw, th := b.Dx(), b.Dy()
		existing, ok := textures["attract"]
		needUpload := !ok || existing.src != img || existing.w != tw || existing.h != th || existing.seq != snap.Attract.FrameSeq
		if needUpload && ok && existing.tex.Valid() && existing.w == tw && existing.h == th && len(img.Pix) > 0 {
			if err := dev.UpdateRGBA(existing.tex, img); err == nil {
				existing.src = img
				existing.seq = snap.Attract.FrameSeq
				textures["attract"] = existing
				needUpload = false
			} else {
				dev.Destroy(existing.tex)
				delete(textures, "attract")
				ok = false
			}
		}
		if needUpload {
			if ok {
				dev.Destroy(existing.tex)
				delete(textures, "attract")
			}
			if tex, err := uploadTexture(dev, img); err == nil {
				tex.src = img
				tex.seq = snap.Attract.FrameSeq
				textures["attract"] = tex
			}
		}
		if tex, ok := textures["attract"]; ok {
			dx, dy, dw, dh := shared.CoverDestRect(x, y, w, stageH, tex.w, tex.h)
			drawGPU(dev, tex, dx, dy, dw, dh)
		}
	} else if item, ok := textures["attract"]; ok {
		dev.Destroy(item.tex)
		delete(textures, "attract")
	}
	title := strings.TrimSpace(snap.Attract.Title)
	if title == "" {
		title = strings.TrimSpace(snap.Attract.GameID)
	}
	if title != "" && titleH > 0 {
		drawLabel(dev, labels, used, "attract-title", x+24, y+stageH+12, w-48, 28, title)
	}
	dropUnusedLabels(labels, used)
	dev.Present()
}
