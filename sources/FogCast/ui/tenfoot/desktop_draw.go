package tenfoot

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// Amiga Workbench 2.0 palette.
var (
	wbDesktopBG   = gfx.RGB(158, 164, 172) // classic steel grey
	wbPanelBG     = gfx.RGB(174, 178, 184)
	wbTitleActive = gfx.RGB(75, 110, 177) // Workbench 2.0 cobalt blue
	wbTitleIdle   = gfx.RGB(140, 145, 154)
	wbLight       = gfx.RGB(242, 242, 242) // top-left bevel highlight
	wbShadow      = gfx.RGB(58, 61, 69)    // bottom-right bevel shadow
	wbInk         = gfx.RGB(24, 26, 31)    // crisp outer border & text
	wbPaper       = gfx.RGB(247, 247, 245) // list/editor well
	wbTermBG      = gfx.RGB(17, 21, 28)    // shell terminal well
	wbTermCursor  = gfx.RGB(94, 162, 255)
	wbSelectBG    = gfx.RGB(75, 110, 177)
	wbWarn        = gfx.RGB(205, 110, 32)
	wbOK          = gfx.RGB(38, 134, 72)
)

func drawBevelRect(dev gfx.Device, x, y, w, h int, fill gfx.Color, raised bool) {
	if w <= 0 || h <= 0 {
		return
	}
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, fill)
	tl, br := wbLight, wbShadow
	if !raised {
		tl, br = wbShadow, wbLight
	}
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: 1}, tl)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: 1, H: float32(h)}, tl)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y + h - 1), W: float32(w), H: 1}, br)
	dev.FillRect(gfx.Rect{X: float32(x + w - 1), Y: float32(y), W: 1, H: float32(h)}, br)
}

func drawOutlinedBevel(dev gfx.Device, x, y, w, h int, fill gfx.Color, raised bool) {
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, wbInk)
	drawBevelRect(dev, x+1, y+1, w-2, h-2, fill, raised)
}

func drawDesktop(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}) {
	d := snap.Console.Desktop
	if !d.Active {
		return
	}
	sw, sh := d.ScreenW, d.ScreenH
	if sw < 320 || sh < 200 {
		return
	}

	// 1. Desktop backdrop.
	dev.FillRect(gfx.Rect{X: 0, Y: 0, W: float32(sw), H: float32(sh)}, wbDesktopBG)
	// Subtle Workbench grid dots on large displays.
	for y := wbMenuBarH + 28; y < sh; y += 48 {
		for x := 32; x < sw; x += 48 {
			dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: 1, H: 1}, gfx.RGB(142, 148, 156))
		}
	}

	// 2. Desktop icons.
	for _, ic := range d.Icons {
		drawDesktopIcon(dev, ic)
	}

	// 3. Windows back-to-front.
	for _, ws := range d.Windows {
		drawDesktopWindow(dev, ws, d, textures)
	}

	// 4. Inline modal prompt.
	if d.Prompt != nil {
		drawDesktopPrompt(dev, sw, sh, d.Prompt)
	}

	// 5. Top Workbench menu bar & active dropdown.
	drawDesktopMenuBar(dev, sw, d)

	// 6. Toast feedback strip.
	if d.Toast != "" {
		tw := len(d.Toast)*8 + 24
		if tw > sw-40 {
			tw = sw - 40
		}
		tx := sw - tw - 12
		ty := sh - 34
		drawOutlinedBevel(dev, tx, ty, tw, 24, wbTitleActive, true)
		dev.DebugText(tx+10, ty+8, d.Toast, 1)
	}

	// 7. Crisp Amiga arrow pointer on top of everything.
	if d.CursorVis {
		drawAmigaCursor(dev, d.CursorX, d.CursorY)
	}
	_ = labels
	_ = used
}

