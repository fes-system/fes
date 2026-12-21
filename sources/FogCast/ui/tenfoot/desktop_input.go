package tenfoot

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

func winRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X, Y: w.Y, W: w.W, H: w.H}
}

func winCloseRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + wbBorder + 2, Y: w.Y + wbBorder + 2, W: 18, H: wbTitleBarH - 4}
}

func winDepthRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + w.W - wbBorder - 20, Y: w.Y + wbBorder + 2, W: 18, H: wbTitleBarH - 4}
}

func winZoomRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + w.W - wbBorder - 41, Y: w.Y + wbBorder + 2, W: 18, H: wbTitleBarH - 4}
}

func winTitleRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + wbBorder + 22, Y: w.Y + wbBorder, W: w.W - 2*wbBorder - 65, H: wbTitleBarH}
}

func winBodyRect(w *desktopWindow) wbRect {
	top := w.Y + wbBorder + wbTitleBarH
	bottom := w.Y + w.H - wbBorder
	if w.Kind != winAbout {
		top += wbToolbarH
		bottom -= wbStatusBarH
	}
	return wbRect{
		X: w.X + wbBorder + 2,
		Y: top + 2,
		W: maxInt(40, w.W-2*wbBorder-4),
		H: maxInt(20, bottom-top-4),
	}
}

func winToolbarRect(w *desktopWindow) wbRect {
	return wbRect{
		X: w.X + wbBorder,
		Y: w.Y + wbBorder + wbTitleBarH,
		W: w.W - 2*wbBorder,
		H: wbToolbarH,
	}
}

func winToolbarButtons(w *desktopWindow, writable bool) []desktopButton {
	bar := winToolbarRect(w)
	var defs [][2]string
	switch w.Kind {
	case winShell:
		defs = [][2]string{
			{"sh-ls", "ls"},
			{"sh-df", "df"},
			{"sh-status", "status"},
			{"sh-net", "net"},
			{"sh-fsck", "fsck"},
			{"sh-clear", "clear"},
			{"sh-up", "Up"},
			{"sh-down", "Down"},
		}
	case winFiles:
		defs = [][2]string{
			{"fm-up", ".."},
			{"fm-refresh", "Refresh"},
			{"fm-shell", "Shell Here"},
		}
		if writable {
			defs = append(defs,
				[2]string{"fm-mkdir", "New Dir"},
				[2]string{"fm-copy", "Copy"},
				[2]string{"fm-del", "Delete"},
				[2]string{"fm-unzip", "Unzip"},
			)
		}
	case winEditor:
		defs = [][2]string{
			{"ed-save", "Save"},
			{"ed-reload", "Reload"},
			{"ed-hex", "Hex/Text"},
		}
	case winSystem:
		defs = [][2]string{
			{"sys-system", "System"},
			{"sys-storage", "Storage"},
			{"sys-network", "Network"},
			{"sys-hardware", "Hardware"},
			{"sys-boot", "Boot/SSH"},
			{"sys-refresh", "Refresh"},
			{"sys-sync", "Sync"},
			{"sys-shot", "Shot"},
		}
	case winFSCheck:
		defs = [][2]string{
			{"ck-all", "Check All"},
			{"ck-fat", "Check FAT"},
			{"ck-ext4", "Check ext4"},
		}
		if writable {
			defs = append(defs, [2]string{"ck-fix", "Fix FAT"})
		}
	default:
		return nil
	}

	out := make([]desktopButton, 0, len(defs))
	x := bar.X + 4
	y := bar.Y + 3
	h := bar.H - 6
	for _, d := range defs {
		bw := len(d[1])*8 + 16
		if bw < 36 {
			bw = 36
		}
		if x+bw > bar.X+bar.W-4 {
			break
		}
		out = append(out, desktopButton{
			ID:    d[0],
			Label: d[1],
			Rect:  wbRect{X: x, Y: y, W: bw, H: h},
		})
		x += bw + 4
	}
	return out
}

func desktopAboutOKRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + w.W/2 - 44, Y: w.Y + w.H - 42, W: 88, H: 26}
}

