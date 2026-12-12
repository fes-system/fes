package tenfoot

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const roomTexturePrefix = "room:"

func roomChromeFooterRows(g Grid) (statusY, hintY int) {
	footerY := g.footerY()
	return footerY - 42, footerY - 16
}

// syncRoomTextures uploads the open room's decoded images and destroys
// textures for images the room no longer holds (or when the room closes).
// Room textures live in the shared map under roomTexturePrefix so the grid's
// prefetch reaping in syncTextures leaves them alone.
func syncRoomTextures(dev gfx.Device, snap Snapshot, textures map[string]gpuTexture) {
	needed := map[string]struct{}{}
	if snap.Room.Open {
		for key, img := range snap.Room.Images {
			if img == nil {
				continue
			}
			id := roomTexturePrefix + key
			needed[id] = struct{}{}
			if existing, ok := textures[id]; ok && existing.src == img {
				continue
			}
			if existing, ok := textures[id]; ok {
				dev.Destroy(existing.tex)
				delete(textures, id)
			}
			tex, err := uploadTexture(dev, img)
			if err != nil {
				continue
			}
			tex.src = img
			textures[id] = tex
		}
	}
	for id, item := range textures {
		if !strings.HasPrefix(id, roomTexturePrefix) {
			continue
		}
		if _, ok := needed[id]; ok {
			continue
		}
		dev.Destroy(item.tex)
		delete(textures, id)
	}
}