func drawDesktopIcon(dev gfx.Device, ic DesktopIconSnapshot) {
	if ic.Selected {
		dev.FillRect(gfx.Rect{X: float32(ic.X), Y: float32(ic.Y), W: float32(wbIconW), H: float32(wbIconH)}, wbSelectBG)
	}
	gx := ic.X + (wbIconW-40)/2
	gy := ic.Y + 6
	switch ic.Kind {
	case "drive":
		drawOutlinedBevel(dev, gx, gy+6, 40, 26, wbLight, true)
		dev.FillRect(gfx.Rect{X: float32(gx + 6), Y: float32(gy + 22), W: 28, H: 4}, wbInk)
		dev.FillRect(gfx.Rect{X: float32(gx + 28), Y: float32(gy + 12), W: 6, H: 4}, wbOK)
	case "shell":
		drawOutlinedBevel(dev, gx, gy+2, 40, 32, wbTermBG, false)
		dev.DebugText(gx+6, gy+12, ">_", 2)
	case "prefs":
		drawOutlinedBevel(dev, gx+2, gy+2, 36, 32, wbPanelBG, true)
		dev.FillRect(gfx.Rect{X: float32(gx + 8), Y: float32(gy + 10), W: 24, H: 3}, wbInk)
		dev.FillRect(gfx.Rect{X: float32(gx + 22), Y: float32(gy + 7), W: 6, H: 9}, wbTitleActive)
		dev.FillRect(gfx.Rect{X: float32(gx + 8), Y: float32(gy + 22), W: 24, H: 3}, wbInk)
		dev.FillRect(gfx.Rect{X: float32(gx + 12), Y: float32(gy + 19), W: 6, H: 9}, wbWarn)
	case "packages":
		drawOutlinedBevel(dev, gx+2, gy+4, 36, 28, wbWarn, true)
		dev.FillRect(gfx.Rect{X: float32(gx + 2), Y: float32(gy + 12), W: 36, H: 3}, wbInk)
		dev.FillRect(gfx.Rect{X: float32(gx + 17), Y: float32(gy + 4), W: 6, H: 28}, wbLight)
	case "logs":
		drawOutlinedBevel(dev, gx+4, gy+2, 32, 32, wbPaper, true)
		for row := 0; row < 4; row++ {
			dev.FillRect(gfx.Rect{X: float32(gx + 10), Y: float32(gy + 8 + row*6), W: 20, H: 2}, wbInk)
		}
	case "hardware":
		drawOutlinedBevel(dev, gx+2, gy+6, 36, 26, wbOK, true)
		dev.FillRect(gfx.Rect{X: float32(gx + 10), Y: float32(gy + 12), W: 20, H: 14}, wbInk)
		for pin := 0; pin < 4; pin++ {
			dev.FillRect(gfx.Rect{X: float32(gx + 12 + pin*5), Y: float32(gy + 2), W: 2, H: 4}, wbLight)
			dev.FillRect(gfx.Rect{X: float32(gx + 12 + pin*5), Y: float32(gy + 32), W: 2, H: 4}, wbLight)
		}
	case "system":
		drawOutlinedBevel(dev, gx+2, gy+2, 36, 32, wbTitleActive, true)
		drawBevelRect(dev, gx+8, gy+8, 24, 18, wbPaper, false)
		dev.FillRect(gfx.Rect{X: float32(gx + 12), Y: float32(gy + 12), W: 16, H: 3}, wbOK)
		dev.FillRect(gfx.Rect{X: float32(gx + 12), Y: float32(gy + 18), W: 10, H: 3}, wbWarn)
	case "fsck":
		drawOutlinedBevel(dev, gx+2, gy+2, 36, 32, wbPanelBG, true)
		dev.FillRect(gfx.Rect{X: float32(gx + 10), Y: float32(gy + 18), W: 6, H: 4}, wbOK)
		dev.FillRect(gfx.Rect{X: float32(gx + 14), Y: float32(gy + 22), W: 6, H: 4}, wbOK)
		dev.FillRect(gfx.Rect{X: float32(gx + 18), Y: float32(gy + 14), W: 10, H: 6}, wbOK)
	}
	lx := ic.X + (wbIconW-len(ic.Label)*8)/2
	if lx < ic.X+2 {
		lx = ic.X + 2
	}
	dev.FillRect(gfx.Rect{X: float32(lx - 2), Y: float32(ic.Y + 46), W: float32(len(ic.Label)*8 + 4), H: 14}, func() gfx.Color {
		if ic.Selected {
			return wbTitleActive
		}
		return wbDesktopBG
	}())
	dev.DebugText(lx, ic.Y+49, ic.Label, 1)
}

func drawDesktopMenuBar(dev gfx.Device, sw int, d DesktopSnapshot) {
	dev.FillRect(gfx.Rect{X: 0, Y: 0, W: float32(sw), H: float32(wbMenuBarH)}, wbLight)
	dev.FillRect(gfx.Rect{X: 0, Y: float32(wbMenuBarH - 2), W: float32(sw), H: 2}, wbInk)

	for _, m := range d.Menus {
		if m.Open {
			dev.FillRect(gfx.Rect{X: float32(m.Rect.X), Y: 0, W: float32(m.Rect.W), H: float32(wbMenuBarH - 2)}, wbInk)
		}
		dev.FillRect(gfx.Rect{X: float32(m.Rect.X + 6), Y: 4, W: float32(len(m.Label)*8 + 4), H: 14}, func() gfx.Color {
			if m.Open {
				return wbTitleActive
			}
			return wbLight
		}())
		dev.DebugText(m.Rect.X+8, 7, m.Label, 1)
	}

	// Open-window switcher pills in the menu bar.
	for _, pill := range d.Taskbar {
		bg := wbPanelBG
		if pill.Active {
			bg = wbTitleActive
		}
		drawOutlinedBevel(dev, pill.Rect.X, pill.Rect.Y, pill.Rect.W, pill.Rect.H, bg, !pill.Active)
		dev.DebugText(pill.Rect.X+5, pill.Rect.Y+6, truncText(pill.Label, maxInt(2, (pill.Rect.W-8)/8)), 1)
	}

	mode := "RO"
	modeCol := wbWarn
	if d.Writable {
		mode = "RW"
		modeCol = wbOK
	}
	dev.FillRect(gfx.Rect{X: float32(sw - 186), Y: 4, W: 118, H: 16}, wbPanelBG)
	dev.DebugText(sw-182, 8, "FesOS 2.0", 1)
	dev.FillRect(gfx.Rect{X: float32(sw - 96), Y: 4, W: 28, H: 16}, modeCol)
	dev.DebugText(sw-90, 8, mode, 1)

	drawOutlinedBevel(dev, d.ExitRect.X, d.ExitRect.Y, d.ExitRect.W, d.ExitRect.H, wbPanelBG, true)
	dev.DebugText(d.ExitRect.X+11, d.ExitRect.Y+6, "Exit", 1)

	// Open dropdown menu (drawn over windows).
	for _, m := range d.Menus {
		if !m.Open {
			continue
		}
		drop := desktopDropdownRect(m)
		dev.FillRect(gfx.Rect{X: float32(drop.X + 4), Y: float32(drop.Y + 4), W: float32(drop.W), H: float32(drop.H)}, gfx.RGBA(0, 0, 0, 90))
		drawOutlinedBevel(dev, drop.X, drop.Y, drop.W, drop.H, wbLight, true)
		for i, it := range m.Items {
			ir := desktopDropdownItemRect(drop, m.Items, i)
			if it.Sep {
				dev.FillRect(gfx.Rect{X: float32(ir.X + 6), Y: float32(ir.Y + 3), W: float32(ir.W - 12), H: 1}, wbShadow)
				continue
			}
			bg := wbPaper
			if it.Disabled {
				bg = wbPanelBG
			}
			dev.FillRect(gfx.Rect{X: float32(ir.X), Y: float32(ir.Y), W: float32(ir.W), H: float32(ir.H)}, bg)
			dev.DebugText(ir.X+8, ir.Y+7, truncText(it.Label, (ir.W-12)/8), 1)
		}
	}
}