func desktopPromptRects(sw, sh int) (box, okBtn, cancelBtn wbRect) {
	pw, ph := 440, 128
	if pw > sw-24 {
		pw = sw - 24
	}
	box = wbRect{X: (sw - pw) / 2, Y: (sh - ph) / 2, W: pw, H: ph}
	okBtn = wbRect{X: box.X + box.W - 180, Y: box.Y + box.H - 36, W: 76, H: 24}
	cancelBtn = wbRect{X: box.X + box.W - 94, Y: box.Y + box.H - 36, W: 76, H: 24}
	return box, okBtn, cancelBtn
}

func desktopIconRect(ic desktopIcon) wbRect {
	return wbRect{X: ic.X, Y: ic.Y, W: wbIconW, H: wbIconH}
}

// FeedDesktopMouseDelta applies relative USB/BT mouse motion and button state
// while the Workbench Desktop OS view is open.
func (a *App) FeedDesktopMouseDelta(dx, dy int, buttons uint8, now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.console.open || !a.console.desktop.initialized {
		return
	}
	a.noteActivityLocked(now)
	d := &a.console.desktop
	d.cursorVis = true
	nx := d.cursorX + dx
	ny := d.cursorY + dy
	if nx < 0 {
		nx = 0
	} else if nx >= d.screenW {
		nx = d.screenW - 1
	}
	if ny < 0 {
		ny = 0
	} else if ny >= d.screenH {
		ny = d.screenH - 1
	}
	d.cursorX = nx
	d.cursorY = ny
	if d.leftDown && d.dragWinID != 0 {
		a.updateDragLocked(nx, ny)
	}
	newLeft := buttons&1 != 0
	if newLeft != d.leftDown {
		d.leftDown = newLeft
		if newLeft {
			a.desktopLeftDownLocked(nx, ny, now)
		} else {
			d.dragWinID = 0
		}
	}
}

// PointerButtonFrom handles SDL/LinuxFB left mouse button press and release
// coordinates when the Workbench Desktop OS view is open.
func (a *App) PointerButtonFrom(id, x, y, button int, down bool, now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	if !a.console.open || !a.console.desktop.initialized {
		if down && button == 1 {
			a.mu.Unlock()
			a.PointerClickFrom(id, x, y, now)
			a.mu.Lock()
		}
		return
	}
	if button != 1 {
		return
	}
	d := &a.console.desktop
	d.cursorVis = true
	d.cursorX = clampInt(x, 0, maxInt(0, d.screenW-1))
	d.cursorY = clampInt(y, 0, maxInt(0, d.screenH-1))
	d.leftDown = down
	if down {
		a.desktopLeftDownLocked(d.cursorX, d.cursorY, now)
	} else {
		d.dragWinID = 0
	}
}

func (a *App) desktopPointerMoveLocked(x, y int) {
	d := &a.console.desktop
	if !d.initialized {
		return
	}
	d.cursorVis = true
	d.cursorX = clampInt(x, 0, maxInt(0, d.screenW-1))
	d.cursorY = clampInt(y, 0, maxInt(0, d.screenH-1))
	if d.leftDown && d.dragWinID != 0 {
		a.updateDragLocked(d.cursorX, d.cursorY)
	}
}

func (a *App) updateDragLocked(x, y int) {
	d := &a.console.desktop
	w, _ := a.findWindowLocked(d.dragWinID)
	if w == nil || w.Zoomed {
		return
	}
	w.X = x - d.dragOffX
	w.Y = y - d.dragOffY
	a.clampWindowLocked(w)
}

func (a *App) isDoubleClickLocked(target string, x, y int, now time.Time) bool {
	d := &a.console.desktop
	dx := x - d.lastClickX
	dy := y - d.lastClickY
	dt := now.Sub(d.lastClickAt)
	isDouble := target != "" && target == d.lastClickTarget && dt >= 0 && dt <= wbDoubleClickMS*time.Millisecond && dx*dx+dy*dy <= 144
	d.lastClickAt = now
	d.lastClickX = x
	d.lastClickY = y
	d.lastClickTarget = target
	return isDouble
}