func intersectRect(a, b gfx.Rect) (gfx.Rect, bool) {
	x0 := max32(a.X, b.X)
	y0 := max32(a.Y, b.Y)
	x1 := min32(a.X+a.W, b.X+b.W)
	y1 := min32(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return gfx.Rect{}, false
	}
	return gfx.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

func max32(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

func min32(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}

// drawClipped blits src→dst limited to clip, cropping src proportionally.
func drawClipped(dev gfx.Device, tex gpuTexture, src *gfx.Rect, dst, clip gfx.Rect) {
	if dst.W <= 0 || dst.H <= 0 {
		return
	}
	visible, ok := intersectRect(dst, clip)
	if !ok {
		return
	}
	full := gfx.Rect{X: 0, Y: 0, W: float32(tex.w), H: float32(tex.h)}
	if src == nil {
		src = &full
	}
	if visible == dst {
		if *src == full {
			dev.Draw(tex.tex, nil, dst)
		} else {
			dev.Draw(tex.tex, src, dst)
		}
		return
	}
	sx := src.X + (visible.X-dst.X)/dst.W*src.W
	sy := src.Y + (visible.Y-dst.Y)/dst.H*src.H
	sw := visible.W / dst.W * src.W
	sh := visible.H / dst.H * src.H
	dev.Draw(tex.tex, &gfx.Rect{X: sx, Y: sy, W: sw, H: sh}, visible)
}

// roomTextKey names a string's mask, which draws in any colour.
func roomTextKey(op rooms.Op) string {
	face := op.Face.String()
	if op.Face == gfx.WeightRegular || op.Face == gfx.WeightBold {
		face = face[:1]
	}
	return fmt.Sprintf("room-text|%s|%d|%s|%d", op.Text, op.Size, face, op.MaxW)
}

// roomText is op's text as a mask. Its box starts at the ink's left edge
// and reaches the pen's advance, at most MaxW wide; alignment uses it.
func roomText(labels map[string]gpuTexture, used map[string]struct{}, op rooms.Op) (gpuTexture, bool) {
	key := roomTextKey(op)
	used[key] = struct{}{}
	if text, ok := labels[key]; ok {
		return text, true
	}
	mask, src, width := gfx.UIText(op.Text, op.Size, op.Face, op.MaxW)
	if mask == nil {
		delete(used, key)
		return gpuTexture{}, false
	}
	text := gpuTexture{w: width, h: src.Dy(), mask: mask, maskSrc: src}
	labels[key] = text
	return text, true
}

// drawTextClipped draws a text entry at x, y in c, inside clip. Like a
// clipped Draw, it keeps every pixel clip touches.
func drawTextClipped(dev gfx.Device, text gpuTexture, x, y int, clip gfx.Rect, c gfx.Color) {
	keep := image.Rect(int(math.Floor(float64(clip.X))), int(math.Floor(float64(clip.Y))),
		int(math.Ceil(float64(clip.X+clip.W))), int(math.Ceil(float64(clip.Y+clip.H))))
	at := image.Pt(x, y).Add(text.maskAt)
	visible := text.maskSrc.Add(at.Sub(text.maskSrc.Min)).Intersect(keep)
	if visible.Empty() {
		return
	}
	src := visible.Sub(at.Sub(text.maskSrc.Min))
	dev.DrawMask(text.mask, src, visible.Min.X, visible.Min.Y, c)
}

// drawRoom replays the room's display list inside the safe content area.
func drawRoom(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}) {
	th := drawTheme(snap)
	room := snap.Room
	if room.Starting {
		// Match Home and Welcome (stdlib/families.lua) across a retry.
		background, ink := th.SofaBackground, th.Text
		if th.Name == theme.NameDefault {
			background, ink = loungeBackground, loungeText
		}
		dev.Clear(background)
		const text = "Starting FES…"
		w := gfx.MeasureText(text, loungeStatePx)
		x, y := (snap.Grid.Width-w)/2, (snap.Grid.Height-gfx.TextHeight(loungeStatePx))/2
		drawTintedLabel(dev, labels, used, "room-starting", x, y, w+8, loungeStatePx, ink, text)
		return
	}
	clear := th.SofaBackground
	if room.Frame.HasClear {
		clear = room.Frame.Clear
	}
	dev.Clear(clear)
	if room.Err != "" {
		drawRoomError(dev, snap, labels, used)
		drawRoomChrome(dev, snap, labels, used)
		return
	}
	ox, oy := float32(room.OffsetX), float32(room.OffsetY)
	bounds := gfx.Rect{X: ox, Y: oy, W: float32(room.Width), H: float32(room.Height)}
	clips := []gfx.Rect{bounds}
	dev.SetBlend(gfx.BlendAlpha)
	for _, op := range room.Frame.Ops {
		clip := clips[len(clips)-1]
		switch op.Kind {
		case rooms.OpRect:
			if r, ok := intersectRect(gfx.Rect{X: ox + op.X, Y: oy + op.Y, W: op.W, H: op.H}, clip); ok {
				dev.FillRect(r, op.Color)
			}
		case rooms.OpImage:
			tex, ok := textures[roomTexturePrefix+op.Image]
			if !ok {
				continue
			}
			drawClipped(dev, tex, op.Src, gfx.Rect{X: ox + op.X, Y: oy + op.Y, W: op.W, H: op.H}, clip)
		case rooms.OpText:
			text, ok := roomText(labels, used, op)
			if !ok {
				continue
			}
			x := ox + op.X
			switch op.Align {
			case "center":
				if op.MaxW > 0 {
					x += (float32(op.MaxW) - float32(text.w)) / 2
				} else {
					x -= float32(text.w) / 2
				}
			case "right":
				if op.MaxW > 0 {
					x += float32(op.MaxW) - float32(text.w)
				} else {
					x -= float32(text.w)
				}
			}
			drawTextClipped(dev, text, int(math.Round(float64(x))), int(math.Round(float64(oy+op.Y))), clip, op.Color)
		case rooms.OpClipPush:
			next, ok := intersectRect(gfx.Rect{X: ox + op.X, Y: oy + op.Y, W: op.W, H: op.H}, clip)
			if !ok {
				next = gfx.Rect{}
			}
			clips = append(clips, next)
		case rooms.OpClipPop:
			if len(clips) > 1 {
				clips = clips[:len(clips)-1]
			}
		case rooms.OpBlend:
			dev.SetBlend(op.Blend)
		}
	}
	dev.SetBlend(gfx.BlendAlpha)
	drawRoomDestination(dev, snap, labels, used)
	drawRoomChrome(dev, snap, labels, used)
}

func drawRoomDestination(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	pane, ok := roomDestGeom(snap)
	if !ok {
		return
	}
	d := snap.Room.Destination
	x, y, w, h := pane.X, pane.Y, pane.W, pane.H
	fillRect(dev, float32(x), float32(y), float32(w), float32(h), 0, 0, 0, 170)
	th := drawTheme(snap)
	fillRect(dev, float32(x), float32(y), 6, float32(h), th.Highlight.R, th.Highlight.G, th.Highlight.B, th.Highlight.A)
	pad := 20
	title := strings.TrimSpace(d.Label)
	if title == "" {
		title = "Selected destination"
	}
	drawLabel(dev, labels, used, "rd-title", x+pad, y+12, w-2*pad, 24, title)
	meta := strings.ToUpper(strings.TrimSpace(d.System))
	if meta == "" {
		meta = strings.ToUpper(strings.TrimSpace(d.Platform))
	}
	switch d.Kind {
	case rooms.KindRoom:
		meta = "ROOM"
	case rooms.KindFamily:
		meta = "COMPUTER"
	case rooms.KindLibrary:
		meta = "LIBRARY"
	case rooms.KindUnresolved:
		meta = "UNRESOLVED"
	}
	if hist := strings.TrimSpace(d.History.Line()); hist != "" {
		if meta != "" {
			meta = meta + "  ·  " + hist
		} else {
			meta = hist
		}
	}
	if meta != "" {
		drawLabel(dev, labels, used, "rd-sys", x+pad, y+42, w-2*pad, 16, meta)
	}
	status := strings.TrimSpace(d.Status)
	if status == "" && d.Kind == rooms.KindUnresolved {
		status = "Matching this location…"
	}
	if status != "" {
		drawLabel(dev, labels, used, "rd-status", x+pad, y+66, w-2*pad, 16, status)
	}
	action := strings.TrimSpace(d.Action)
	if snap.Room.WaitAck {
		action = waitAckCopy(snap)
	}
	if action != "" {
		drawLabel(dev, labels, used, "rd-action", x+pad, y+88, w-2*pad, 16, action)
	}
}

func drawRoomChoice(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := roomChoicePanel(snap)
	if !ok {
		return
	}
	rows := snap.Room.Choice.Rows
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	fillRect(dev, float32(x-4), float32(y-4), float32(panelW+8), float32(panelH+8), 255, 184, 48, 255)
	fillRect(dev, float32(x), float32(y), float32(panelW), float32(panelH), 18, 20, 28, 255)
	title := rooms.EditionChoiceAction
	if snap.Room.Destination.Choice == rooms.ChoiceBackend {
		title = rooms.BackendChoiceAction
	}
	if snap.Room.ID == colecoArcadeRoomID && snap.Room.DuringPlay && snap.Session.State == "active" && snap.Session.Coleco {
		title = colecoRunningDestinationAction
	}
	drawLabel(dev, labels, used, "rchoice-title", x+16, y+12, panelW-32, 18, title)
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.Room.Choice.Index {
			fillRect(dev, float32(x+8), float32(rowY), float32(panelW-16), float32(panel.RowH-4), 48, 56, 80, 255)
			th := drawTheme(snap)
			fillRect(dev, float32(x+8), float32(rowY), 6, float32(panel.RowH-4), th.Highlight.R, th.Highlight.G, th.Highlight.B, th.Highlight.A)
		}
		label := strings.TrimSpace(rows[idx].Title)
		if label == "" {
			label = rows[idx].ID
		}
		if snap.Room.Destination.Choice == rooms.ChoiceBackend {
			if backend := rooms.BackendLabel(rows[idx]); backend != "" && backend != label {
				label = label + "  ·  " + backend
			}
		} else if sys := strings.ToUpper(strings.TrimSpace(rows[idx].System)); sys != "" {
			label = label + "  ·  " + sys
		}
		if !rows[idx].LaunchEligible() {
			label = label + "  (unavailable)"
		}
		drawLabel(dev, labels, used, fmt.Sprintf("rchoice-%d", idx), x+20, rowY+8, panelW-40, 16, label)
	}
	hint := strings.TrimSpace(snap.Room.Choice.Hint)
	if hint == "" {
		hint = roomChoiceHint(snap.Affinity)
	}
	hint = snap.padHint(hint)
	drawLabel(dev, labels, used, "rchoice-hint", x+16, y+panelH-24, panelW-32, 14, hint)
}

func drawFirmwarePicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	drawFilePicker(dev, snap, labels, used, firmwarePickerRowLabel)
}

func drawFilePicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}, rowLabel func(FirmwarePickerRow) string) {
	panel, ok := firmwarePickerPanel(snap)
	if !ok {
		return
	}
	rows := snap.FirmwarePicker.Rows
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	if !snap.Session.MediaSelector {
		dimOutsidePanel(dev, snap.Grid, rectI{x - 4, y - 4, panelW + 8, panelH + 8})
	}
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	title := strings.TrimSpace(snap.FirmwarePicker.Title)
	if title == "" {
		title = firmwarePickerTitle
	}
	loungeLine(dev, labels, used, x+16, y+12, panelW-32, 28, true, loungeText, title)
	if path := strings.TrimSpace(snap.FirmwarePicker.Path); path != "" {
		loungeLine(dev, labels, used, x+16, y+49, panelW-32, 18, false, loungeSecondary, path)
	}
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.FirmwarePicker.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY), W: float32(panelW - 16), H: float32(panel.RowH - 4)}, loungeRaised)
			loungeOutline(dev, x+8, rowY, panelW-16, panel.RowH-4, 2, loungeAccent)
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("fw-%d", idx), x+20, rowY+10, panelW-40, 22, rowLabel(rows[idx]))
	}
	status := strings.TrimSpace(snap.FirmwarePicker.Status)
	if status == "" {
		status = strings.TrimSpace(snap.FirmwarePicker.Path)
	}
	if status != "" {
		for i, line := range gfx.WrapText(status, 18, panelW-32, 2) {
			drawFESLabel(dev, labels, used, fmt.Sprintf("fw-status-%d", i), x+16, y+panelH-panel.FooterH+4+i*22, panelW-32, 18, line)
		}
	}
	hint := strings.TrimSpace(snap.FirmwarePicker.Hint)
	if hint == "" {
		hint = firmwarePickerHint(snap.Affinity)
	}
	hint = snap.padHint(hint)
	drawFESLabel(dev, labels, used, "fw-hint", x+16, y+panelH-29, panelW-32, 18, hint)
}

func drawTapePicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := tapePickerPanel(snap)
	if !ok {
		return
	}
	rows := snap.TapePicker.Rows
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	if !snap.Session.MediaSelector {
		dimOutsidePanel(dev, snap.Grid, rectI{x - 4, y - 4, panelW + 8, panelH + 8})
	}
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	title := strings.TrimSpace(snap.TapePicker.Title)
	if title == "" {
		title = tapePickerTitle
	}
	loungeLine(dev, labels, used, x+16, y+12, panelW-32, 28, true, loungeText, title)
	drawFESLabel(dev, labels, used, "tape-current", x+16, y+49, panelW-32, 18, snap.TapePicker.Current)
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		rowY := panel.rowY(i)
		if idx == snap.TapePicker.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY), W: float32(panelW - 16), H: float32(panel.RowH - 4)}, loungeRaised)
			loungeOutline(dev, x+8, rowY, panelW-16, panel.RowH-4, 2, loungeAccent)
		}
		drawFESLabel(dev, labels, used, fmt.Sprintf("tape-%d", idx), x+20, rowY+10, panelW-40, 22, tapePickerRowLabel(rows[idx]))
	}
	status := strings.TrimSpace(snap.TapePicker.Status)
	if status == "" {
		status = strings.TrimSpace(snap.TapePicker.Path)
	}
	if status != "" {
		for i, line := range gfx.WrapText(status, 18, panelW-32, 2) {
			drawFESLabel(dev, labels, used, fmt.Sprintf("tape-status-%d", i), x+16, y+panelH-panel.FooterH+4+i*22, panelW-32, 18, line)
		}
	}
	hint := strings.TrimSpace(snap.TapePicker.Hint)
	if hint == "" {
		hint = tapePickerHint(snap.Affinity)
	}
	hint = snap.padHint(hint)
	drawFESLabel(dev, labels, used, "tape-hint", x+16, y+panelH-29, panelW-32, 18, hint)
}