func drawDesktopWindow(dev gfx.Device, ws DesktopWindowSnapshot, d DesktopSnapshot, textures map[string]gpuTexture) {
	w := &desktopWindow{
		ID: ws.ID, Kind: ws.Kind, Title: ws.Title, Tab: ws.Tab, TestPattern: ws.TestPattern,
		X: ws.X, Y: ws.Y, W: ws.W, H: ws.H, Zoomed: ws.Zoomed,
	}
	// Drop shadow.
	dev.FillRect(gfx.Rect{X: float32(w.X + 5), Y: float32(w.Y + 5), W: float32(w.W), H: float32(w.H)}, gfx.RGBA(0, 0, 0, 80))
	// Outer bevel frame.
	drawOutlinedBevel(dev, w.X, w.Y, w.W, w.H, wbPanelBG, true)

	// Titlebar.
	titleBG := wbTitleIdle
	if ws.Active {
		titleBG = wbTitleActive
	}
	tbX, tbY, tbW := w.X+wbBorder, w.Y+wbBorder, w.W-2*wbBorder
	dev.FillRect(gfx.Rect{X: float32(tbX), Y: float32(tbY), W: float32(tbW), H: float32(wbTitleBarH)}, titleBG)
	// Classic Workbench drag stripes on the active window.
	if ws.Active {
		for sy := tbY + 4; sy < tbY+wbTitleBarH-4; sy += 4 {
			dev.FillRect(gfx.Rect{X: float32(tbX + 24), Y: float32(sy), W: float32(tbW - 68), H: 1}, wbLight)
		}
	}
	// Title text pill for crisp legibility over stripes.
	titleText := truncText(ws.Title, maxInt(4, (tbW-82)/8))
	pillW := len(titleText)*8 + 10
	pillX := tbX + 28
	dev.FillRect(gfx.Rect{X: float32(pillX - 4), Y: float32(tbY + 3), W: float32(pillW), H: float32(wbTitleBarH - 6)}, titleBG)
	dev.DebugText(pillX, tbY+7, titleText, 1)

	// Close / Zoom / Depth gadgets.
	cr := winCloseRect(w)
	drawOutlinedBevel(dev, cr.X, cr.Y, cr.W, cr.H, wbPanelBG, true)
	dev.FillRect(gfx.Rect{X: float32(cr.X + 5), Y: float32(cr.Y + 5), W: 8, H: 8}, wbInk)
	dev.FillRect(gfx.Rect{X: float32(cr.X + 7), Y: float32(cr.Y + 7), W: 4, H: 4}, wbLight)

	zr := winZoomRect(w)
	drawOutlinedBevel(dev, zr.X, zr.Y, zr.W, zr.H, wbPanelBG, true)
	dev.FillRect(gfx.Rect{X: float32(zr.X + 4), Y: float32(zr.Y + 4), W: 10, H: 10}, wbInk)
	dev.FillRect(gfx.Rect{X: float32(zr.X + 5), Y: float32(zr.Y + 5), W: 5, H: 5}, wbLight)

	dr := winDepthRect(w)
	drawOutlinedBevel(dev, dr.X, dr.Y, dr.W, dr.H, wbPanelBG, true)
	dev.FillRect(gfx.Rect{X: float32(dr.X + 4), Y: float32(dr.Y + 4), W: 7, H: 7}, wbShadow)
	dev.FillRect(gfx.Rect{X: float32(dr.X + 7), Y: float32(dr.Y + 7), W: 7, H: 7}, wbLight)

	if ws.Kind == winAbout {
		body := winBodyRect(w)
		drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbPaper, false)
		for i, ln := range ws.Output {
			dev.DebugText(body.X+14, body.Y+14+i*16, ln, 1)
		}
		ok := desktopAboutOKRect(w)
		drawOutlinedBevel(dev, ok.X, ok.Y, ok.W, ok.H, wbPanelBG, true)
		dev.DebugText(ok.X+36, ok.Y+9, "OK", 1)
		return
	}

	// Toolbar buttons.
	for _, btn := range winToolbarButtons(w, d.Writable) {
		active := (ws.Kind == winSystem && btn.ID == "sys-"+ws.Tab) ||
			(ws.Kind == winPrefs && btn.ID == "prefs-"+ws.Tab) ||
			(ws.Kind == winHardware && btn.ID == "hw-"+ws.Tab) ||
			(ws.Kind == winImage && ((btn.ID == "img-fit" && !ws.ImgNative) || (btn.ID == "img-1x" && ws.ImgNative))) ||
			(ws.Kind == winFiles && btn.ID == "fm-sort" && ws.SortBySize)
		bg := wbPanelBG
		if active {
			bg = wbTitleActive
		}
		drawOutlinedBevel(dev, btn.Rect.X, btn.Rect.Y, btn.Rect.W, btn.Rect.H, bg, !active)
		dev.DebugText(btn.Rect.X+7, btn.Rect.Y+6, btn.Label, 1)
	}

	body := winBodyRect(w)
	switch ws.Kind {
	case winShell:
		drawShellWindowBody(dev, body, d)
	case winFiles:
		drawFilesWindowBody(dev, body, ws)
	case winEditor:
		drawEditorWindowBody(dev, body, ws)
	case winSystem:
		drawTextOutputBody(dev, body, ws.Output, ws.Scroll, wbPaper)
	case winFSCheck:
		drawTextOutputBody(dev, body, ws.Output, ws.Scroll, wbPaper)
	case winPrefs:
		drawPrefsWindowBody(dev, body, w, ws, d.Writable)
	case winPackages:
		drawPackagesWindowBody(dev, body, ws)
	case winLogs:
		drawLogsWindowBody(dev, body, ws)
	case winImage:
		drawImageWindowBody(dev, body, ws, textures)
	case winHardware:
		drawHardwareWindowBody(dev, body, w, ws, d)
	}

	// Status bar.
	sbY := w.Y + w.H - wbBorder - wbStatusBarH
	drawBevelRect(dev, w.X+wbBorder, sbY, w.W-2*wbBorder, wbStatusBarH, wbPanelBG, false)
	msg := ws.Status
	if ws.ErrorMsg != "" {
		msg = "ERROR: " + ws.ErrorMsg
	} else if ws.Kind == winShell {
		if d.ShellScroll > 0 {
			msg = fmt.Sprintf("scroll +%d · Ctrl-] exit", d.ShellScroll)
		} else {
			msg = "ready · local shell (no SSH/network)"
		}
	} else if ws.Kind == winFSCheck && ws.CheckTag != "" {
		msg = fmt.Sprintf("[%s] %s", ws.CheckTag, msg)
	} else if ws.Kind == winEditor && ws.Modified {
		msg = "[MOD] " + msg + " · Ctrl-S to save"
	}
	dev.DebugText(w.X+wbBorder+6, sbY+6, truncText(msg, maxInt(8, (w.W-20)/8)), 1)
	if ws.Kind != winAbout && !ws.Zoomed {
		rr := winResizeRect(w)
		drawOutlinedBevel(dev, rr.X, rr.Y, rr.W, rr.H, wbPanelBG, true)
		for g := 3; g < rr.W-2; g += 4 {
			dev.FillRect(gfx.Rect{X: float32(rr.X + rr.W - g - 1), Y: float32(rr.Y + rr.H - 4), W: 2, H: 2}, wbInk)
			dev.FillRect(gfx.Rect{X: float32(rr.X + rr.W - 4), Y: float32(rr.Y + rr.H - g - 1), W: 2, H: 2}, wbInk)
		}
	}
}