func (a *App) desktopLeftDownLocked(x, y int, now time.Time) {
	d := &a.console.desktop

	// 1. Inline prompt modal captures clicks first.
	if d.prompt != nil {
		_, okBtn, cancelBtn := desktopPromptRects(d.screenW, d.screenH)
		if okBtn.contains(x, y) {
			a.runPromptConfirmLocked(now)
		} else if cancelBtn.contains(x, y) {
			d.prompt = nil
		}
		return
	}

	// 2. Open menu dropdown.
	menus, exitRect := a.desktopMenusLocked()
	if d.openMenu != "" {
		for _, m := range menus {
			if !m.Open {
				continue
			}
			drop := desktopDropdownRect(m)
			if drop.contains(x, y) {
				for idx, it := range m.Items {
					if it.Sep || it.Disabled {
						continue
					}
					if desktopDropdownItemRect(drop, m.Items, idx).contains(x, y) {
						d.openMenu = ""
						a.runMenuActionLocked(it.ID, now)
						return
					}
				}
				return
			}
		}
	}

	// 3. Top menu bar.
	if y < wbMenuBarH {
		if exitRect.contains(x, y) {
			a.closeConsoleLocked()
			return
		}
		for _, m := range menus {
			if m.Rect.contains(x, y) {
				if d.openMenu == m.ID {
					d.openMenu = ""
				} else {
					d.openMenu = m.ID
				}
				return
			}
		}
		d.openMenu = ""
		return
	}
	d.openMenu = ""

	// 4. Windows front-to-back.
	for i := len(d.windows) - 1; i >= 0; i-- {
		w := d.windows[i]
		if !winRect(w).contains(x, y) {
			continue
		}
		a.bringToFrontLocked(w.ID)
		if winCloseRect(w).contains(x, y) {
			a.closeDesktopWindowLocked(w.ID)
			return
		}
		if winZoomRect(w).contains(x, y) {
			a.toggleZoomWindowLocked(w.ID)
			return
		}
		if winDepthRect(w).contains(x, y) {
			a.sendToBackLocked(w.ID)
			return
		}
		if winTitleRect(w).contains(x, y) {
			d.dragWinID = w.ID
			d.dragOffX = x - w.X
			d.dragOffY = y - w.Y
			return
		}
		if w.Kind == winAbout {
			if desktopAboutOKRect(w).contains(x, y) {
				a.closeDesktopWindowLocked(w.ID)
			}
			return
		}
		for _, btn := range winToolbarButtons(w, a.desktopWritableLocked()) {
			if btn.Rect.contains(x, y) {
				a.runWindowButtonLocked(w, btn.ID, now)
				return
			}
		}
		if winBodyRect(w).contains(x, y) {
			a.clickWindowBodyLocked(w, x, y, now)
		}
		return
	}

	// 5. Desktop icons.
	for _, ic := range d.icons {
		if desktopIconRect(ic).contains(x, y) {
			d.selectedIco = ic.ID
			if a.isDoubleClickLocked("ico:"+ic.ID, x, y, now) {
				a.activateDesktopIconLocked(ic)
			}
			return
		}
	}
	d.selectedIco = ""
}

func (a *App) activateDesktopIconLocked(ic desktopIcon) {
	switch ic.Kind {
	case "drive":
		a.openDesktopWindowLocked(winFiles, ic.Path)
	case "shell":
		a.openDesktopWindowLocked(winShell, "")
	case "system":
		a.openDesktopWindowLocked(winSystem, "")
	case "fsck":
		a.openDesktopWindowLocked(winFSCheck, "")
	}
}

