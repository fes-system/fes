package tenfoot

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/ui/shared"
)

// SetDesktopServices registers filesystem and command execution callbacks used
// by FesOS Workbench windows (File Manager, Editor, System Info, Disk Check).
func (a *App) SetDesktopServices(svc DesktopServices) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.desktopSvc = svc
	a.mu.Unlock()
}

func (a *App) desktopBoundsLocked() (int, int) {
	w, h := a.screen.Width, a.screen.Height
	if w < 320 {
		w = 1280
	}
	if h < 200 {
		h = 720
	}
	return w, h
}

func (a *App) initDesktopLocked(now time.Time) {
	w, h := a.desktopBoundsLocked()
	d := &a.console.desktop
	d.initialized = true
	d.screenW = w
	d.screenH = h
	d.cursorX = w / 2
	d.cursorY = h / 2
	d.cursorVis = true
	d.leftDown = false
	d.dragWinID = 0
	d.resizeWinID = 0
	d.lastPadCmd = ""
	d.lastPadDir = CmdNone
	d.lastPadAt = time.Time{}
	d.openMenu = ""
	d.prompt = nil
	d.selectedIco = ""
	d.toast = ""
	d.toastUntil = time.Time{}
	d.windows = nil
	d.nextWinID = 1
	d.escState = 0
	d.escBuf = d.escBuf[:0]
	if a.desktopSvc.Writable != nil {
		d.writable = a.desktopSvc.Writable()
	} else {
		d.writable = false
	}
	iconDefs := []desktopIcon{
		{ID: "fes", Label: "FES:", Kind: "drive", Path: "/"},
		{ID: "fesdata3", Label: "FESDATA3:", Kind: "drive", Path: "/fesdata3"},
		{ID: "usb0", Label: "USB0:", Kind: "drive", Path: "/usb0"},
		{ID: "smb0", Label: "SMB0:", Kind: "drive", Path: "/smb0"},
		{ID: "shell", Label: "Shell", Kind: "shell"},
		{ID: "prefs", Label: "Prefs", Kind: "prefs"},
		{ID: "packages", Label: "Packages", Kind: "packages"},
		{ID: "logs", Label: "Logs", Kind: "logs"},
		{ID: "system", Label: "System", Kind: "system"},
		{ID: "hardware", Label: "Hardware", Kind: "hardware"},
		{ID: "fsck", Label: "DiskCheck", Kind: "fsck"},
	}
	ix, iy := wbIconStartX, wbIconStartY
	for i := range iconDefs {
		if i > 0 && iy+wbIconH > h-16 {
			ix += wbIconW + 10
			iy = wbIconStartY
		}
		iconDefs[i].X = ix
		iconDefs[i].Y = iy
		iy += wbIconH + wbIconGapY
	}
	d.icons = iconDefs
	_ = now
	a.openDesktopWindowLocked(winShell, "")
}

func (a *App) desktopWritableLocked() bool {
	if a.desktopSvc.Writable != nil {
		a.console.desktop.writable = a.desktopSvc.Writable()
	}
	return a.console.desktop.writable
}

func (a *App) setDesktopToastLocked(msg string, now time.Time) {
	a.console.desktop.toast = msg
	a.console.desktop.toastUntil = now.Add(3 * time.Second)
}

func (a *App) desktopMenusLocked() ([]DesktopMenuSnapshot, wbRect) {
	w := a.console.desktop.screenW
	if w < 320 {
		w, _ = a.desktopBoundsLocked()
	}
	defs := []desktopMenuDef{
		{
			ID:    "workbench",
			Label: "Workbench",
			Items: []desktopMenuItem{
				{ID: "wb-about", Label: "About FesOS Workbench"},
				{ID: "wb-refresh", Label: "Refresh Desktop"},
				{ID: "wb-cascade", Label: "Cascade Windows"},
				{Sep: true},
				{ID: "wb-exit", Label: "Return to Tenfoot (Ctrl-])"},
			},
		},
		{
			ID:    "window",
			Label: "Window",
			Items: []desktopMenuItem{
				{ID: "win-shell", Label: "Shell Terminal"},
				{ID: "win-files-root", Label: "Files: FES:"},
				{ID: "win-files-data3", Label: "Files: FESDATA3:"},
				{ID: "win-files-usb0", Label: "Files: USB0:"},
				{ID: "win-files-smb0", Label: "Files: SMB0:"},
				{ID: "win-prefs", Label: "Prefs (Net/SMB/SSH/Boot/NTP)"},
				{ID: "win-packages", Label: "Packages & Cores"},
				{ID: "win-logs", Label: "Logs (dmesg)"},
				{ID: "win-hardware", Label: "Hardware (BT/HDMI/Audio/USB)"},
				{ID: "win-system", Label: "System & Diagnostics"},
				{ID: "win-fsck", Label: "Disk Check (fsck)"},
				{Sep: true},
				{ID: "win-close", Label: "Close Active Window", Disabled: len(a.console.desktop.windows) == 0},
			},
		},
		{
			ID:    "tools",
			Label: "Tools",
			Items: []desktopMenuItem{
				{ID: "tool-screenshot", Label: "Screenshot (/FES/SCREEN.PNG)", Disabled: a.desktopSvc.Exec == nil},
				{ID: "tool-sync", Label: "Sync Storage", Disabled: a.desktopSvc.Exec == nil},
				{ID: "tool-backup", Label: "Backup User Data", Disabled: a.desktopSvc.Exec == nil || !a.desktopWritableLocked()},
				{ID: "tool-restore", Label: "Restore Backup...", Disabled: a.desktopSvc.Exec == nil || !a.desktopWritableLocked()},
				{ID: "tool-bios", Label: "BIOS / Firmware Check", Disabled: a.desktopSvc.Exec == nil},
				{Sep: true},
				{ID: "tool-boot-linux", Label: "Boot -> Linux", Disabled: a.desktopSvc.Exec == nil},
				{ID: "tool-reboot", Label: "Reboot Console", Disabled: a.desktopSvc.Exec == nil},
				{ID: "tool-poweroff", Label: "Poweroff Console", Disabled: a.desktopSvc.Exec == nil},
			},
		},
	}

	out := make([]DesktopMenuSnapshot, 0, len(defs))
	x := 8
	for _, def := range defs {
		mw := len(def.Label)*9 + 20
		if mw < 72 {
			mw = 72
		}
		items := make([]DesktopMenuItemSnapshot, len(def.Items))
		for i, it := range def.Items {
			items[i] = DesktopMenuItemSnapshot{ID: it.ID, Label: it.Label, Disabled: it.Disabled, Sep: it.Sep}
		}
		out = append(out, DesktopMenuSnapshot{
			ID:    def.ID,
			Label: def.Label,
			Rect:  wbRect{X: x, Y: 0, W: mw, H: wbMenuBarH},
			Open:  a.console.desktop.openMenu == def.ID,
			Items: items,
		})
		x += mw + 4
	}
	exitRect := wbRect{X: w - 62, Y: 2, W: 54, H: wbMenuBarH - 4}
	return out, exitRect
}

func desktopDropdownRect(m DesktopMenuSnapshot) wbRect {
	dw := 228
	dh := 8
	for _, it := range m.Items {
		if it.Sep {
			dh += 8
		} else {
			dh += 22
		}
	}
	return wbRect{X: m.Rect.X, Y: wbMenuBarH, W: dw, H: dh}
}

func desktopDropdownItemRect(drop wbRect, items []DesktopMenuItemSnapshot, idx int) wbRect {
	y := drop.Y + 4
	for i := 0; i < idx && i < len(items); i++ {
		if items[i].Sep {
			y += 8
		} else {
			y += 22
		}
	}
	h := 22
	if idx >= 0 && idx < len(items) && items[idx].Sep {
		h = 8
	}
	return wbRect{X: drop.X + 2, Y: y, W: drop.W - 4, H: h}
}

func (a *App) findWindowLocked(id int) (*desktopWindow, int) {
	for i, w := range a.console.desktop.windows {
		if w.ID == id {
			return w, i
		}
	}
	return nil, -1
}