func drawShellWindowBody(dev gfx.Device, body wbRect, d DesktopSnapshot) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbTermBG, false)
	scale := 1
	charW := 8
	lineH := 13
	if body.W >= consoleCols*16+20 && body.H >= 24*18+16 {
		scale = 2
		charW = 16
		lineH = 18
	}
	tx := body.X + 8
	ty := body.Y + 6
	maxRows := maxInt(1, (body.H-12)/lineH)
	maxCols := maxInt(1, (body.W-16)/charW)
	start := 0
	if len(d.ShellLines) > maxRows {
		if d.ShellScroll > 0 {
			start = len(d.ShellLines) - maxRows
		} else if d.ShellRow >= maxRows {
			start = d.ShellRow - maxRows + 1
			if start > len(d.ShellLines)-maxRows {
				start = len(d.ShellLines) - maxRows
			}
		}
	}
	for i := 0; i < maxRows && start+i < len(d.ShellLines); i++ {
		ln := d.ShellLines[start+i]
		if ln != "" {
			dev.DebugText(tx, ty+i*lineH, truncText(ln, maxCols), scale)
		}
	}
	cursorRow := d.ShellRow - start
	if d.ShellScroll == 0 && cursorRow >= 0 && cursorRow < maxRows {
		cx := tx + d.ShellCol*charW
		cy := ty + cursorRow*lineH
		if cx+charW <= body.X+body.W-4 {
			dev.FillRect(gfx.Rect{X: float32(cx), Y: float32(cy), W: float32(charW), H: float32(8 * scale)}, wbTermCursor)
		}
	}
}