func (a *App) runMenuActionLocked(id string, now time.Time) {
	switch id {
	case "wb-about":
		a.openDesktopWindowLocked(winAbout, "")
	case "wb-refresh":
		a.desktopWritableLocked()
		for _, w := range a.console.desktop.windows {
			switch w.Kind {
			case winFiles:
				a.loadFilesWindowLocked(w.ID, w.Path)
			case winSystem:
				a.loadSystemTabLocked(w.ID, w.Tab)
			}
		}
		a.setDesktopToastLocked("Desktop refreshed", now)
	case "wb-cascade":
		a.cascadeWindowsLocked()
	case "wb-exit":
		a.closeConsoleLocked()
	case "win-shell":
		a.openDesktopWindowLocked(winShell, "")
	case "win-files-root":
		a.openDesktopWindowLocked(winFiles, "/")
	case "win-files-data3":
		a.openDesktopWindowLocked(winFiles, "/fesdata3")
	case "win-system":
		a.openDesktopWindowLocked(winSystem, "")
	case "win-fsck":
		a.openDesktopWindowLocked(winFSCheck, "")
	case "win-close":
		if active := a.activeWindowLocked(); active != nil {
			a.closeDesktopWindowLocked(active.ID)
		}
	case "tool-screenshot":
		a.runQuickToolLocked("screenshot /FES/SCREEN.PNG", "Screenshot", now)
	case "tool-sync":
		a.runQuickToolLocked("sync", "Sync", now)
	case "tool-boot-linux":
		a.runQuickToolLocked("boot switch linux", "Boot -> Linux", now)
	case "tool-reboot":
		a.runQuickToolLocked("reboot", "Reboot", now)
	}
}

func (a *App) runWindowButtonLocked(w *desktopWindow, btnID string, now time.Time) {
	switch btnID {
	case "sh-ls":
		a.sendShellCommandLocked("ls -l\r")
	case "sh-df":
		a.sendShellCommandLocked("df\r")
	case "sh-status":
		a.sendShellCommandLocked("status\r")
	case "sh-net":
		a.sendShellCommandLocked("net status\r")
	case "sh-fsck":
		a.sendShellCommandLocked("fsck\r")
	case "sh-clear":
		a.sendShellCommandLocked("clear\r")
	case "sh-up":
		a.scrollConsoleLocked(5)
	case "sh-down":
		a.scrollConsoleLocked(-5)
	case "fm-up":
		parent := path.Dir(cleanDesktopPath(w.Path))
		a.loadFilesWindowLocked(w.ID, parent)
	case "fm-refresh":
		a.loadFilesWindowLocked(w.ID, w.Path)
	case "fm-shell":
		a.openDesktopWindowLocked(winShell, "")
		a.sendShellCommandLocked(fmt.Sprintf("cd %q\r", w.Path))
	case "fm-mkdir":
		a.console.desktop.prompt = &desktopPrompt{Kind: "mkdir", Title: "New directory name:", Path: w.Path}
	case "fm-copy":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			if !e.IsDir {
				src := joinDesktopPath(w.Path, e.Name)
				a.console.desktop.prompt = &desktopPrompt{Kind: "copy", Title: "Copy " + e.Name + " to:", Path: src, Value: src + ".BAK", Cursor: len(src) + 4}
			}
		}
	case "fm-del":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			target := joinDesktopPath(w.Path, e.Name)
			val := ""
			if e.IsDir {
				val = "dir"
			}
			a.console.desktop.prompt = &desktopPrompt{Kind: "delete", Title: "Delete " + e.Name + "? (Enter to confirm)", Path: target, Value: val, Cursor: len(val)}
		}
	case "fm-unzip":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			if !e.IsDir && strings.HasSuffix(strings.ToLower(e.Name), ".zip") {
				src := joinDesktopPath(w.Path, e.Name)
				a.console.desktop.prompt = &desktopPrompt{Kind: "unzip", Title: "Extract zip to directory:", Path: src, Value: w.Path, Cursor: len(w.Path)}
			} else {
				a.setDesktopToastLocked("Select a .zip file first", now)
			}
		}
	case "ed-save":
		a.saveEditorWindowLocked(w.ID, now)
	case "ed-reload":
		a.loadEditorWindowLocked(w.ID, w.FilePath)
	case "ed-hex":
		if !w.Binary {
			w.HexMode = !w.HexMode
			w.Scroll = 0
		}
	case "sys-system":
		a.loadSystemTabLocked(w.ID, "system")
	case "sys-storage":
		a.loadSystemTabLocked(w.ID, "storage")
	case "sys-network":
		a.loadSystemTabLocked(w.ID, "network")
	case "sys-hardware":
		a.loadSystemTabLocked(w.ID, "hardware")
	case "sys-boot":
		a.loadSystemTabLocked(w.ID, "boot")
	case "sys-refresh":
		a.loadSystemTabLocked(w.ID, w.Tab)
	case "sys-sync":
		a.runQuickToolLocked("sync", "Sync", now)
	case "sys-shot":
		a.runQuickToolLocked("screenshot /FES/SCREEN.PNG", "Screenshot", now)
	case "ck-all":
		a.runFSCheckLocked(w.ID, "fsck")
	case "ck-fat":
		a.runFSCheckLocked(w.ID, "fsck fat")
	case "ck-ext4":
		a.runFSCheckLocked(w.ID, "fsck ext4")
	case "ck-fix":
		a.runFSCheckLocked(w.ID, "fsck -y fat")
	}
}

