package tenfoot

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/ui/shared"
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

func winResizeRect(w *desktopWindow) wbRect {
	return wbRect{X: w.X + w.W - wbBorder - 16, Y: w.Y + w.H - wbBorder - 16, W: 16, H: 16}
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
			{"sh-input", "Type..."},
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
			{"fm-find", "Find"},
			{"fm-sort", "Sort"},
			{"fm-shell", "Shell"},
		}
		if writable {
			defs = append(defs,
				[2]string{"fm-mkfile", "New"},
				[2]string{"fm-mkdir", "Dir"},
				[2]string{"fm-ren", "Ren"},
				[2]string{"fm-copy", "Copy"},
				[2]string{"fm-del", "Del"},
				[2]string{"fm-unzip", "Unzip"},
				[2]string{"fm-install", "Install"},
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
			{"sys-bios", "BIOS"},
			{"sys-network", "Network"},
			{"sys-hardware", "Hardware"},
			{"sys-boot", "Boot/SSH"},
			{"sys-refresh", "Refresh"},
		}
		if w.Tab == "bios" {
			defs = append(defs,
				[2]string{"sys-bios-scan", "Scan"},
				[2]string{"sys-bios-verify", "Verify"},
			)
			if writable {
				defs = append(defs, [2]string{"sys-bios-import", "Import..."})
			}
		} else {
			defs = append(defs,
				[2]string{"sys-sync", "Sync"},
				[2]string{"sys-shot", "Shot"},
			)
			if w.Tab == "storage" && writable {
				defs = append(defs,
					[2]string{"sys-expand", "Expand"},
					[2]string{"sys-cleanup", "Cleanup"},
				)
			}
		}
	case winFSCheck:
		defs = [][2]string{
			{"ck-all", "Check All"},
			{"ck-fat", "Check FAT"},
			{"ck-ext4", "ext4"},
			{"ck-status", "Status"},
			{"ck-log", "Log"},
		}
		if writable {
			defs = append(defs,
				[2]string{"ck-fix", "Fix FAT"},
				[2]string{"ck-boot-repair", "Boot Repair"},
				[2]string{"ck-cancel", "Cancel"},
			)
		}
	case winPrefs:
		defs = [][2]string{
			{"prefs-network", "Network"},
			{"prefs-smb", "SMB/NAS"},
			{"prefs-ssh", "SSH"},
			{"prefs-boot", "Boot"},
			{"prefs-ntp", "Clock/NTP"},
			{"prefs-refresh", "Refresh"},
		}
	case winPackages:
		defs = [][2]string{
			{"pkg-refresh", "Refresh"},
		}
		if writable {
			defs = append(defs,
				[2]string{"pkg-select", "Select"},
				[2]string{"pkg-rm", "Remove"},
				[2]string{"pkg-stop", "Stop Core"},
				[2]string{"pkg-install", "Install..."},
				[2]string{"pkg-rescan", "Rescan"},
			)
		}
	case winLogs:
		defs = [][2]string{
			{"log-refresh", "Refresh"},
			{"log-filter", "Filter"},
			{"log-clear", "Clear"},
			{"log-tail", "Tail"},
		}
		if writable {
			defs = append(defs, [2]string{"log-save", "Save"})
		}
	case winImage:
		defs = [][2]string{
			{"img-fit", "Fit"},
			{"img-1x", "1:1"},
			{"img-reload", "Reload"},
			{"img-hex", "Open Hex"},
		}
	case winHardware:
		defs = [][2]string{
			{"hw-bt", "Bluetooth"},
			{"hw-hdmi", "HDMI"},
			{"hw-audio", "Audio"},
			{"hw-usb", "USB/Input"},
			{"hw-refresh", "Refresh"},
		}
	default:
		return nil
	}

	out := make([]desktopButton, 0, len(defs))
	x := bar.X + 4
	y := bar.Y + 3
	h := bar.H - 6
	for _, d := range defs {
		bw := len(d[1])*8 + 14
		if bw < 34 {
			bw = 34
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

func prefsActionButtons(w *desktopWindow, writable bool) []desktopButton {
	if w == nil || w.Kind != winPrefs {
		return nil
	}
	body := winBodyRect(w)
	var defs [][2]string
	switch w.Tab {
	case "network":
		if writable {
			defs = append(defs, [2]string{"pa-net-dhcp", "DHCP"}, [2]string{"pa-net-static", "Static IP"})
		}
		defs = append(defs, [2]string{"pa-net-ping", "Ping"}, [2]string{"pa-net-dns", "DNS"})
	case "smb":
		defs = append(defs,
			[2]string{"pa-smb-mount", "Mount..."},
			[2]string{"pa-smb-mount-saved", "Mount Saved"},
			[2]string{"pa-smb-unmount", "Unmount"},
			[2]string{"pa-smb-open", "Open SMB0:"},
		)
		if writable {
			defs = append(defs,
				[2]string{"pa-smb-save", "Save..."},
				[2]string{"pa-smb-clear", "Clear"},
			)
		}
	case "ssh":
		if writable {
			defs = [][2]string{
				{"pa-ssh-enable", "Enable"},
				{"pa-ssh-pw", "Password"},
				{"pa-ssh-port", "Port"},
				{"pa-ssh-disable", "Disable"},
				{"pa-devmode-on", "Dev On"},
				{"pa-devmode-off", "Dev Off"},
			}
		}
	case "boot":
		if writable {
			defs = [][2]string{
				{"pa-boot-fesos", "Def FesOS"},
				{"pa-boot-linux", "Def Linux"},
				{"pa-boot-next-linux", "Next Linux"},
				{"pa-boot-clear", "Clear Next"},
				{"pa-boot-switch", "Switch Linux"},
				{"pa-boot-rollback", "Rollback"},
				{"pa-reboot", "Reboot"},
				{"pa-poweroff", "Poweroff"},
			}
		}
	case "ntp":
		defs = [][2]string{
			{"pa-ntp-sync", "Sync Now"},
		}
	}
	if len(defs) == 0 {
		return nil
	}
	out := make([]desktopButton, 0, len(defs))
	x := body.X + 4
	y := body.Y + 3
	h := 20
	for _, d := range defs {
		bw := len(d[1])*8 + 14
		if x+bw > body.X+body.W-4 {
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

func hardwareActionButtons(w *desktopWindow, writable bool) []desktopButton {
	if w == nil || w.Kind != winHardware {
		return nil
	}
	_ = writable
	body := winBodyRect(w)
	var defs [][2]string
	switch w.Tab {
	case "bt":
		defs = [][2]string{
			{"hw-bt-pair", "Pair 30s"},
			{"hw-bt-stop", "Stop Pair"},
			{"hw-bt-forget", "Forget MAC"},
		}
	case "hdmi":
		defs = [][2]string{
			{"hw-hdmi-pattern", "Test Pattern"},
			{"hw-hdmi-reinit", "Reinit HDMI"},
		}
	case "audio":
		defs = [][2]string{
			{"hw-audio-left", "Test Left"},
			{"hw-audio-right", "Test Right"},
			{"hw-audio-both", "Test Both"},
			{"hw-audio-sweep", "L/R Sweep"},
		}
	case "usb":
		defs = [][2]string{
			{"hw-refresh", "Refresh USB"},
			{"hw-usb-eject", "Eject USB0"},
		}
	}
	if len(defs) == 0 {
		return nil
	}
	out := make([]desktopButton, 0, len(defs))
	x := body.X + 4
	y := body.Y + 3
	h := 20
	for _, d := range defs {
		bw := len(d[1])*8 + 14
		if x+bw > body.X+body.W-4 {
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

func desktopPromptRects(sw, sh int, confirmOnly bool) (box, okBtn, cancelBtn wbRect) {
	pw, ph := 500, 258
	if confirmOnly {
		pw, ph = 440, 128
	}
	if pw > sw-24 {
		pw = sw - 24
	}
	if !confirmOnly {
		maxH := maxInt(160, sh-wbMenuBarH-16)
		if ph > maxH {
			ph = maxH
		}
	}
	by := (sh - ph) / 2
	if by < wbMenuBarH+8 {
		by = wbMenuBarH + 8
	}
	box = wbRect{X: (sw - pw) / 2, Y: by, W: pw, H: ph}
	okBtn = wbRect{X: box.X + box.W - 180, Y: box.Y + box.H - 34, W: 76, H: 24}
	cancelBtn = wbRect{X: box.X + box.W - 94, Y: box.Y + box.H - 34, W: 76, H: 24}
	return box, okBtn, cancelBtn
}

func desktopPromptOSKKeys(box wbRect, rows [][]shared.OSKKey) []DesktopOSKKeyRect {
	if len(rows) == 0 {
		return nil
	}
	gridX := box.X + 14
	gridY := box.Y + 62
	gridW := box.W - 28
	bottomPad := 40
	if box.H >= 230 {
		bottomPad = 54
	}
	gridMaxH := (box.Y + box.H - bottomPad) - gridY
	if gridMaxH <= 0 {
		return nil
	}
	gap := 4
	if gridMaxH < 90 {
		gap = 2
	}
	rowCount := len(rows)
	maxKeyH := (gridMaxH - (rowCount-1)*gap) / maxInt(1, rowCount)
	if maxKeyH < 1 {
		return nil
	}
	keyH := clampInt(maxKeyH, 1, 28)

	maxSpan := 10
	for _, row := range rows {
		total := 0
		for _, k := range row {
			sp := k.Span
			if sp < 1 {
				sp = 1
			}
			total += sp
		}
		if total > maxSpan {
			maxSpan = total
		}
	}
	unitW := (gridW - (maxSpan-1)*gap) / maxInt(1, maxSpan)
	if unitW < 12 {
		unitW = 12
	}

	var out []DesktopOSKKeyRect
	for r, row := range rows {
		rowW := 0
		for i, k := range row {
			sp := k.Span
			if sp < 1 {
				sp = 1
			}
			if i > 0 {
				rowW += gap
			}
			rowW += sp*unitW + (sp-1)*gap
		}
		kx := gridX + (gridW-rowW)/2
		ky := gridY + r*(keyH+gap)
		for _, k := range row {
			sp := k.Span
			if sp < 1 {
				sp = 1
			}
			kw := sp*unitW + (sp-1)*gap
			out = append(out, DesktopOSKKeyRect{
				Key:  k,
				Rect: wbRect{X: kx, Y: ky, W: kw, H: keyH},
			})
			kx += kw + gap
		}
	}
	return out
}

func (a *App) applyDesktopPromptOSKKeyLocked(key shared.OSKKey, now time.Time) {
	p := a.console.desktop.prompt
	if p == nil || p.ConfirmOnly {
		return
	}
	p.Cursor = clampInt(p.Cursor, 0, len(p.Value))
	switch key.Kind {
	case shared.OSKInsert:
		p.Value = p.Value[:p.Cursor] + key.Text + p.Value[p.Cursor:]
		p.Cursor += len(key.Text)
	case shared.OSKBackspace:
		if p.Cursor > 0 {
			_, size := utf8.DecodeLastRuneInString(p.Value[:p.Cursor])
			if size <= 0 || size > p.Cursor {
				size = 1
			}
			p.Value = p.Value[:p.Cursor-size] + p.Value[p.Cursor:]
			p.Cursor -= size
		}
	case shared.OSKClear:
		p.Value = ""
		p.Cursor = 0
	case shared.OSKPage:
		p.OSK.CyclePage(1)
	case shared.OSKDone:
		a.runPromptConfirmLocked(now)
	}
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
	} else if d.leftDown && d.resizeWinID != 0 {
		a.updateResizeLocked(nx, ny)
	}
	newLeft := buttons&1 != 0
	if newLeft != d.leftDown {
		d.leftDown = newLeft
		if newLeft {
			a.desktopLeftDownLocked(nx, ny, now)
		} else {
			d.dragWinID = 0
			d.resizeWinID = 0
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
		d.resizeWinID = 0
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
	} else if d.leftDown && d.resizeWinID != 0 {
		a.updateResizeLocked(d.cursorX, d.cursorY)
	}
}

func (a *App) updateResizeLocked(x, y int) {
	d := &a.console.desktop
	w, _ := a.findWindowLocked(d.resizeWinID)
	if w == nil || w.Zoomed || w.Kind == winAbout {
		return
	}
	nw := d.resizeOrigW + (x - d.resizeStartX)
	nh := d.resizeOrigH + (y - d.resizeStartY)
	maxW := maxInt(320, d.screenW-w.X)
	maxH := maxInt(180, d.screenH-w.Y)
	w.W = clampInt(nw, 320, maxW)
	w.H = clampInt(nh, 180, maxH)
}

func (a *App) handleDesktopCommandLocked(cmd Command, now time.Time) {
	d := &a.console.desktop
	switch cmd {
	case CmdUp:
		d.lastPadCmd = "Up"
	case CmdDown:
		d.lastPadCmd = "Down"
	case CmdLeft:
		d.lastPadCmd = "Left"
	case CmdRight:
		d.lastPadCmd = "Right"
	case CmdSelect:
		d.lastPadCmd = "A"
	case CmdBack:
		d.lastPadCmd = "B"
	case CmdFilterNext:
		d.lastPadCmd = "RB"
	case CmdFilterPrev:
		d.lastPadCmd = "LB"
	case CmdSortCycle:
		d.lastPadCmd = "X"
	case CmdDetails, CmdSearch, CmdFilters:
		d.lastPadCmd = "Y"
	}

	if d.prompt != nil {
		if d.prompt.ConfirmOnly {
			switch cmd {
			case CmdSelect:
				a.runPromptConfirmLocked(now)
			case CmdBack:
				d.prompt = nil
			}
			return
		}
		switch cmd {
		case CmdUp:
			d.prompt.OSK.Move(0, -1)
		case CmdDown:
			d.prompt.OSK.Move(0, 1)
		case CmdLeft:
			d.prompt.OSK.Move(-1, 0)
		case CmdRight:
			d.prompt.OSK.Move(1, 0)
		case CmdSelect:
			a.applyDesktopPromptOSKKeyLocked(d.prompt.OSK.Focused(), now)
		case CmdBack:
			d.prompt = nil
		case CmdFilterPrev:
			d.prompt.OSK.CyclePage(-1)
		case CmdFilterNext:
			d.prompt.OSK.CyclePage(1)
		case CmdSortCycle:
			a.applyDesktopPromptOSKKeyLocked(shared.OSKKey{Kind: shared.OSKBackspace}, now)
		case CmdDetails, CmdSearch, CmdFilters:
			a.runPromptConfirmLocked(now)
		}
		return
	}

	switch cmd {
	case CmdUp, CmdDown, CmdLeft, CmdRight:
		step := 18
		if d.lastPadDir == cmd && now.Sub(d.lastPadAt) <= 250*time.Millisecond {
			step = 32
		}
		d.lastPadDir = cmd
		d.lastPadAt = now
		d.cursorVis = true
		switch cmd {
		case CmdUp:
			d.cursorY = clampInt(d.cursorY-step, 0, maxInt(0, d.screenH-1))
		case CmdDown:
			d.cursorY = clampInt(d.cursorY+step, 0, maxInt(0, d.screenH-1))
		case CmdLeft:
			d.cursorX = clampInt(d.cursorX-step, 0, maxInt(0, d.screenW-1))
		case CmdRight:
			d.cursorX = clampInt(d.cursorX+step, 0, maxInt(0, d.screenW-1))
		}
	case CmdSelect:
		d.cursorVis = true
		a.desktopLeftDownLocked(d.cursorX, d.cursorY, now)
		d.leftDown = false
		d.dragWinID = 0
		d.resizeWinID = 0
	case CmdBack:
		if d.prompt != nil {
			d.prompt = nil
			return
		}
		if d.openMenu != "" {
			d.openMenu = ""
			return
		}
		a.closeConsoleLocked()
	case CmdFilterNext:
		if len(d.windows) >= 2 {
			d.openMenu = ""
			a.bringToFrontLocked(d.windows[0].ID)
		}
	case CmdFilterPrev:
		if active := a.activeWindowLocked(); active != nil && len(d.windows) >= 2 {
			d.openMenu = ""
			a.sendToBackLocked(active.ID)
		}
	case CmdSortCycle:
		if active := a.activeWindowLocked(); active != nil && active.Kind != winAbout {
			a.toggleZoomWindowLocked(active.ID)
		}
	case CmdDetails, CmdSearch, CmdFilters:
		if d.openMenu == "workbench" {
			d.openMenu = ""
		} else {
			d.openMenu = "workbench"
		}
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
		box, okBtn, cancelBtn := desktopPromptRects(d.screenW, d.screenH, d.prompt.ConfirmOnly)
		if okBtn.contains(x, y) {
			a.runPromptConfirmLocked(now)
			return
		}
		if cancelBtn.contains(x, y) {
			d.prompt = nil
			return
		}
		if !d.prompt.ConfirmOnly {
			oskSnap := (&shared.TextField{Buffer: d.prompt.Value, OSK: d.prompt.OSK}).Snapshot()
			for _, kr := range desktopPromptOSKKeys(box, oskSnap.Rows) {
				if kr.Rect.contains(x, y) {
					d.prompt.OSK.SelectID(kr.Key.ID)
					a.applyDesktopPromptOSKKeyLocked(kr.Key, now)
					return
				}
			}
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
		for _, pill := range a.desktopTaskbarLocked(menus) {
			if pill.Rect.contains(x, y) {
				d.openMenu = ""
				a.bringToFrontLocked(pill.WinID)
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
		if w.Kind != winAbout && !w.Zoomed && winResizeRect(w).contains(x, y) {
			d.resizeWinID = w.ID
			d.resizeOrigW = w.W
			d.resizeOrigH = w.H
			d.resizeStartX = x
			d.resizeStartY = y
			return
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
				a.activateDesktopIconLocked(ic, now)
			}
			return
		}
	}
	d.selectedIco = ""
}

func (a *App) activateDesktopIconLocked(ic desktopIcon, now time.Time) {
	switch ic.Kind {
	case "drive":
		if ic.Path == "/smb0" {
			a.openSMBDriveLocked(now)
			return
		}
		a.openDesktopWindowLocked(winFiles, ic.Path)
	case "shell":
		a.openDesktopWindowLocked(winShell, "")
	case "prefs":
		a.openDesktopWindowLocked(winPrefs, "")
	case "packages":
		a.openDesktopWindowLocked(winPackages, "")
	case "logs":
		a.openDesktopWindowLocked(winLogs, "")
	case "system":
		a.openDesktopWindowLocked(winSystem, "")
	case "hardware":
		a.openDesktopWindowLocked(winHardware, "")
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
			case winPrefs:
				a.loadPrefsTabLocked(w.ID, w.Tab)
			case winPackages:
				a.loadPackagesWindowLocked(w.ID)
			case winLogs:
				a.loadLogsWindowLocked(w.ID)
			case winHardware:
				a.loadHardwareTabLocked(w.ID, w.Tab)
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
	case "win-files-usb0":
		a.openDesktopWindowLocked(winFiles, "/usb0")
	case "win-files-smb0":
		a.openSMBDriveLocked(now)
	case "win-prefs":
		a.openDesktopWindowLocked(winPrefs, "")
	case "win-packages":
		a.openDesktopWindowLocked(winPackages, "")
	case "win-logs":
		a.openDesktopWindowLocked(winLogs, "")
	case "win-hardware":
		a.openDesktopWindowLocked(winHardware, "")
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
	case "tool-backup":
		a.runQuickToolLocked("backup", "Backup", now)
	case "tool-bios":
		a.openDesktopWindowLocked(winSystem, "bios")
	case "tool-restore":
		a.console.desktop.prompt = &desktopPrompt{
			Kind:   "restore-path",
			Title:  "Backup zip path to restore:",
			Path:   "Restore",
			Value:  "/fesdata3/fesos/backups/",
			Cursor: len("/fesdata3/fesos/backups/"),
		}
	case "tool-boot-linux":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Switch boot to Linux and reboot now?", Path: "Boot -> Linux", ExecCmd: "boot switch linux", ConfirmOnly: true,
		}
	case "tool-reboot":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Reboot the console now?", Path: "Reboot", ExecCmd: "reboot", ConfirmOnly: true,
		}
	case "tool-poweroff":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Power off the console now?", Path: "Poweroff", ExecCmd: "poweroff", ConfirmOnly: true,
		}
	}
}

func (a *App) runWindowButtonLocked(w *desktopWindow, btnID string, now time.Time) {
	switch btnID {
	case "sh-input":
		a.console.desktop.prompt = &desktopPrompt{Kind: "shell-cmd", Title: "Shell command:", WinID: w.ID}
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
	case "fm-find":
		a.console.desktop.prompt = &desktopPrompt{Kind: "find", Title: "Find glob in " + w.Path + ":", Path: w.Path, Value: "*.CFG", Cursor: 5}
	case "fm-sort":
		w.SortBySize = !w.SortBySize
		sortDesktopEntries(w.Entries, w.SortBySize)
		w.Selected = 0
		w.Scroll = 0
		if w.SortBySize {
			w.Status = fmt.Sprintf("%d item(s) · sort: size", len(w.Entries))
		} else {
			w.Status = fmt.Sprintf("%d item(s) · sort: name", len(w.Entries))
		}
	case "fm-shell":
		a.openDesktopWindowLocked(winShell, "")
		if qp, ok := shellQuoteArg(w.Path); ok {
			a.sendShellCommandLocked("cd " + qp + "\r")
		}
	case "fm-mkfile":
		a.console.desktop.prompt = &desktopPrompt{Kind: "mkfile", Title: "New file name:", Path: w.Path}
	case "fm-mkdir":
		a.console.desktop.prompt = &desktopPrompt{Kind: "mkdir", Title: "New directory name:", Path: w.Path}
	case "fm-ren":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			src := joinDesktopPath(w.Path, e.Name)
			a.console.desktop.prompt = &desktopPrompt{Kind: "rename", Title: "Rename " + e.Name + " to:", Path: src, Value: e.Name, Cursor: len(e.Name)}
		}
	case "fm-copy":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			src := joinDesktopPath(w.Path, e.Name)
			if e.IsDir {
				dst := src + "_copy"
				title := "Copy folder " + e.Name + " recursively to:"
				if strings.HasPrefix(src, "/usb0/") || strings.HasPrefix(src, "/smb0/") {
					dst = "/fesdata3/games/" + e.Name
				}
				a.console.desktop.prompt = &desktopPrompt{Kind: "copy", Title: title, Path: src, Value: dst, Cursor: len(dst)}
			} else {
				dst := src + ".BAK"
				title := "Copy " + e.Name + " to:"
				if strings.HasPrefix(src, "/usb0/") || strings.HasPrefix(src, "/smb0/") {
					if gameDst, ok := defaultUSBGameCopyDest(e.Name); ok {
						dst = gameDst
						title = "Copy " + e.Name + " to (edit system dir if needed):"
					}
				}
				a.console.desktop.prompt = &desktopPrompt{Kind: "copy", Title: title, Path: src, Value: dst, Cursor: len(dst)}
			}
		}
	case "fm-del":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			target := joinDesktopPath(w.Path, e.Name)
			a.console.desktop.prompt = &desktopPrompt{
				Kind: "delete", Title: "Delete " + e.Name + "?", Path: target, ConfirmOnly: true, Recursive: e.IsDir,
			}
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
	case "fm-install":
		if w.Selected >= 0 && w.Selected < len(w.Entries) {
			e := w.Entries[w.Selected]
			if !e.IsDir && strings.HasSuffix(strings.ToLower(e.Name), ".fcore") {
				src := joinDesktopPath(w.Path, e.Name)
				if qsrc, ok := shellQuoteArg(src); ok {
					a.console.desktop.prompt = &desktopPrompt{
						Kind:        "confirm",
						Title:       "Install & select core " + e.Name + "?",
						Path:        "Install Core",
						ExecCmd:     "packages install --select " + qsrc,
						ConfirmOnly: true,
					}
				} else {
					a.setDesktopToastLocked("Invalid package path", now)
				}
			} else {
				a.setDesktopToastLocked("Select a .fcore file first", now)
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
	case "sys-bios":
		a.loadSystemTabLocked(w.ID, "bios")
	case "sys-bios-scan":
		a.runSystemExecLocked(w.ID, "bios scan", now)
	case "sys-bios-verify":
		a.runSystemExecLocked(w.ID, "bios verify", now)
	case "sys-bios-import":
		a.console.desktop.prompt = &desktopPrompt{
			Kind:    "sys-exec",
			Title:   "Import BIOS from file/folder (blank scans /usb0 & /smb0):",
			ExecCmd: "bios import",
			WinID:   w.ID,
			Value:   "/usb0",
			Cursor:  len("/usb0"),
		}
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
	case "sys-expand":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Expand FESDATA3 partition to fill free SD space?", ExecCmd: "storage expand", WinID: w.ID, ConfirmOnly: true,
		}
	case "sys-cleanup":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Remove unused staged upload temp files?", ExecCmd: "storage cleanup", WinID: w.ID, ConfirmOnly: true,
		}
	case "ck-all":
		a.runFSCheckLocked(w.ID, "fsck")
	case "ck-fat":
		a.runFSCheckLocked(w.ID, "fsck fat")
	case "ck-ext4":
		a.runFSCheckLocked(w.ID, "fsck ext4")
	case "ck-status":
		a.runFSCheckLocked(w.ID, "fsck status")
	case "ck-log":
		a.runFSCheckLocked(w.ID, "fsck log")
	case "ck-fix":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Run FAT32 repair (fsck -y fat)?", ExecCmd: "fsck -y fat", WinID: w.ID, ConfirmOnly: true,
		}
	case "ck-boot-repair":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Schedule offline FAT32 repair and reboot now?", ExecCmd: "fsck schedule fat --reboot", WinID: w.ID, ConfirmOnly: true,
		}
	case "ck-cancel":
		a.runFSCheckLocked(w.ID, "fsck cancel")
	case "prefs-network":
		a.loadPrefsTabLocked(w.ID, "network")
	case "prefs-smb":
		a.loadPrefsTabLocked(w.ID, "smb")
	case "prefs-ssh":
		a.loadPrefsTabLocked(w.ID, "ssh")
	case "prefs-boot":
		a.loadPrefsTabLocked(w.ID, "boot")
	case "prefs-ntp":
		a.loadPrefsTabLocked(w.ID, "ntp")
	case "prefs-refresh":
		a.loadPrefsTabLocked(w.ID, w.Tab)
	case "pa-net-dhcp":
		a.runPrefsExecLocked(w.ID, "net dhcp", now)
	case "pa-net-static":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "Static IP: <ip/prefix> <gateway> [dns]", ExecCmd: "net static", WinID: w.ID}
	case "pa-net-ping":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "Ping host or IP:", ExecCmd: "ping -c 2", WinID: w.ID}
	case "pa-net-dns":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "DNS lookup hostname:", ExecCmd: "dns", WinID: w.ID}
	case "pa-smb-mount":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "Mount SMB: //server/share [user [pass]]", ExecCmd: "smb mount", WinID: w.ID}
	case "pa-smb-mount-saved":
		a.runPrefsExecLocked(w.ID, "smb mount", now)
	case "pa-smb-unmount":
		a.runPrefsExecLocked(w.ID, "smb unmount", now)
	case "pa-smb-open":
		a.openSMBDriveLocked(now)
	case "pa-smb-save":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "Save SMB: [--auto] //server/share [user [pass]]", ExecCmd: "smb save", WinID: w.ID}
	case "pa-smb-clear":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Clear saved SMB share (FES/SMB.JSON)?", ExecCmd: "smb clear", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-ssh-enable":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "SSH Enable: <user> <password> [port]", ExecCmd: "ssh enable", WinID: w.ID}
	case "pa-ssh-pw":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "New SSH password:", ExecCmd: "ssh password", WinID: w.ID}
	case "pa-ssh-port":
		a.console.desktop.prompt = &desktopPrompt{Kind: "prefs-exec", Title: "New SSH port (1-65535):", ExecCmd: "ssh port", WinID: w.ID}
	case "pa-ssh-disable":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Disable SSH on next boot?", ExecCmd: "ssh disable", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-devmode-on":
		a.runPrefsExecLocked(w.ID, "devmode on", now)
	case "pa-devmode-off":
		a.runPrefsExecLocked(w.ID, "devmode off", now)
	case "pa-boot-fesos":
		a.runPrefsExecLocked(w.ID, "boot default fesos", now)
	case "pa-boot-linux":
		a.runPrefsExecLocked(w.ID, "boot default linux", now)
	case "pa-boot-next-linux":
		a.runPrefsExecLocked(w.ID, "boot next linux", now)
	case "pa-boot-clear":
		a.runPrefsExecLocked(w.ID, "boot next clear", now)
	case "pa-boot-switch":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Switch boot to Linux and reboot now?", ExecCmd: "boot switch linux", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-boot-rollback":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Roll back FES/UPLOAD.BIN to UPLOAD.BAK and reboot?", ExecCmd: "boot rollback --reboot", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-reboot":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Reboot the console now?", ExecCmd: "reboot", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-poweroff":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Power off the console now?", ExecCmd: "poweroff", WinID: w.ID, ConfirmOnly: true,
		}
	case "pa-ntp-sync":
		a.runPrefsExecLocked(w.ID, "ntp sync", now)
	case "pkg-refresh":
		a.loadPackagesWindowLocked(w.ID)
	case "pkg-select":
		if w.Selected >= 0 && w.Selected < len(w.Packages) {
			pkg := w.Packages[w.Selected]
			qcore, ok1 := shellQuoteArg(pkg.CoreID)
			qpid, ok2 := shellQuoteArg(pkg.PackageID)
			if ok1 && ok2 {
				a.runPackagesCmdLocked(w.ID, "packages select "+qcore+" "+qpid, now)
			}
		}
	case "pkg-rm":
		if w.Selected >= 0 && w.Selected < len(w.Packages) {
			pkg := w.Packages[w.Selected]
			if qpid, ok := shellQuoteArg(pkg.PackageID); ok {
				a.console.desktop.prompt = &desktopPrompt{
					Kind: "confirm", Title: "Remove package " + pkg.CoreID + " " + pkg.Version + "?", ExecCmd: "packages rm " + qpid, WinID: w.ID, ConfirmOnly: true,
				}
			}
		}
	case "pkg-stop":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Stop active FPGA core?", ExecCmd: "core stop", WinID: w.ID, ConfirmOnly: true,
		}
	case "pkg-install":
		a.console.desktop.prompt = &desktopPrompt{
			Kind:   "pkg-install-path",
			Title:  "Install .fcore path:",
			Path:   "Install Core",
			Value:  "/usb0/",
			Cursor: len("/usb0/"),
			WinID:  w.ID,
		}
	case "pkg-rescan":
		a.runPackagesCmdLocked(w.ID, "packages refresh", now)
	case "log-refresh":
		a.loadLogsWindowLocked(w.ID)
	case "log-filter":
		a.console.desktop.prompt = &desktopPrompt{Kind: "log-filter", Title: "Filter text (substring):", Value: w.Filter, Cursor: len(w.Filter), WinID: w.ID}
	case "log-clear":
		w.Filter = ""
		w.Scroll = 0
		w.Selected = 0
		a.applyLogFilterLocked(w)
	case "log-tail":
		vis := maxInt(1, (winBodyRect(w).H-10)/15)
		w.Scroll = maxInt(0, len(w.Output)-vis)
	case "log-save":
		a.saveLogsWindowLocked(w.ID, now)
	case "img-fit":
		w.ImgNative = false
		if w.ImgW > 0 {
			w.Status = fmt.Sprintf("%dx%d PNG (fit)", w.ImgW, w.ImgH)
		}
	case "img-1x":
		w.ImgNative = true
		if w.ImgW > 0 {
			w.Status = fmt.Sprintf("%dx%d PNG (1:1)", w.ImgW, w.ImgH)
		}
	case "img-reload":
		a.loadImageWindowLocked(w.ID, w.FilePath)
	case "img-hex":
		target := w.FilePath
		a.openDesktopWindowLocked(winEditor, target)
	case "hw-bt":
		a.loadHardwareTabLocked(w.ID, "bt")
	case "hw-hdmi":
		a.loadHardwareTabLocked(w.ID, "hdmi")
	case "hw-audio":
		a.loadHardwareTabLocked(w.ID, "audio")
	case "hw-usb":
		a.loadHardwareTabLocked(w.ID, "usb")
	case "hw-refresh":
		a.loadHardwareTabLocked(w.ID, w.Tab)
	case "hw-audio-left":
		a.runHardwareExecLocked(w.ID, "audio test left", now)
	case "hw-audio-right":
		a.runHardwareExecLocked(w.ID, "audio test right", now)
	case "hw-audio-both":
		a.runHardwareExecLocked(w.ID, "audio test both", now)
	case "hw-audio-sweep":
		a.runHardwareExecLocked(w.ID, "audio test sweep", now)
	case "hw-usb-eject":
		a.runHardwareExecLocked(w.ID, "usb eject", now)
	case "hw-bt-pair":
		a.runHardwareExecLocked(w.ID, "bt pair 30", now)
	case "hw-bt-stop":
		a.runHardwareExecLocked(w.ID, "bt stop", now)
	case "hw-bt-forget":
		a.console.desktop.prompt = &desktopPrompt{Kind: "hw-exec", Title: "Forget BT MAC (AA:BB:CC:DD:EE:FF):", ExecCmd: "bt forget", WinID: w.ID}
	case "hw-hdmi-pattern":
		w.TestPattern = !w.TestPattern
		if w.TestPattern {
			w.Status = "Test pattern active"
		} else {
			w.Status = "Updated (hdmi)"
		}
	case "hw-hdmi-reinit":
		a.console.desktop.prompt = &desktopPrompt{
			Kind: "confirm", Title: "Re-initialize HDMI output?", ExecCmd: "hdmi reinit", WinID: w.ID, ConfirmOnly: true,
		}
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
				a.openDesktopFileLocked(full)
			}
		}
	case winPrefs:
		for _, btn := range prefsActionButtons(w, a.desktopWritableLocked()) {
			if btn.Rect.contains(x, y) {
				a.runWindowButtonLocked(w, btn.ID, now)
				return
			}
		}
	case winPackages:
		rowH := 18
		headerH := 20
		if y < body.Y+headerH {
			return
		}
		idx := w.Scroll + (y-body.Y-headerH)/rowH
		if idx >= 0 && idx < len(w.Packages) {
			w.Selected = idx
		}
	case winLogs:
		if !w.FindMode {
			return
		}
		rowH := 15
		idx := w.Scroll + (y-body.Y-6)/rowH
		if idx < 0 || idx >= len(w.Output) {
			return
		}
		w.Selected = idx
		line := strings.TrimSpace(w.Output[idx])
		if strings.HasPrefix(line, "/") && a.isDoubleClickLocked(fmt.Sprintf("find:%d:%s", w.ID, line), x, y, now) {
			a.openDesktopFileLocked(line)
		}
	case winHardware:
		for _, btn := range hardwareActionButtons(w, a.desktopWritableLocked()) {
			if btn.Rect.contains(x, y) {
				a.runWindowButtonLocked(w, btn.ID, now)
				return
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
		case winLogs:
			a.handleLogsKeyLocked(active, ch)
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
	case winSystem, winFSCheck, winPrefs, winLogs, winHardware:
		lines := w.Output
		switch final {
		case 'A':
			if w.Kind == winLogs && w.FindMode {
				if w.Selected > 0 {
					w.Selected--
					if w.Selected < w.Scroll {
						w.Scroll = w.Selected
					}
				}
			} else if w.Scroll > 0 {
				w.Scroll--
			}
		case 'B':
			if w.Kind == winLogs && w.FindMode {
				if w.Selected+1 < len(lines) {
					w.Selected++
					vis := maxInt(1, (winBodyRect(w).H-10)/15)
					if w.Selected >= w.Scroll+vis {
						w.Scroll = w.Selected - vis + 1
					}
				}
			} else if w.Scroll+1 < len(lines) {
				w.Scroll++
			}
		case 'H':
			w.Scroll = 0
			w.Selected = 0
		case 'F':
			vis := maxInt(1, (winBodyRect(w).H-10)/15)
			w.Scroll = maxInt(0, len(lines)-vis)
			if len(lines) > 0 {
				w.Selected = len(lines) - 1
			}
		case '~':
			if param == "5" {
				w.Scroll = maxInt(0, w.Scroll-10)
			} else if param == "6" {
				w.Scroll = minInt(maxInt(0, len(lines)-1), w.Scroll+10)
			}
		}
	case winPackages:
		switch final {
		case 'A':
			if w.Selected > 0 {
				w.Selected--
				if w.Selected < w.Scroll {
					w.Scroll = w.Selected
				}
			}
		case 'B':
			if w.Selected+1 < len(w.Packages) {
				w.Selected++
				vis := maxInt(1, (winBodyRect(w).H-20)/18)
				if w.Selected >= w.Scroll+vis {
					w.Scroll = w.Selected - vis + 1
				}
			}
		}
	}
}