func drawFilesWindowBody(dev gfx.Device, body wbRect, ws DesktopWindowSnapshot) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbPaper, false)
	// Column header.
	dev.FillRect(gfx.Rect{X: float32(body.X + 1), Y: float32(body.Y + 1), W: float32(body.W - 2), H: 19}, wbPanelBG)
	dev.DebugText(body.X+8, body.Y+6, "Type  Name", 1)
	sizeColX := body.X + body.W - 86
	dev.DebugText(sizeColX, body.Y+6, "Size", 1)

	rowH := 18
	maxRows := maxInt(1, (body.H-22)/rowH)
	for i := 0; i < maxRows; i++ {
		idx := ws.Scroll + i
		if idx >= len(ws.Entries) {
			break
		}
		e := ws.Entries[idx]
		ry := body.Y + 21 + i*rowH
		if idx == ws.Selected {
			dev.FillRect(gfx.Rect{X: float32(body.X + 2), Y: float32(ry), W: float32(body.W - 4), H: float32(rowH)}, wbSelectBG)
		}
		tag := "FILE"
		sz := formatSizeCompact(e.Size)
		if e.IsDir {
			tag = "<DIR>"
			sz = "-"
		}
		maxName := maxInt(8, (sizeColX-body.X-62)/8)
		line := fmt.Sprintf("%-5s %s", tag, truncText(e.Name, maxName))
		dev.DebugText(body.X+8, ry+5, line, 1)
		dev.DebugText(sizeColX, ry+5, sz, 1)
	}
	if len(ws.Entries) == 0 && !ws.Busy && ws.ErrorMsg == "" {
		dev.DebugText(body.X+12, body.Y+30, "(empty directory)", 1)
	}
}

func drawEditorWindowBody(dev gfx.Device, body wbRect, ws DesktopWindowSnapshot) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbPaper, false)
	rowH := 16
	maxRows := maxInt(1, (body.H-8)/rowH)
	gutterW := 42
	if ws.HexMode {
		gutterW = 8
	}
	maxCols := maxInt(8, (body.W-gutterW-8)/8)
	if !ws.HexMode {
		dev.FillRect(gfx.Rect{X: float32(body.X + 1), Y: float32(body.Y + 1), W: float32(gutterW - 2), H: float32(body.H - 2)}, wbPanelBG)
	}
	for i := 0; i < maxRows; i++ {
		idx := ws.Scroll + i
		if idx >= len(ws.Lines) {
			break
		}
		ly := body.Y + 5 + i*rowH
		if !ws.HexMode {
			dev.DebugText(body.X+5, ly, fmt.Sprintf("%4d", idx+1), 1)
		}
		line := ws.Lines[idx]
		if !ws.HexMode && ws.HorizOff > 0 {
			if ws.HorizOff < len(line) {
				line = line[ws.HorizOff:]
			} else {
				line = ""
			}
		}
		dev.DebugText(body.X+gutterW+2, ly, truncText(line, maxCols), 1)
		if !ws.HexMode && ws.Active && idx == ws.CursorLine {
			cx := body.X + gutterW + 2 + (ws.CursorCol-ws.HorizOff)*8
			if cx >= body.X+gutterW && cx+2 < body.X+body.W {
				dev.FillRect(gfx.Rect{X: float32(cx), Y: float32(ly - 1), W: 2, H: 11}, wbTitleActive)
			}
		}
	}
}

func drawTextOutputBody(dev gfx.Device, body wbRect, lines []string, scroll int, bg gfx.Color) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, bg, false)
	rowH := 15
	maxRows := maxInt(1, (body.H-10)/rowH)
	maxCols := maxInt(8, (body.W-16)/8)
	for i := 0; i < maxRows; i++ {
		idx := scroll + i
		if idx >= len(lines) {
			break
		}
		ln := lines[idx]
		if ln != "" {
			dev.DebugText(body.X+8, body.Y+6+i*rowH, truncText(ln, maxCols), 1)
		}
	}
}