func (a *App) findWindowByKindLocked(kind desktopWinKind, arg string) *desktopWindow {
	for i := len(a.console.desktop.windows) - 1; i >= 0; i-- {
		w := a.console.desktop.windows[i]
		if w.Kind != kind {
			continue
		}
		if kind == winFiles && arg != "" && w.Path != arg {
			continue
		}
		if (kind == winEditor || kind == winImage) && arg != "" && w.FilePath != arg {
			continue
		}
		return w
	}
	return nil
}

func (a *App) activeWindowLocked() *desktopWindow {
	ws := a.console.desktop.windows
	if len(ws) == 0 {
		return nil
	}
	return ws[len(ws)-1]
}

func (a *App) bringToFrontLocked(id int) {
	ws := a.console.desktop.windows
	_, idx := a.findWindowLocked(id)
	if idx < 0 || idx == len(ws)-1 {
		return
	}
	win := ws[idx]
	copy(ws[idx:], ws[idx+1:])
	ws[len(ws)-1] = win
}

func (a *App) sendToBackLocked(id int) {
	ws := a.console.desktop.windows
	_, idx := a.findWindowLocked(id)
	if idx <= 0 {
		return
	}
	win := ws[idx]
	copy(ws[1:idx+1], ws[0:idx])
	ws[0] = win
}

func (a *App) clampWindowLocked(w *desktopWindow) {
	sw, sh := a.console.desktop.screenW, a.console.desktop.screenH
	if w.W < 220 {
		w.W = 220
	}
	if w.H < 120 {
		w.H = 120
	}
	if w.W > sw-16 {
		w.W = sw - 16
	}
	if w.H > sh-wbMenuBarH-8 {
		w.H = sh - wbMenuBarH - 8
	}
	if w.X < 0 {
		w.X = 0
	}
	if w.Y < wbMenuBarH {
		w.Y = wbMenuBarH
	}
	if w.X > sw-80 {
		w.X = sw - 80
	}
	if w.Y > sh-wbTitleBarH-12 {
		w.Y = sh - wbTitleBarH - 12
	}
}

func (a *App) openDesktopWindowLocked(kind desktopWinKind, arg string) *desktopWindow {
	// Focus existing singleton/same-target window when present.
	if kind == winShell || kind == winSystem || kind == winFSCheck || kind == winPrefs || kind == winPackages || kind == winHardware || kind == winAbout || kind == winEditor || kind == winImage {
		if existing := a.findWindowByKindLocked(kind, arg); existing != nil {
			a.bringToFrontLocked(existing.ID)
			if kind == winSystem && arg != "" && existing.Tab != arg {
				a.loadSystemTabLocked(existing.ID, arg)
			}
			return existing
		}
	}

	d := &a.console.desktop
	sw, sh := d.screenW, d.screenH
	id := d.nextWinID
	d.nextWinID++

	off := ((id - 1) % 6) * 26
	var w *desktopWindow
	switch kind {
	case winShell:
		w = &desktopWindow{
			ID:    id,
			Kind:  winShell,
			Title: "Shell Terminal",
			X:     120,
			Y:     wbMenuBarH + 20,
			W:     minInt(880, sw-140),
			H:     minInt(580, sh-wbMenuBarH-40),
		}
		if a.console.io == nil {
			a.startLocalShellLocked()
		}
	case winFiles:
		p := cleanDesktopPath(arg)
		w = &desktopWindow{
			ID:     id,
			Kind:   winFiles,
			Title:  "Files: " + p,
			X:      150 + off,
			Y:      wbMenuBarH + 34 + off,
			W:      minInt(780, sw-170),
			H:      minInt(480, sh-wbMenuBarH-60),
			Path:   p,
			Status: "Loading...",
		}
	case winEditor:
		p := cleanDesktopPath(arg)
		w = &desktopWindow{
			ID:       id,
			Kind:     winEditor,
			Title:    "Edit: " + p,
			X:        190 + off,
			Y:        wbMenuBarH + 46 + off,
			W:        minInt(780, sw-210),
			H:        minInt(500, sh-wbMenuBarH-70),
			FilePath: p,
			Status:   "Loading...",
		}
	case winSystem:
		tab := "system"
		switch arg {
		case "storage", "bios", "network", "hardware", "boot":
			tab = arg
		}
		w = &desktopWindow{
			ID:    id,
			Kind:  winSystem,
			Title: "System & Diagnostics",
			X:     200 + off,
			Y:     wbMenuBarH + 40 + off,
			W:     minInt(800, sw-200),
			H:     minInt(470, sh-wbMenuBarH-64),
			Tab:   tab,
		}
	case winFSCheck:
		w = &desktopWindow{
			ID:       id,
			Kind:     winFSCheck,
			Title:    "Disk Check (fsck)",
			X:        230 + off,
			Y:        wbMenuBarH + 56 + off,
			W:        minInt(720, sw-240),
			H:        minInt(420, sh-wbMenuBarH-80),
			CheckTag: "Idle",
			Output: []string{
				"Select an action above to check FAT32 (/) and ext4 (/fesdata3).",
				"Use 'Boot Repair' to run offline FAT32 repair on next boot before services start.",
			},
		}
	case winPrefs:
		tab := "network"
		if arg == "smb" || arg == "ssh" || arg == "boot" || arg == "ntp" || arg == "network" {
			tab = arg
		}
		w = &desktopWindow{
			ID:    id,
			Kind:  winPrefs,
			Title: "Prefs & Control Panel",
			X:     200 + off,
			Y:     wbMenuBarH + 32 + off,
			W:     minInt(780, sw-210),
			H:     minInt(480, sh-wbMenuBarH-60),
			Tab:   tab,
		}
	case winPackages:
		w = &desktopWindow{
			ID:    id,
			Kind:  winPackages,
			Title: "Packages & Cores",
			X:     215 + off,
			Y:     wbMenuBarH + 44 + off,
			W:     minInt(780, sw-220),
			H:     minInt(460, sh-wbMenuBarH-64),
		}
	case winLogs:
		cmd := strings.TrimSpace(arg)
		title := "Logs (dmesg)"
		findMode := false
		if strings.HasPrefix(cmd, "find ") {
			title = "Find Results"
			findMode = true
		} else if cmd == "" {
			cmd = "dmesg -n 200"
		}
		w = &desktopWindow{
			ID:       id,
			Kind:     winLogs,
			Title:    title,
			X:        220 + off,
			Y:        wbMenuBarH + 36 + off,
			W:        minInt(800, sw-230),
			H:        minInt(480, sh-wbMenuBarH-64),
			LogCmd:   cmd,
			FindMode: findMode,
		}
	case winImage:
		p := cleanDesktopPath(arg)
		w = &desktopWindow{
			ID:       id,
			Kind:     winImage,
			Title:    "Image: " + p,
			X:        200 + off,
			Y:        wbMenuBarH + 38 + off,
			W:        minInt(760, sw-220),
			H:        minInt(500, sh-wbMenuBarH-66),
			FilePath: p,
			Status:   "Loading...",
		}
	case winHardware:
		w = &desktopWindow{
			ID:    id,
			Kind:  winHardware,
			Title: "Hardware (BT/HDMI/Audio/USB)",
			X:     205 + off,
			Y:     wbMenuBarH + 42 + off,
			W:     minInt(760, sw-220),
			H:     minInt(470, sh-wbMenuBarH-64),
			Tab:   "bt",
		}
	case winAbout:
		w = &desktopWindow{
			ID:    id,
			Kind:  winAbout,
			Title: "About FesOS Workbench",
			X:     (sw - 460) / 2,
			Y:     (sh - 270) / 2,
			W:     460,
			H:     270,
			Output: []string{
				"FesOS Workbench  (local desktop)",
				"Early-era Amiga Workbench 2.0 inspired UI",
				"",
				"Mouse:    Click focus · Double-click open",
				"          Drag titlebar to move windows",
				"Keyboard: Alt+Tab cycle windows",
				"          Ctrl-S save file in Editor",
				"          Ctrl-] or Esc close menu / exit",
				"UART:     Ctrl-] remains plain-text shell",
			},
		}
	}
	if w == nil {
		return nil
	}
	a.clampWindowLocked(w)
	d.windows = append(d.windows, w)

	switch w.Kind {
	case winFiles:
		a.loadFilesWindowLocked(w.ID, w.Path)
	case winEditor:
		a.loadEditorWindowLocked(w.ID, w.FilePath)
	case winSystem:
		a.loadSystemTabLocked(w.ID, w.Tab)
	case winPrefs:
		a.loadPrefsTabLocked(w.ID, w.Tab)
	case winPackages:
		a.loadPackagesWindowLocked(w.ID)
	case winLogs:
		a.loadLogsWindowLocked(w.ID)
	case winImage:
		a.loadImageWindowLocked(w.ID, w.FilePath)
	case winHardware:
		a.loadHardwareTabLocked(w.ID, w.Tab)
	}
	return w
}