func (a *App) clickWindowBodyLocked(w *desktopWindow, x, y int, now time.Time) {
	body := winBodyRect(w)
	switch w.Kind {
	case winFiles:
		rowH := 18
		headerH := 20
		if y < body.Y+headerH {
			return
		}
		row := (y - body.Y - headerH) / rowH
		idx := w.Scroll + row
		if idx < 0 || idx >= len(w.Entries) {
			return
		}
		w.Selected = idx
		e := w.Entries[idx]
		target := fmt.Sprintf("fm:%d:%s", w.ID, e.Name)
		if a.isDoubleClickLocked(target, x, y, now) {
			full := joinDesktopPath(w.Path, e.Name)
			if e.IsDir {
				a.loadFilesWindowLocked(w.ID, full)
			} else {
				a.openDesktopWindowLocked(winEditor, full)
			}
		}
	case winEditor:
		if w.HexMode || len(w.Lines) == 0 {
			return
		}
		rowH := 16
		charW := 8
		lineIdx := w.Scroll + (y-body.Y-4)/rowH
		if lineIdx < 0 {
			lineIdx = 0
		}
		if lineIdx >= len(w.Lines) {
			lineIdx = len(w.Lines) - 1
		}
		colIdx := w.HorizOff + maxInt(0, (x-body.X-44)/charW)
		if colIdx > len(w.Lines[lineIdx]) {
			colIdx = len(w.Lines[lineIdx])
		}
		w.CursorLine = lineIdx
		w.CursorCol = colIdx
	}
}

func (a *App) sendShellCommandLocked(cmd string) {
	if a.console.io == nil {
		return
	}
	a.console.scrollOffset = 0
	a.console.io.feed([]byte(cmd))
}

// HandleDesktopEscape closes an open menu or inline prompt before exiting the
// Workbench Desktop back to Tenfoot.
func (a *App) HandleDesktopEscape(now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.noteActivityLocked(now)
	if !a.console.open {
		return
	}
	d := &a.console.desktop
	if d.prompt != nil {
		d.prompt = nil
		return
	}
	if d.openMenu != "" {
		d.openMenu = ""
		return
	}
	a.closeConsoleLocked()
}

func (a *App) routeDesktopBytesLocked(b []byte, now time.Time) (shellFeed []byte) {
	d := &a.console.desktop
	if !d.initialized {
		return b
	}
	active := a.activeWindowLocked()
	if d.prompt == nil && (active == nil || active.Kind == winShell) {
		a.console.scrollOffset = 0
		return b
	}

	// Parse minimal CSI sequences for arrows/Home/End/Delete/PgUp/PgDn.
	for _, ch := range b {
		if d.escState == 1 {
			if ch == '[' {
				d.escState = 2
				d.escBuf = d.escBuf[:0]
			} else {
				d.escState = 0
			}
			continue
		}
		if d.escState == 2 {
			if ch >= 0x40 && ch <= 0x7e {
				seq := string(d.escBuf)
				d.escState = 0
				d.escBuf = d.escBuf[:0]
				a.handleDesktopCSILocked(active, ch, seq)
			} else if len(d.escBuf) < 12 {
				d.escBuf = append(d.escBuf, ch)
			} else {
				d.escState = 0
				d.escBuf = d.escBuf[:0]
			}
			continue
		}
		if ch == 0x1b {
			d.escState = 1
			continue
		}
		if d.prompt != nil {
			a.handlePromptKeyLocked(ch, now)
			continue
		}
		if active == nil {
			continue
		}
		switch active.Kind {
		case winFiles:
			a.handleFilesKeyLocked(active, ch)
		case winEditor:
			a.handleEditorKeyLocked(active, ch, now)
		case winAbout:
			if ch == '\r' || ch == '\n' {
				a.closeDesktopWindowLocked(active.ID)
			}
		}
	}
	return nil
}