func drawPrefsWindowBody(dev gfx.Device, body wbRect, w *desktopWindow, ws DesktopWindowSnapshot, writable bool) {
	buttons := prefsActionButtons(w, writable)
	outBody := body
	if len(buttons) > 0 {
		barH := 26
		dev.FillRect(gfx.Rect{X: float32(body.X), Y: float32(body.Y), W: float32(body.W), H: float32(barH)}, wbPanelBG)
		for _, btn := range buttons {
			bg := wbPanelBG
			if btn.ID == "pa-reboot" || btn.ID == "pa-poweroff" || btn.ID == "pa-ssh-disable" || btn.ID == "pa-boot-rollback" {
				bg = wbWarn
			}
			drawOutlinedBevel(dev, btn.Rect.X, btn.Rect.Y, btn.Rect.W, btn.Rect.H, bg, true)
			dev.DebugText(btn.Rect.X+7, btn.Rect.Y+6, btn.Label, 1)
		}
		outBody.Y += barH
		outBody.H = maxInt(20, outBody.H-barH)
	}
	drawTextOutputBody(dev, outBody, ws.Output, ws.Scroll, wbPaper)
}

func drawPackagesWindowBody(dev gfx.Device, body wbRect, ws DesktopWindowSnapshot) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbPaper, false)
	dev.FillRect(gfx.Rect{X: float32(body.X + 1), Y: float32(body.Y + 1), W: float32(body.W - 2), H: 19}, wbPanelBG)
	dev.DebugText(body.X+8, body.Y+6, "Sel Core                 Version      Package ID", 1)

	rowH := 18
	maxRows := maxInt(1, (body.H-22)/rowH)
	maxCols := maxInt(8, (body.W-16)/8)
	for i := 0; i < maxRows; i++ {
		idx := ws.Scroll + i
		if idx >= len(ws.Packages) {
			break
		}
		pkg := ws.Packages[idx]
		ry := body.Y + 21 + i*rowH
		if idx == ws.Selected {
			dev.FillRect(gfx.Rect{X: float32(body.X + 2), Y: float32(ry), W: float32(body.W - 4), H: float32(rowH)}, wbSelectBG)
		}
		mark := " "
		if pkg.Selected {
			mark = "*"
		}
		line := fmt.Sprintf(" %s  %-20s %-12s %s", mark, truncText(pkg.CoreID, 20), truncText(pkg.Version, 12), pkg.PackageID)
		dev.DebugText(body.X+8, ry+5, truncText(line, maxCols), 1)
	}
	if len(ws.Packages) == 0 && !ws.Busy && ws.ErrorMsg == "" {
		dev.DebugText(body.X+12, body.Y+30, "(no installed packages)", 1)
	}
}

func drawLogsWindowBody(dev gfx.Device, body wbRect, ws DesktopWindowSnapshot) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbPaper, false)
	rowH := 15
	maxRows := maxInt(1, (body.H-10)/rowH)
	maxCols := maxInt(8, (body.W-16)/8)
	for i := 0; i < maxRows; i++ {
		idx := ws.Scroll + i
		if idx >= len(ws.Output) {
			break
		}
		ly := body.Y + 6 + i*rowH
		if ws.FindMode && idx == ws.Selected {
			dev.FillRect(gfx.Rect{X: float32(body.X + 2), Y: float32(ly - 2), W: float32(body.W - 4), H: float32(rowH)}, wbSelectBG)
		}
		ln := ws.Output[idx]
		if ln != "" {
			dev.DebugText(body.X+8, ly, truncText(ln, maxCols), 1)
		}
	}
	if len(ws.Output) == 0 && !ws.Busy && ws.ErrorMsg == "" {
		msg := "(no log lines)"
		if ws.FindMode {
			msg = "(no matching files)"
		} else if ws.Filter != "" {
			msg = fmt.Sprintf("(no lines matching %q)", ws.Filter)
		}
		dev.DebugText(body.X+12, body.Y+18, msg, 1)
	}
}

func drawImageWindowBody(dev gfx.Device, body wbRect, ws DesktopWindowSnapshot, textures map[string]gpuTexture) {
	drawBevelRect(dev, body.X, body.Y, body.W, body.H, wbTermBG, false)
	if ws.Image == nil {
		msg := ws.Status
		if ws.ErrorMsg != "" {
			msg = ws.ErrorMsg
		}
		dev.DebugText(body.X+12, body.Y+16, truncText(msg, maxInt(8, (body.W-24)/8)), 1)
		return
	}
	key := fmt.Sprintf("%s%d", desktopTexturePrefix, ws.ID)
	tex, ok := textures[key]
	if !ok {
		dev.DebugText(body.X+12, body.Y+16, "Uploading image texture...", 1)
		return
	}
	availW := float32(maxInt(1, body.W-8))
	availH := float32(maxInt(1, body.H-8))
	dw := float32(ws.ImgW)
	dh := float32(ws.ImgH)
	if dw <= 0 || dh <= 0 {
		return
	}
	var src *gfx.Rect
	if !ws.ImgNative {
		scaleW := availW / dw
		scaleH := availH / dh
		scale := scaleW
		if scaleH < scale {
			scale = scaleH
		}
		dw *= scale
		dh *= scale
	} else {
		if dw > availW {
			dw = availW
		}
		if dh > availH {
			dh = availH
		}
		if dw < float32(ws.ImgW) || dh < float32(ws.ImgH) {
			src = &gfx.Rect{X: 0, Y: 0, W: dw, H: dh}
		}
	}
	dx := float32(body.X) + (float32(body.W)-dw)/2
	dy := float32(body.Y) + (float32(body.H)-dh)/2
	dev.Draw(tex.tex, src, gfx.Rect{X: dx, Y: dy, W: dw, H: dh})
}