func (a *App) closeDesktopWindowLocked(id int) {
	ws := a.console.desktop.windows
	_, idx := a.findWindowLocked(id)
	if idx < 0 {
		return
	}
	w := ws[idx]
	copy(ws[idx:], ws[idx+1:])
	a.console.desktop.windows = ws[:len(ws)-1]
	if a.console.desktop.dragWinID == id {
		a.console.desktop.dragWinID = 0
	}
	if a.console.desktop.resizeWinID == id {
		a.console.desktop.resizeWinID = 0
	}
	if w.Kind == winShell && len(a.console.desktop.windows) == 0 {
		a.closeConsoleLocked()
	}
}

func (a *App) toggleZoomWindowLocked(id int) {
	w, _ := a.findWindowLocked(id)
	if w == nil {
		return
	}
	sw, sh := a.console.desktop.screenW, a.console.desktop.screenH
	if w.Zoomed {
		w.X, w.Y, w.W, w.H = w.Saved.X, w.Saved.Y, w.Saved.W, w.Saved.H
		w.Zoomed = false
	} else {
		w.Saved = wbRect{X: w.X, Y: w.Y, W: w.W, H: w.H}
		w.X = 110
		w.Y = wbMenuBarH + 4
		w.W = sw - 118
		w.H = sh - wbMenuBarH - 12
		w.Zoomed = true
	}
	a.clampWindowLocked(w)
}

func (a *App) cascadeWindowsLocked() {
	for i, w := range a.console.desktop.windows {
		w.Zoomed = false
		w.X = 120 + (i%6)*30
		w.Y = wbMenuBarH + 20 + (i%6)*26
		a.clampWindowLocked(w)
	}
}

// CycleDesktopWindow brings the bottom-most Workbench window to the front (Alt+Tab).
func (a *App) CycleDesktopWindow(now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.console.open || len(a.console.desktop.windows) < 2 {
		return
	}
	a.noteActivityLocked(now)
	a.console.desktop.openMenu = ""
	a.bringToFrontLocked(a.console.desktop.windows[0].ID)
}

func (a *App) runDesktopAsync(winID int, fn func(ctx context.Context, desktopGen, gen uint64)) {
	w, _ := a.findWindowLocked(winID)
	if w == nil {
		return
	}
	w.ReqGen++
	w.Busy = true
	w.ErrorMsg = ""
	gen := w.ReqGen
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	desktopGen := a.console.gen
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 90*time.Second)
		defer cancel()
		fn(ctx, desktopGen, gen)
	}()
}

func (a *App) withWindowGenLocked(desktopGen uint64, winID int, gen uint64, fn func(w *desktopWindow)) {
	if !a.console.open || a.console.gen != desktopGen {
		return
	}
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.ReqGen != gen {
		return
	}
	w.Busy = w.Saving
	fn(w)
}

func (a *App) loadFilesWindowLocked(winID int, dirPath string) {
	clean := cleanDesktopPath(dirPath)
	w, _ := a.findWindowLocked(winID)
	if w == nil {
		return
	}
	w.Path = clean
	w.Title = "Files: " + clean
	w.Status = "Loading..."
	if a.desktopSvc.ReadDir == nil {
		w.ErrorMsg = "Filesystem browsing unavailable."
		w.Status = "Unavailable"
		return
	}
	readDir := a.desktopSvc.ReadDir
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		entries, err := readDir(ctx, clean)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if err != nil {
				win.ErrorMsg = err.Error()
				win.Entries = nil
				win.Selected = 0
				win.Status = "Error"
				return
			}
			sortDesktopEntries(entries, win.SortBySize)
			win.Entries = entries
			if win.Selected >= len(entries) {
				win.Selected = maxInt(0, len(entries)-1)
			}
			win.Scroll = 0
			win.Status = fmt.Sprintf("%d item(s)", len(entries))
		})
		a.mu.Unlock()
	})
}

func sortDesktopEntries(entries []DesktopDirEntry, bySize bool) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		if bySize && entries[i].Size != entries[j].Size {
			return entries[i].Size > entries[j].Size
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

func (a *App) openDesktopFileLocked(fullPath string) {
	clean := cleanDesktopPath(fullPath)
	if strings.HasSuffix(strings.ToLower(clean), ".fcore") {
		if !a.desktopWritableLocked() || a.desktopSvc.Exec == nil {
			a.setDesktopToastLocked("Core install requires writable storage", time.Now())
			return
		}
		if qPath, ok := shellQuoteArg(clean); ok {
			a.console.desktop.prompt = &desktopPrompt{
				Kind:        "confirm",
				Title:       "Install & select core " + path.Base(clean) + "?",
				Path:        "Install Core",
				ExecCmd:     "packages install --select " + qPath,
				ConfirmOnly: true,
			}
		}
		return
	}
	if strings.HasSuffix(strings.ToLower(clean), ".png") {
		a.openDesktopWindowLocked(winImage, clean)
		return
	}
	a.openDesktopWindowLocked(winEditor, clean)
}

func (a *App) loadEditorWindowLocked(winID int, filePath string) {
	clean := cleanDesktopPath(filePath)
	w, _ := a.findWindowLocked(winID)
	if w == nil {
		return
	}
	if w.Saving {
		w.ErrorMsg = "Save in progress."
		return
	}
	w.FilePath = clean
	w.Title = "Edit: " + clean
	w.Loaded = false
	w.Modified = false
	w.SavePending = false
	w.EditRev = 0
	w.Lines = nil
	w.RawHex = nil
	w.Status = "Loading..."
	if a.desktopSvc.ReadFile == nil {
		w.ErrorMsg = "File reader unavailable."
		w.Status = "Unavailable"
		return
	}
	readFile := a.desktopSvc.ReadFile
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		data, truncated, err := readFile(ctx, clean, wbEditorMaxSize)
		var lines []string
		var hexLines []string
		binaryFile := false
		if err == nil {
			binaryFile = isBinarySample(data)
			hexLines = formatHexLines(data, 16)
			if !binaryFile {
				text := strings.ReplaceAll(string(data), "\r\n", "\n")
				text = strings.ReplaceAll(text, "\r", "\n")
				lines = strings.Split(text, "\n")
				if len(lines) == 0 {
					lines = []string{""}
				}
			}
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if err != nil {
				win.Loaded = false
				win.ErrorMsg = err.Error()
				win.Status = "Error"
				return
			}
			win.Loaded = true
			win.Binary = binaryFile
			win.HexMode = binaryFile
			win.Truncated = truncated
			win.RawHex = hexLines
			win.Lines = lines
			win.Modified = false
			win.EditRev = 0
			win.CursorLine = 0
			win.CursorCol = 0
			win.Scroll = 0
			win.HorizOff = 0
			if binaryFile {
				win.Status = fmt.Sprintf("%d bytes (hex, read-only)", len(data))
			} else if truncated {
				win.Status = fmt.Sprintf("truncated at %d bytes (read-only)", len(data))
			} else {
				win.Status = fmt.Sprintf("%d bytes, %d line(s)", len(data), len(lines))
			}
		})
		a.mu.Unlock()
	})
}