// drawRoomChrome keeps host/kit health, launch progress and the input hint
// visible over any room without the library header.
func drawRoomChrome(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	// Rooms can draw their own hints and suppress ordinary status text.
	// Give recovery instructions the entire footer on an opaque background.
	if line := snap.Session.Notice; line != "" {
		g := snap.Grid
		x, w := g.contentLeft(), g.contentWidth()
		h := max(44, g.contentHeight()*7/100)
		y := g.contentTop() + g.contentHeight() - h
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, loungeText)
		drawTintedLabel(dev, labels, used, "session-notice", x+16, y+(h-gfx.TextHeight(20))/2, w-32, 20, loungeOnAccent, line)
		return
	}
	if roomHasWorkbenchFooter(snap.Room.ID) {
		x, y := snap.Room.OffsetX, snap.Room.OffsetY+snap.Room.Height
		fillRect(dev, float32(x), float32(y), float32(snap.Room.Width), hardwareRoomFooterHeight, 37, 48, 45, 255)
		drawLabel(dev, labels, used, "hardware-status", x+16, y+6, snap.Room.Width-32, 18, hardwareRoomStatus(snap))
		drawLabel(dev, labels, used, "hardware-hint", x+16, y+29, snap.Room.Width-32, 16, snap.HeaderHint())
		return
	}
	if snap.Room.NoPanel {
		// The room draws its own footer hint; only a condition the player
		// can act on goes on the left of that band.
		if line := roomFooterStatus(snap); line != "" {
			footer := max(44, snap.Room.Height*7/100)
			width := snap.Room.Width / 2
			if line == setupBlockedStatus {
				// Setup owns this footer. Replace its hint while the actionable
				// status is shown so neither line obscures the other.
				x, y := snap.Room.OffsetX, snap.Room.OffsetY+snap.Room.Height-footer+2
				fillRect(dev, float32(x), float32(y), float32(snap.Room.Width), float32(footer-2), 244, 240, 232, 255)
				width = snap.Room.Width - 32
			}
			drawFESLabel(dev, labels, used, "nopanel-status", snap.Room.OffsetX+16, snap.Room.OffsetY+snap.Room.Height-footer+12, width, 18, line)
		}
		return
	}
	g := snap.Grid
	x, w := g.contentLeft(), g.contentWidth()
	// This band ends before the destination pane. Its opaque surface keeps
	// authored artwork from reducing the legibility of launcher controls.
	y := g.footerY() - 30
	if pane, ok := roomDestGeom(snap); ok {
		y = pane.Y - 30
	}
	line := roomFooterStatus(snap)
	if snap.Room.ID == colecoArcadeRoomID && snap.Room.DuringPlay && snap.Session.Coleco {
		switch strings.TrimSpace(snap.Room.Notice) {
		case colecoCartridgeSessionStatus, runningMachineLibraryBlockedStatus:
			line = strings.TrimSpace(snap.Room.Notice)
		default:
			switch snap.Status {
			case colecoCartridgeSessionStatus, runningMachineLibraryBlockedStatus:
				line = snap.Status
			}
		}
	}
	y = max(g.contentTop(), y)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: 28}, loungeText)
	statusW := 0
	if line != "" {
		statusW = min(w/3, gfx.MeasureText(line, 16)+24)
		drawTintedLabel(dev, labels, used, "room-status", x+12, y+4, statusW-20, 16, loungeOnAccent, line)
	}
	drawTintedLabel(dev, labels, used, "room-hint", x+12+statusW, y+3, w-24-statusW, 18, loungeOnAccent, snap.HeaderHint())
}