func drawHardwareWindowBody(dev gfx.Device, body wbRect, w *desktopWindow, ws DesktopWindowSnapshot, d DesktopSnapshot) {
	buttons := hardwareActionButtons(w, d.Writable)
	outBody := body
	if len(buttons) > 0 {
		barH := 26
		dev.FillRect(gfx.Rect{X: float32(body.X), Y: float32(body.Y), W: float32(body.W), H: float32(barH)}, wbPanelBG)
		for _, btn := range buttons {
			active := btn.ID == "hw-hdmi-pattern" && ws.TestPattern
			bg := wbPanelBG
			if active {
				bg = wbTitleActive
			} else if btn.ID == "hw-hdmi-reinit" {
				bg = wbWarn
			}
			drawOutlinedBevel(dev, btn.Rect.X, btn.Rect.Y, btn.Rect.W, btn.Rect.H, bg, !active)
			dev.DebugText(btn.Rect.X+7, btn.Rect.Y+6, btn.Label, 1)
		}
		outBody.Y += barH
		outBody.H = maxInt(20, outBody.H-barH)
	}
	if ws.Tab == "hdmi" && ws.TestPattern {
		drawBevelRect(dev, outBody.X, outBody.Y, outBody.W, outBody.H, wbTermBG, false)
		bars := []gfx.Color{
			gfx.RGB(235, 235, 235),
			gfx.RGB(235, 235, 16),
			gfx.RGB(16, 235, 235),
			gfx.RGB(16, 235, 16),
			gfx.RGB(235, 16, 235),
			gfx.RGB(235, 16, 16),
			gfx.RGB(16, 16, 235),
			gfx.RGB(20, 20, 24),
		}
		pw := outBody.W - 4
		ph := maxInt(20, (outBody.H-4)*3/4)
		bw := maxInt(1, pw/len(bars))
		for i, c := range bars {
			bx := outBody.X + 2 + i*bw
			wBar := bw
			if i == len(bars)-1 {
				wBar = outBody.X + outBody.W - 2 - bx
			}
			dev.FillRect(gfx.Rect{X: float32(bx), Y: float32(outBody.Y + 2), W: float32(wBar), H: float32(ph)}, c)
		}
		// Grayscale ramp along the bottom quarter.
		ry := outBody.Y + 2 + ph
		rh := maxInt(8, outBody.Y+outBody.H-2-ry)
		steps := 16
		sw := maxInt(1, pw/steps)
		for i := 0; i < steps; i++ {
			v := uint8(i * 17)
			sx := outBody.X + 2 + i*sw
			wStep := sw
			if i == steps-1 {
				wStep = outBody.X + outBody.W - 2 - sx
			}
			dev.FillRect(gfx.Rect{X: float32(sx), Y: float32(ry), W: float32(wStep), H: float32(rh)}, gfx.RGB(v, v, v))
		}
		// Center crosshair + resolution label.
		cx := outBody.X + outBody.W/2
		cy := outBody.Y + outBody.H/2
		dev.FillRect(gfx.Rect{X: float32(cx - 20), Y: float32(cy), W: 40, H: 1}, wbInk)
		dev.FillRect(gfx.Rect{X: float32(cx), Y: float32(cy - 20), W: 1, H: 40}, wbInk)
		label := fmt.Sprintf("Display Test Pattern · %dx%d", d.ScreenW, d.ScreenH)
		lw := len(label)*8 + 16
		lx := outBody.X + (outBody.W-lw)/2
		dev.FillRect(gfx.Rect{X: float32(lx), Y: float32(outBody.Y + 12), W: float32(lw), H: 20}, wbInk)
		dev.DebugText(lx+8, outBody.Y+18, label, 1)
		return
	}
	if ws.Tab == "usb" {
		testerH := 76
		if outBody.H > testerH+30 {
			drawBevelRect(dev, outBody.X, outBody.Y, outBody.W, testerH, wbPanelBG, false)
			lastPad := d.LastPadCmd
			if lastPad == "" {
				lastPad = "(none)"
			}
			line1 := fmt.Sprintf("Input Tester  Cursor: (%d, %d)  LMB=%t  Last Pad: %s", d.CursorX, d.CursorY, d.LeftDown, lastPad)
			dev.DebugText(outBody.X+8, outBody.Y+8, truncText(line1, maxInt(8, (outBody.W-16)/8)), 1)
			if len(d.Pads) == 0 {
				dev.DebugText(outBody.X+8, outBody.Y+28, "Pads: (none connected)", 1)
			} else {
				for i, pl := range d.Pads {
					if i >= 2 {
						break
					}
					dev.DebugText(outBody.X+8, outBody.Y+26+i*15, truncText(pl, maxInt(8, (outBody.W-16)/8)), 1)
				}
			}
			legend := "Pad: D-Pad Move/OSK · A Click/Key · B Back · LB/RB Win/123 · X Zoom/Bksp · Y Menu/OK"
			dev.DebugText(outBody.X+8, outBody.Y+testerH-16, truncText(legend, maxInt(8, (outBody.W-16)/8)), 1)
			outBody.Y += testerH + 2
			outBody.H = maxInt(20, outBody.H-testerH-2)
		}
	}
	drawTextOutputBody(dev, outBody, ws.Output, ws.Scroll, wbPaper)
}

