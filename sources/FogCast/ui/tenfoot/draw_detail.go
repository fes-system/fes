package tenfoot

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func sessionPreviewTexture(dev gfx.Device, snap Snapshot, textures map[string]gpuTexture) (gpuTexture, bool) {
	img := snap.Preview.Image
	if img == nil {
		return gpuTexture{}, false
	}
	b := img.Bounds()
	tw, th := b.Dx(), b.Dy()
	existing, ok := textures["preview"]
	needUpload := !ok || existing.src != img || existing.w != tw || existing.h != th || existing.seq != snap.Preview.FrameSeq
	if needUpload && ok && existing.tex.Valid() && existing.w == tw && existing.h == th && len(img.Pix) > 0 {
		if err := dev.UpdateRGBA(existing.tex, img); err == nil {
			existing.src = img
			existing.seq = snap.Preview.FrameSeq
			textures["preview"] = existing
			needUpload = false
		} else {
			dev.Destroy(existing.tex)
			delete(textures, "preview")
			ok = false
		}
	}
	if needUpload {
		if ok {
			dev.Destroy(existing.tex)
			delete(textures, "preview")
		}
		if tex, err := uploadTexture(dev, img); err == nil {
			tex.src = img
			tex.seq = snap.Preview.FrameSeq
			textures["preview"] = tex
		}
	}
	tex, ok := textures["preview"]
	return tex, ok
}

func drawSessionPreview(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}, x, y, maxW int) int {
	show := snap.Preview.Live || snap.Preview.Image != nil
	if !show {
		if item, ok := textures["preview"]; ok {
			dev.Destroy(item.tex)
			delete(textures, "preview")
		}
		return y
	}
	label := strings.TrimSpace(snap.Preview.Label)
	if label == "" {
		label = previewLabel
	}
	drawLabel(dev, labels, used, "np-preview-label", x, y, maxW, 16, label)
	y += 24
	if tex, ok := sessionPreviewTexture(dev, snap, textures); ok {
		stageH := 280
		remain := snap.Screen.Height - snap.Screen.Safe.Bottom - y - 160
		if remain < stageH {
			stageH = remain
		}
		if stageH < 80 {
			stageH = 80
		}
		dx, dy, dw, dh := shared.CoverDestRect(x, y, maxW, stageH, tex.w, tex.h)
		drawGPU(dev, tex, dx, dy, dw, dh)
		y += int(dh) + 16
	}
	return y
}

func drawNowPlaying(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture) {
	dev.BeginFrame()
	if snap.Preview.nds != nil {
		drawNDSPlaying(dev, snap, textures, labels)
		return
	}
	dev.Clear(drawTheme(snap).SofaBackground)
	used := map[string]struct{}{}
	drawHeader(dev, snap, labels, used)
	pad := 48
	x := snap.Screen.contentLeft() + pad
	y := snap.Screen.headerY() + snap.Screen.HeaderHeight + 40
	maxW := snap.Screen.contentWidth() - 2*pad
	if maxW < 1 {
		maxW = snap.Screen.contentWidth()
		x = snap.Screen.contentLeft() + 8
	}
	title := strings.TrimSpace(snap.Session.Title)
	if title == "" {
		title = strings.TrimSpace(snap.Session.GameID)
	}
	heading := nowPlayingHeading(snap)
	if snap.Session.Diagnostic {
		title = "DIAGNOSTIC RBF"
	} else if heading == nowPlayingHeadingSave || heading == nowPlayingHeadingStop {
		if title == "" {
			title = heading
		}
	} else if title == "" {
		title = "Session active"
	}
	if heading == nowPlayingHeadingSave || heading == nowPlayingHeadingStop {
		drawLabel(dev, labels, used, "np-head", x, y, maxW, 20, heading)
		y += 28
	}
	drawLabel(dev, labels, used, "np-title", x, y, maxW, 28, title)
	y += 40
	if snap.Session.Diagnostic {
		drawLabel(dev, labels, used, "np-diag", x, y, maxW, 16, diagnosticHint)
		y += 28
	}
	meta := strings.TrimSpace(strings.TrimPrefix(snap.NowPlayingLine(), nowPlayingHeading(snap)))
	meta = strings.TrimSpace(strings.TrimPrefix(meta, "  ·  "))
	if snap.Session.Diagnostic {
		meta = strings.TrimSpace(strings.TrimPrefix(snap.NowPlayingLine(), diagnosticLabel))
		meta = strings.TrimSpace(strings.TrimPrefix(meta, "  ·  "))
	}
	if meta == "" {
		meta = snap.Session.State
	}
	drawLabel(dev, labels, used, "np-meta", x, y, maxW, 18, meta)
	y += 32
	y = drawSessionPreview(dev, snap, textures, labels, used, x, y, maxW)
	if progress := strings.TrimSpace(snap.Session.Progress); progress != "" {
		drawLabel(dev, labels, used, "np-progress", x, y, maxW, 16, progress)
		y += 28
	}
	if lease := strings.TrimSpace(snap.KitLease.Line); lease != "" {
		drawLabel(dev, labels, used, "np-lease", x, y, maxW, 16, lease)
		y += 26
	}
	if snap.Session.RetryStop {
		hint := strings.TrimSpace(snap.Session.RetryHint)
		if hint == "" {
			hint = "retry Stop"
		}
		drawLabel(dev, labels, used, "np-retry", x, y, maxW, 16, hint)
		y += 26
	}
	if status := strings.TrimSpace(snap.Status); status != "" && status != snap.NowPlayingLine() {
		drawLabel(dev, labels, used, "np-status", x, y, maxW, 16, status)
		y += 26
	}
	for i, line := range snap.Session.Events {
		if strings.TrimSpace(line) == "" {
			continue
		}
		drawLabel(dev, labels, used, fmt.Sprintf("np-ev-%d", i), x, y, maxW, 15, line)
		y += 22
	}
	drawHardwareRoomButton(dev, snap, labels, used)
	drawTapePicker(dev, snap, labels, used)
	drawOSK(dev, snap, labels, used)
	drawDebugHUD(dev, snap)
	dropUnusedLabels(labels, used)
	dev.Present()
}