func (a *App) saveEditorWindowLocked(winID int, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winEditor {
		return
	}
	if !w.Loaded {
		w.ErrorMsg = "File not loaded yet."
		return
	}
	if !a.desktopWritableLocked() {
		w.ErrorMsg = "Storage is read-only."
		return
	}
	if w.HexMode || w.Binary || w.Truncated {
		w.ErrorMsg = "Read-only in hex/truncated mode."
		return
	}
	if a.desktopSvc.WriteFile == nil {
		w.ErrorMsg = "File writer unavailable."
		return
	}
	if w.Saving {
		w.SavePending = true
		w.Status = "Save queued..."
		return
	}
	target := w.FilePath
	payload := []byte(strings.Join(w.Lines, "\n"))
	savedRev := w.EditRev
	writeFile := a.desktopSvc.WriteFile
	desktopGen := a.console.gen
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	w.Saving = true
	w.SavePending = false
	w.Busy = true
	w.ErrorMsg = ""
	w.Status = "Saving..."
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 45*time.Second)
		defer cancel()
		err := writeFile(ctx, target, payload)
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.console.open || a.console.gen != desktopGen {
			return
		}
		win, _ := a.findWindowLocked(winID)
		if win == nil || win.Kind != winEditor || win.FilePath != target {
			return
		}
		win.Saving = false
		win.Busy = false
		if err != nil {
			win.SavePending = false
			win.ErrorMsg = err.Error()
			win.Status = "Save failed"
			return
		}
		if win.EditRev == savedRev {
			win.Modified = false
		}
		win.Status = fmt.Sprintf("Saved %d bytes", len(payload))
		a.setDesktopToastLocked("Saved "+target, time.Now())
		if win.SavePending {
			win.SavePending = false
			if win.Modified {
				a.saveEditorWindowLocked(winID, time.Now())
			}
		}
	}()
}

func (a *App) loadSystemTabLocked(winID int, tab string) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winSystem {
		return
	}
	w.Tab = tab
	w.Scroll = 0
	if a.desktopSvc.Exec == nil {
		w.Output = []string{"Shell command service unavailable."}
		w.Status = "Unavailable"
		return
	}
	var cmds []string
	switch tab {
	case "storage":
		cmds = []string{"df", "storage status"}
	case "bios":
		cmds = []string{"bios status"}
	case "network":
		cmds = []string{"net status", "ntp status"}
	case "hardware":
		cmds = []string{"usb", "hdmi status", "audio status", "bt status"}
	case "boot":
		cmds = []string{"boot status", "ssh status", "core status"}
	default:
		w.Tab = "system"
		cmds = []string{"uname", "status", "date"}
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Refreshing..."
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		var outLines []string
		for i, c := range cmds {
			if i > 0 {
				outLines = append(outLines, "")
			}
			outLines = append(outLines, "$ "+c)
			txt, _ := execFn(ctx, c)
			for _, ln := range splitCleanLines(txt) {
				outLines = append(outLines, ln)
			}
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = outLines
			win.Status = "Updated"
		})
		a.mu.Unlock()
	})
}

func (a *App) runFSCheckLocked(winID int, cmd string) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winFSCheck {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		return
	}
	execFn := a.desktopSvc.Exec
	w.CheckTag = "Running"
	w.Status = "Running: " + cmd
	w.Scroll = 0
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := append([]string{"$ " + cmd}, splitCleanLines(txt)...)
		tag := "CLEAN"
		switch {
		case rc != 0 || strings.Contains(txt, "ISSUES"):
			tag = "ISSUES"
		case strings.HasPrefix(cmd, "fsck schedule"):
			tag = "Scheduled"
		case cmd == "fsck log":
			tag = "Log"
		case cmd == "fsck status":
			if strings.Contains(txt, "pending: yes") || strings.Contains(txt, "pending: invalid") {
				tag = "Scheduled"
			} else {
				tag = "OK"
			}
		case cmd == "fsck cancel":
			tag = "OK"
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = lines
			win.CheckTag = tag
			win.Status = fmt.Sprintf("Finished (rc=%d)", rc)
		})
		a.mu.Unlock()
	})
}

func (a *App) runQuickToolLocked(cmd string, label string, now time.Time) {
	if a.desktopSvc.Exec == nil {
		a.setDesktopToastLocked(label+" unavailable", now)
		return
	}
	execFn := a.desktopSvc.Exec
	a.setDesktopToastLocked(label+"...", now)
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	desktopGen := a.console.gen
	go func() {
		ctx, cancel := context.WithTimeout(baseCtx, 90*time.Second)
		defer cancel()
		out, rc := execFn(ctx, cmd)
		first := firstNonEmptyLine(out)
		msg := label + " done"
		if rc != 0 {
			msg = fmt.Sprintf("%s failed (rc=%d)", label, rc)
		}
		if first != "" {
			if len(first) > 48 {
				first = first[:48]
			}
			msg = first
		}
		a.mu.Lock()
		if a.console.open && a.console.gen == desktopGen {
			a.setDesktopToastLocked(msg, time.Now())
			if rc == 0 && strings.HasPrefix(cmd, "packages install ") {
				for _, w := range a.console.desktop.windows {
					if w.Kind == winPackages {
						a.loadPackagesWindowLocked(w.ID)
						break
					}
				}
			}
		}
		a.mu.Unlock()
	}()
}