func drawDesktopPrompt(dev gfx.Device, sw, sh int, p *DesktopPromptSnapshot) {
	box, okBtn, cancelBtn := desktopPromptRects(sw, sh, p.ConfirmOnly)
	dev.FillRect(gfx.Rect{X: float32(box.X + 5), Y: float32(box.Y + 5), W: float32(box.W), H: float32(box.H)}, gfx.RGBA(0, 0, 0, 100))
	drawOutlinedBevel(dev, box.X, box.Y, box.W, box.H, wbPanelBG, true)
	dev.FillRect(gfx.Rect{X: float32(box.X + 3), Y: float32(box.Y + 3), W: float32(box.W - 6), H: 20}, wbTitleActive)
	dev.DebugText(box.X+10, box.Y+9, truncText(p.Title, (box.W-20)/8), 1)

	if p.ConfirmOnly {
		dev.DebugText(box.X+14, box.Y+48, truncText("Press Enter / A / Confirm, or Esc / B / Cancel.", (box.W-28)/8), 1)
		drawOutlinedBevel(dev, okBtn.X, okBtn.Y, okBtn.W, okBtn.H, wbWarn, true)
		dev.DebugText(okBtn.X+10, okBtn.Y+8, "Confirm", 1)
	} else {
		inX, inY, inW, inH := box.X+14, box.Y+32, box.W-28, 26
		drawBevelRect(dev, inX, inY, inW, inH, wbPaper, false)
		dev.DebugText(inX+6, inY+9, truncText(p.Value, (inW-12)/8), 1)
		cx := inX + 6 + p.Cursor*8
		if cx < inX+inW-4 {
			dev.FillRect(gfx.Rect{X: float32(cx), Y: float32(inY + 6), W: 2, H: 14}, wbTitleActive)
		}
		keys := desktopPromptOSKKeys(box, p.OSKRows)
		maxKeyBottom := inY + inH
		for _, kr := range keys {
			bg := wbPanelBG
			if kr.Key.Focus {
				bg = wbTitleActive
			} else if kr.Key.ID == "done" {
				bg = wbOK
			}
			drawOutlinedBevel(dev, kr.Rect.X, kr.Rect.Y, kr.Rect.W, kr.Rect.H, bg, !kr.Key.Focus)
			lbl := truncText(kr.Key.Label, maxInt(1, (kr.Rect.W-4)/8))
			tx := kr.Rect.X + maxInt(2, (kr.Rect.W-len(lbl)*8)/2)
			ty := kr.Rect.Y + maxInt(1, (kr.Rect.H-8)/2)
			dev.DebugText(tx, ty, lbl, 1)
			if b := kr.Rect.Y + kr.Rect.H; b > maxKeyBottom {
				maxKeyBottom = b
			}
		}
		hintY := okBtn.Y - 14
		if hintY > maxKeyBottom+2 {
			dev.DebugText(box.X+14, hintY, truncText("D-Pad Key · A Type · X Bksp · LB/RB 123 · Y OK · B Cancel", (box.W-28)/8), 1)
		}
		drawOutlinedBevel(dev, okBtn.X, okBtn.Y, okBtn.W, okBtn.H, wbPanelBG, true)
		dev.DebugText(okBtn.X+30, okBtn.Y+8, "OK", 1)
	}
	drawOutlinedBevel(dev, cancelBtn.X, cancelBtn.Y, cancelBtn.W, cancelBtn.H, wbPanelBG, true)
	dev.DebugText(cancelBtn.X+14, cancelBtn.Y+8, "Cancel", 1)
}

var amigaCursorRows = []string{
	"X",
	"XX",
	"XOX",
	"XOOX",
	"XOOOX",
	"XOOOOX",
	"XOOOOOX",
	"XOOOOOOX",
	"XOOOOOOOX",
	"XOOOOXXXXX",
	"XOXOOX",
	"XX XOOX",
	"X  XOOX",
	"    XOOX",
	"    XOOX",
	"     XX",
}

func drawAmigaCursor(dev gfx.Device, cx, cy int) {
	orange := gfx.RGB(232, 118, 42)
	for ry, row := range amigaCursorRows {
		for rx := 0; rx < len(row); rx++ {
			switch row[rx] {
			case 'X':
				dev.FillRect(gfx.Rect{X: float32(cx + rx), Y: float32(cy + ry), W: 1, H: 1}, wbInk)
			case 'O':
				dev.FillRect(gfx.Rect{X: float32(cx + rx), Y: float32(cy + ry), W: 1, H: 1}, orange)
			}
		}
	}
}

func truncText(s string, maxChars int) string {
	s = strings.TrimRight(s, "\r")
	if maxChars <= 0 {
		return ""
	}
	if len(s) <= maxChars {
		return s
	}
	if maxChars <= 2 {
		return s[:maxChars]
	}
	return s[:maxChars-1] + "~"
}