func (a *App) handleDesktopCSILocked(w *desktopWindow, final byte, param string) {
	if a.console.desktop.prompt != nil {
		p := a.console.desktop.prompt
		switch final {
		case 'C':
			if p.Cursor < len(p.Value) {
				p.Cursor++
			}
		case 'D':
			if p.Cursor > 0 {
				p.Cursor--
			}
		case 'H':
			p.Cursor = 0
		case 'F':
			p.Cursor = len(p.Value)
		case '~':
			if param == "3" && p.Cursor < len(p.Value) {
				p.Value = p.Value[:p.Cursor] + p.Value[p.Cursor+1:]
			}
		}
		return
	}
	if w == nil {
		return
	}
	switch w.Kind {
	case winFiles:
		switch final {
		case 'A':
			if w.Selected > 0 {
				w.Selected--
				if w.Selected < w.Scroll {
					w.Scroll = w.Selected
				}
			}
		case 'B':
			if w.Selected+1 < len(w.Entries) {
				w.Selected++
				vis := maxInt(1, (winBodyRect(w).H-20)/18)
				if w.Selected >= w.Scroll+vis {
					w.Scroll = w.Selected - vis + 1
				}
			}
		}
	case winEditor:
		if w.HexMode {
			if final == 'A' && w.Scroll > 0 {
				w.Scroll--
			} else if final == 'B' && w.Scroll+1 < len(w.RawHex) {
				w.Scroll++
			}
			return
		}
		if len(w.Lines) == 0 {
			return
		}
		switch final {
		case 'A':
			if w.CursorLine > 0 {
				w.CursorLine--
				if w.CursorCol > len(w.Lines[w.CursorLine]) {
					w.CursorCol = len(w.Lines[w.CursorLine])
				}
			}
		case 'B':
			if w.CursorLine+1 < len(w.Lines) {
				w.CursorLine++
				if w.CursorCol > len(w.Lines[w.CursorLine]) {
					w.CursorCol = len(w.Lines[w.CursorLine])
				}
			}
		case 'C':
			if w.CursorCol < len(w.Lines[w.CursorLine]) {
				w.CursorCol++
			}
		case 'D':
			if w.CursorCol > 0 {
				w.CursorCol--
			}
		case 'H':
			w.CursorCol = 0
		case 'F':
			w.CursorCol = len(w.Lines[w.CursorLine])
		case '~':
			if param == "3" && w.Loaded && !w.Binary && !w.Truncated && a.desktopWritableLocked() {
				ln := w.Lines[w.CursorLine]
				if w.CursorCol < len(ln) {
					w.Lines[w.CursorLine] = ln[:w.CursorCol] + ln[w.CursorCol+1:]
					w.Modified = true
					w.EditRev++
				} else if w.CursorLine+1 < len(w.Lines) {
					w.Lines[w.CursorLine] = ln + w.Lines[w.CursorLine+1]
					w.Lines = append(w.Lines[:w.CursorLine+1], w.Lines[w.CursorLine+2:]...)
					w.Modified = true
					w.EditRev++
				}
			} else if param == "5" {
				w.CursorLine = maxInt(0, w.CursorLine-10)
			} else if param == "6" {
				w.CursorLine = minInt(len(w.Lines)-1, w.CursorLine+10)
			}
		}
		ensureEditorCursorVisible(w)
	case winSystem, winFSCheck:
		switch final {
		case 'A':
			if w.Scroll > 0 {
				w.Scroll--
			}
		case 'B':
			if w.Scroll+1 < len(w.Output) {
				w.Scroll++
			}
		}
	}
}