// defaultUSBGameCopyDest maps known FESDATA3 media extensions to a directory
// scanned by nativefabric.fesData3SystemScans so copied USB games appear in
// Tenfoot after `packages refresh`.
func defaultUSBGameCopyDest(src string) (string, bool) {
	name := path.Base(src)
	// Both machines use .tap. Respect C64 folders on the source drive
	// without guessing the encoding or reading a file on the UI thread.
	if strings.EqualFold(path.Ext(name), ".tap") {
		for _, part := range strings.Split(path.Dir(src), "/") {
			if strings.EqualFold(part, "c64") || strings.EqualFold(part, "Commodore 64") || strings.EqualFold(part, "Commodore64") {
				return "/fesdata3/games/c64/" + name, true
			}
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".gdi":
		return "/fesdata3/games/dc/" + name, true
	case ".p":
		return "/fesdata3/games/zx81/" + name, true
	case ".tap", ".tzx", ".pzx", ".sna":
		return "/fesdata3/games/spectrum/" + name, true
	case ".dsk":
		return "/fesdata3/games/spectrum-plus3/" + name, true
	case ".d64":
		return "/fesdata3/games/c64/" + name, true
	case ".st":
		return "/fesdata3/games/atari-st/" + name, true
	case ".img":
		return "/fesdata3/games/pcxt-dos/" + name, true
	case ".vhd":
		return "/fesdata3/games/pc386/" + name, true
	default:
		return "", false
	}
}

func (a *App) runPromptConfirmLocked(now time.Time) {
	p := a.console.desktop.prompt
	if p == nil {
		return
	}
	a.console.desktop.prompt = nil
	val := strings.TrimSpace(p.Value)

	desktopGen := a.console.gen
	activeFilesID := 0
	for i := len(a.console.desktop.windows) - 1; i >= 0; i-- {
		if a.console.desktop.windows[i].Kind == winFiles {
			activeFilesID = a.console.desktop.windows[i].ID
			break
		}
	}

	switch p.Kind {
	case "mkdir":
		if val == "" || a.desktopSvc.Mkdir == nil {
			return
		}
		target := joinDesktopPath(p.Path, val)
		mkdirFn := a.desktopSvc.Mkdir
		go func() {
			err := mkdirFn(context.Background(), target)
			a.mu.Lock()
			if a.console.open && a.console.gen == desktopGen {
				if err != nil {
					a.setDesktopToastLocked("mkdir failed: "+err.Error(), now)
				} else {
					a.setDesktopToastLocked("Created "+target, now)
					if activeFilesID != 0 {
						if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
							a.loadFilesWindowLocked(fw.ID, fw.Path)
						}
					}
				}
			}
			a.mu.Unlock()
		}()
	case "mkfile":
		if val == "" || a.desktopSvc.WriteFile == nil {
			return
		}
		target := joinDesktopPath(p.Path, val)
		writeFn := a.desktopSvc.WriteFile
		readDirFn := a.desktopSvc.ReadDir
		readFileFn := a.desktopSvc.ReadFile
		go func() {
			ctx := context.Background()
			exists := false
			if readDirFn != nil {
				dir := path.Dir(target)
				base := path.Base(target)
				if entries, err := readDirFn(ctx, dir); err == nil {
					for _, e := range entries {
						if e.Name == base {
							exists = true
							break
						}
					}
				}
			}
			if !exists && readFileFn != nil {
				if _, _, err := readFileFn(ctx, target, 1); err == nil {
					exists = true
				}
			}
			if exists {
				a.mu.Lock()
				if a.console.open && a.console.gen == desktopGen {
					a.setDesktopToastLocked("Already exists: "+target, now)
				}
				a.mu.Unlock()
				return
			}
			err := writeFn(ctx, target, []byte{})
			a.mu.Lock()
			if a.console.open && a.console.gen == desktopGen {
				if err != nil {
					a.setDesktopToastLocked("new file failed: "+err.Error(), now)
				} else {
					a.setDesktopToastLocked("Created "+target, now)
					if activeFilesID != 0 {
						if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
							a.loadFilesWindowLocked(fw.ID, fw.Path)
						}
					}
					a.openDesktopWindowLocked(winEditor, target)
				}
			}
			a.mu.Unlock()
		}()
	case "rename":
		if val == "" {
			return
		}
		dst := val
		if !strings.HasPrefix(dst, "/") {
			dst = joinDesktopPath(path.Dir(p.Path), dst)
		}
		src := p.Path
		if a.desktopSvc.Rename != nil {
			renFn := a.desktopSvc.Rename
			go func() {
				err := renFn(context.Background(), src, dst)
				a.mu.Lock()
				if a.console.open && a.console.gen == desktopGen {
					if err != nil {
						a.setDesktopToastLocked("rename failed: "+err.Error(), now)
					} else {
						a.setDesktopToastLocked("Renamed to "+dst, now)
						if activeFilesID != 0 {
							if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
								a.loadFilesWindowLocked(fw.ID, fw.Path)
							}
						}
					}
				}
				a.mu.Unlock()
			}()
		} else if a.desktopSvc.Exec != nil {
			qsrc, ok1 := shellQuoteArg(src)
			qdst, ok2 := shellQuoteArg(dst)
			if !ok1 || !ok2 {
				a.setDesktopToastLocked("Invalid filename characters", now)
				return
			}
			execFn := a.desktopSvc.Exec
			cmd := "mv " + qsrc + " " + qdst
			go func() {
				out, rc := execFn(context.Background(), cmd)
				a.mu.Lock()
				if a.console.open && a.console.gen == desktopGen {
					if rc != 0 {
						msg := firstNonEmptyLine(out)
						if msg == "" {
							msg = fmt.Sprintf("rc=%d", rc)
						}
						a.setDesktopToastLocked("rename failed: "+msg, now)
					} else {
						a.setDesktopToastLocked("Renamed to "+dst, now)
						if activeFilesID != 0 {
							if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
								a.loadFilesWindowLocked(fw.ID, fw.Path)
							}
						}
					}
				}
				a.mu.Unlock()
			}()
		}
	case "copy":
		if val == "" || a.desktopSvc.CopyFile == nil {
			return
		}
		dst := val
		if !strings.HasPrefix(dst, "/") {
			dst = joinDesktopPath(path.Dir(p.Path), dst)
		}
		src := p.Path
		copyFn := a.desktopSvc.CopyFile
		execFn := a.desktopSvc.Exec
		a.setDesktopToastLocked("Copying "+path.Base(src)+"...", now)
		go func() {
			ctx := context.Background()
			err := copyFn(ctx, src, dst)
			if err == nil && (strings.HasPrefix(dst, "/fesdata3/games/") || strings.HasPrefix(dst, "/fesdata3/disk-images/")) && execFn != nil {
				_, _ = execFn(ctx, "packages refresh")
			}
			a.mu.Lock()
			if a.console.open && a.console.gen == desktopGen {
				if err != nil {
					a.setDesktopToastLocked("copy failed: "+err.Error(), now)
				} else {
					a.setDesktopToastLocked("Copied to "+dst, now)
					if activeFilesID != 0 {
						if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
							a.loadFilesWindowLocked(fw.ID, fw.Path)
						}
					}
				}
			}
			a.mu.Unlock()
		}()
	case "delete":
		if a.desktopSvc.Remove == nil {
			return
		}
		target := p.Path
		rmFn := a.desktopSvc.Remove
		recursive := p.Recursive
		go func() {
			err := rmFn(context.Background(), target, recursive)
			a.mu.Lock()
			if a.console.open && a.console.gen == desktopGen {
				if err != nil {
					a.setDesktopToastLocked("delete failed: "+err.Error(), now)
				} else {
					a.setDesktopToastLocked("Deleted "+target, now)
					if activeFilesID != 0 {
						if fw, _ := a.findWindowLocked(activeFilesID); fw != nil && fw.Kind == winFiles {
							a.loadFilesWindowLocked(fw.ID, fw.Path)
						}
					}
				}
			}
			a.mu.Unlock()
		}()
	case "unzip":
		if a.desktopSvc.Exec == nil {
			return
		}
		dest := val
		if dest == "" {
			dest = path.Dir(p.Path)
		}
		qsrc, ok1 := shellQuoteArg(p.Path)
		qdst, ok2 := shellQuoteArg(dest)
		if !ok1 || !ok2 {
			a.setDesktopToastLocked("Invalid archive or destination path", now)
			return
		}
		a.runQuickToolLocked("unzip "+qsrc+" -d "+qdst, "Unzip", now)
	case "restore-path":
		if val == "" {
			return
		}
		qPath, ok := shellQuoteArg(val)
		if !ok {
			a.setDesktopToastLocked("Invalid backup path", now)
			return
		}
		a.console.desktop.prompt = &desktopPrompt{
			Kind:        "confirm",
			Title:       "Restore backup " + path.Base(val) + "?",
			Path:        "Restore",
			ExecCmd:     "restore " + qPath,
			ConfirmOnly: true,
		}
	case "pkg-install-path":
		if val == "" {
			return
		}
		qPath, ok := shellQuoteArg(val)
		if !ok {
			a.setDesktopToastLocked("Invalid package path", now)
			return
		}
		a.console.desktop.prompt = &desktopPrompt{
			Kind:        "confirm",
			Title:       "Install & select core " + path.Base(val) + "?",
			Path:        "Install Core",
			ExecCmd:     "packages install --select " + qPath,
			WinID:       p.WinID,
			ConfirmOnly: true,
		}
	case "find":
		if val == "" {
			return
		}
		qdir, ok1 := shellQuoteArg(p.Path)
		qglob, ok2 := shellQuoteArg(val)
		if !ok1 || !ok2 {
			a.setDesktopToastLocked("Invalid search pattern", now)
			return
		}
		a.openDesktopWindowLocked(winLogs, "find "+qdir+" -name "+qglob)
	case "log-filter":
		if w, _ := a.findWindowLocked(p.WinID); w != nil && w.Kind == winLogs {
			w.Filter = val
			w.Scroll = 0
			w.Selected = 0
			a.applyLogFilterLocked(w)
		}
	case "prefs-exec":
		if val == "" || p.ExecCmd == "" {
			return
		}
		qArgs, ok := shellQuoteTokens(val)
		if !ok {
			a.setDesktopToastLocked("Invalid command arguments", now)
			return
		}
		a.runPrefsExecLocked(p.WinID, p.ExecCmd+" "+qArgs, now)
	case "sys-exec":
		if p.ExecCmd == "" {
			return
		}
		if val == "" {
			a.runSystemExecLocked(p.WinID, p.ExecCmd, now)
			return
		}
		qArgs, ok := shellQuoteTokens(val)
		if !ok {
			a.setDesktopToastLocked("Invalid command arguments", now)
			return
		}
		a.runSystemExecLocked(p.WinID, p.ExecCmd+" "+qArgs, now)
	case "shell-cmd":
		if val == "" {
			return
		}
		a.sendShellCommandLocked(val + "\r")
	case "hw-exec":
		if val == "" || p.ExecCmd == "" {
			return
		}
		qArgs, ok := shellQuoteTokens(val)
		if !ok {
			a.setDesktopToastLocked("Invalid command arguments", now)
			return
		}
		a.runHardwareExecLocked(p.WinID, p.ExecCmd+" "+qArgs, now)
	case "confirm":
		if p.ExecCmd == "" {
			return
		}
		if w, _ := a.findWindowLocked(p.WinID); w != nil {
			switch w.Kind {
			case winFSCheck:
				a.runFSCheckLocked(w.ID, p.ExecCmd)
				return
			case winPackages:
				a.runPackagesCmdLocked(w.ID, p.ExecCmd, now)
				return
			case winPrefs:
				a.runPrefsExecLocked(w.ID, p.ExecCmd, now)
				return
			case winHardware:
				a.runHardwareExecLocked(w.ID, p.ExecCmd, now)
				return
			case winSystem:
				a.runSystemExecLocked(w.ID, p.ExecCmd, now)
				return
			}
		}
		a.runQuickToolLocked(p.ExecCmd, p.Path, now)
	}
}