func (a *App) handleLogsKeyLocked(w *desktopWindow, ch byte) {
	switch ch {
	case '/':
		a.console.desktop.prompt = &desktopPrompt{Kind: "log-filter", Title: "Filter text (substring):", Value: w.Filter, Cursor: len(w.Filter), WinID: w.ID}
	case 'r', 'R':
		a.loadLogsWindowLocked(w.ID)
	case '\r', '\n':
		if w.FindMode && w.Selected >= 0 && w.Selected < len(w.Output) {
			line := strings.TrimSpace(w.Output[w.Selected])
			if strings.HasPrefix(line, "/") {
				a.openDesktopFileLocked(line)
			}
		}
	}
}

// PointerWheel scrolls the topmost Workbench window under the cursor (or the
// active window) by 3 lines per wheel notch. Positive deltaY scrolls up.
func (a *App) PointerWheel(deltaY int, now time.Time) {
	if a == nil || deltaY == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.console.open || !a.console.desktop.initialized {
		return
	}
	a.noteActivityLocked(now)
	d := &a.console.desktop
	var target *desktopWindow
	for i := len(d.windows) - 1; i >= 0; i-- {
		if winRect(d.windows[i]).contains(d.cursorX, d.cursorY) {
			target = d.windows[i]
			break
		}
	}
	if target == nil {
		target = a.activeWindowLocked()
	}
	if target == nil {
		return
	}
	step := deltaY * 3
	switch target.Kind {
	case winShell:
		a.scrollConsoleLocked(step)
	case winFiles:
		target.Scroll = clampInt(target.Scroll-step, 0, maxInt(0, len(target.Entries)-1))
	case winEditor:
		lines := target.Lines
		if target.HexMode {
			lines = target.RawHex
		}
		target.Scroll = clampInt(target.Scroll-step, 0, maxInt(0, len(lines)-1))
	case winPackages:
		target.Scroll = clampInt(target.Scroll-step, 0, maxInt(0, len(target.Packages)-1))
	case winSystem, winFSCheck, winPrefs, winLogs, winHardware:
		target.Scroll = clampInt(target.Scroll-step, 0, maxInt(0, len(target.Output)-1))
	}
}

func (a *App) handlePromptKeyLocked(ch byte, now time.Time) {
	p := a.console.desktop.prompt
	if p == nil {
		return
	}
	if p.ConfirmOnly {
		switch ch {
		case '\r', '\n':
			a.runPromptConfirmLocked(now)
		case 0x03: // Ctrl-C
			a.console.desktop.prompt = nil
		}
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
				a.openDesktopFileLocked(full)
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