func hardwareRoomStatus(snap Snapshot) string {
	if snap.Session.KeyboardUnavailable {
		return kitLocalKeyboardUnavailableStatus
	}
	if snap.Room.Notice != "" {
		return snap.Room.Notice
	}
	connection := strings.TrimSpace(snap.Health.Connection.State)
	healthyConnection := connection == "" || connection == "active" || connection == "ready"
	duringPlay := snap.Room.DuringPlay && snap.Session.State == "active"
	// TargetReady admits a new launch. A healthy running machine can keep
	// using its controls while idle launch admission is unavailable.
	if snap.Health.Line != "" && (snap.Health.HostUnreachable || !snap.Health.Ready || !snap.Health.TargetReachable || !healthyConnection || (!snap.Health.TargetReady && !duringPlay)) {
		return snap.Health.Line
	}
	lease := kitlease.Status{State: snap.KitLease.State, Owner: snap.KitLease.Owner, Purpose: snap.KitLease.Purpose}
	if snap.KitLease.Line != "" && (snap.KitLease.Unreachable || kitlease.ForeignHID(lease)) {
		return snap.KitLease.Line
	}
	status := strings.TrimSpace(snap.Status)
	if strings.HasPrefix(status, "host accepted launch") {
		return "The machine is running. Return to play whenever you are ready."
	}
	return status
}

func drawLaunchOverlay(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := launchOverlayPanel(snap)
	if !ok {
		return
	}
	copy := launchOverlayCopy(snap)
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	borderR, borderG, borderB := uint8(255), uint8(184), uint8(48)
	if copy.Failed {
		borderR, borderG, borderB = 200, 64, 48
	}
	fillRect(dev, float32(x-4), float32(y-4), float32(panelW+8), float32(panelH+8), borderR, borderG, borderB, 255)
	fillRect(dev, float32(x), float32(y), float32(panelW), float32(panelH), 18, 20, 28, 255)
	drawLabel(dev, labels, used, "launch-ov-head", x+20, y+16, panelW-40, 20, copy.Heading)
	if copy.Title != "" {
		drawLabel(dev, labels, used, "launch-ov-title", x+20, y+44, panelW-40, 18, copy.Title)
	}
	bodyY := y + 72
	if phase := strings.TrimSpace(copy.Phase); phase != "" && phase != copy.Title {
		drawLabel(dev, labels, used, "launch-ov-phase", x+20, bodyY, panelW-40, 16, phase)
		bodyY += 24
	}
	if !copy.Failed {
		barW := panelW - 40
		barY := bodyY
		fillRect(dev, float32(x+20), float32(barY), float32(barW), 7, 48, 52, 62, 255)
		segment := barW / 4
		if segment < 8 {
			segment = barW
		}
		travel := barW - segment
		barX := x + 20 + int(time.Now().UnixMilli()%1000)*travel/1000
		fillRect(dev, float32(barX), float32(barY), float32(segment), 7, 255, 184, 48, 255)
		bodyY += 16
		if copy.Elapsed != "" {
			drawLabel(dev, labels, used, "launch-ov-elapsed", x+20, bodyY, panelW-40, 14, copy.Elapsed)
		}
	}
	if reason := strings.TrimSpace(copy.Reason); reason != "" && reason != copy.Phase {
		drawLabel(dev, labels, used, "launch-ov-reason", x+20, bodyY, panelW-40, 16, reason)
	}
	hint := strings.TrimSpace(copy.Hint)
	if hint == "" {
		if copy.Failed {
			hint = launchOverlayFailHint(snap.Affinity)
		} else {
			hint = launchOverlayBusyHint(snap.Affinity)
		}
	}
	hint = snap.padHint(hint)
	drawLabel(dev, labels, used, "launch-ov-hint", x+20, y+panelH-28, panelW-40, 14, hint)
}