func shellQuoteArg(s string) (string, bool) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", false
	}
	return strconv.Quote(s), true
}

func shellQuoteTokens(line string) (string, bool) {
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", false
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return "", false
	}
	quoted := make([]string, len(toks))
	for i, tok := range toks {
		q, ok := shellQuoteArg(tok)
		if !ok {
			return "", false
		}
		quoted[i] = q
	}
	return strings.Join(quoted, " "), true
}

func (a *App) loadPrefsTabLocked(winID int, tab string) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winPrefs {
		return
	}
	switch tab {
	case "network", "smb", "ssh", "boot", "ntp":
		w.Tab = tab
	default:
		w.Tab = "network"
	}
	w.Scroll = 0
	if a.desktopSvc.Exec == nil {
		w.Output = []string{"Shell command service unavailable."}
		w.Status = "Unavailable"
		return
	}
	execFn := a.desktopSvc.Exec
	curTab := w.Tab
	w.Status = "Refreshing..."
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		var outLines []string
		switch curTab {
		case "network":
			outLines = append(outLines, "$ net status")
			txt, _ := execFn(ctx, "net status")
			outLines = append(outLines, splitCleanLines(txt)...)
		case "smb":
			outLines = append(outLines, "$ smb status")
			txt, _ := execFn(ctx, "smb status")
			outLines = append(outLines, splitCleanLines(txt)...)
		case "ssh":
			outLines = append(outLines, "$ ssh status")
			sshTxt, _ := execFn(ctx, "ssh status")
			outLines = append(outLines, splitCleanLines(sshTxt)...)
			netTxt, _ := execFn(ctx, "net status")
			if ip := parseKVLine(netTxt, "Address:"); ip != "" {
				user := parseKVLine(sshTxt, "Username:")
				if user == "" {
					user = "fes"
				}
				port := parseKVLine(sshTxt, "Port:")
				hint := fmt.Sprintf("Connect: ssh %s@%s", user, ip)
				if port != "" && port != "22" {
					hint += " -p " + port
				}
				outLines = append(outLines, "", hint)
			}
			if parseKVLine(sshTxt, "Configured:") == "true" && parseKVLine(sshTxt, "Running:") == "false" {
				outLines = append(outLines, "", "Note: SSH starts when Developer Mode is enabled in Settings -> Developer Mode.")
			}
			outLines = append(outLines, "", "SSH config changes apply on reboot; Dev On/Off toggles live.")
		case "boot":
			outLines = append(outLines, "$ boot status")
			txt, _ := execFn(ctx, "boot status")
			outLines = append(outLines, splitCleanLines(txt)...)
			outLines = append(outLines, "", "Switch/Reboot/Poweroff require confirmation.")
		case "ntp":
			outLines = append(outLines, "$ date")
			dt, _ := execFn(ctx, "date")
			outLines = append(outLines, splitCleanLines(dt)...)
			outLines = append(outLines, "", "$ ntp status")
			nt, _ := execFn(ctx, "ntp status")
			outLines = append(outLines, splitCleanLines(nt)...)
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = outLines
			win.Status = "Updated (" + curTab + ")"
		})
		a.mu.Unlock()
	})
}

func (a *App) openSMBDriveLocked(now time.Time) {
	if a.desktopSvc.SMBMounted != nil {
		if !a.desktopSvc.SMBMounted() {
			pw := a.openDesktopWindowLocked(winPrefs, "smb")
			if pw != nil && pw.Tab != "smb" {
				a.loadPrefsTabLocked(pw.ID, "smb")
			}
			a.setDesktopToastLocked("Mount a NAS/SMB share first", now)
			return
		}
		a.openDesktopWindowLocked(winFiles, "/smb0")
		return
	}
	if a.desktopSvc.StatMounts != nil {
		statFn := a.desktopSvc.StatMounts
		desktopGen := a.console.gen
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			mounts := statFn(ctx)
			cancel()
			mounted := false
			for _, m := range mounts {
				if strings.HasPrefix(strings.TrimSpace(m), "/smb0") {
					mounted = true
					break
				}
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			if !a.console.open || a.console.gen != desktopGen {
				return
			}
			if !mounted {
				pw := a.openDesktopWindowLocked(winPrefs, "smb")
				if pw != nil && pw.Tab != "smb" {
					a.loadPrefsTabLocked(pw.ID, "smb")
				}
				a.setDesktopToastLocked("Mount a NAS/SMB share first", time.Now())
				return
			}
			a.openDesktopWindowLocked(winFiles, "/smb0")
		}()
		return
	}
	a.openDesktopWindowLocked(winFiles, "/smb0")
}

func parseKVLine(text, key string) string {
	for _, ln := range splitCleanLines(text) {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, key) {
			return strings.TrimSpace(strings.TrimPrefix(ln, key))
		}
	}
	return ""
}

func (a *App) runSystemExecLocked(winID int, cmd string, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winSystem {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		return
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Running: " + cmd
	w.Scroll = 0
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := append([]string{"$ " + cmd}, splitCleanLines(txt)...)
		if strings.HasPrefix(cmd, "storage ") {
			for _, refreshCmd := range []string{"df", "storage status"} {
				rtxt, _ := execFn(ctx, refreshCmd)
				lines = append(lines, "", "$ "+refreshCmd)
				lines = append(lines, splitCleanLines(rtxt)...)
			}
		} else if strings.HasPrefix(cmd, "bios import") {
			rtxt, _ := execFn(ctx, "bios status")
			lines = append(lines, "", "$ bios status")
			lines = append(lines, splitCleanLines(rtxt)...)
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = lines
			win.Status = fmt.Sprintf("Done (rc=%d)", rc)
			if rc == 0 {
				a.setDesktopToastLocked("Completed: "+cmd, now)
			} else {
				win.ErrorMsg = firstNonEmptyLine(txt)
			}
		})
		a.mu.Unlock()
	})
}

func (a *App) runPrefsExecLocked(winID int, cmd string, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winPrefs {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		return
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Running: " + cmd
	w.Scroll = 0
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := append([]string{"$ " + cmd}, splitCleanLines(txt)...)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = lines
			win.Status = fmt.Sprintf("Done (rc=%d)", rc)
			if rc == 0 {
				a.setDesktopToastLocked("Completed: "+cmd, now)
			} else {
				win.ErrorMsg = firstNonEmptyLine(txt)
			}
		})
		a.mu.Unlock()
	})
}

func parsePackageList(txt string) []DesktopPackageEntry {
	var out []DesktopPackageEntry
	for _, raw := range splitCleanLines(txt) {
		if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "(") {
			continue
		}
		selected := strings.HasPrefix(raw, "*")
		fields := strings.Fields(strings.TrimPrefix(raw, "*"))
		if len(fields) < 3 {
			continue
		}
		out = append(out, DesktopPackageEntry{
			Selected:  selected,
			CoreID:    fields[0],
			Version:   fields[1],
			PackageID: fields[2],
		})
	}
	return out
}

