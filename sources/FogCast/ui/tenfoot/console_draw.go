package tenfoot

import (
	"fmt"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func drawConsole(dev gfx.Device, snap Snapshot, textures, labels map[string]gpuTexture, used map[string]struct{}) {
	if !snap.Console.Open {
		return
	}
	if snap.Console.Desktop.Active {
		drawDesktop(dev, snap, textures, labels, used)
		return
	}
	gw, gh := snap.Screen.Width, snap.Screen.Height
	if gw < 320 || gh < 200 {
		return
	}
	padX := 24
	padY := 24
	if gw < 1280 {
		padX = 8
	}
	if gh < 720 {
		padY = 8
	}
	x := padX
	y := padY
	w := gw - 2*padX
	h := gh - 2*padY

	headerH := 38
	footerH := 32

	termBG := gfx.RGB(13, 17, 23)
	termHeader := gfx.RGB(22, 27, 34)
	termCursor := gfx.RGB(88, 166, 255)

	dev.FillRect(gfx.Rect{X: float32(x - 3), Y: float32(y - 3), W: float32(w + 6), H: float32(h + 6)}, loungeAccent)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, termBG)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(headerH)}, termHeader)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y + h - footerH), W: float32(w), H: float32(footerH)}, termHeader)

	title := "FES System Shell  ·  local console (no SSH/network)"
	if snap.Console.ScrollOffset > 0 {
		title = fmt.Sprintf("%s  ·  scroll +%d", title, snap.Console.ScrollOffset)
	}
	loungeLine(dev, labels, used, x+14, y+8, w-28, 22, true, loungeText, title)

	scale := 2
	charW := 8 * scale
	lineH := 18
	if w < consoleCols*charW+24 {
		scale = 1
		charW = 8
		lineH = 10
	}
	textX := x + 14
	textY := y + headerH + 8
	maxRows := (h - headerH - footerH - 16) / lineH
	if maxRows < 1 {
		maxRows = 1
	}

	for i, line := range snap.Console.Lines {
		if i >= maxRows {
			break
		}
		if line != "" {
			dev.DebugText(textX, textY+i*lineH, line, scale)
		}
	}

	if snap.Console.ScrollOffset == 0 && snap.Console.CursorRow >= 0 && snap.Console.CursorRow < maxRows {
		cx := textX + snap.Console.CursorCol*charW
		cy := textY + snap.Console.CursorRow*lineH
		if cx+charW <= x+w-8 {
			dev.FillRect(gfx.Rect{
				X: float32(cx),
				Y: float32(cy),
				W: float32(charW),
				H: float32(8 * scale),
			}, termCursor)
		}
	}

	hint := "Type commands  ·  exit or Ctrl-D to close  ·  Esc / " + snap.padHint("B") + " to close"
	drawFESLabel(dev, labels, used, "console-hint", x+14, y+h-footerH+7, w-28, 18, hint)
}