func drawRoomError(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	g := snap.Grid
	contentW := g.contentWidth()
	panelW := 760
	if panelW > contentW-48 {
		panelW = contentW - 48
	}
	lines := gfx.WrapText(snap.Room.Err, 16, panelW-40, 8)
	panelH := 64 + len(lines)*22 + 40
	x := g.contentLeft() + (contentW-panelW)/2
	y := g.contentTop() + (g.contentHeight()-panelH)/2
	fillRect(dev, float32(x-4), float32(y-4), float32(panelW+8), float32(panelH+8), 200, 64, 48, 255)
	fillRect(dev, float32(x), float32(y), float32(panelW), float32(panelH), 18, 20, 28, 255)
	drawLabel(dev, labels, used, "room-err-title", x+20, y+14, panelW-40, 20, "Room failed: "+snap.Room.Title)
	for i, line := range lines {
		drawLabel(dev, labels, used, fmt.Sprintf("room-err-%d", i), x+20, y+52+i*22, panelW-40, 16, line)
	}
	drawLabel(dev, labels, used, "room-err-hint", x+20, y+panelH-26, panelW-40, 14, snap.padHint(roomErrorHint(snap.Room, snap.Affinity)))
}

// roomErrorHint says what Back does on the failed-room panel.
func roomErrorHint(room RoomSnapshot, kind InputKind) string {
	back := backWord(kind)
	switch {
	case room.HomeRetry > 0:
		return fmt.Sprintf("Home reopens by itself shortly (try %d of %d). %s reopens it now.", room.HomeRetry, homeAutoReopenMax, back)
	case room.ErrHome:
		return back + " reopens Home."
	case len(room.Parents) > 0:
		return back + " returns to the previous room."
	default:
		return back + " opens the menu."
	}
}

func drawRoomPicker(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	panel, ok := roomPickerPanel(snap)
	if !ok {
		return
	}
	rows := snap.RoomPicker.Rows
	x, y, panelW, panelH := panel.X, panel.Y, panel.W, panel.H
	if !snap.Session.MediaSelector {
		dimOutsidePanel(dev, snap.Grid, rectI{x - 4, y - 4, panelW + 8, panelH + 8})
	}
	dev.FillRect(gfx.Rect{X: float32(x - 4), Y: float32(y - 4), W: float32(panelW + 8), H: float32(panelH + 8)}, loungeDivider)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(panelW), H: float32(panelH)}, loungeSurface)
	loungeLine(dev, labels, used, x+20, y+14, panelW-40, 28, true, loungeText, "Menu")
	currentRoom := ""
	if snap.Room.Open {
		currentRoom = snap.Room.ID
	}
	for i := 0; i < panel.Visible; i++ {
		idx := panel.Start + i
		if idx >= len(rows) {
			break
		}
		row := rows[idx]
		rowY := panel.rowY(i)
		if idx == snap.RoomPicker.Index {
			dev.FillRect(gfx.Rect{X: float32(x + 8), Y: float32(rowY), W: float32(panelW - 16), H: float32(panel.RowH - 4)}, loungeRaised)
			loungeOutline(dev, x+8, rowY, panelW-16, panel.RowH-4, 2, loungeAccent)
		}
		label := homeRowLabel(row, currentRoom)
		drawFESLabel(dev, labels, used, fmt.Sprintf("rooms-%d", idx), x+24, rowY+6, panelW-48, 22, label)
		if detail := strings.TrimSpace(row.Detail); detail != "" {
			drawFESLabel(dev, labels, used, fmt.Sprintf("rooms-%d-detail", idx), x+24, rowY+34, panelW-48, 18, detail)
		}
	}
	hint := snap.padHint(roomPickerHint(snap.Affinity))
	for i, line := range gfx.WrapText(hint, 18, panelW-40, 2) {
		drawFESLabel(dev, labels, used, fmt.Sprintf("rooms-hint-%d", i), x+20, y+panelH-panel.FooterH+6+i*22, panelW-40, 18, line)
	}
}