func (a *App) loadPackagesWindowLocked(winID int) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winPackages {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		w.Status = "Unavailable"
		return
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Loading packages..."
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		pkgTxt, pkgRC := execFn(ctx, "packages list")
		coreTxt, _ := execFn(ctx, "core status")
		pkgs := parsePackageList(pkgTxt)
		coreLine := firstNonEmptyLine(coreTxt)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if pkgRC != 0 {
				win.ErrorMsg = firstNonEmptyLine(pkgTxt)
				win.Packages = nil
				win.Selected = 0
				win.Status = "Error"
				return
			}
			win.Packages = pkgs
			if win.Selected >= len(pkgs) {
				win.Selected = maxInt(0, len(pkgs)-1)
			}
			win.Scroll = 0
			status := fmt.Sprintf("%d package(s)", len(pkgs))
			if coreLine != "" {
				status += " · " + coreLine
			}
			win.Status = status
		})
		a.mu.Unlock()
	})
}

func (a *App) runPackagesCmdLocked(winID int, cmd string, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winPackages {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		return
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Running: " + cmd
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if rc != 0 {
				win.ErrorMsg = firstNonEmptyLine(txt)
				win.Status = fmt.Sprintf("Failed (rc=%d)", rc)
				return
			}
			a.setDesktopToastLocked(firstNonEmptyLine(txt), now)
			a.loadPackagesWindowLocked(winID)
		})
		a.mu.Unlock()
	})
}

func (a *App) loadLogsWindowLocked(winID int) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winLogs {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.Output = []string{"Shell command service unavailable."}
		w.Status = "Unavailable"
		return
	}
	cmd := w.LogCmd
	if cmd == "" {
		cmd = "dmesg -n 200"
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Loading..."
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := splitCleanLines(txt)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if rc != 0 {
				win.ErrorMsg = firstNonEmptyLine(txt)
			}
			win.RawLogs = lines
			a.applyLogFilterLocked(win)
		})
		a.mu.Unlock()
	})
}

func (a *App) applyLogFilterLocked(w *desktopWindow) {
	if w == nil || w.Kind != winLogs {
		return
	}
	q := strings.ToLower(strings.TrimSpace(w.Filter))
	if q == "" {
		w.Output = append([]string(nil), w.RawLogs...)
	} else {
		filtered := make([]string, 0, len(w.RawLogs))
		for _, ln := range w.RawLogs {
			if strings.Contains(strings.ToLower(ln), q) {
				filtered = append(filtered, ln)
			}
		}
		w.Output = filtered
	}
	if w.Selected >= len(w.Output) {
		w.Selected = maxInt(0, len(w.Output)-1)
	}
	if w.Scroll >= len(w.Output) {
		w.Scroll = 0
	}
	if q != "" {
		w.Status = fmt.Sprintf("%d/%d line(s) matching %q", len(w.Output), len(w.RawLogs), w.Filter)
	} else {
		w.Status = fmt.Sprintf("%d line(s)", len(w.Output))
	}
}

func (a *App) saveLogsWindowLocked(winID int, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winLogs {
		return
	}
	if !a.desktopWritableLocked() {
		w.ErrorMsg = "Storage is read-only."
		return
	}
	if a.desktopSvc.WriteFile == nil {
		w.ErrorMsg = "File writer unavailable."
		return
	}
	target := "/FES/DMESG.LOG"
	if w.FindMode {
		target = "/FES/FIND.TXT"
	}
	payload := []byte(strings.Join(w.Output, "\n") + "\n")
	writeFn := a.desktopSvc.WriteFile
	desktopGen := a.console.gen
	go func() {
		err := writeFn(context.Background(), target, payload)
		a.mu.Lock()
		if a.console.open && a.console.gen == desktopGen {
			if err != nil {
				a.setDesktopToastLocked("Save failed: "+err.Error(), now)
			} else {
				a.setDesktopToastLocked("Saved "+target, now)
				if lw, _ := a.findWindowLocked(winID); lw != nil && lw.Kind == winLogs {
					lw.Status = fmt.Sprintf("Saved %d bytes to %s", len(payload), target)
				}
			}
		}
		a.mu.Unlock()
	}()
}

func (a *App) loadImageWindowLocked(winID int, filePath string) {
	clean := cleanDesktopPath(filePath)
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winImage {
		return
	}
	w.FilePath = clean
	w.Title = "Image: " + clean
	w.Image = nil
	w.ImgW = 0
	w.ImgH = 0
	w.Status = "Loading..."
	if a.desktopSvc.ReadFile == nil {
		w.ErrorMsg = "File reader unavailable."
		w.Status = "Unavailable"
		return
	}
	readFile := a.desktopSvc.ReadFile
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		data, truncated, err := readFile(ctx, clean, wbImageMaxSize)
		var rgba *image.RGBA
		var iw, ih int
		if err == nil && truncated {
			err = fmt.Errorf("image exceeds %d bytes limit", wbImageMaxSize)
		}
		if err == nil {
			cfg, cfgErr := png.DecodeConfig(bytes.NewReader(data))
			if cfgErr != nil {
				err = fmt.Errorf("invalid PNG: %w", cfgErr)
			} else if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > wbImageMaxDim || cfg.Height > wbImageMaxDim {
				err = fmt.Errorf("PNG dimensions %dx%d exceed %dx%d cap", cfg.Width, cfg.Height, wbImageMaxDim, wbImageMaxDim)
			} else {
				decoded, decErr := png.Decode(bytes.NewReader(data))
				if decErr != nil {
					err = fmt.Errorf("decode PNG: %w", decErr)
				} else {
					iw, ih = cfg.Width, cfg.Height
					if existing, ok := decoded.(*image.RGBA); ok {
						rgba = existing
					} else {
						b := decoded.Bounds()
						rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
						draw.Draw(rgba, rgba.Bounds(), decoded, b.Min, draw.Src)
					}
				}
			}
		}
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			if err != nil {
				win.Image = nil
				win.ErrorMsg = err.Error()
				win.Status = "Image error"
				return
			}
			win.Image = rgba
			win.ImgW = iw
			win.ImgH = ih
			mode := "fit"
			if win.ImgNative {
				mode = "1:1"
			}
			win.Status = fmt.Sprintf("%dx%d PNG (%d bytes, %s)", iw, ih, len(data), mode)
		})
		a.mu.Unlock()
	})
}

func (a *App) desktopTaskbarLocked(menus []DesktopMenuSnapshot) []DesktopTaskbarItem {
	ws := a.console.desktop.windows
	if len(ws) == 0 || len(menus) == 0 {
		return nil
	}
	sw := a.console.desktop.screenW
	startX := menus[len(menus)-1].Rect.X + menus[len(menus)-1].Rect.W + 8
	endX := sw - 196
	avail := endX - startX
	if avail < 60 {
		return nil
	}
	ordered := make([]*desktopWindow, len(ws))
	copy(ordered, ws)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	activeID := 0
	if active := a.activeWindowLocked(); active != nil {
		activeID = active.ID
	}
	gap := 3
	maxFit := (avail + gap) / (54 + gap)
	if maxFit < 1 {
		return nil
	}
	count := minInt(len(ordered), maxFit)
	pillW := (avail - (count-1)*gap) / count
	if pillW > 116 {
		pillW = 116
	}
	out := make([]DesktopTaskbarItem, 0, count)
	x := startX
	for i := 0; i < count; i++ {
		w := ordered[i]
		lbl := w.Title
		if len(lbl) > 12 {
			if idx := strings.Index(lbl, ":"); idx > 0 {
				lbl = lbl[:idx]
			}
		}
		out = append(out, DesktopTaskbarItem{
			WinID:  w.ID,
			Label:  lbl,
			Rect:   wbRect{X: x, Y: 2, W: pillW, H: wbMenuBarH - 4},
			Active: w.ID == activeID,
		})
		x += pillW + gap
	}
	return out
}