func drawDetail(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, textures map[string]gpuTexture) {
	if picker := snap.Detail.nds; picker != nil {
		picker.draw(dev, snap, labels, used)
		return
	}
	geom, ok := detailGeomOf(snap)
	if !ok {
		return
	}
	x, y, w, h := geom.Pane.X, geom.Pane.Y, geom.Pane.W, geom.Pane.H
	if snap.Detail.Open {
		dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(w + 8), H: float32(h + 8)}, loungeAccent)
	}
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, loungeSurface)
	detail := snap.FocusDetail
	pad := 24
	title := strings.TrimSpace(detail.Title)
	if title == "" {
		title = "No title focused"
	}
	if detail.Favorite {
		title = "* " + title
	}
	textW := w - 2*pad
	if geom.Carousel.W > 0 {
		textW = geom.Carousel.X - x - 2*pad
		if textW < 160 {
			textW = w - 2*pad
		}
	}
	titleLines := 1
	if snap.Detail.Open {
		titleLines = 2
	}
	titleY := y + 10
	for _, line := range gfx.WrapTextWeight(title, 32, textW, titleLines, gfx.WeightBold) {
		loungeLine(dev, labels, used, x+pad, titleY, textW, 32, true, loungeText, line)
		titleY += 38
	}
	creatorBesideTitle := false
	if studio := strings.TrimSpace(detail.Studio); studio != "" {
		titleW := min(gfx.MeasureTextWeight(title, 32, gfx.WeightBold), textW)
		if byX := x + pad + titleW + 16; byX < x+pad+textW-80 {
			drawFESLabel(dev, labels, used, "d-by", byX, y+22, x+pad+textW-byX, 18, "by "+studio)
			creatorBesideTitle = true
		}
	}
	metaY := titleY + 2
	factDetail := detail
	if creatorBesideTitle {
		factDetail.Studio = ""
	}
	facts, factsX, factsW, attr, attrX, attrW := layoutDetailMeta(factDetail, x+pad, textW, 18)
	if facts != "" && factsW > 0 {
		drawFESLabel(dev, labels, used, "d-meta", factsX, metaY, factsW, 18, facts)
	}
	if attr != "" && attrW > 0 {
		drawFESLabel(dev, labels, used, "d-attr", attrX, metaY, attrW, 18, attr)
	}
	lineY := metaY + 28
	bottom := y + h - 8
	if snap.Room.NoPanel && snap.Detail.Open {
		// The pane covers the room's own legend.
		hintY := y + h - 34
		drawFESLabel(dev, labels, used, "d-hint", x+pad, hintY, w-pad-330, 18, snap.HeaderHint())
		bottom = hintY - 8
	}
	// Readiness comes before history and editorial text. Every later row
	// consumes the space it actually draws, within the same pane boundary.
	lineY += drawDetailReadiness(dev, labels, used, x+pad, lineY, textW, bottom, snap.DetailPlay)
	if snap.Room.Open {
		if hist := strings.TrimSpace(snap.Room.Destination.History.Line()); hist != "" && lineY+gfx.TextHeight(18) <= bottom {
			drawFESLabel(dev, labels, used, "d-history", x+pad, lineY, textW, 18, hist)
			lineY += 26
		}
	}
	credit, note := "", ""
	if snap.Room.Open {
		note = strings.TrimSpace(snap.Room.Destination.Note)
		if note != "" {
			credit = snap.Room.Destination.CuratorAttribution()
			if credit == "" {
				credit = "Note from this room"
			}
		}
	}
	// Reserve room for attribution and as much of the note as fits before
	// filling the remainder with the title's general summary.
	var noteLines []string
	noteH := 0
	for limit := 3; note != "" && limit > 0; limit-- {
		noteLines = gfx.WrapText(note, 18, textW, limit)
		noteH = 8 + gfx.TextHeight(16) + 4 + len(noteLines)*24
		if lineY+noteH <= bottom {
			break
		}
		noteLines, noteH = nil, 0
	}
	summaryLines := 2
	if snap.Detail.Open {
		summaryLines = detailSummaryLines
	}
	for i, line := range gfx.WrapText(detail.Summary, 20, textW, summaryLines) {
		if lineY+gfx.TextHeight(20) > bottom-noteH {
			break
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("d-sum-%d", i), x+pad, lineY, textW, 20, line)
		lineY += 26
	}
	if len(noteLines) > 0 {
		lineY += 8
		drawFESLabel(dev, labels, used, "d-note-attr", x+pad, lineY, textW, 16, credit)
		lineY += gfx.TextHeight(16) + 4
		for i, line := range noteLines {
			if lineY+gfx.TextHeight(18) > bottom {
				break
			}
			drawFESLabel(dev, labels, used, fmt.Sprintf("d-note-%d", i), x+pad, lineY, textW, 18, line)
			lineY += 24
		}
	}
	if geom.Carousel.W > 0 {
		drawScreenshotCarousel(dev, snap, labels, used, textures, geom.Carousel.X, geom.Carousel.Y, geom.Carousel.W, geom.Carousel.H)
	}
	if action, cancel, ok := detailRemoveRects(snap); ok {
		if snap.Detail.RemoveConfirm {
			// Explain exactly what will happen before any removal is requested.
			dev.FillRect(gfx.Rect{X: float32(cancel.X - 8), Y: float32(cancel.Y - 54), W: float32(action.X + action.W - cancel.X + 16), H: 91}, loungeSurface)
			message := "Remove this title? Saved data is kept."
			if snap.Detail.RemoveDeletesFile {
				message = "Delete this game's file from the card? Saves are kept."
			}
			if snap.Detail.RemoveError != "" {
				message = snap.Detail.RemoveError
			}
			for i, line := range gfx.WrapText(message, 16, action.X+action.W-cancel.X, 2) {
				drawFESLabel(dev, labels, used, fmt.Sprintf("d-remove-confirm-%d", i), cancel.X, cancel.Y-47+i*20, action.X+action.W-cancel.X, 16, line)
			}
			dev.FillRect(gfx.Rect{X: float32(cancel.X), Y: float32(cancel.Y), W: float32(cancel.W), H: float32(cancel.H)}, loungeAccent)
			drawTintedLabel(dev, labels, used, "d-remove-cancel", cancel.X+12, cancel.Y+6, cancel.W-24, 16, loungeOnAccent, "Cancel")
		}
		dev.FillRect(gfx.Rect{X: float32(action.X), Y: float32(action.Y), W: float32(action.W), H: float32(action.H)}, loungeAccent)
		label := "Remove..."
		if snap.Detail.RemoveConfirm {
			label = "Remove"
		}
		if snap.Detail.RemoveBusy {
			label = "Removing..."
		}
		drawTintedLabel(dev, labels, used, "d-remove", action.X+12, action.Y+6, action.W-24, 16, loungeOnAccent, label)
	}
}

func drawScreenshotCarousel(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, textures map[string]gpuTexture, x, y, w, h int) {
	if w < 1 || h < 1 {
		return
	}
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, loungeSurface)
	ids := snap.FocusDetail.ScreenshotIDs
	index := clampCarouselIndex(snap.Detail.Index, len(ids))
	captionH := 22
	innerH := h - captionH
	if innerH < 1 {
		innerH = h
		captionH = 0
	}
	if index >= 0 && index < len(ids) {
		handle := ids[index]
		if tex, ok := textures[screenshotWorkKey(handle)]; ok {
			dx, dy, dw, dh := shared.CoverDestRect(x+8, y+8, w-16, innerH-16, tex.w, tex.h)
			drawGPU(dev, tex, dx, dy, dw, dh)
		} else {
			drawFESLabel(dev, labels, used, "d-shot-miss", x+12, y+innerH/2-8, w-24, 16, "…")
		}
	}
	if captionH > 0 {
		caption := carouselCaption(index, len(ids))
		drawFESLabel(dev, labels, used, "d-shot-cap", x+8, y+h-captionH, w-16, 16, caption)
	}
}
