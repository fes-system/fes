package tenfoot

import (
	"fmt"
	"image"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// The live picker keeps its rows, scroll position, file and swap semantics.
func machineMediaPanel(s Snapshot) bool {
	return s.Session.MediaSelector && s.Session.ControlsOpen && s.TapePicker.Medium != "" &&
		s.Screen.contentWidth() >= 690 && s.Screen.contentHeight() >= 390
}

func (s Snapshot) keyboardShortcutRect(p listPanel) rectI {
	word := s.padHint(s.TapePicker.KeyboardHint)
	width := max(211, retroMeasure(word, 22, gfx.WeightBold)+36)
	return rectI{p.X + p.W - 6 - width, p.Y + 6, width, 46}
}

func drawMachineMedia(dev gfx.Device, s Snapshot, p listPanel, labels map[string]gpuTexture, used map[string]struct{}) {
	m := s.TapePicker
	ink, paper := gfx.RGB(24, 33, 53), gfx.RGB(235, 228, 214)
	focus := gfx.RGB(175, 231, 187)
	title, device := "DISK DRIVE", "Commodore 1541"
	switch m.Medium {
	case "st-floppy":
		device = "Atari ST"
	case "amiga-floppy":
		device = "Amiga"
	case "pc-35", "pc-525":
		device = "PC floppy drive"
	case "cd-rom":
		title, device = "CD-ROM", "Optical drive"
	case "tape":
		title, device = "CASSETTE", "ZX Spectrum"
	case "disk":
		device = "ZX Spectrum"
	}
	if m.DriveLabel != "" && m.Medium != "cd-rom" {
		title += " " + m.DriveLabel
	}
	if m.Device != "" {
		device = m.Device
	}
	if m.Medium != "d64" {
		focus = gfx.RGB(255, 220, 96)
	}
	fill := func(x, y, w, h int, c gfx.Color) { fillRectI(dev, image.Rect(x, y, x+w, y+h), c) }
	line := func(key string, x, y, w, size int, c gfx.Color, text string) {
		drawRetroLine(dev, labels, used, key, x, y, w, size, gfx.WeightBold, c, text)
	}
	x, y, w := p.X, p.Y, p.W
	dev.SetBlend(gfx.BlendAlpha)
	fill(x+7, y+9, w, p.H, gfx.RGBA(6, 9, 21, 115))
	fill(x, y, w, p.H, ink)
	fill(x+3, y+3, w-6, p.H-6, paper)
	fill(x+6, y+6, w-12, 46, ink)
	line("drive-title", x+22, y+14, w-252, 25, paper, title)
	if m.KeyboardHint != "" {
		b := s.keyboardShortcutRect(p)
		word := s.padHint(m.KeyboardHint)
		line("drive-keys", b.X+b.W-18-retroMeasure(word, 22, gfx.WeightBold), b.Y+9, b.W, 22, focus, word)
	}
	drawMachineMedium(dev, rectI{x + 16, y + 60, 144, 104}, m.Medium)
	line("drive-model", x+168, y+79, w-196, 20, gfx.RGB(78, 75, 71), device)
	line("drive-medium", x+168, y+112, w-196, 26, ink, m.Current)
	for row := 0; row < p.Visible && p.Start+row < len(m.Rows); row++ {
		i := p.Start + row
		ry := p.rowY(row)
		color := gfx.RGB(223, 216, 203)
		if i == m.Index {
			fill(x+18, ry, w-36, p.RowH-4, ink)
			color = focus
		}
		fill(x+20, ry+2, w-40, p.RowH-8, color)
		line(fmt.Sprintf("drive-row-%d", row), x+34, ry+8, w-68, 23, ink, tapePickerRowLabel(m.Rows[i]))
	}
	status := strings.TrimSpace(m.Status)
	if status == "" {
		status = m.Path
	}
	by := y + p.H - p.FooterH
	for i, text := range gfx.WrapTextWeight(status, 19, w-52, 2, gfx.WeightRegular) {
		drawRetroLine(dev, labels, used, fmt.Sprintf("drive-status-%d", i), x+26, by+i*23, w-52, 19, gfx.WeightRegular, ink, text)
	}
	hintWidth := w - 52
	if len(m.Rows) > p.Visible {
		count := fmt.Sprintf("%d / %d", m.Index+1, len(m.Rows))
		width := retroMeasure(count, 20, gfx.WeightBold)
		line("drive-index", x+w-26-width, by+56, width, 20, ink, count)
		hintWidth -= width + 18
	}
	hint := s.padHint(m.Hint)
	size := 20
	for size > 15 && retroMeasure(hint, size, gfx.WeightBold) > hintWidth {
		size--
	}
	line("drive-hint", x+26, by+56, hintWidth, size, ink, hint)
}