func (a *App) loadHardwareTabLocked(winID int, tab string) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winHardware {
		return
	}
	switch tab {
	case "bt", "hdmi", "audio", "usb":
		w.Tab = tab
	default:
		w.Tab = "bt"
	}
	w.Scroll = 0
	if a.desktopSvc.Exec == nil {
		w.Output = []string{"Shell command service unavailable."}
		w.Status = "Unavailable"
		return
	}
	execFn := a.desktopSvc.Exec
	curTab := w.Tab
	cmd := "bt status"
	switch curTab {
	case "hdmi":
		cmd = "hdmi status"
	case "audio":
		cmd = "audio status"
	case "usb":
		cmd = "usb"
	}
	w.Status = "Refreshing..."
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := append([]string{"$ " + cmd}, splitCleanLines(txt)...)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = lines
			if rc != 0 {
				win.ErrorMsg = firstNonEmptyLine(txt)
				win.Status = fmt.Sprintf("Done (rc=%d)", rc)
			} else {
				win.Status = "Updated (" + curTab + ")"
			}
		})
		a.mu.Unlock()
	})
}

func (a *App) runHardwareExecLocked(winID int, cmd string, now time.Time) {
	w, _ := a.findWindowLocked(winID)
	if w == nil || w.Kind != winHardware {
		return
	}
	if a.desktopSvc.Exec == nil {
		w.ErrorMsg = "Shell command service unavailable."
		return
	}
	execFn := a.desktopSvc.Exec
	w.Status = "Running: " + cmd
	w.Scroll = 0
	a.runDesktopAsync(winID, func(ctx context.Context, desktopGen, gen uint64) {
		txt, rc := execFn(ctx, cmd)
		lines := append([]string{"$ " + cmd}, splitCleanLines(txt)...)
		a.mu.Lock()
		a.withWindowGenLocked(desktopGen, winID, gen, func(win *desktopWindow) {
			win.Output = lines
			win.Status = fmt.Sprintf("Done (rc=%d)", rc)
			if rc == 0 {
				a.setDesktopToastLocked("Completed: "+cmd, now)
			} else {
				win.ErrorMsg = firstNonEmptyLine(txt)
			}
		})
		a.mu.Unlock()
	})
}

func (a *App) desktopSnapshotLocked(now time.Time) DesktopSnapshot {
	d := &a.console.desktop
	if !a.console.open || !d.initialized {
		return DesktopSnapshot{}
	}
	menus, exitRect := a.desktopMenusLocked()
	icons := make([]DesktopIconSnapshot, len(d.icons))
	for i, ic := range d.icons {
		icons[i] = DesktopIconSnapshot{
			ID:       ic.ID,
			Label:    ic.Label,
			Kind:     ic.Kind,
			X:        ic.X,
			Y:        ic.Y,
			Selected: d.selectedIco == ic.ID,
		}
	}
	wins := make([]DesktopWindowSnapshot, len(d.windows))
	for i, w := range d.windows {
		active := i == len(d.windows)-1
		ws := DesktopWindowSnapshot{
			ID:          w.ID,
			Kind:        w.Kind,
			Title:       w.Title,
			X:           w.X,
			Y:           w.Y,
			W:           w.W,
			H:           w.H,
			Active:      active,
			Zoomed:      w.Zoomed,
			Scroll:      w.Scroll,
			Busy:        w.Busy,
			Status:      w.Status,
			ErrorMsg:    w.ErrorMsg,
			Path:        w.Path,
			Selected:    w.Selected,
			SortBySize:  w.SortBySize,
			FilePath:    w.FilePath,
			HexMode:     w.HexMode,
			Binary:      w.Binary,
			Truncated:   w.Truncated,
			Modified:    w.Modified,
			CursorLine:  w.CursorLine,
			CursorCol:   w.CursorCol,
			HorizOff:    w.HorizOff,
			Tab:         w.Tab,
			CheckTag:    w.CheckTag,
			Filter:      w.Filter,
			FindMode:    w.FindMode,
			Image:       w.Image,
			ImgW:        w.ImgW,
			ImgH:        w.ImgH,
			ImgNative:   w.ImgNative,
			TestPattern: w.TestPattern,
		}
		if len(w.Entries) > 0 {
			ws.Entries = append([]DesktopDirEntry(nil), w.Entries...)
		}
		if len(w.Packages) > 0 {
			ws.Packages = append([]DesktopPackageEntry(nil), w.Packages...)
		}
		if w.Kind == winEditor {
			if w.HexMode {
				ws.Lines = append([]string(nil), w.RawHex...)
			} else {
				ws.Lines = append([]string(nil), w.Lines...)
			}
		} else if len(w.Output) > 0 {
			ws.Output = append([]string(nil), w.Output...)
		}
		wins[i] = ws
	}
	var promptSnap *DesktopPromptSnapshot
	if d.prompt != nil {
		promptSnap = &DesktopPromptSnapshot{
			Kind:        d.prompt.Kind,
			Title:       d.prompt.Title,
			Value:       d.prompt.Value,
			Cursor:      d.prompt.Cursor,
			ConfirmOnly: d.prompt.ConfirmOnly,
		}
		if !d.prompt.ConfirmOnly {
			oskSnap := (&shared.TextField{Buffer: d.prompt.Value, OSK: d.prompt.OSK}).Snapshot()
			promptSnap.OSKPage = oskSnap.Page
			promptSnap.OSKRows = oskSnap.Rows
		}
	}
	toast := ""
	if d.toast != "" && (d.toastUntil.IsZero() || now.Before(d.toastUntil)) {
		toast = d.toast
	}
	var shellLines []string
	var crow, ccol, cscroll int
	if a.console.screen != nil {
		shellLines, crow, ccol, cscroll = a.console.screen.snapshot(a.console.scrollOffset)
		a.console.scrollOffset = cscroll
	}
	var padIDs []int
	for id := range a.pads {
		padIDs = append(padIDs, id)
	}
	sort.Ints(padIDs)
	var padLines []string
	for _, id := range padIDs {
		p := a.pads[id]
		padLines = append(padLines, fmt.Sprintf("P%d: %s (%04x:%04x)", id, p.Name, p.Vendor, p.Product))
	}
	return DesktopSnapshot{
		Active:       true,
		ScreenW:      d.screenW,
		ScreenH:      d.screenH,
		Writable:     d.writable,
		CursorX:      d.cursorX,
		CursorY:      d.cursorY,
		CursorVis:    d.cursorVis,
		LeftDown:     d.leftDown,
		LastPadCmd:   d.lastPadCmd,
		Pads:         padLines,
		Icons:        icons,
		Menus:        menus,
		Taskbar:      a.desktopTaskbarLocked(menus),
		ExitRect:     exitRect,
		Windows:      wins,
		Prompt:       promptSnap,
		Toast:        toast,
		ShellRunning: a.console.running,
		ShellLines:   shellLines,
		ShellRow:     crow,
		ShellCol:     ccol,
		ShellScroll:  cscroll,
	}
}

func cleanDesktopPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return path.Clean(p)
}

func joinDesktopPath(dir, name string) string {
	if strings.HasPrefix(name, "/") {
		return path.Clean(name)
	}
	return path.Clean(path.Join(cleanDesktopPath(dir), name))
}

func isBinarySample(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	check := data
	if len(check) > 4096 {
		check = check[:4096]
	}
	if bytes.IndexByte(check, 0) >= 0 {
		return true
	}
	nonPrint := 0
	for _, b := range check {
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			nonPrint++
		}
	}
	return nonPrint*10 > len(check)
}

func formatHexLines(data []byte, width int) []string {
	if len(data) == 0 {
		return []string{"(empty file)"}
	}
	lines := make([]string, 0, (len(data)+width-1)/width)
	for off := 0; off < len(data); off += width {
		end := minInt(off+width, len(data))
		var b strings.Builder
		fmt.Fprintf(&b, "%06x  ", off)
		for i := off; i < off+width; i++ {
			if i < end {
				fmt.Fprintf(&b, "%02x ", data[i])
			} else {
				b.WriteString("   ")
			}
			if i == off+7 {
				b.WriteByte(' ')
			}
		}
		b.WriteString(" |")
		for i := off; i < end; i++ {
			c := data[i]
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('|')
		lines = append(lines, b.String())
	}
	return lines
}

func splitCleanLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{}
	}
	return strings.Split(s, "\n")
}

func firstNonEmptyLine(s string) string {
	for _, ln := range splitCleanLines(s) {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			return ln
		}
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