func (a *App) handlePromptKeyLocked(ch byte, now time.Time) {
	p := a.console.desktop.prompt
	if p == nil {
		return
	}
	switch ch {
	case '\r', '\n':
		a.runPromptConfirmLocked(now)
	case 0x08, 0x7f:
		if p.Cursor > 0 {
			p.Value = p.Value[:p.Cursor-1] + p.Value[p.Cursor:]
			p.Cursor--
		}
	case 0x03: // Ctrl-C
		a.console.desktop.prompt = nil
	default:
		if ch >= 0x20 && ch <= 0x7e && len(p.Value) < 120 {
			p.Value = p.Value[:p.Cursor] + string(ch) + p.Value[p.Cursor:]
			p.Cursor++
		}
	}
}

func (a *App) handleFilesKeyLocked(w *desktopWindow, ch byte) {
	switch ch {
	case '\r', '\n':
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			full := joinDesktopPath(w.Path, e.Name)
			if e.IsDir {
				a.loadFilesWindowLocked(w.ID, full)
			} else {
				a.openDesktopWindowLocked(winEditor, full)
			}
		}
	case 0x08, 0x7f:
		a.loadFilesWindowLocked(w.ID, path.Dir(cleanDesktopPath(w.Path)))
	case 'r', 'R':
		a.loadFilesWindowLocked(w.ID, w.Path)
	}
}

func (a *App) handleEditorKeyLocked(w *desktopWindow, ch byte, now time.Time) {
	if ch == 0x13 { // Ctrl-S
		a.saveEditorWindowLocked(w.ID, now)
		return
	}
	if !w.Loaded || w.HexMode || w.Binary || w.Truncated || !a.desktopWritableLocked() {
		return
	}
	if len(w.Lines) == 0 {
		w.Lines = []string{""}
	}
	ln := w.Lines[w.CursorLine]
	if w.CursorCol > len(ln) {
		w.CursorCol = len(ln)
	}
	switch ch {
	case '\r', '\n':
		left := ln[:w.CursorCol]
		right := ln[w.CursorCol:]
		w.Lines[w.CursorLine] = left
		next := make([]string, len(w.Lines)+1)
		copy(next, w.Lines[:w.CursorLine+1])
		next[w.CursorLine+1] = right
		copy(next[w.CursorLine+2:], w.Lines[w.CursorLine+1:])
		w.Lines = next
		w.CursorLine++
		w.CursorCol = 0
		w.Modified = true
		w.EditRev++
	case 0x08, 0x7f:
		if w.CursorCol > 0 {
			w.Lines[w.CursorLine] = ln[:w.CursorCol-1] + ln[w.CursorCol:]
			w.CursorCol--
			w.Modified = true
			w.EditRev++
		} else if w.CursorLine > 0 {
			prev := w.Lines[w.CursorLine-1]
			w.CursorCol = len(prev)
			w.Lines[w.CursorLine-1] = prev + ln
			w.Lines = append(w.Lines[:w.CursorLine], w.Lines[w.CursorLine+1:]...)
			w.CursorLine--
			w.Modified = true
			w.EditRev++
		}
	case '\t':
		w.Lines[w.CursorLine] = ln[:w.CursorCol] + "  " + ln[w.CursorCol:]
		w.CursorCol += 2
		w.Modified = true
		w.EditRev++
	default:
		if ch >= 0x20 && ch <= 0x7e {
			w.Lines[w.CursorLine] = ln[:w.CursorCol] + string(ch) + ln[w.CursorCol:]
			w.CursorCol++
			w.Modified = true
			w.EditRev++
		}
	}
	ensureEditorCursorVisible(w)
}

func ensureEditorCursorVisible(w *desktopWindow) {
	body := winBodyRect(w)
	visRows := maxInt(1, (body.H-8)/16)
	if w.CursorLine < w.Scroll {
		w.Scroll = w.CursorLine
	} else if w.CursorLine >= w.Scroll+visRows {
		w.Scroll = w.CursorLine - visRows + 1
	}
	if w.CursorCol < w.HorizOff {
		w.HorizOff = w.CursorCol
	}
}

func formatSizeCompact(n int64) string {
	switch {
	case n >= 1<<30:
		return strconv.FormatInt(n>>30, 10) + "G"
	case n >= 1<<20:
		return strconv.FormatInt(n>>20, 10) + "M"
	case n >= 1<<10:
		return strconv.FormatInt(n>>10, 10) + "K"
	default:
		return strconv.FormatInt(n, 10) + "B"
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
